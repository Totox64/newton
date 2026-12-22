package engine_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/runner"
	"newton/internal/store"
)

// copies joue la copie isolée : elle écrit un fichier dans le dossier demandé et compte les ouvertures et arrêts.
type copies struct {
	mu            sync.Mutex
	dirs, addrs   []string
	opened, ended int
}

func (c *copies) open(dir, addr string) (func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "newton.db"), []byte("copie"), 0o600); err != nil {
		return nil, err
	}
	c.dirs, c.addrs = append(c.dirs, dir), append(c.addrs, addr)
	c.opened++
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.ended++
	}, nil
}

func (c *copies) counts() (opened, ended int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.opened, c.ended
}

func envOf(sp runner.Spec, key string) string {
	for _, kv := range sp.Env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return v
		}
	}
	return ""
}

// toErgonomie joue les trois premières passes, sans proposition.
func (b *bench) toErgonomie(t *testing.T) {
	t.Helper()
	b.f.set("auditeur", audited())
	b.start(t)
	for range 3 {
		b.step(context.Background())
	}
	if a := b.lastAudit(t); a.Pass != store.PassErgonomie || a.State != store.AuditIdle {
		t.Fatalf("%+v", a)
	}
	if opened, _ := b.copies.counts(); opened != 0 {
		t.Fatal("copie ouverte avant la passe ergonomie")
	}
}

// cleaned vérifie que la copie est arrêtée, son dossier supprimé et les ports rendus.
func (b *bench) cleanedUp(t *testing.T) {
	t.Helper()
	opened, ended := b.copies.counts()
	if opened == 0 || opened != ended {
		t.Fatalf("copies ouvertes %d, arrêtées %d", opened, ended)
	}
	if _, err := os.Stat(filepath.Join(b.data, "audit")); !os.IsNotExist(err) {
		t.Fatal("dossier de l'audit restant :", err)
	}
	if n := b.e.HeldPortsForTest(); n != 0 {
		t.Fatal("plages tenues :", n)
	}
}

func TestErgonomiePreparesAndCleans(t *testing.T) {
	b := auditBench(t)
	b.toErgonomie(t)
	root := filepath.Join(b.data, "audit")
	// Un reste d'une passe précédente est vidé avant la copie.
	os.MkdirAll(filepath.Join(root, "captures"), 0o700)
	os.WriteFile(filepath.Join(root, "captures", "vieux.png"), []byte("x"), 0o600)
	var seen []string
	b.f.do("auditeur", func(string) {
		if _, ended := b.copies.counts(); ended != 0 {
			seen = append(seen, "copie arrêtée pendant la passe")
		}
		entries, _ := os.ReadDir(filepath.Join(root, "captures"))
		if len(entries) != 0 {
			seen = append(seen, "vieilles captures")
		}
	})
	b.step(context.Background())
	if len(seen) != 0 {
		t.Fatal(seen)
	}
	c := b.f.callsOf("auditeur")
	last := c[len(c)-1]
	addr := b.copies.addrs[0]
	port := strings.TrimPrefix(addr, "127.0.0.1:")
	if !strings.HasPrefix(envOf(last, "NEWTON_PORTS"), port+"-") || envOf(last, "NEWTON_COPIE") != "http://"+addr ||
		envOf(last, "NEWTON_AUDIT_DIR") != root || envOf(last, "NEWTON_CHROME_BIN") != os.Args[0] || b.copies.dirs[0] != filepath.Join(root, "donnees") {
		t.Fatal(last.Env, addr, b.copies.dirs)
	}
	if !slices.Contains(last.AddDirs, filepath.Join(root, "captures")) {
		t.Fatal(last.AddDirs)
	}
	for _, want := range []string{"Passe : ergonomie", "http://" + addr, filepath.Join(root, "captures")} {
		if !strings.Contains(last.Prompt, want) {
			t.Errorf("%q absent de la consigne :\n%s", want, last.Prompt)
		}
	}
	for _, other := range c[:len(c)-1] {
		if envOf(other, "NEWTON_COPIE") != "" || len(other.AddDirs) != 0 {
			t.Fatal("une autre passe reçoit la copie", other.Env)
		}
	}
	if a := b.lastAudit(t); a.State != store.AuditDone {
		t.Fatalf("%+v", a)
	}
	b.cleanedUp(t)
}

func TestErgonomieCleansAfterEveryEnd(t *testing.T) {
	cut := runner.Result{SessionID: "s", IsError: true, Text: "You've hit your session limit", Quota: &runner.Quota{Status: "rejected"}}
	for name, c := range map[string]struct {
		res runner.Result
		err error
	}{
		"échec":   {res: runner.Result{IsError: true, Text: "x"}},
		"durée":   {err: runner.ErrTimeout},
		"quota":   {res: cut},
		"mal lu":  {res: out("")},
		"arrêtée": {err: runner.ErrCanceled},
	} {
		t.Run(name, func(t *testing.T) {
			b := auditBench(t)
			b.toErgonomie(t)
			d := b.deps()
			d.NoAutoAudit = true
			d.Run = func(context.Context, runner.Spec) (runner.Result, error) { return c.res, c.err }
			b.e = engine.New(d)
			b.step(context.Background())
			b.cleanedUp(t)
		})
	}
}

func TestErgonomieCleansWhenNewtonStops(t *testing.T) {
	b := auditBench(t)
	b.toErgonomie(t)
	b.f.hold()
	ctx, cancel := context.WithCancel(context.Background())
	b.e.Tick(ctx)
	for deadline := time.Now().Add(5 * time.Second); len(b.f.all()) < 4; sleepShort() {
		if time.Now().After(deadline) {
			t.Fatal("passe non lancée")
		}
	}
	cancel()
	b.e.Wait()
	if a := b.lastAudit(t); a.State != store.AuditIdle || a.Tries != 0 {
		t.Fatalf("%+v", a)
	}
	b.cleanedUp(t)
}

func TestRecoverRemovesAuditDir(t *testing.T) {
	b := auditBench(t)
	left := filepath.Join(b.data, "audit", "donnees", "newton.db")
	os.MkdirAll(filepath.Dir(left), 0o700)
	os.WriteFile(left, []byte("copie"), 0o600)
	if err := b.e.Recover(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(b.data, "audit")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestErgonomieWithoutChrome(t *testing.T) {
	b := auditBench(t)
	d := b.deps()
	d.NoAutoAudit, d.ChromeBin = true, "/chrome-absent"
	b.e = engine.New(d)
	b.f.set("auditeur", audited())
	b.start(t)
	b.drain()
	a := b.lastAudit(t)
	if a.State != store.AuditFailed || a.Pass != store.PassErgonomie ||
		a.Error != "google-chrome est introuvable sur cette machine. Installe Chrome, puis relance l'audit." {
		t.Fatalf("%+v", a)
	}
	opened, _ := b.copies.counts()
	if opened != 0 || len(b.f.all()) != 3 || len(eventsOf(t, b.s, store.EventRelance)) != 1 || b.e.HeldPortsForTest() != 0 {
		t.Fatal(opened, len(b.f.all()))
	}
}

func TestAgentsCannotReadTheCopy(t *testing.T) {
	raw, err := engine.AgentSettingsForTest("/d", "/home/x")
	if err != nil || !strings.Contains(string(raw), `"Read(//d/audit/donnees/**)"`) {
		t.Fatal(string(raw), err)
	}
}
