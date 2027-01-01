package store_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"newton/internal/store"
)

func open(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.OpenSeededForTest(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestOpenIsIdempotentAndPrivate(t *testing.T) {
	p := filepath.Join(t.TempDir(), "newton.db")
	a, err := store.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	a.CreateProject("p", "u", "main")
	a.Close()
	b, err := store.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if ps, _ := b.Projects(); len(ps) != 1 {
		t.Fatal(len(ps))
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Fatal(fi.Mode())
	}
}

func TestDuplicateNames(t *testing.T) {
	s := open(t)
	s.CreateProject("p", "u", "main")
	if _, err := s.CreateProject("p", "u2", "main"); !errors.Is(err, store.ErrDuplicate) {
		t.Fatal(err)
	}
	s.CreateSubscription("a", "tok")
	if _, err := s.CreateSubscription("a", "tok2"); !errors.Is(err, store.ErrDuplicate) {
		t.Fatal(err)
	}
}

func TestTicketLifecycleAndClaim(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	if _, err := s.CreateTicket(p.ID, "tache", "t", "d"); err == nil {
		t.Fatal("type invalide accepté")
	}
	tk, err := s.CreateTicket(p.ID, "feature", "Filtre", "desc")
	if err != nil {
		t.Fatal(err)
	}
	if tk.Step != "backlog" || tk.State != "idle" || tk.Title != "Filtre" || tk.Description != "desc" || tk.Kind != "feature" {
		t.Fatalf("%+v", tk)
	}
	ok, _ := s.Claim(tk.ID, "idle", "failed")
	if !ok {
		t.Fatal("premier claim refusé")
	}
	ok, _ = s.Claim(tk.ID, "idle", "failed")
	if ok {
		t.Fatal("second claim accepté")
	}
	if got, _ := s.Ticket(tk.ID); got.State != "running" {
		t.Fatal(got.State)
	}
	if _, err := s.Ticket(999); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if list, _ := s.TicketsByProject(p.ID); len(list) != 1 || list[0].ID != tk.ID {
		t.Fatalf("%+v", list)
	}
}

func TestClaimIgnoresArchivedTickets(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "feature", "t", "d")
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Archived = true })
	if ok, err := s.Claim(tk.ID, "idle"); err != nil || ok {
		t.Fatalf("ticket annulé pris : %v %v", ok, err)
	}
	if got, _ := s.Ticket(tk.ID); got.State != "idle" {
		t.Fatal(got.State)
	}
}

func TestSectionsUpsert(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	s.PutSection(tk.ID, "spec", "v1")
	s.PutSection(tk.ID, "spec", "v2")
	if m, _ := s.Sections(tk.ID); len(m) != 1 || m["spec"] != "v2" {
		t.Fatalf("%v", m)
	}
	if err := s.PutSection(tk.ID, "autre", "x"); err == nil {
		t.Fatal("partie invalide acceptée")
	}
}

func TestRunOutcomeAndQuota(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, _ := s.CreateSubscription("a", "tok")
	r, err := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	if err != nil || r.Status != "running" {
		t.Fatal(r, err)
	}
	s.FinishRun(r.ID, "done", store.RunOutcome{SessionID: "s1", DurationMS: 5672, InputTokens: 4, OutputTokens: 115, CostUSD: 0.0027})
	got, _ := s.Run(r.ID)
	if got.Status != "done" || got.SessionID != "s1" || got.OutputTokens != 115 || got.CostUSD != 0.0027 || got.Agent != "analyste" || got.Model != "opus" {
		t.Fatalf("%+v", got)
	}
	if runs, _ := s.RunsByTicket(tk.ID); len(runs) != 1 || runs[0].ID != r.ID {
		t.Fatalf("%+v", runs)
	}
	s.UpdateQuota(sub.ID, store.QuotaUpdate{Status: "allowed", FiveHourUtil: 0.05, FiveHourResetsAt: 1797810000})
	g, _ := s.Subscription(sub.ID)
	if g.FiveHourUtil != 0.05 || g.FiveHourResetsAt != 1797810000 || g.QuotaStatus != "allowed" || g.Token != "tok" {
		t.Fatalf("%+v", g)
	}
	if subs, _ := s.Subscriptions(); len(subs) != 1 || subs[0].Name != "a" {
		t.Fatalf("%+v", subs)
	}
}

