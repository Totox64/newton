package navigateur

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Variables posées par Newton pour la passe ergonomie.
const (
	EnvCopy   = "NEWTON_COPIE"      // adresse de la copie isolée, « http://127.0.0.1:port »
	EnvDir    = "NEWTON_AUDIT_DIR"  // dossier jetable de l'audit
	EnvChrome = "NEWTON_CHROME_BIN" // exécutable de Chrome ; vide : cherché sur le PATH
)

// Sous-dossiers du dossier de l'audit : les captures, et le profil de Chrome.
const (
	CaptureDir = "captures"
	browserDir = "navigateur"
)

// Timeout borne chaque appel de la commande.
const Timeout = 60 * time.Second

const help = `usage : newton navigateur <<'FIN'
<une action par ligne>
FIN

Chaque appel ouvre un navigateur neuf sur la copie isolée, joue les actions dans l'ordre, puis le ferme : commence
par « ouvrir ». Rien n'est gardé d'un appel à l'autre, hormis ce qui est enregistré dans la copie.

  taille <largeur> <hauteur>    taille de la fenêtre, en pixels (1280 900 au départ)
  ouvrir /chemin                ouvre une page de la copie, par exemple « ouvrir /a-traiter »
  cliquer <texte ou sélecteur>  clique sur un sélecteur CSS, ou sur le lien ou bouton de ce texte
  remplir <sélecteur> <texte>   remplit un champ ; le sélecteur est sans espace
  texte                         affiche le texte visible de la page
  structure                     affiche l'arbre d'accessibilité de la page (rôles, noms, états)
  capture nom.png               capture la fenêtre ; nom simple, en .png

Lignes vides et lignes commençant par # : ignorées. La première action qui échoue arrête l'appel.
`

type action struct {
	line, verb, arg, text string
	width, height         int
}

