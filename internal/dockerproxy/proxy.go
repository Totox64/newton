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
	"os"
	"regexp"
	"sync"
	"time"
)

// created repère les créations à noter : conteneurs et réseaux, avec ou sans préfixe de version de l'API.
var created = regexp.MustCompile(`^(?:/v[0-9.]+)?/(containers|networks)/create$`)

// Proxy écoute sur le socket d'une exécution et relaie vers le démon.
type Proxy struct {
	path   string
	daemon string
	srv    *http.Server
	ln     net.Listener

	mu         sync.Mutex
	containers []string
	networks   []string
}

func dialer(sock string) func(ctx context.Context, _, _ string) (net.Conn, error) {
	return func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}
}

// Start écoute sur socketPath (lisible par l'utilisateur seul) et relaie chaque requête vers daemonSock.
// Si le démon est absent, l'agent reçoit une erreur 502 à chaque requête : il ne voit jamais un autre démon.
func Start(socketPath, daemonSock string) (*Proxy, error) {
	os.Remove(socketPath)
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return nil, fmt.Errorf("proxy Docker : %w", err)
	}
	if err := os.Chmod(socketPath, 0o600); err != nil {
		ln.Close()
		return nil, fmt.Errorf("proxy Docker : %w", err)
	}
	p := &Proxy{path: socketPath, daemon: daemonSock, ln: ln}
	rp := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host, r.Out.Host = "http", "docker", "docker"
		},
		Transport:      &http.Transport{DialContext: dialer(daemonSock)},
		FlushInterval:  -1, // journaux et attachements en flux : rien n'est retenu
		ModifyResponse: p.record,
		ErrorHandler:   unavailable,
		ErrorLog:       log.New(io.Discard, "", 0), // une ligne par appel de l'agent noierait le journal de Newton
	}
	p.srv = &http.Server{Handler: rp, ReadHeaderTimeout: 10 * time.Second}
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

// record note l'identifiant de ce que l'agent vient de créer.
func (p *Proxy) record(resp *http.Response) error {
	m := created.FindStringSubmatch(resp.Request.URL.Path)
	if resp.Request.Method != http.MethodPost || resp.StatusCode != http.StatusCreated || m == nil {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if err != nil {
		return err
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	var v struct{ Id string }
	if json.Unmarshal(body, &v) == nil && v.Id != "" {
		p.mu.Lock()
		if m[1] == "containers" {
			p.containers = append(p.containers, v.Id)
		} else {
			p.networks = append(p.networks, v.Id)
		}
		p.mu.Unlock()
	}
	return nil
}

// Close arrête d'écouter, puis supprime les conteneurs (de force, avec leurs volumes anonymes) et les réseaux
// créés par l'exécution. Ce qui a déjà disparu n'est pas une erreur.
func (p *Proxy) Close(ctx context.Context) error {
	p.srv.Close()
	os.Remove(p.path)
	p.mu.Lock()
	containers, networks := p.containers, p.networks
	p.containers, p.networks = nil, nil
	p.mu.Unlock()
	c := &http.Client{Transport: &http.Transport{DialContext: dialer(p.daemon)}, Timeout: 30 * time.Second}
	var errs []error
	del := func(path string) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodDelete, "http://docker"+path, nil)
		resp, err := c.Do(req)
		if err != nil {
			errs = append(errs, err)
			return
		}
		resp.Body.Close()
		if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound {
			errs = append(errs, fmt.Errorf("suppression %s : code %d", path, resp.StatusCode))
		}
	}
	for _, id := range containers {
		del("/containers/" + id + "?force=1&v=1")
	}
	for _, id := range networks {
		del("/networks/" + id)
	}
	return errors.Join(errs...)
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