// Newton redémarré pendant une exécution : le ticket repartira seul.
func TestInterruptRunningMakesIdle(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, _ := s.CreateSubscription("a", "tok")
	s.Claim(tk.ID, "idle")
	r, _ := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	if n, _ := s.InterruptRunning(); n != 1 {
		t.Fatal(n)
	}
	if g, _ := s.Ticket(tk.ID); g.State != "idle" || g.Error != "" {
		t.Fatalf("%+v", g)
	}
	if g, _ := s.Run(r.ID); g.Status != "interrupted" {
		t.Fatal(g.Status)
	}
	if n, _ := s.InterruptRunning(); n != 0 {
		t.Fatal("second passage :", n)
	}
}

func TestQuestionRoundTrip(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, _ := s.CreateSubscription("a", "tok")
	r, _ := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	if g, _ := s.OpenQuestions(tk.ID); len(g) != 0 {
		t.Fatal("question fantôme")
	}
	q, _ := s.AskQuestion(tk.ID, r.ID, "15 minutes ?")
	if g, _ := s.OpenQuestions(tk.ID); len(g) != 1 || g[0].Text != "15 minutes ?" || g[0].RunID != r.ID {
		t.Fatalf("%+v", g)
	}
	s.AnswerQuestion(q.ID, "oui")
	if g, _ := s.OpenQuestions(tk.ID); len(g) != 0 {
		t.Fatal("question encore ouverte")
	}
}

func TestUpdateTicketRoundTrip(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	yes := true
	got, err := s.UpdateTicket(tk.ID, func(x *store.Ticket) {
		x.Step, x.State, x.Agent, x.Branch, x.Error = "revue", "idle", "relecteur", "b", "e"
		x.Autonomous, x.Paused, x.TouchesUI, x.Retries, x.Feedback = &yes, true, true, 1, "plus court"
		x.Title, x.Kind = "interdit", "feature" // ignorés à l'écriture
	})
	if err != nil {
		t.Fatal(err)
	}
	again, _ := s.Ticket(tk.ID)
	for _, g := range []store.Ticket{got, again} {
		if g.Step != "revue" || g.Agent != "relecteur" || g.Autonomous == nil || !*g.Autonomous || !g.Paused ||
			!g.TouchesUI || g.Retries != 1 || g.Feedback != "plus court" || g.Error != "e" || g.Branch != "b" {
			t.Fatalf("%+v", g)
		}
		if g.Title != "t" || g.Kind != "bug" {
			t.Fatalf("champ figé modifié : %+v", g)
		}
	}
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Autonomous = nil })
	if g, _ := s.Ticket(tk.ID); g.Autonomous != nil {
		t.Fatal("surcharge non retirée")
	}
	no := false
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Autonomous = &no })
	if g, _ := s.Ticket(tk.ID); g.Autonomous == nil || *g.Autonomous {
		t.Fatal("surcharge « non » perdue")
	}
	if _, err := s.UpdateTicket(999, func(*store.Ticket) {}); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestPositionsAndArchive(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	a, _ := s.CreateTicket(p.ID, "bug", "a", "")
	b, _ := s.CreateTicket(p.ID, "bug", "b", "")
	c, _ := s.CreateTicket(p.ID, "bug", "c", "")
	if !(a.Position < b.Position && b.Position < c.Position) {
		t.Fatal(a.Position, b.Position, c.Position)
	}
	if err := s.MoveFirst(c.ID); err != nil {
		t.Fatal(err)
	}
	list, _ := s.TicketsByProject(p.ID)
	if list[0].ID != c.ID || list[1].ID != a.ID {
		t.Fatalf("%+v", list)
	}
	s.UpdateTicket(a.ID, func(x *store.Ticket) { x.Archived = true })
	if list, _ := s.TicketsByProject(p.ID); len(list) != 2 {
		t.Fatal(len(list))
	}
	if all, _ := s.ActiveTickets(); len(all) != 2 {
		t.Fatal(len(all))
	}
}

