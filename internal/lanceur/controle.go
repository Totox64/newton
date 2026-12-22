package lanceur

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"newton/internal/update"
)

// ControlTimeout borne le contrôle de bon fonctionnement d'une nouvelle version.
const ControlTimeout = 2 * time.Minute

// control vérifie de l'extérieur la nouvelle version c. Il rend l'étape en échec avec l'erreur.
func (l *lanceur) control(ctx context.Context, c *child, p update.Pending) (stage string, err error) {
	timeout := l.o.ControlTimeout
	if timeout == 0 {
		timeout = ControlTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	base := "http://" + l.o.Addr
	stage = "demarrage"
	for {
		select {
		case <-c.done:
			return stage, fmt.Errorf("le processus s'est arrêté (%s)", c.cmd.ProcessState)
		case <-ctx.Done():
			return stage, fmt.Errorf("aucune réponse après %s", timeout)
		case <-time.After(100 * time.Millisecond):
		}
		resp, err := get(ctx, client, base+"/controle")
		if err != nil {
			continue // pas encore à l'écoute
		}
		stage = "controle"
		var r update.ControlReport
		if resp.StatusCode == http.StatusOK {
			err = json.NewDecoder(resp.Body).Decode(&r)
		} else {
			err = fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		resp.Body.Close()
		switch {
		case err != nil:
			return stage, fmt.Errorf("/controle : %w", err)
		case r.Commit != p.Commit:
			return stage, fmt.Errorf("la version « %s » répond au lieu de %s", r.Commit, p.Commit)
		case r.Schema != r.Expected:
			return stage, fmt.Errorf("base au schéma %d, %d attendu", r.Schema, r.Expected)
		case !r.Sound:
			return stage, errors.New("base abîmée (contrôle d'intégrité)")
		case r.Projects != p.Counts.Projects:
			return stage, fmt.Errorf("%d projets attendus, %d retrouvés", p.Counts.Projects, r.Projects)
		case r.Tickets != p.Counts.Tickets:
			return stage, fmt.Errorf("%d tickets attendus, %d retrouvés", p.Counts.Tickets, r.Tickets)
		}
		page, err := get(ctx, client, base+"/projets")
		if err != nil {
			return stage, fmt.Errorf("/projets : %w", err)
		}
		page.Body.Close()
		if page.StatusCode != http.StatusOK {
			return stage, fmt.Errorf("/projets : HTTP %d", page.StatusCode)
		}
		select {
		case <-c.done:
			return stage, fmt.Errorf("le processus s'est arrêté (%s)", c.cmd.ProcessState)
		default:
			return "", nil
		}
	}
}

func get(ctx context.Context, client *http.Client, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	return client.Do(req)
}
