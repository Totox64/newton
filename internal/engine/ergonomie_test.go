package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	raw, err := engine.AgentSettingsForTest("/d", "/home/x")
	if err != nil || !strings.Contains(string(raw), `"Read(//d/audit/donnees/**)"`) {
		t.Fatal(string(raw), err)
	}
}

func seen(kind, title, capture string) string {
	raw, _ := json.Marshal(map[string]string{"type": kind, "title": title, "description": "## Constaté\n\nillisible", "capture": capture})
	return string(raw)
}

func pngBytes(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 4, 3))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// shoots fait écrire à l'Auditeur, pendant la passe, les captures données.
func (b *bench) shoots(t *testing.T, files map[string][]byte) {
	t.Helper()
	b.f.do("auditeur", func(string) {
		dir := filepath.Join(b.data, "audit", "captures")
		for name, content := range files {
			os.WriteFile(filepath.Join(dir, name), content, 0o600)
		}
	})
}

func (b *bench) capture(id int64) string {
	return filepath.Join(b.e.PiecesDir(id), "auditeur", "capture.png")
}

func TestErgonomieProposalsKeepTheirCapture(t *testing.T) {
	t.Parallel()
	b := auditBench(t)
	rejected := b.proposal(t, "Déjà refusé")
	b.s.RejectProposal(rejected.ID, "non")
	b.toErgonomie(t)
	img := pngBytes(t)
	b.shoots(t, map[string][]byte{"a.png": img, "b.png": img, "c.png": img})
	b.f.set("auditeur", audited(seen("feature", "Bouton introuvable", "a.png"), seen("bug", " DÉJÀ refusé ", "b.png"), seen("bug", "Contraste faible", "c.png")))
	b.step(context.Background())
	if len(b.proposals(t)) != 0 || len(b.candidates(t)) != 3 {
		t.Fatal(titles(b.proposals(t)))
	}
	b.f.set("auditeur", selection(ids(1, 2, 3), nil))
	b.step(context.Background())
	a := b.lastAudit(t)
	if a.State != store.AuditDone || a.Created != 2 || a.Discarded != 1 {
		t.Fatalf("%+v", a)
	}
	got := b.proposals(t)
	if titles(got) != "Bouton introuvable,Contraste faible" {
		t.Fatal(titles(got))
	}
	for _, tk := range got {
		content, err := os.ReadFile(b.capture(tk.ID))
		if tk.Capture != "capture.png" || tk.Origin != (store.Origin{Audit: "1", Pass: "ergonomie"}) || err != nil || !bytes.Equal(content, img) {
			t.Fatalf("%+v %v", tk, err)
		}
	}
	// La capture de la proposition écartée n'est gardée nulle part.
	all, _ := filepath.Glob(filepath.Join(b.data, "pieces", "*", "auditeur", "*"))
	if len(all) != 2 {
		t.Fatal(all)
	}
	c := b.f.callsOf("auditeur")
	if !strings.Contains(c[3].Schema, `"capture"`) || strings.Contains(c[0].Schema, "capture") {
		t.Fatal("schéma", c[3].Schema, c[0].Schema)
	}
}

func TestErgonomieInvalidCaptureFailsThePass(t *testing.T) {
	t.Parallel()
	outside := filepath.Join(t.TempDir(), "dehors.png")
	os.WriteFile(outside, pngBytes(t), 0o600)
	for name, capture := range map[string]string{
		"absente": "", "fichier manquant": "rien.png", "chemin": "../captures/bon.png", "lien": "lien.png",
		"faux png": "faux.png", "tronqué": "tronque.png", "dossier": "dossier.png",
	} {
		t.Run(name, func(t *testing.T) {
			b := auditBench(t)
			b.toErgonomie(t)
			img := pngBytes(t)
			b.f.do("auditeur", func(string) {
				dir := filepath.Join(b.data, "audit", "captures")
				os.WriteFile(filepath.Join(dir, "bon.png"), img, 0o600)
				os.WriteFile(filepath.Join(dir, "faux.png"), []byte("du texte"), 0o600)
				os.WriteFile(filepath.Join(dir, "tronque.png"), img[:len(img)-20], 0o600)
				os.Symlink(outside, filepath.Join(dir, "lien.png"))
				os.Mkdir(filepath.Join(dir, "dossier.png"), 0o700)
			})
			b.f.set("auditeur", audited(seen("bug", "bonne", "bon.png"), seen("bug", "mauvaise", capture)))
			b.drain()
			a := b.lastAudit(t)
			if a.State != store.AuditFailed || a.Pass != store.PassErgonomie || !strings.Contains(a.Error, "capture") || a.Created != 0 {
				t.Fatalf("%+v", a)
			}
			if len(b.proposals(t)) != 0 || len(b.candidates(t)) != 0 {
				t.Fatal(titles(b.proposals(t)), candidateTitles(b.candidates(t)))
			}
		})
	}
}

// The cap applies to the selection, ergonomics candidates included.
func TestErgonomieRespectsTheCap(t *testing.T) {
	t.Parallel()
	b := auditBench(t)
	b.f.set("auditeur", audited(prop("bug", "p1"), prop("bug", "p2")), audited(prop("bug", "p3"), prop("bug", "p4")), audited())
	b.start(t)
	for range 3 {
		b.step(context.Background())
	}
	b.shoots(t, map[string][]byte{"a.png": pngBytes(t)})
	b.f.set("auditeur", audited(seen("bug", "p5", "a.png"), seen("bug", "p6", "a.png")))
	b.step(context.Background())
	b.f.set("auditeur", selection(ids(1, 2, 3, 4, 5, 6), nil))
	b.step(context.Background())
	if a := b.lastAudit(t); a.State != store.AuditDone || a.Created != 5 || a.Discarded != 0 || titles(b.proposals(t)) != "p1,p2,p3,p4,p5" ||
		candidateTitles(b.candidates(t)) != "p6" {
		t.Fatalf("%+v %s", a, titles(b.proposals(t)))
	}
}