func TestRunsQuestionsAndFlags(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, _ := s.CreateSubscription("a", "tok")
	if _, ok, _ := s.LastRun(tk.ID); ok {
		t.Fatal("exécution fantôme")
	}
	r1, _ := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	r2, _ := s.StartRun(tk.ID, sub.ID, "architecte", "opus")
	if last, ok, _ := s.LastRun(tk.ID); !ok || last.ID != r2.ID {
		t.Fatalf("%+v", last)
	}
	if g, _ := s.QuestionsByRun(r1.ID); len(g) != 0 {
		t.Fatal("question fantôme")
	}
	q, _ := s.AskQuestion(tk.ID, r1.ID, "15 minutes ?")
	if list, _ := s.AnsweredQuestions(tk.ID); len(list) != 0 {
		t.Fatal("question sans réponse listée")
	}
	s.AnswerQuestion(q.ID, "oui")
	if g, _ := s.QuestionsByRun(r1.ID); len(g) != 1 || g[0].Answer != "oui" || g[0].Text != "15 minutes ?" {
		t.Fatalf("%+v", g)
	}
	if list, _ := s.AnsweredQuestions(tk.ID); len(list) != 1 || list[0].Answer != "oui" {
		t.Fatalf("%+v", list)
	}
	s.PutSection(tk.ID, "spec", "a")
	s.PutSection(tk.ID, "design", "b")
	s.PutSection(tk.ID, "architecture", "c")
	s.DeleteSections(tk.ID, "design", "architecture")
	s.DeleteSections(tk.ID)
	if m, _ := s.Sections(tk.ID); len(m) != 1 || m["spec"] != "a" {
		t.Fatalf("%v", m)
	}
	s.SetProjectAutonomous(p.ID, true)
	s.TouchProject(p.ID, 42)
	s.SetExhaustedUntil(sub.ID, 1797810000)
	if g, _ := s.Project(p.ID); !g.Autonomous || g.LastServedAt != 42 {
		t.Fatalf("%+v", g)
	}
	if g, _ := s.Subscription(sub.ID); g.ExhaustedUntil != 1797810000 {
		t.Fatalf("%+v", g)
	}
}

// Le compteur de changements sert à la mise à jour en direct des pages.
func TestChangesGrowsOnWrite(t *testing.T) {
	s := open(t)
	a, err := s.Changes()
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := s.Changes(); b != a {
		t.Fatal("le compteur bouge sans écriture :", a, b)
	}
	p, _ := s.CreateProject("p", "u", "main")
	b, _ := s.Changes()
	if b <= a {
		t.Fatal("pas de changement après une création :", a, b)
	}
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	c, _ := s.Changes()
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Paused = true })
	if d, _ := s.Changes(); d <= c {
		t.Fatal("pas de changement après une modification :", c, d)
	}
}

func TestRunDates(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, _ := s.CreateSubscription("a", "tok")
	r, _ := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	if r.StartedAt.IsZero() || !r.EndedAt.IsZero() {
		t.Fatalf("exécution en cours : %+v", r)
	}
	if time.Since(r.StartedAt) > time.Minute || time.Since(r.StartedAt) < -time.Minute {
		t.Fatal("début hors du temps présent :", r.StartedAt)
	}
	s.FinishRun(r.ID, "done", store.RunOutcome{})
	runs, _ := s.RunsByTicket(tk.ID)
	if got := runs[0]; got.EndedAt.IsZero() || got.EndedAt.Before(got.StartedAt) {
		t.Fatalf("%+v", got)
	}
}

// La date d'expiration survit à la fermeture ; CreateSubscription propose aujourd'hui + 1 an.
func TestSubscriptionExpiry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	s, err := store.OpenSeededForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := s.AddSubscription("a", "tok", "2027-06-01")
	if err != nil || sub.ExpiresOn != "2027-06-01" {
		t.Fatalf("%+v %v", sub, err)
	}
	def, err := s.CreateSubscription("b", "tok2")
	if want := time.Now().AddDate(1, 0, 0).Format("2006-01-02"); err != nil || def.ExpiresOn != want {
		t.Fatalf("%+v %v, attendu %s", def, err, want)
	}
	s.Close()
	s, err = store.OpenSeededForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, _ := s.Subscription(sub.ID); got.ExpiresOn != "2027-06-01" {
		t.Fatalf("%+v", got)
	}
}

