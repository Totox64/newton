// Package dockerproxy relaie l'API Docker d'une exécution d'agent vers le Docker réservé aux agents,
// en notant ce qu'elle crée pour tout supprimer à la fin.
package dockerproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
)

// created repère les créations à étiqueter et à noter : conteneurs, réseaux et volumes nommés,
// avec ou sans préfixe de version de l'API.
var created = regexp.MustCompile(`^(?:/v[0-9.]+)?/(containers|networks|volumes)/create$`)

// Étiquettes posées sur tout ce qu'une exécution crée : le dossier de données de l'instance, et l'exécution.
const (
	LabelData = "newton.data"
	LabelRun  = "newton.run"
)

// build repère la construction d'une image.
var build = regexp.MustCompile(`^(?:/v[0-9.]+)?/build$`)

// requestTimeout borne chaque requête de nettoyage : une suppression lente n'empêche pas les suivantes.
var requestTimeout = 30 * time.Second

// pendingWait borne l'attente des créations en cours à la fermeture.
var pendingWait = 30 * time.Second

// maxCreateBody est la taille au-delà de laquelle un corps de création est relayé sans étiquettes.
const maxCreateBody = 8 << 20

// Proxy écoute sur le socket d'une exécution et relaie vers le démon.
type Proxy struct {
	path   string
	daemon string
	srv    *http.Server
	ln     net.Listener

	labels  map[string]string // étiquettes ajoutées aux créations
	cgroup  string            // groupe parent imposé aux conteneurs et aux constructions d'image, vide pour aucun
	tmpDir  string            // what the agent sees as /tmp, empty when it is the one of the machine
	pending sync.WaitGroup    // créations en cours dans le démon

	mu         sync.Mutex
	closed     bool
	containers []string
	networks   []string
	volumes    []string
	made       bool // the run may have created something in the daemon
}

func dialer(sock string) func(ctx context.Context, _, _ string) (net.Conn, error) {
	return func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}
}

// Start écoute sur socketPath (lisible par l'utilisateur seul) et relaie chaque requête vers daemonSock.
// Si le démon est absent, l'agent reçoit une erreur 502 à chaque requête : il ne voit jamais un autre démon.
func Start(socketPath, daemonSock string) (*Proxy, error) {
	return StartLabeled(socketPath, daemonSock, nil)
}

// StartLabeled est Start, avec des étiquettes ajoutées à tout conteneur, réseau et volume créé. À la fermeture,
// ce qui porte l'étiquette newton.run est supprimé, même si sa création n'a fini qu'après la fin de l'exécution.
func StartLabeled(socketPath, daemonSock string, labels map[string]string) (*Proxy, error) {
	return StartWith(socketPath, daemonSock, Options{Labels: labels})
}

// Options règle un proxy.
type Options struct {
	Labels map[string]string // étiquettes ajoutées à tout ce qui est créé
	// CgroupParent : groupe de processus (slice systemd) imposé à tout conteneur créé et à toute construction
	// d'image, quoi que demande l'agent. Vide : rien n'est imposé.
	CgroupParent string
	// TmpDir is the directory the agent sees as /tmp: the sources of bind mounts under /tmp are moved into it, as
	// the daemon only knows the /tmp of the machine. Empty: nothing is moved.
	TmpDir string
}

// StartWith est StartLabeled avec toutes les options.
func StartWith(socketPath, daemonSock string, o Options) (*Proxy, error) {
	labels := o.Labels
	os.Remove(socketPath)
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return nil, fmt.Errorf("proxy Docker : %w", err)
	}
	if err := os.Chmod(socketPath, 0o600); err != nil {
		ln.Close()
		return nil, fmt.Errorf("proxy Docker : %w", err)
	}
	p := &Proxy{path: socketPath, daemon: daemonSock, ln: ln, labels: labels, cgroup: o.CgroupParent, tmpDir: o.TmpDir}
	rp := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host, r.Out.Host = "http", "docker", "docker"
		},
		Transport:      &http.Transport{DialContext: dialer(daemonSock)},
		FlushInterval:  -1, // journaux et attachements en flux : rien n'est retenu
		ModifyResponse: p.record,
		ErrorHandler:   p.failed,
		ErrorLog:       log.New(io.Discard, "", 0), // une ligne par appel de l'agent noierait le journal de Newton
	}
	p.srv = &http.Server{Handler: p.handler(rp), ReadHeaderTimeout: 10 * time.Second}
	go p.srv.Serve(ln)
	return p, nil
}

