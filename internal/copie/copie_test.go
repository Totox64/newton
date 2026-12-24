package copie_test

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/copie"
	"newton/internal/store"
	"newton/internal/store/storetest"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", args, out)
	}
	return string(out)
}

func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

func TestCopyIsInert(t *testing.T) {
	const token, sheet, answer, subMark = "REPERE-TOKEN-51a", "REPERE-FICHE-62b", "REPERE-REPONSE-73c", "REPERE-SUBS-84d"
	// Témoins : un gh et un CLI sur le PATH, et un dépôt distant.
	bin, calls := t.TempDir(), filepath.Join(t.TempDir(), "appels")
	for _, name := range []string{"gh", "claude"} {
		write(t, filepath.Join(bin, name), "#!/bin/sh\necho "+name+" \"$@\" >> '"+calls+"'\n", 0o755)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	remote := t.TempDir()
	git(t, remote, "init", "-q", "--bare", "-b", "main")
	refs := func() string { return git(t, remote, "for-each-ref") }
	before := refs()

	data := t.TempDir()
	st, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	p, _ := st.CreateProject("newton", remote, "main")
	st.SetNewton(p.ID, true)
	st.SetLaunch(p.ID, "done", sheet, "")
	st.CreateSubscription("perso", token)
	integ, _ := st.CreateTicket(p.ID, "bug", "Ticket en intégration", "d")
	st.UpdateTicket(integ.ID, func(x *store.Ticket) {
		x.Step, x.Branch, x.PRNumber = "integration", "newton/1-x", 7
	})
	spec, _ := st.CreateTicket(p.ID, "feature", "Spec à valider", "d")
	st.UpdateTicket(spec.ID, func(x *store.Ticket) { x.Step, x.State = "specification", "validation" })
	prop, _ := st.CreateProposal(p.ID, "feature", "Proposition à rejeter", "d", store.Origin{})
	run, _ := st.StartRun(integ.ID, 1, "analyste", "opus")
	q, _ := st.AskQuestion(integ.ID, run.ID, "?")
	st.AnswerQuestion(q.ID, answer)
	write(t, filepath.Join(data, "pieces", "1", "critere-1.png"), "image", 0o644)
	write(t, filepath.Join(data, "pieces", "1", "utilisateur", "note.txt"), "note", 0o644)
	write(t, filepath.Join(data, "subs", "1", "credentials.json"), subMark, 0o600)
	// Un lien posé par un agent parmi les pièces n'est pas suivi.
	if err := os.Symlink(filepath.Join(data, "subs", "1", "credentials.json"), filepath.Join(data, "pieces", "1", "lien.txt")); err != nil {
		t.Fatal(err)
	}
	changes, _ := st.Changes()

	dir, addr := filepath.Join(t.TempDir(), "donnees"), freeAddr(t)
	stop, err := copie.Open(st, data, dir, addr)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	// Aucun secret dans le dossier de la copie.
	filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || !info.Mode().IsRegular() {
			return err
		}
		b, err := os.ReadFile(path)
		for _, m := range []string{token, sheet, answer, subMark} {
			if bytes.Contains(b, []byte(m)) {
				t.Errorf("%s contient %s", path, m)
			}
		}
		return err
	})
	for _, rel := range []string{"subs", "repos", "worktrees", "pieces/1/lien.txt"} {
		if _, err := os.Lstat(filepath.Join(dir, rel)); err == nil {
			t.Error(rel, "copié")
		}
	}

	base := "http://" + addr
	client := &http.Client{Timeout: 10 * time.Second}
	get := func(path string) string {
		t.Helper()
		r, err := client.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return string(b)
	}
	post := func(path string, v url.Values) (int, string) {
		t.Helper()
		r, err := client.PostForm(base+path, v)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, string(b)
	}
	board := get("/projets/1")
	for _, want := range []string{"Copie isolée pour l&#39;audit — rien ici ne touche l&#39;instance en service.", "Ticket en intégration", "Spec à valider", "Proposition à rejeter"} {
		if !strings.Contains(board, want) && !strings.Contains(board, strings.ReplaceAll(want, "&#39;", "'")) {
			t.Errorf("%q absent : %s", want, board)
		}
	}
	if got := get("/tickets/1/pieces/critere-1.png"); got != "image" {
		t.Error(got)
	}
	if got := get("/tickets/1/jointes/note.txt"); got != "note" {
		t.Error(got)
	}

	ok := func(path string, v url.Values) {
		t.Helper()
		if code, body := post(path, v); code != 200 {
			t.Errorf("%s : %d %s", path, code, body)
		}
	}
	ok("/tickets/1/annuler", nil)
	ok("/tickets/2/valider", nil)
	ok("/tickets/3/rejeter-proposition", url.Values{"reason": {"non"}})
	ok("/reglages/part-machine", url.Values{"cpu": {"20"}, "ram": {"20"}})
	ok("/reglages/abonnements", url.Values{"name": {"autre"}, "token": {"tok2"}, "expires": {time.Now().AddDate(1, 0, 0).Format("2006-01-02")}})
	post("/reglages/abonnements/1/tester", nil)
	post("/projets", url.Values{"name": {"nouveau"}, "remote_url": {remote}})
	ok("/projets/1/audit", nil)
	time.Sleep(300 * time.Millisecond) // aucune boucle : rien ne doit partir

	if strings.Contains(get("/projets"), "nouveau</a>") {
		t.Error("un projet a été cloné dans la copie")
	}
	if b, err := os.ReadFile(calls); err == nil {
		t.Errorf("témoins appelés : %s", b)
	}
	if after := refs(); after != before {
		t.Errorf("dépôt distant modifié : %s", after)
	}
	if after, _ := st.Changes(); after != changes {
		t.Errorf("la base source a été écrite : %d puis %d", changes, after)
	}
	if rows, _ := st.UsageRows(); len(rows) != 0 {
		t.Error("usage ajouté", rows)
	}
	if tk, _ := st.Ticket(prop.ID); tk.Archived {
		t.Error("proposition réelle rejetée")
	}

	stop()
	stop() // sans effet la seconde fois
	if _, err := client.Get(base + "/healthz"); err == nil {
		t.Error("la copie répond encore")
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal("port pris :", err)
	}
	ln.Close()
}
