package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"newton/internal/measure"
	"newton/internal/quota"
	"newton/internal/store"
)

// measurer reçoit les appels du hook et des commandes des agents (socket de l'instance), et mesure chaque commande
// de l'extérieur : Newton reste hors du groupe plafonné, rien n'est à tuer pour que la mesure survive à un signal,
// au délai de l'outil Bash ou au plafond mémoire.
type measurer struct {
	e    *Engine
	sock string

	mu      sync.Mutex
	ln      net.Listener
	serving chan struct{}
	runs    map[string]measuredRun // par marqueur d'exécution
	pending map[string]pendingCmd  // jetons rendus par le hook, pas encore démarrés
	ctx     context.Context
	cancel  context.CancelFunc
	watches sync.WaitGroup // surveillances de commandes en cours
}

type measuredRun struct {
	id    int64
	slice string // "" sans plafond
}

type pendingCmd struct {
	run     measuredRun
	command string
}

func newMeasurer(e *Engine) *measurer {
	return &measurer{e: e, sock: filepath.Join(e.d.RunDir, "hook.sock"), runs: map[string]measuredRun{}, pending: map[string]pendingCmd{}}
}

// ensureMeasure ouvre le socket de l'instance s'il ne l'est pas.
func (e *Engine) ensureMeasure() error { return e.measure.open() }

func (m *measurer) open() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ln != nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(m.sock), 0o700); err != nil {
		return err
	}
	os.Remove(m.sock)
	ln, err := net.Listen("unix", m.sock)
	if err != nil {
		return err
	}
	os.Chmod(m.sock, 0o600)
	m.ln = ln
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.serving = make(chan struct{})
	go func() {
		measure.Serve(ln, m)
		close(m.serving)
	}()
	return nil
}

// close arrête le service, abandonne les surveillances en cours (rien n'est écrit pour elles) et les attend.
func (m *measurer) close() {
	m.mu.Lock()
	ln, serving, cancel := m.ln, m.serving, m.cancel
	m.ln = nil
	m.mu.Unlock()
	if ln == nil {
		return
	}
	ln.Close()
	<-serving
	cancel()
	m.watches.Wait()
	os.Remove(m.sock)
}

// register annonce une exécution : ses commandes sont mesurées jusqu'à unregister.
func (m *measurer) register(mark string, runID int64, slice string) {
	m.mu.Lock()
	m.runs[mark] = measuredRun{id: runID, slice: slice}
	m.mu.Unlock()
}

// unregister oublie l'exécution et les jetons qu'elle n'a jamais démarrés.
func (m *measurer) unregister(mark string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[mark]
	delete(m.runs, mark)
	if !ok {
		return
	}
	for tok, p := range m.pending {
		if p.run.id == r.id && p.run.slice == r.slice {
			delete(m.pending, tok)
		}
	}
}

// Hook : le marqueur est la valeur de NEWTON_RUN, une liste séparée par des virgules dont le dernier élément est
// l'exécution la plus intérieure. Rend "" pour une exécution inconnue : la commande n'est pas mesurée.
func (m *measurer) Hook(_ context.Context, marker, command string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	parts := strings.Split(marker, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		if r, ok := m.runs[parts[i]]; ok {
			var raw [12]byte
			rand.Read(raw[:])
			tok := hex.EncodeToString(raw[:])
			m.pending[tok] = pendingCmd{run: r, command: command}
			return tok
		}
	}
	return ""
}

// Start : la commande démarre dans le shell pid. Le shell est placé dans le sous-groupe de la commande avant de
// rendre la main, puis la mesure se poursuit seule. Un jeton inconnu ou déjà démarré est ignoré.
func (m *measurer) Start(token string, pid int) {
	m.mu.Lock()
	p, ok := m.pending[token]
	delete(m.pending, token)
	ctx := m.ctx
	if ok {
		m.watches.Add(1)
	}
	m.mu.Unlock()
	if !ok || pid <= 0 {
		if ok {
			m.watches.Done()
		}
		return
	}
	began := time.Now()
	var g *quota.Group
	if g = m.e.d.Quota.CommandGroup(p.run.slice, "cmd-"+token); g != nil {
		if err := g.Join(pid); err != nil {
			m.e.d.Log.Warn("commande hors du sous-groupe : durée seule", "exécution", p.run.id, "erreur", err)
			g.Remove()
			g = nil
		}
	}
	go func() {
		defer m.watches.Done()
		meas := store.CommandMeasure{RunID: p.run.id, Command: p.command, StartedAt: began}
		if g != nil {
			defer g.Remove()
			u, err := g.Wait(ctx)
			if err != nil {
				return // mesure abandonnée : jamais partielle ni fausse
			}
			meas.PeakBytes, meas.CPUMS, meas.OOMKills = u.PeakBytes, u.CPUMS, u.OOMKills
		} else if err := measure.WaitPid(ctx, pid); err != nil {
			return
		}
		meas.DurationMS = time.Since(began).Milliseconds()
		m.e.logErr("enregistrement de la mesure d'une commande", m.e.d.Store.AddCommandMeasure(meas))
	}()
}

// points rend les points des commandes pesées en cours (pas encore de file : voir la suite).
func (m *measurer) points() int { return 0 }
