// Package navigateur pilote le Chrome installé sur la machine, sans affichage, par son protocole de débogage sur un
// tube : ni Node, ni WebSocket, ni dépendance. C'est la commande « newton navigateur » de l'Auditeur.
package navigateur

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// ErrNoChrome : aucun Chrome à lancer.
var ErrNoChrome = errors.New("google-chrome est introuvable sur cette machine. Installe Chrome, puis relance l'audit.")

// Find rend l'exécutable de Chrome : bin s'il est donné, sinon le premier nom connu présent sur le PATH.
func Find(bin string) (string, error) {
	names := []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"}
	if bin != "" {
		names = []string{bin}
	}
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", ErrNoChrome
}

const shortcutPrefix = "newton-nav-"

// sweepShortcuts retire les raccourcis devenus vides de sens : ceux d'une commande tuée net, dont le profil a
// depuis été supprimé.
func sweepShortcuts() {
	links, _ := filepath.Glob("/tmp/" + shortcutPrefix + "*/t")
	for _, link := range links {
		if _, err := os.Stat(link); errors.Is(err, os.ErrNotExist) && os.Remove(link) == nil {
			os.Remove(filepath.Dir(link))
		}
	}
}

// chrome est un Chrome lancé, attaché à un seul onglet.
type chrome struct {
	cmd     *exec.Cmd
	in      *os.File // ce que Chrome lit
	out     *bufio.Reader
	outFile *os.File
	short   string // dossier du raccourci vers TMPDIR
	session string
	next    int
	loading bool // l'onglet charge une page
	loaded  int  // événements « page chargée » reçus
}

type message struct {
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// launch démarre Chrome avec son profil dans dir. Il n'atteint que l'adresse allowed (« 127.0.0.1:port ») : tout
// le reste part vers un mandataire fermé. L'annulation de ctx le tue.
func launch(ctx context.Context, path, dir, allowed string) (started *chrome, err error) {
	// Chrome crée un socket sous TMPDIR, et le système borne la longueur de son chemin : il passe par un raccourci
	// court, les fichiers restant dans dir. Un dossier de données au chemin long le ferait sinon planter.
	sweepShortcuts()
	short, err := os.MkdirTemp("/tmp", shortcutPrefix)
	if err != nil {
		return nil, err
	}
	tmp := filepath.Join(short, "t")
	if err := os.Symlink(dir, tmp); err != nil {
		os.RemoveAll(short)
		return nil, err
	}
	defer func() {
		if started == nil {
			os.RemoveAll(short)
		}
	}()
	toChrome, in, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	out, fromChrome, err := os.Pipe()
	if err != nil {
		toChrome.Close()
		in.Close()
		return nil, err
	}
	cmd := exec.CommandContext(ctx, path,
		// Sans bac à sable : Chrome n'atteint que la copie, et son bac à sable peut manquer (conteneur, CI).
		"--headless=new", "--no-sandbox", "--disable-gpu", "--no-first-run", "--no-default-browser-check",
		"--disable-background-networking", "--disable-breakpad", "--remote-debugging-pipe",
		// Sans le trousseau du bureau : son attente retarderait la première page de 25 secondes.
		"--password-store=basic",
		"--user-data-dir="+filepath.Join(dir, "profil"),
		"--proxy-server=127.0.0.1:1", "--proxy-bypass-list=<-loopback>;"+allowed,
		"about:blank")
	cmd.Env = append(os.Environ(), "TMPDIR="+tmp, "XDG_CONFIG_HOME="+dir, "XDG_CACHE_HOME="+dir)
	cmd.ExtraFiles = []*os.File{toChrome, fromChrome} // descripteurs 3 et 4, attendus par --remote-debugging-pipe
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	err = cmd.Start()
	toChrome.Close()
	fromChrome.Close()
	if err != nil {
		in.Close()
		out.Close()
		return nil, fmt.Errorf("lancement de Chrome : %w", err)
	}
	c := &chrome{cmd: cmd, in: in, out: bufio.NewReader(out), outFile: out, short: short}
	var target struct {
		TargetID string `json:"targetId"`
	}
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	err = c.call("Target.createTarget", map[string]any{"url": "about:blank"}, &target)
	if err == nil {
		err = c.call("Target.attachToTarget", map[string]any{"targetId": target.TargetID, "flatten": true}, &attached)
	}
	if err == nil {
		c.session = attached.SessionID
		err = c.call("Page.enable", nil, nil)
	}
	if err != nil {
		c.close()
		return nil, fmt.Errorf("démarrage de Chrome : %w", err)
	}
	return c, nil
}

// close arrête Chrome et tous ses processus, et attend sa fin.
func (c *chrome) close() {
	if c.session != "" {
		c.session = ""
		c.call("Browser.close", nil, nil) // arrêt propre : ses enfants sortent avec lui
	}
	c.in.Close()
	done := make(chan struct{})
	go func() {
		c.cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
	syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL)
	<-done
	c.outFile.Close()
	os.RemoveAll(c.short) // le raccourci seulement : RemoveAll ne suit pas les liens
}

// call envoie une demande et lit les messages jusqu'à sa réponse, en notant les événements de chargement.
func (c *chrome) call(method string, params, result any) error {
	c.next++
	req := map[string]any{"id": c.next, "method": method}
	if params != nil {
		req["params"] = params
	}
	if c.session != "" {
		req["sessionId"] = c.session
	}
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if _, err := c.in.Write(append(b, 0)); err != nil {
		return fmt.Errorf("Chrome ne répond plus : %w", err)
	}
	for {
		raw, err := c.out.ReadBytes(0)
		if err != nil {
			return fmt.Errorf("Chrome ne répond plus : %w", err)
		}
		var m message
		if err := json.Unmarshal(raw[:len(raw)-1], &m); err != nil {
			return fmt.Errorf("réponse de Chrome illisible : %w", err)
		}
		switch m.Method {
		case "Page.frameStartedLoading":
			c.loading = true
		case "Page.frameStoppedLoading":
			c.loading = false
		case "Page.loadEventFired":
			c.loaded++
		}
		if m.ID != c.next {
			continue
		}
		if m.Error != nil {
			return fmt.Errorf("%s : %s", method, m.Error.Message)
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(m.Result, result)
	}
}

// eval évalue une expression dans la page et range sa valeur dans result (nil : ignorée).
func (c *chrome) eval(expr string, result any) error {
	var r struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		Exception *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := c.call("Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true}, &r); err != nil {
		return err
	}
	if r.Exception != nil {
		return fmt.Errorf("erreur dans la page : %s", r.Exception.Text)
	}
	if result == nil || len(r.Result.Value) == 0 {
		return nil
	}
	return json.Unmarshal(r.Result.Value, result)
}

// settle attend que l'onglet ait fini de charger : un clic peut ouvrir une autre page un instant après.
func (c *chrome) settle(ctx context.Context) error {
	wait := 200 * time.Millisecond
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		wait = 50 * time.Millisecond
		// Une évaluation lit les événements arrivés entre-temps ; elle échoue pendant un changement de page.
		var state string
		err := c.eval("document.readyState", &state)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil && state == "complete" && !c.loading {
			return nil
		}
	}
}