// Remplacer le token garde la ligne : id, nom, quota et exécutions restent.
func TestReplaceToken(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, _ := s.AddSubscription("a", "ancien", "2026-12-25")
	s.UpdateQuota(sub.ID, store.QuotaUpdate{Status: "allowed", FiveHourUtil: 0.3})
	r, _ := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	if err := s.ReplaceToken(sub.ID, "nouveau", "2027-12-21"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Subscription(sub.ID)
	if got.ID != sub.ID || got.Token != "nouveau" || got.ExpiresOn != "2027-12-21" || got.Name != "a" ||
		got.QuotaStatus != "allowed" || got.FiveHourUtil != 0.3 {
		t.Fatalf("%+v", got)
	}
	if run, _ := s.Run(r.ID); run.SubscriptionID != sub.ID {
		t.Fatalf("%+v", run)
	}
	if err := s.ReplaceToken(999, "x", "2027-01-01"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestClearWindowUnknownWindow(t *testing.T) {
	s, err := store.OpenSeededForTest(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sub, _ := s.AddSubscription("a", "tok", "2027-06-01")
	if err := s.ClearWindow(sub.ID, "hourly"); err == nil {
		t.Error("une fenêtre inconnue doit être refusée")
	}
}

func TestUpdateTicketKeepsPRTitle(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	if _, err := s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.PRTitle = "fix(x): y" }); err != nil {
		t.Fatal(err)
	}
	again, _ := s.Ticket(tk.ID)
	if again.PRTitle != "fix(x): y" {
		t.Fatalf("%+v", again)
	}
}

func TestCreateTicketWithMode(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	yes, no := true, false
	for _, want := range []*bool{nil, &yes, &no} {
		tk, err := s.CreateTicketWithMode(p.ID, "feature", "t", "d", want)
		if err != nil {
			t.Fatal(err)
		}
		read, _ := s.Ticket(tk.ID)
		for _, got := range []*bool{tk.Autonomous, read.Autonomous} {
			if (got == nil) != (want == nil) || (got != nil && *got != *want) {
				t.Errorf("mode %v : %v", want, got)
			}
		}
	}
	if tk, err := s.CreateTicket(p.ID, "bug", "t", "d"); err != nil || tk.Autonomous != nil {
		t.Fatalf("%v %+v", err, tk)
	}
}

func TestSectionPassesKeepEveryWriting(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "feature", "t", "d")
	for _, content := range []string{"un", "deux", "trois"} {
		if err := s.PutSection(tk.ID, "developpement", content); err != nil {
			t.Fatal(err)
		}
	}
	all, err := s.Passes(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := all["developpement"]
	if len(got) != 3 || len(all) != 1 {
		t.Fatalf("%+v", all)
	}
	for i, want := range []string{"un", "deux", "trois"} {
		if got[i].Number != i+1 || got[i].Content != want || got[i].Current != (i == 2) || got[i].At.IsZero() {
			t.Errorf("passe %d : %+v", i+1, got[i])
		}
	}
	if sec, _ := s.Sections(tk.ID); sec["developpement"] != "trois" {
		t.Fatal(sec)
	}
}

func TestDeletedSectionKeepsItsPass(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "feature", "t", "d")
	s.PutSection(tk.ID, "design", "un")
	// Deleting a part that was never written archives nothing.
	if err := s.DeleteSections(tk.ID, "design", "architecture"); err != nil {
		t.Fatal(err)
	}
	all, _ := s.Passes(tk.ID)
	if got := all["design"]; len(got) != 1 || got[0].Number != 1 || got[0].Content != "un" || got[0].Current {
		t.Fatalf("%+v", all)
	}
	if _, ok := all["architecture"]; ok {
		t.Fatalf("%+v", all)
	}
	if sec, _ := s.Sections(tk.ID); len(sec) != 0 {
		t.Fatal(sec)
	}
	s.PutSection(tk.ID, "design", "deux")
	all, _ = s.Passes(tk.ID)
	if got := all["design"]; len(got) != 2 || got[1].Number != 2 || !got[1].Current || got[0].Current {
		t.Fatalf("%+v", got)
	}
	if err := s.PutSection(tk.ID, "inconnue", "x"); err == nil {
		t.Fatal("partie invalide acceptée")
	}
}
