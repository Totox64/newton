package store

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// noTrace échoue si l'un des repères est lisible dans les octets d'un fichier du dossier.
func noTrace(t *testing.T, dir string, marks ...string) {
	t.Helper()
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range marks {
			if bytes.Contains(b, []byte(m)) {
				t.Errorf("%s contient %s", f.Name(), m)
			}
		}
	}
}

func TestCopyToHasNoSecret(t *testing.T) {
	s := auditStore(t)
	const token, sheet, answer = "REPERE-TOKEN-7c1", "REPERE-FICHE-9d2", "REPERE-REPONSE-4e3"
	s.CreateSubscription("perso", token)
	// Assez long pour occuper des pages à part, puis remplacé : les pages libres ne doivent rien garder.
	s.SetLaunch(1, "done", strings.Repeat(sheet+" ", 2000), "")
	s.SetLaunch(1, "done", sheet, "")
	tk, _ := s.CreateTicket(1, "bug", "Titre visible", "d")
	run, _ := s.StartRun(tk.ID, 1, "analyste", "opus")
	q, _ := s.AskQuestion(tk.ID, run.ID, "Question visible ?")
	s.AnswerQuestion(q.ID, answer)
	s.CreateProposal(1, "feature", "Proposition visible", "d", Origin{})
	s.AddUsage(Usage{Screen: ScreenKanban, Action: ActLancerAudit, Result: UsageAcceptee})
	changes, _ := s.Changes()

	dir := t.TempDir()
	path := filepath.Join(dir, "newton.db")
	if err := s.CopyTo(path); err != nil {
		t.Fatal(err)
	}
	noTrace(t, dir, token, sheet, answer)
	if files, _ := os.ReadDir(dir); len(files) != 1 {
		t.Fatal("fichiers annexes :", files)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatal(fi.Mode())
	}

	// La source n'a pas changé.
	sub, _ := s.Subscription(1)
	p, _ := s.Project(1)
	qa, _ := s.AnsweredQuestions(tk.ID)
	if after, _ := s.Changes(); sub.Token != token || p.LaunchSheet != sheet || qa[0].Answer != answer || after != changes {
		t.Fatal("source modifiée", sub.Token, p.LaunchSheet, qa, after, changes)
	}

	c := openStore(t, path)
	projects, _ := c.Projects()
	tickets, _ := c.TicketsByProject(1)
	usage, _ := c.UsageRows()
	sub, _ = c.Subscription(1)
	qa, _ = c.AnsweredQuestions(tk.ID)
	if len(projects) != 2 || len(tickets) != 2 || len(usage) != 1 || sub.Name != "perso" || sub.Token != "" {
		t.Fatal(projects, tickets, usage, sub)
	}
	if projects[1].LaunchSheet != CopiedSecret || projects[0].LaunchSheet != "" || len(qa) != 1 || qa[0].Answer != CopiedSecret || qa[0].Text != "Question visible ?" {
		t.Fatalf("%+v %+v", projects, qa)
	}
}

// Une base qui n'existe pas encore à l'arrivée seulement : CopyTo n'écrase rien.
func TestCopyToRefusesExistingFile(t *testing.T) {
	s := auditStore(t)
	path := filepath.Join(t.TempDir(), "deja.db")
	db, _ := sql.Open("sqlite", "file:"+path)
	db.Exec(`CREATE TABLE x (y)`)
	db.Close()
	if err := s.CopyTo(path); err == nil {
		t.Fatal("fichier existant écrasé")
	}
}

func TestCopyToMasksTokensInCommands(t *testing.T) {
	s := auditStore(t)
	// The short token is a prefix of the long one: the longest must be masked first.
	const short, long = "REPERE-TOKEN-a1", "REPERE-TOKEN-a1-suite"
	s.CreateSubscription("perso", short)
	s.CreateSubscription("pro", long)
	tk, _ := s.CreateTicket(1, "bug", "t", "d")
	run, _ := s.StartRun(tk.ID, 1, "analyste", "opus")
	command := "A=" + long + " B=" + short + " go test"
	if err := s.AddCommandMeasure(CommandMeasure{RunID: run.ID, Command: command, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "newton.db")
	if err := s.CopyTo(path); err != nil {
		t.Fatal(err)
	}
	noTrace(t, dir, short)
	got, err := openStore(t, path).MeasuresByRun(run.ID)
	if err != nil || len(got) != 1 || got[0].Command != "A="+Masque+" B="+Masque+" go test" {
		t.Fatalf("%+v %v", got, err)
	}
	if got, _ := s.MeasuresByRun(run.ID); got[0].Command != command {
		t.Fatal("source modified:", got[0].Command)
	}
}

func TestCopyToHidesEveryAnswer(t *testing.T) {
	s := auditStore(t)
	sub, _ := s.CreateSubscription("perso", "tok")
	tk, _ := s.CreateTicket(1, "bug", "t", "d")
	run, _ := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	q, err := s.AskQuestions(tk.ID, run.ID, []string{"Un ?", "Deux ?"})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.AnswerQuestions(tk.ID, []Answer{{q[0].ID, "REPERE-UN-5a1"}, {q[1].ID, "REPERE-DEUX-6b2"}}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "newton.db")
	if err := s.CopyTo(path); err != nil {
		t.Fatal(err)
	}
	noTrace(t, dir, "REPERE-UN-5a1", "REPERE-DEUX-6b2")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var masked int
	if err := db.QueryRow(`SELECT COUNT(*) FROM questions WHERE answer = ?`, CopiedSecret).Scan(&masked); err != nil || masked != 2 {
		t.Fatal(masked, err)
	}
}
