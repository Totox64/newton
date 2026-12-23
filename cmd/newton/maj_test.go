package main

// Bout en bout avec de vrais processus : le faux dépôt distant contient le code de Newton, plus un commit par
// scénario ; un lanceur installé le construit, bascule et, au besoin, revient en arrière.

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/update"
)

func sh(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v : %s", name, args, out)
	}
	return strings.TrimSpace(string(out))
}

type e2e struct {
	t                  *testing.T
	origin, work, user string // dépôt distant, clone qui pousse, « dépôt de l'utilisateur »
	data, addr, base   string
	first              string // commit installé
	env                []string
	launcher           launcher // the running one
}

// newE2E pousse le code de ce dépôt sur un faux dépôt distant, construit la version de départ dans un faux dépôt
// d'utilisateur et l'installe, avec un projet qui est celui de Newton.
func newE2E(t *testing.T) *e2e {
	t.Helper()
	if testing.Short() {
		t.Skip("mise à jour de bout en bout sautée en mode court")
	}
	root := t.TempDir()
	e := &e2e{t: t, origin: filepath.Join(root, "distant.git"), work: filepath.Join(root, "travail"),
		user: filepath.Join(root, "utilisateur"), data: filepath.Join(root, "donnees"), addr: freeAddr(t)}
	e.base = "http://" + e.addr
	// Les fichiers du dépôt courant, modifications non commitées comprises.
	source, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	files := sh(t, source, "git", "ls-files", "--cached", "--others", "--exclude-standard")
	for _, name := range strings.Split(files, "\n") {
		b, err := os.ReadFile(filepath.Join(source, name))
		if err != nil {
			continue
		}
		info, err := os.Stat(filepath.Join(source, name))
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(e.work, name)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, b, info.Mode().Perm()); err != nil {
			t.Fatal(err)
		}
	}
	sh(t, root, "git", "init", "-q", "--bare", "-b", "main", e.origin)
	sh(t, e.work, "git", "init", "-q", "-b", "main")
	sh(t, e.work, "git", "remote", "add", "origin", e.origin)
	e.first = e.push("départ", nil)
	sh(t, root, "git", "clone", "-q", "--no-hardlinks", e.origin, e.user)
	sh(t, e.user, "make", "build")
	sh(t, e.user, filepath.Join(e.user, "bin", "newton"), "installer", "--data", e.data)

	e.env = []string{"NEWTON_DOCKER_SOCK=" + filepath.Join(root, "absent.sock"), "NEWTON_CLAUDE_BIN=" + buildFake(t)}
	e.start()
	post(t, e.base, "/projets", url.Values{"name": {"newton"}, "remote_url": {e.origin}})
	e.stop()
	return e
}

// push écrit les fichiers, commite, pousse sur main et rend le commit.
func (e *e2e) push(message string, files map[string]string) string {
	e.t.Helper()
	for name, content := range files {
		path := filepath.Join(e.work, name)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			e.t.Fatal(err)
		}
	}
	sh(e.t, e.work, "git", "add", "-A")
	sh(e.t, e.work, "git", "commit", "-q", "--allow-empty", "-m", message)
	sh(e.t, e.work, "git", "push", "-q", "origin", "main")
	return sh(e.t, e.work, "git", "rev-parse", "HEAD")
}

func (e *e2e) start() {
	e.t.Helper()
	e.launcher = startLauncher(e.t, update.DirOf(e.data).Link(), e.data, e.addr, e.env...)
}

func (e *e2e) stop() {
	e.t.Helper()
	e.launcher.cmd.Process.Signal(syscall.SIGTERM)
	if code := e.launcher.exit(e.t); code != 0 {
		e.t.Fatal(code, e.launcher.out.String())
	}
}

// serving rend le commit qui répond, "" pendant un redémarrage.
func (e *e2e) serving() (commit string, control bool) {
	r, err := http.Get(e.base + "/version")
	if err != nil {
		return "", false
	}
	defer r.Body.Close()
	var v struct {
		Commit   string `json:"commit"`
		Controle bool   `json:"controle"`
	}
	b, _ := io.ReadAll(r.Body)
	json.Unmarshal(b, &v)
	return v.Commit, v.Controle
}