// unavailableMessage est affiché par le CLI docker (« Error response from daemon: … ») quand le démon ne répond pas.
const unavailableMessage = "Le Docker réservé aux agents de Newton n'est pas installé ou est arrêté " +
	"(scripts/docker-agents.sh install). N'utilise pas d'autre Docker : fais sans, ou signale-le dans ta partie."

// unavailable répond à l'agent quand le Docker réservé ne répond pas, dans le format d'erreur de l'API Docker.
func unavailable(w http.ResponseWriter, _ *http.Request, _ error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	json.NewEncoder(w).Encode(map[string]string{"message": unavailableMessage})
}

// failed handles a request the daemon did not answer. A creation that failed after the connection was
// established may have succeeded in the daemon.
func (p *Proxy) failed(w http.ResponseWriter, r *http.Request, err error) {
	if r.Method == http.MethodPost && created.MatchString(r.URL.Path) && !unreachable(err) {
		p.setMade()
	}
	unavailable(w, r, err)
}

func (p *Proxy) setMade() {
	p.mu.Lock()
	p.made = true
	p.mu.Unlock()
}

// unreachable reports whether err means the connection to the daemon could not be opened.
func unreachable(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

// handler enveloppe le relais : les créations reçoivent les étiquettes, et sont suivies jusqu'à la réponse du démon.
func (p *Proxy) handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && p.cgroup != "" && build.MatchString(r.URL.Path) {
			q := r.URL.Query()
			q.Set("cgroupparent", p.cgroup)
			r.URL.RawQuery = q.Encode()
		}
		if r.Method != http.MethodPost || !created.MatchString(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			unavailable(w, r, nil)
			return
		}
		p.pending.Add(1)
		p.mu.Unlock()
		defer p.pending.Done()
		cgroup, tmpDir := "", ""
		if strings.HasSuffix(r.URL.Path, "/containers/create") {
			cgroup, tmpDir = p.cgroup, p.tmpDir
		}
		if len(p.labels) > 0 || cgroup != "" || tmpDir != "" {
			rewriteCreate(r, p.labels, cgroup, tmpDir)
		}
		// Le démon finit sa création même si l'agent coupe sa requête : Close l'attend, puis la supprime.
		next.ServeHTTP(noNotify{w}, r.WithContext(context.WithoutCancel(r.Context())))
	})
}

// noNotify cache http.CloseNotifier : sinon ReverseProxy annulerait la requête au démon dès que l'agent coupe.
type noNotify struct{ http.ResponseWriter }

func (n noNotify) Unwrap() http.ResponseWriter { return n.ResponseWriter }

// rewriteCreate ajoute labels au champ Labels du corps JSON de la requête, en gardant ceux de l'agent, et impose
// cgroup (s'il n'est pas vide) comme HostConfig.CgroupParent, écrasant la valeur de l'agent. With a tmpDir, the bind
// mounts from /tmp are moved into it.
// Un corps illisible ou trop gros est relayé tel quel.
func rewriteCreate(r *http.Request, labels map[string]string, cgroup, tmpDir string) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxCreateBody+1))
	r.Body.Close()
	set := func(b []byte) {
		r.Body = io.NopCloser(bytes.NewReader(b))
		r.ContentLength = int64(len(b))
		r.Header.Set("Content-Length", fmt.Sprint(len(b)))
	}
	if err != nil || len(raw) > maxCreateBody {
		// Rien d'exploitable : on rend ce qui a été lu, le démon répondra comme il l'entend.
		set(raw)
		return
	}
	body := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(raw)) > 0 && json.Unmarshal(raw, &body) != nil {
		set(raw)
		return
	}
	own := map[string]string{}
	if l, ok := body["Labels"]; ok && string(l) != "null" {
		if json.Unmarshal(l, &own) != nil {
			set(raw)
			return
		}
	}
	for k, v := range labels {
		own[k] = v
	}
	if len(labels) > 0 {
		body["Labels"], _ = json.Marshal(own)
	}
	h, hasHost := body["HostConfig"]
	hasHost = hasHost && string(h) != "null"
	if cgroup != "" || (tmpDir != "" && hasHost) {
		host := map[string]json.RawMessage{}
		if hasHost && json.Unmarshal(h, &host) != nil {
			set(raw)
			return
		}
		if cgroup != "" {
			host["CgroupParent"], _ = json.Marshal(cgroup)
		}
		if tmpDir != "" {
			moveMounts(host, tmpDir)
		}
		body["HostConfig"], _ = json.Marshal(host)
	}
	out, err := json.Marshal(body)
	if err != nil {
		set(raw)
		return
	}
	set(out)
}

