package engine_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/forge"
	"newton/internal/gitops"
	"newton/internal/quota"
	"newton/internal/runner"
	"newton/internal/store"
	"newton/internal/store/storetest"
)

// remote crée un dépôt nu avec un commit sur main et renvoie son chemin.
func remote(t *testing.T) string {
	t.Helper()
	src, bare := t.TempDir(), filepath.Join(t.TempDir(), "remote.git")
	run := func(dir string, args ...string) {
		c := exec.Command("git", args...)
		c.Dir = dir
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", args, out)
		}
	}
	run(src, "init", "-b", "main")
	os.WriteFile(filepath.Join(src, "README.md"), []byte("x"), 0o644)
	run(src, "add", ".")
	run(src, "commit", "-m", "init")
	run(src, "clone", "--bare", src, bare)
	return bare
}

// fake joue des résultats par agent et enregistre les lancements.
type fake struct {
	mu            sync.Mutex
	queue         map[string][]runner.Result // résultats successifs par agent ; le dernier est rejoué
	calls         []runner.Spec
	block         chan struct{} // non nil : chaque exécution attend sa fermeture ou l'annulation
	running, peak int
	act           map[string]func(dir string) // travail fait dans le worktree par un agent, avant son résultat
}

func agentOf(sp runner.Spec) string {
	for _, kv := range sp.Env {
		if v, ok := strings.CutPrefix(kv, "NEWTON_AGENT="); ok {
			return v
		}
	}
	return ""
}

func (f *fake) run(ctx context.Context, sp runner.Spec) (runner.Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, sp)
	f.running++
	f.peak = max(f.peak, f.running)
	block := f.block
	agent := agentOf(sp)
	var res runner.Result
	if q := f.queue[agent]; len(q) > 0 {
		res = q[0]
		if len(q) > 1 {
			f.queue[agent] = q[1:]
		}
	}
	act := f.act[agent]
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.running--
		f.mu.Unlock()
	}()
	if act != nil {
		act(sp.WorkDir)
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return runner.Result{}, runner.ErrCanceled
		}
	}
	return res, nil
}

// hold fait attendre les exécutions à venir ; la fonction rendue les libère.
func (f *fake) hold() (release func()) {
	ch := make(chan struct{})
	f.mu.Lock()
	f.block = ch
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		f.block = nil
		f.mu.Unlock()
		close(ch)
	}
}

// do fait faire un travail à un agent dans son dossier de travail, à chaque exécution.
func (f *fake) do(agent string, fn func(dir string)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.act == nil {
		f.act = map[string]func(string){}
	}
	f.act[agent] = fn
}

func (f *fake) set(agent string, results ...runner.Result) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queue[agent] = results
}

func (f *fake) all() []runner.Spec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]runner.Spec(nil), f.calls...)
}

func (f *fake) callsOf(agent string) []runner.Spec {
	var out []runner.Spec
	for _, c := range f.all() {
		if agentOf(c) == agent {
			out = append(out, c)
		}
	}
	return out
}

type bench struct {
	e      *engine.Engine
	s      *store.Store
	f      *fake
	ff     *fakeForge
	local  bool   // the remote is local: Newton merges itself, on ff
	runDir string // dossier des sockets du banc
	data   string
	quota  *quota.Manager // nil : sans plafond
	mu     sync.Mutex
	now    time.Time
	copies copies // copies isolées ouvertes par la passe ergonomie
}

func (b *bench) clock() time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.now
}

func (b *bench) advance(d time.Duration) {
	b.mu.Lock()
	b.now = b.now.Add(d)
	b.mu.Unlock()
}

// newBench prépare un projet « boutique » cloné, un abonnement « perso » et une horloge fixe.
func newBench(t *testing.T) *bench {
	t.Helper()
	return newBenchIn(t, t.TempDir(), shortTemp(t))
}

// newBenchIn is newBench with its data directory and the directory of its sockets.
func newBenchIn(t *testing.T, data, runDir string) *bench {
	t.Helper()
	s, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	b := &bench{s: s, data: data, runDir: runDir, f: &fake{queue: map[string][]runner.Result{}}, ff: &fakeForge{}, now: time.Unix(1797800000, 0)}
	b.e = engine.New(b.deps())
	if _, err := gitops.Clone(context.Background(), remote(t), filepath.Join(data, "repos", "boutique")); err != nil {
		t.Fatal(err)
	}
	s.CreateProject("boutique", "inutile", "main")
	s.SetLaunch(1, "done", "", "") // fiche de lancement déjà écrite : l'Éclaireur ne part pas dans les autres tests
	s.CreateSubscription("perso", "tok")
	return b
}

// deps rend les dépendances du moteur du banc : en construire un second simule un redémarrage de Newton.
func (b *bench) deps() engine.Deps {
	return engine.Deps{Store: b.s, DataDir: b.data, RunDir: b.runDir, ClaudeBin: "claude", Run: b.f.run, Now: b.clock, Quota: b.quota,
		Forge: func(string) forge.Forge {
			if b.local {
				return fakeMerger{b.ff}
			}
			return b.ff
		},
		// Le binaire de test tient lieu de Chrome : la passe vérifie seulement qu'un exécutable est là.
		ChromeBin: os.Args[0], OpenCopy: b.copies.open}
}

func (b *bench) ticket(t *testing.T, kind, title string) store.Ticket {
	t.Helper()
	tk, err := b.s.CreateTicket(1, kind, title, "description de "+title)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// drain fait tourner le moteur jusqu'à ce que plus rien ne puisse démarrer.
func (b *bench) drain() {
	for i := 0; i < 1000; i++ {
		n := b.e.Tick(context.Background())
		b.e.Wait()
		if n == 0 {
			return
		}
	}
	panic("le moteur ne se stabilise pas")
}

// out fabrique un résultat réussi avec la partie « PARTIE » ; extra ajoute des champs JSON.
func out(extra string) runner.Result {
	return runner.Result{SessionID: "s", DurationMS: 1000, CostUSD: 0.01,
		Usage:      runner.Usage{Input: 10, Output: 20},
		Structured: json.RawMessage(`{"status":"done","section":"PARTIE"` + extra + `}`)}
}

// happy : tous les agents réussissent, sans interface.
func (b *bench) happy() {
	for _, a := range []string{"analyste", "designer", "architecte", "developpeur"} {
		b.f.set(a, out(""))
	}
	for _, a := range []string{"relecteur", "testeur"} {
		b.f.set(a, out(`,"verdict":"ok"`))
	}
}

// runner_ok fabrique un résultat de revue favorable dont la partie est section.
func runner_ok(section string) runner.Result {
	r := out(`,"verdict":"ok"`)
	r.Structured = json.RawMessage(`{"status":"done","verdict":"ok","section":` + strconvQuote(section) + `}`)
	return r
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func sleepShort() { time.Sleep(10 * time.Millisecond) }