// trigger redémarre le service pour que main soit regardé, crée un ticket puis lance la mise à jour.
func (e *e2e) trigger(commit, ticket string) {
	e.t.Helper()
	e.start()
	waitUntil(e.t, "nouvelle version vue", func() bool {
		return strings.Contains(get(e.t, e.base+"/reglages"), "<code>"+commit[:7]+"</code> est sur main")
	})
	post(e.t, e.base, "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {ticket}, "description": {"d"}})
	post(e.t, e.base, "/reglages/maj/lancer", nil)
}

// result attend le résultat de la mise à jour vers commit, lu dans les réglages une fois la version want en service.
func (e *e2e) result(commit, want string) (page string) {
	e.t.Helper()
	waitLong(e.t, e.launcher, "résultat de la mise à jour vers "+commit[:7], func() bool {
		serving, control := e.serving()
		if serving != want || control {
			return false
		}
		r, err := http.Get(e.base + "/reglages")
		if err != nil {
			return false
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		page = string(b)
		return strings.Contains(page, "vers <code>"+commit[:7]+"</code> · ")
	})
	return page
}

// database ouvre la base, le service arrêté.
func (e *e2e) database() *store.Store {
	e.t.Helper()
	st, err := storetest.Open(filepath.Join(e.data, "newton.db"))
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { st.Close() })
	return st
}

func titles(t *testing.T, st *store.Store) (all []string, bugs int) {
	t.Helper()
	tickets, err := st.TicketsByProject(1)
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range tickets {
		all = append(all, tk.Title)
		if strings.HasPrefix(tk.Title, "Mise à jour vers ") {
			bugs++
		}
	}
	return all, bugs
}

func TestUpdateSucceeds(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	userBefore := fingerprintRepo(t, e.user)
	next := e.push("suite", map[string]string{"NOTES": "v2"})
	e.trigger(next, "Créé juste avant")
	e.result(next, next)
	d := update.DirOf(e.data)
	if d.Current() != next {
		t.Fatal("lien", d.Current())
	}
	page := get(t, e.base+"/reglages")
	if !strings.Contains(page, "En service : <code>"+next[:7]+"</code>") || !strings.Contains(page, "réussie") || strings.Contains(page, "est sur main") {
		t.Fatal(page)
	}
	// Le projet Newton est toujours reconnu, et la version suivante est vue depuis la source de Newton.
	if !strings.Contains(get(t, e.base+"/projets/1"), "Propositions") {
		t.Fatal("projet Newton non reconnu")
	}
	e.stop()
	if fingerprintRepo(t, e.user) != userBefore {
		t.Fatal("le dépôt de l'utilisateur a changé")
	}
	third := e.push("encore", map[string]string{"NOTES": "v3"})
	e.start()
	waitUntil(t, "commit suivant vu", func() bool {
		return strings.Contains(get(t, e.base+"/reglages"), "<code>"+third[:7]+"</code> est sur main")
	})
	e.stop()
	all, bugs := titles(t, e.database())
	if len(all) != 1 || all[0] != "Créé juste avant" || bugs != 0 {
		t.Fatal(all)
	}
}

// failure joue une version cassée et vérifie que l'ancienne répond de nouveau avec ses tickets.
func failure(t *testing.T, files map[string]string, stage string) (e *e2e, pidBefore, pidAfter []int) {
	t.Helper()
	e = newE2E(t)
	userBefore := fingerprintRepo(t, e.user)
	bad := e.push("cassé", files)
	e.start()
	waitUntil(t, "nouvelle version vue", func() bool {
		return strings.Contains(get(t, e.base+"/reglages"), "<code>"+bad[:7]+"</code> est sur main")
	})
	post(t, e.base, "/reglages/maj", url.Values{"on": {"0"}})
	pidBefore = children(e.launcher.cmd.Process.Pid)
	post(t, e.base, "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"Créé juste avant"}, "description": {"d"}})
	post(t, e.base, "/reglages/maj/lancer", nil)
	page := e.result(bad, e.first)
	for _, want := range []string{stage, "déjà en échec", "Ticket de bug #"} {
		if !strings.Contains(page, want) {
			t.Fatal(want, "absent de", page)
		}
	}
	pidAfter = children(e.launcher.cmd.Process.Pid)
	// L'interrupteur activé ne retente pas la version en échec, même après un redémarrage.
	post(t, e.base, "/reglages/maj", url.Values{"on": {"1"}})
	e.stop()
	e.start()
	waitUntil(t, "version revue", func() bool { return strings.Contains(get(t, e.base+"/reglages"), "déjà en échec") })
	if page := get(t, e.base+"/reglages"); strings.Contains(page, "Mise à jour en cours") || !strings.Contains(page, `aria-checked="true"`) {
		t.Fatal("nouvelle tentative", page)
	}
	e.stop()
	if update.DirOf(e.data).Current() != e.first || fingerprintRepo(t, e.user) != userBefore {
		t.Fatal("version en service ou dépôt de l'utilisateur changés")
	}
	st := e.database()
	all, bugs := titles(t, st)
	if len(all) != 2 || all[0] != "Créé juste avant" || bugs != 1 {
		t.Fatal(all)
	}
	return e, pidBefore, pidAfter
}

func TestUpdateThatDoesNotBuild(t *testing.T) {
	t.Parallel()
	_, before, after := failure(t, map[string]string{"internal/web/casse.go": "package web\n\nfunc casse() { pas du Go }\n"},
		"étape <b>construction</b>")
	if len(before) != 1 || len(after) != 1 || before[0] != after[0] {
		t.Fatal("la version en service a été interrompue", before, after)
	}
}

func TestUpdateThatDoesNotStart(t *testing.T) {
	t.Parallel()
	failure(t, map[string]string{"cmd/newton/boum.go": `package main

import (
	"fmt"
	"os"
)

func init() {
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		fmt.Fprintln(os.Stderr, "boum au démarrage")
		os.Exit(2)
	}
}
`}, "étape <b>démarrage</b>")
}

// Une migration qui supprime les tickets : la version démarre, le contrôle la refuse.
func TestUpdateThatFailsTheControl(t *testing.T) {
	t.Parallel()
	migrate, err := os.ReadFile("../../internal/store/migrate.go")
	if err != nil {
		t.Fatal(err)
	}
	broken := regexp.MustCompile(`(?m)^(var migrations = \[\]string\{.*)\}$`).ReplaceAllString(string(migrate), "${1}, migrationCasse}") +
		"\nvar migrationCasse = `DELETE FROM usage_actions; DELETE FROM events; DELETE FROM updates; DELETE FROM tickets;`\n"
	if broken == string(migrate) || !strings.Contains(broken, "migrationCasse}") {
		t.Fatal("liste des migrations introuvable")
	}
	e, _, _ := failure(t, map[string]string{"internal/store/migrate.go": broken}, "étape <b>contrôle de bon fonctionnement</b>")
	if last, ok, err := e.database().LastUpdate(); err != nil || !ok || !last.RolledBack || !strings.Contains(last.Error, "tickets attendus, 0 retrouvés") {
		t.Fatal(last, err)
	}
}

// waitLong laisse le temps d'une construction complète de Newton.
func waitLong(t *testing.T, l launcher, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(6 * time.Minute); !cond(); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("délai dépassé :", what, "\n", l.out.String())
		}
	}
}

// fingerprintRepo résume tout le contenu d'un dépôt : fichiers, index, références, exécutables construits.
func fingerprintRepo(t *testing.T, dir string) string {
	t.Helper()
	h := sha256.New()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s %v %d %x\n", p, info.Mode(), info.ModTime().UnixNano(), sha256.Sum256(b))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}