// moveMounts replaces /tmp with tmpDir in the sources of the bind mounts of a HostConfig, in both of the forms of
// the API (Binds and Mounts). A field of an unexpected shape is left as it is, for the daemon to refuse.
func moveMounts(host map[string]json.RawMessage, tmpDir string) {
	var binds []string
	if json.Unmarshal(host["Binds"], &binds) == nil && len(binds) > 0 {
		for i, b := range binds {
			source, rest, _ := strings.Cut(b, ":")
			if moved, ok := moveSource(source, tmpDir); ok {
				binds[i] = moved + ":" + rest
			}
		}
		host["Binds"], _ = json.Marshal(binds)
	}
	var mounts []map[string]json.RawMessage
	if json.Unmarshal(host["Mounts"], &mounts) == nil && len(mounts) > 0 {
		for _, m := range mounts {
			var kind, source string
			if json.Unmarshal(m["Type"], &kind) != nil || kind != "bind" || json.Unmarshal(m["Source"], &source) != nil {
				continue
			}
			if moved, ok := moveSource(source, tmpDir); ok {
				m["Source"], _ = json.Marshal(moved)
			}
		}
		host["Mounts"], _ = json.Marshal(mounts)
	}
}

// moveSource moves a path under /tmp into tmpDir. A name without a leading slash is a volume, not a path.
func moveSource(source, tmpDir string) (string, bool) {
	rest, ok := strings.CutPrefix(path.Clean(source), "/tmp")
	if !ok || (rest != "" && rest[0] != '/') {
		return "", false
	}
	return tmpDir + rest, true
}

// record note l'identifiant de ce que l'agent vient de créer.
func (p *Proxy) record(resp *http.Response) error {
	m := created.FindStringSubmatch(resp.Request.URL.Path)
	if resp.Request.Method != http.MethodPost || resp.StatusCode != http.StatusCreated || m == nil {
		return nil
	}
	p.setMade() // before reading the body: the resource exists even if the answer is unreadable
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if err != nil {
		return err
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	var v struct{ Id, Name string }
	if json.Unmarshal(body, &v) != nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case m[1] == "containers" && v.Id != "":
		p.containers = append(p.containers, v.Id)
	case m[1] == "networks" && v.Id != "":
		p.networks = append(p.networks, v.Id)
	case m[1] == "volumes" && v.Name != "":
		p.volumes = append(p.volumes, v.Name)
	}
	return nil
}

func client(daemon string) *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: dialer(daemon), DisableKeepAlives: true}}
}

// item est un conteneur, un réseau ou un volume vu par le démon.
type item struct {
	ID     string
	Labels map[string]string
}

// list rend ce qui porte l'étiquette label (« clé=valeur »), par genre : containers, networks ou volumes.
func list(ctx context.Context, c *http.Client, kind, label string) ([]item, error) {
	filters, _ := json.Marshal(map[string][]string{"label": {label}})
	q := url.Values{"filters": {string(filters)}}
	path := "/" + kind
	switch kind {
	case "containers":
		path += "/json"
		q.Set("all", "1")
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+path+"?"+q.Encode(), nil)
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("liste %s : code %d", kind, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	var out []item
	if kind == "volumes" {
		var v struct {
			Volumes []struct {
				Name   string
				Labels map[string]string
			}
		}
		if err := json.Unmarshal(body, &v); err != nil {
			return nil, err
		}
		for _, x := range v.Volumes {
			out = append(out, item{x.Name, x.Labels})
		}
		return out, nil
	}
	var v []struct {
		Id     string
		Labels map[string]string
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, err
	}
	for _, x := range v {
		out = append(out, item{x.Id, x.Labels})
	}
	return out, nil
}

// del supprime une ressource. Ce qui a déjà disparu (404) n'est pas une erreur.
func del(ctx context.Context, c *http.Client, path string) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodDelete, "http://docker"+path, nil)
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("suppression %s : code %d", path, resp.StatusCode)
	}
	return nil
}