// CaptureName est la forme d'un nom de capture : un nom simple en .png.
var CaptureName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*\.png$`)

// parse lit toutes les actions avant de lancer Chrome : une ligne refusée ne laisse rien se jouer.
func parse(r io.Reader) ([]action, error) {
	var out []action
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		verb, rest, _ := strings.Cut(line, " ")
		a := action{line: line, verb: verb, arg: strings.TrimSpace(rest)}
		var err error
		switch verb {
		case "taille":
			w, h, _ := strings.Cut(a.arg, " ")
			a.width, _ = strconv.Atoi(w)
			a.height, _ = strconv.Atoi(strings.TrimSpace(h))
			if a.width < 200 || a.width > 4000 || a.height < 200 || a.height > 4000 {
				err = errors.New("taille attendue : largeur et hauteur entre 200 et 4000")
			}
		case "ouvrir":
			// Un chemin de la copie seulement : « //hôte » et « /\hôte » désigneraient une autre machine.
			if !strings.HasPrefix(a.arg, "/") || strings.HasPrefix(a.arg, "//") || strings.Contains(a.arg, `\`) {
				err = errors.New("seul un chemin de la copie est accepté, par exemple « ouvrir /projets »")
			}
		case "cliquer":
			if a.arg == "" {
				err = errors.New("cliquer : donne un texte ou un sélecteur")
			}
		case "remplir":
			var ok bool
			if a.arg, a.text, ok = strings.Cut(a.arg, " "); !ok {
				err = errors.New("remplir : donne un sélecteur puis un texte")
			}
		case "texte", "structure":
			if a.arg != "" {
				err = fmt.Errorf("%s ne prend pas d'argument", verb)
			}
		case "capture":
			if !CaptureName.MatchString(a.arg) {
				err = errors.New("nom de capture refusé : un nom simple en .png, sans dossier")
			}
		default:
			err = fmt.Errorf("action inconnue : %q (voir « newton navigateur --aide »)", verb)
		}
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, errors.New("aucune action sur l'entrée standard (voir « newton navigateur --aide »)")
	}
	return out, nil
}

// Command joue « newton navigateur » et rend son code de sortie.
func Command(args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	if len(args) == 1 && args[0] == "--aide" {
		io.WriteString(stdout, help)
		return 0
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "newton navigateur :", err)
		return 1
	}
	if len(args) != 0 {
		return fail(errors.New("les actions se donnent sur l'entrée standard (voir « newton navigateur --aide »)"))
	}
	base, dir := getenv(EnvCopy), getenv(EnvDir)
	u, err := url.Parse(base)
	if base == "" || dir == "" || err != nil || u.Hostname() != "127.0.0.1" || u.Port() == "" {
		return fail(errors.New("se lance depuis la passe ergonomie de l'Auditeur, qui fournit la copie à parcourir"))
	}
	actions, err := parse(stdin)
	if err != nil {
		return fail(err)
	}
	path, err := Find(getenv(EnvChrome))
	if err != nil {
		return fail(err)
	}
	stopped, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	ctx, cancel := context.WithTimeout(stopped, Timeout)
	defer cancel()
	if err := play(ctx, path, base, dir, u.Host, actions, stdout); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("appel trop long (plus de %s) : découpe-le", Timeout)
		}
		return fail(err)
	}
	return 0
}

func play(ctx context.Context, path, base, dir, allowed string, actions []action, out io.Writer) error {
	root := filepath.Join(dir, browserDir)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	// Un dossier par appel : deux appels simultanés ne se disputent pas un profil.
	profile, err := os.MkdirTemp(root, "p")
	if err != nil {
		return err
	}
	defer removeAll(profile)
	c, err := launch(ctx, path, profile, allowed)
	if err != nil {
		return err
	}
	defer c.close()
	if err := c.resize(1280, 900); err != nil {
		return err
	}
	for _, a := range actions {
		fmt.Fprintf(out, "> %s\n", a.line)
		if err := c.play(ctx, a, base, dir, out); err != nil {
			return fmt.Errorf("« %s » : %w", a.line, err)
		}
	}
	return nil
}

// removeAll insiste : un processus de Chrome en train de finir peut encore écrire dans son profil.
func removeAll(dir string) {
	for range 20 {
		if os.RemoveAll(dir) == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (c *chrome) resize(width, height int) error {
	return c.call("Emulation.setDeviceMetricsOverride", map[string]any{"width": width, "height": height, "deviceScaleFactor": 1, "mobile": false}, nil)
}

func (c *chrome) play(ctx context.Context, a action, base, dir string, out io.Writer) error {
	switch a.verb {
	case "taille":
		if err := c.resize(a.width, a.height); err != nil {
			return err
		}
		return c.settle(ctx)
	case "ouvrir":
		var r struct {
			ErrorText string `json:"errorText"`
		}
		if err := c.call("Page.navigate", map[string]any{"url": base + a.arg}, &r); err != nil {
			return err
		}
		if r.ErrorText != "" {
			return errors.New(r.ErrorText)
		}
		return c.settle(ctx)
	case "cliquer":
		return c.act(ctx, clickScript, a.arg, "")
	case "remplir":
		return c.act(ctx, fillScript, a.arg, a.text)
	case "texte":
		var text string
		if err := c.eval(`document.body ? document.body.innerText : ""`, &text); err != nil {
			return err
		}
		fmt.Fprintln(out, text)
	case "structure":
		return c.tree(out)
	case "capture":
		var r struct {
			Data string `json:"data"`
		}
		if err := c.call("Page.captureScreenshot", map[string]any{"format": "png"}, &r); err != nil {
			return err
		}
		png, err := base64.StdEncoding.DecodeString(r.Data)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(dir, CaptureDir), 0o700); err != nil {
			return err
		}
		path := filepath.Join(dir, CaptureDir, a.arg)
		if err := os.WriteFile(path, png, 0o600); err != nil {
			return err
		}
		fmt.Fprintln(out, path)
	}
	return nil
}

// clickScript clique sur le sélecteur CSS s'il désigne un élément, sinon sur le contrôle qui porte ce texte.
const clickScript = `(target) => {
	let el = null;
	try { el = document.querySelector(target) } catch {}
	if (!el) {
		const all = [...document.querySelectorAll("a,button,summary,label,input[type=submit],input[type=button],[role=button],[role=tab],[role=switch]")];
		const names = e => [e.innerText, e.value, e.getAttribute("aria-label"), e.title].map(s => String(s || "").trim());
		const shown = all.filter(e => e.getClientRects().length);
		el = shown.find(e => names(e).includes(target)) || shown.find(e => names(e).some(n => n.includes(target)));
	}
	if (!el) return "aucun élément pour ce texte ou ce sélecteur";
	if (el.disabled) return "l'élément est désactivé";
	el.scrollIntoView({block: "center"});
	el.click();
	return "";
}`

const fillScript = `(target, text) => {
	const el = document.querySelector(target);
	if (!el || !("value" in el)) return "aucun champ pour ce sélecteur";
	el.focus();
	el.value = text;
	el.dispatchEvent(new Event("input", {bubbles: true}));
	el.dispatchEvent(new Event("change", {bubbles: true}));
	return "";
}`

// act appelle un script de la page, qui rend "" ou pourquoi il n'a rien fait, puis attend la fin du chargement.
func (c *chrome) act(ctx context.Context, script, target, text string) error {
	args, err := json.Marshal([]string{target, text})
	if err != nil {
		return err
	}
	var refused string
	if err := c.eval(fmt.Sprintf("(%s)(...%s)", script, args), &refused); err != nil {
		return err
	}
	if refused != "" {
		return errors.New(refused)
	}
	return c.settle(ctx)
}

type axValue struct {
	Value any `json:"value"`
}

type axNode struct {
	ID         string   `json:"nodeId"`
	Parent     string   `json:"parentId"`
	Ignored    bool     `json:"ignored"`
	Role       axValue  `json:"role"`
	Name       axValue  `json:"name"`
	Value      axValue  `json:"value"`
	Children   []string `json:"childIds"`
	Properties []struct {
		Name  string  `json:"name"`
		Value axValue `json:"value"`
	} `json:"properties"`
}

// tree écrit l'arbre d'accessibilité, sans les nœuds de pure mise en page.
func (c *chrome) tree(out io.Writer) error {
	var r struct {
		Nodes []axNode `json:"nodes"`
	}
	if err := c.call("Accessibility.getFullAXTree", nil, &r); err != nil {
		return err
	}
	byID := map[string]axNode{}
	for _, n := range r.Nodes {
		byID[n.ID] = n
	}
	var walk func(n axNode, depth int)
	walk = func(n axNode, depth int) {
		role, _ := n.Role.Value.(string)
		name, _ := n.Name.Value.(string)
		if role == "InlineTextBox" {
			return
		}
		if !n.Ignored && role != "none" && !(role == "generic" && name == "") {
			line := strings.Repeat("  ", depth) + role
			if name != "" {
				line += " " + strconv.Quote(name)
			}
			if n.Value.Value != nil && n.Value.Value != "" {
				line += fmt.Sprintf(" valeur=%q", fmt.Sprint(n.Value.Value))
			}
			for _, p := range n.Properties {
				switch p.Name {
				case "disabled", "checked", "expanded", "required", "invalid", "level", "description":
					if v := fmt.Sprint(p.Value.Value); v != "false" {
						line += " " + p.Name + "=" + v
					}
				}
			}
			fmt.Fprintln(out, line)
			depth++
		}
		for _, id := range n.Children {
			if child, ok := byID[id]; ok {
				walk(child, depth)
			}
		}
	}
	for _, n := range r.Nodes {
		if n.Parent == "" {
			walk(n, 0)
		}
	}
	return nil
}
