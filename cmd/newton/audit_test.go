package main

import (
	"bytes"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"newton/internal/navigateur"
)

// waitPage attend que la page contienne want.
func waitPage(t *testing.T, u, want string) string {
	t.Helper()
	deadline := time.Now().Add(40 * time.Second)
	for {
		b := get(t, u)
		if strings.Contains(b, want) {
			return b
		}
		if time.Now().After(deadline) {
			t.Fatalf("%q jamais affiché :\n%s", want, b)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// testInstance est une instance de test lancée par le vrai exécutable : la passe ergonomie appelle « newton
// navigateur », et dans un test en processus le lanceur rappellerait le binaire de test.
type testInstance struct {
	bin, data, addr, base string
	env                   []string
	cmd                   *exec.Cmd
}

func newTestInstance(t *testing.T) (in *testInstance, source string) {
	t.Helper()
	if _, err := navigateur.Find(""); err != nil {
		t.Skip("Chrome absent")
	}
	source = cloneOf(t, remote(t))
	bin := filepath.Join(t.TempDir(), "newton")
	if out, err := exec.Command("go", "build", "-ldflags", "-X main.sourceDir="+source, "-o", bin, "newton/cmd/newton").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	in = &testInstance{bin: bin, data: t.TempDir(), addr: addr, base: "http://" + addr,
		env: append(os.Environ(), "NEWTON_CLAUDE_BIN="+buildFake(t), "NEWTON_GH_BIN=gh-absent", "XDG_RUNTIME_DIR="+t.TempDir(),
			"FAKECLAUDE_SCRIPT_DIR=", "FAKECLAUDE_RECORD_DIR=", "FAKECLAUDE_SCRIPT=", "FAKECLAUDE_RECORD=")}
	t.Cleanup(in.kill)
	in.start(t)
	return in, source
}

func (in *testInstance) start(t *testing.T) {
	t.Helper()
	in.cmd = exec.Command(in.bin, "serve", "--test", "--data", in.data, "--addr", in.addr)
	in.cmd.Env = in.env
	startMu.Lock()
	defer startMu.Unlock()
	if err := in.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if r, err := http.Get(in.base + "/healthz"); err == nil {
			r.Body.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("l'instance n'a pas démarré")
		}
	}
}

func (in *testInstance) kill() {
	if in.cmd != nil {
		in.cmd.Process.Signal(syscall.SIGTERM)
		in.cmd.Wait()
		in.cmd = nil
	}
}

// processesCiting compte les processus dont la ligne de commande cite s.
func processesCiting(s string) int {
	n := 0
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		if b, err := os.ReadFile("/proc/" + e.Name() + "/cmdline"); err == nil && bytes.Contains(b, []byte(s)) {
			n++
		}
	}
	return n
}

var copyAddr = regexp.MustCompile(`"NEWTON_COPIE":"http://([^"]+)"`)

// cleanedAfterPass vérifie qu'il ne reste ni Chrome, ni copie qui écoute, ni dossier de l'audit.
func (in *testInstance) cleanedAfterPass(t *testing.T) {
	t.Helper()
	audit := filepath.Join(in.data, "audit")
	if _, err := os.Stat(audit); !os.IsNotExist(err) {
		t.Fatal("dossier de l'audit restant :", err)
	}
	if n := processesCiting(audit); n != 0 {
		t.Fatal("processus restants :", n)
	}
	records, _ := filepath.Glob(filepath.Join(in.data, "scenario", "appels", "auditeur.*.json"))
	seen := 0
	for _, path := range records {
		b, _ := os.ReadFile(path)
		if m := copyAddr.FindSubmatch(b); m != nil {
			seen++
			if c, err := net.DialTimeout("tcp", string(m[1]), time.Second); err == nil {
				c.Close()
				t.Fatal("la copie écoute encore sur", string(m[1]))
			}
		}
	}
	if seen == 0 {
		t.Fatal("aucune passe ergonomie enregistrée")
	}
}

func TestTestInstanceReplaysAudit(t *testing.T) {
	// Not parallel: the audit copy listens on the port range shared by all instances.
	in, source := newTestInstance(t)
	base := in.base
	post(t, base, "/projets", url.Values{"name": {"source"}, "remote_url": {source}})
	project := base + "/projets/1"
	// Aucun audit automatique sur l'instance de test.
	waitPage(t, project, "écrite")
	if page := get(t, project); !strings.Contains(page, "Aucun audit pour l'instant") {
		t.Fatal(page)
	}

	post(t, base, "/projets/1/audit", nil)
	waitPage(t, project, "<b>5 propositions créées</b>, 2 gardées pour le prochain audit, aucune écartée.")
	// Relue après la fin de l'audit : le premier rendu a pu lire les tickets avant la sélection.
	page := get(t, project)
	if strings.Count(page, "<td>Auditeur</td>") != 5 || strings.Count(page, "card proposition") != 6 || // avec la proposition d'exemple
		!strings.Contains(page, "Audit 1 · sélection") {
		t.Fatal(page)
	}
	if card := get(t, base+"/tickets/2"); !strings.Contains(card, "Origine : <b>audit 1</b> · passe <b>fiabilité</b>") {
		t.Fatal(card)
	}

	// The next audit takes up the two kept candidates, the ergonomics one with its capture, and discards the seven
	// subjects found again.
	post(t, base, "/projets/1/audit", nil)
	waitPage(t, project, "<b>2 propositions créées</b>, aucune gardée pour le prochain audit, 7 écartées.")
	card := get(t, base+"/tickets/8")
	if !strings.Contains(card, "Origine : <b>audit 1</b> · passe <b>ergonomie</b>") || !strings.Contains(card, `src="/tickets/8/auditeur/capture.png"`) {
		t.Fatal(card)
	}
	if img := get(t, base+"/tickets/8/auditeur/capture.png"); !strings.HasPrefix(img, "\x89PNG") || len(img) < 1000 {
		t.Fatal("capture illisible", len(img))
	}
	in.cleanedAfterPass(t)

	witness := func(name string) string { return filepath.Join(in.data, "scenario", name) }
	if err := os.WriteFile(witness("audit-vide"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	post(t, base, "/projets/1/audit", nil)
	waitPage(t, project, "<b>Rien à proposer.</b>")
	os.Remove(witness("audit-vide"))

	os.WriteFile(witness("audit-echec"), []byte("usage"), 0o600)
	post(t, base, "/projets/1/audit", nil)
	waitPage(t, project, "Passe <b>usage</b> en échec deux fois")
	waitPage(t, base+"/a-traiter?audit=4", "Audit arrêté · source")
	os.Remove(witness("audit-echec"))
	post(t, base, "/projets/1/audit/relancer", nil)
	waitPage(t, project, "Audit 4 · terminé")

	// A failed selection is retried alone.
	os.WriteFile(witness("audit-echec"), []byte("selection"), 0o600)
	post(t, base, "/projets/1/audit", nil)
	waitPage(t, project, "<b>Sélection</b> en échec deux fois")
	waitPage(t, base+"/a-traiter?audit=5", "Audit 5 : sélection en échec")
	os.Remove(witness("audit-echec"))
	post(t, base, "/projets/1/audit/relancer", nil)
	waitPage(t, project, "Audit 5 · terminé")

	os.WriteFile(witness("audit-echec"), []byte("ergonomie"), 0o600)
	post(t, base, "/projets/1/audit", nil)
	waitPage(t, project, "Passe <b>ergonomie</b> en échec deux fois")
	in.cleanedAfterPass(t)
}

// The new button creates the proposals of the reserve without replaying the passes.
func TestTestInstanceReplaysSelectionAlone(t *testing.T) {
	// Not parallel: the audit copy listens on the port range shared by all instances.
	in, source := newTestInstance(t)
	base := in.base
	post(t, base, "/projets", url.Values{"name": {"source"}, "remote_url": {source}})
	project := base + "/projets/1"
	waitPage(t, project, "écrite")
	post(t, base, "/projets/1/audit", nil)
	waitPage(t, project, "<b>5 propositions créées</b>, 2 gardées pour le prochain audit, aucune écartée.")

	post(t, base, "/projets/1/audit/selection", nil)
	waitPage(t, project, "<b>2 propositions créées</b>, aucun candidat gardé en réserve, aucun écarté.")
	page := get(t, project)
	if strings.Count(page, "<td>Auditeur</td>") != 6 || strings.Count(page, "card proposition") != 8 || // with the example proposal
		!strings.Contains(page, `disabled title="La réserve est vide.">Nouvelle sélection dans la réserve`) {
		t.Fatal(page)
	}
	card := get(t, base+"/tickets/8")
	if !strings.Contains(card, "Origine : <b>audit 1</b> · passe <b>ergonomie</b>") || !strings.Contains(card, `src="/tickets/8/auditeur/capture.png"`) {
		t.Fatal(card)
	}
	if img := get(t, base+"/tickets/8/auditeur/capture.png"); !strings.HasPrefix(img, "\x89PNG") || len(img) < 1000 {
		t.Fatal("capture illisible", len(img))
	}
	in.cleanedAfterPass(t)
}

// Après un arrêt brutal pendant la passe, le dossier de la copie disparaît au démarrage suivant.
func TestAuditDirRemovedAfterBrutalStop(t *testing.T) {
	// Not parallel: the audit copy listens on the port range shared by all instances.
	in, source := newTestInstance(t)
	post(t, in.base, "/projets", url.Values{"name": {"source"}, "remote_url": {source}})
	waitPage(t, in.base+"/projets/1", "écrite")
	marker := filepath.Join(t.TempDir(), "passe")
	script := "newton navigateur <<'FIN'\nouvrir /projets\ncapture a.png\nFIN\necho ok > '" + marker + "'\nsleep 60\n"
	if err := os.WriteFile(filepath.Join(in.data, "scenario", "auditeur.ergonomie.sh"), []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	post(t, in.base, "/projets/1/audit", nil)
	waitFile(t, marker)
	in.cmd.Process.Kill()
	in.cmd.Wait()
	in.cmd = nil
	db := filepath.Join(in.data, "audit", "donnees", "newton.db")
	if _, err := os.Stat(db); err != nil {
		t.Fatal("la copie devait exister à l'arrêt :", err)
	}
	// Un témoin que seule la suppression du dossier fait disparaître.
	left := filepath.Join(in.data, "audit", "temoin")
	os.WriteFile(left, nil, 0o600)
	in.start(t)
	if _, err := os.Stat(left); !os.IsNotExist(err) {
		t.Fatal("dossier de l'audit gardé après le redémarrage :", err)
	}
	// La passe reprend, avec le scénario d'origine, puis tout est nettoyé.
	waitPage(t, in.base+"/projets/1", "Audit 1 · terminé")
	in.cleanedAfterPass(t)
}

// Newton arrêté pendant une action du navigateur : rien ne reste de la copie ni du profil, même un instant après.
func TestStopDuringBrowsingRemovesAuditDir(t *testing.T) {
	// Not parallel: the audit copy listens on the port range shared by all instances.
	// Arrêt à des moments différents de la navigation, chacun sur une instance neuve.
	for _, delay := range []time.Duration{0, 200 * time.Millisecond, 500 * time.Millisecond} {
		t.Run(delay.String(), func(t *testing.T) {
			in, source := newTestInstance(t)
			post(t, in.base, "/projets", url.Values{"name": {"source"}, "remote_url": {source}})
			waitPage(t, in.base+"/projets/1", "écrite")
			// La première capture dit que Chrome est lancé ; les pages suivantes le gardent occupé.
			script := "{ echo 'ouvrir /projets'; echo 'capture a.png'; for i in $(seq 500); do echo 'ouvrir /projets'; done; } | newton navigateur\n"
			if err := os.WriteFile(filepath.Join(in.data, "scenario", "auditeur.ergonomie.sh"), []byte(script), 0o600); err != nil {
				t.Fatal(err)
			}
			audit := filepath.Join(in.data, "audit")
			post(t, in.base, "/projets/1/audit", nil)
			waitFile(t, filepath.Join(audit, "captures", "a.png"))
			time.Sleep(delay)
			in.kill()
			time.Sleep(2 * time.Second) // un Chrome qui finirait après Newton recréerait le dossier
			if _, err := os.Stat(audit); !os.IsNotExist(err) {
				var left []string
				filepath.WalkDir(audit, func(path string, _ os.DirEntry, _ error) error {
					left = append(left, strings.TrimPrefix(path, audit))
					return nil
				})
				t.Fatal("dossier de l'audit restant :", left)
			}
			if n := processesCiting(audit); n != 0 {
				t.Fatal("processus restants :", n)
			}
			links, _ := filepath.Glob("/tmp/newton-nav-*/t")
			for _, link := range links {
				if to, err := os.Readlink(link); err == nil && strings.HasPrefix(to, audit) {
					t.Fatal("raccourci restant :", link, "->", to)
				}
			}
		})
	}
}