// deletePath rend la requête de suppression d'une ressource.
func deletePath(kind, id string) string {
	switch kind {
	case "containers":
		return "/containers/" + id + "?force=1&v=1"
	case "volumes":
		return "/volumes/" + id + "?force=1"
	}
	return "/" + kind + "/" + id
}

// Close arrête d'écouter, attend les créations en cours, puis supprime les conteneurs (de force, avec leurs
// volumes anonymes), les réseaux et les volumes créés par l'exécution : ce qu'elle a noté, et ce qui porte
// son étiquette newton.run. Chaque suppression a son délai : une lente n'empêche pas les suivantes.
// Ce qui a déjà disparu n'est pas une erreur.
// Docker is optional: a list that fails because the daemon cannot be reached is ignored when the run cannot
// have created anything.
func (p *Proxy) Close(ctx context.Context) error {
	p.srv.Close()
	os.Remove(p.path)
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	done := make(chan struct{})
	go func() { p.pending.Wait(); close(done) }()
	abandoned := false
	select {
	case <-done:
	case <-time.After(pendingWait):
		abandoned = true
	case <-ctx.Done():
		abandoned = true
	}
	p.mu.Lock()
	made := p.made || abandoned
	byKind := map[string][]string{"containers": p.containers, "networks": p.networks, "volumes": p.volumes}
	p.containers, p.networks, p.volumes = nil, nil, nil
	p.mu.Unlock()
	c := client(p.daemon)
	defer c.CloseIdleConnections()
	var errs []error
	if mark := p.labels[LabelRun]; mark != "" {
		for kind := range byKind {
			items, err := list(ctx, c, kind, LabelRun+"="+mark)
			if err != nil {
				if made || !unreachable(err) {
					errs = append(errs, err)
				}
				continue
			}
			for _, it := range items {
				byKind[kind] = append(byKind[kind], it.ID)
			}
		}
	}
	// Conteneurs d'abord : ils tiennent les réseaux et les volumes.
	for _, kind := range []string{"containers", "networks", "volumes"} {
		seen := map[string]bool{}
		for _, id := range byKind[kind] {
			if seen[id] {
				continue
			}
			seen[id] = true
			if err := del(ctx, c, deletePath(kind, id)); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// Sweep supprime ce qu'une instance précédente a laissé : conteneurs, réseaux et volumes étiquetés
// newton.data=dataLabel dont newton.run ne commence pas par keepPrefix (l'instance courante).
// Le dossier de données étant verrouillé, une autre instance en cours n'a jamais cette étiquette.
func Sweep(ctx context.Context, daemonSock, dataLabel, keepPrefix string) error {
	c := client(daemonSock)
	defer c.CloseIdleConnections()
	var errs []error
	for _, kind := range []string{"containers", "networks", "volumes"} {
		items, err := list(ctx, c, kind, LabelData+"="+dataLabel)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, it := range items {
			if run := it.Labels[LabelRun]; keepPrefix != "" && strings.HasPrefix(run, keepPrefix) {
				continue
			}
			if err := del(ctx, c, deletePath(kind, it.ID)); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// Info rend le pilote de cgroup du démon (« systemd » ou « cgroupfs ») et la version de cgroup (« 2 »).
func Info(daemonSock string) (driver, cgroupVersion string, err error) {
	c := &http.Client{Transport: &http.Transport{DialContext: dialer(daemonSock)}, Timeout: 3 * time.Second}
	resp, err := c.Get("http://docker/info")
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("info du démon : code %d", resp.StatusCode)
	}
	var v struct{ CgroupDriver, CgroupVersion string }
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&v); err != nil {
		return "", "", err
	}
	return v.CgroupDriver, v.CgroupVersion, nil
}

// Available dit si le démon répond, en moins de 2 secondes.
func Available(daemonSock string) bool {
	c := &http.Client{Transport: &http.Transport{DialContext: dialer(daemonSock)}, Timeout: 2 * time.Second}
	resp, err := c.Get("http://docker/_ping")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
