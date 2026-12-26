package web_test

import (
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
)

const badParentMsg = "Le ticket n'a pas été créé : le ticket parent choisi n'est plus disponible (terminé, annulé ou introuvable). Choisis-en un autre ou « Aucun »."

var parentSelect = regexp.MustCompile(`(?s)<select name="parent">.*?</select>`)

var optionTag = regexp.MustCompile(`<option value="([^"]*)"( selected)?>([^<]*)</option>`)

// parentOptions returns the options of the parent list as « label » or « label* » for the selected one.
func parentOptions(t *testing.T, body string) []string {
	t.Helper()
	sel := parentSelect.FindString(body)
	if sel == "" {
		t.Fatal("parent list missing")
	}
	var out []string
	for _, m := range optionTag.FindAllStringSubmatch(sel, -1) {
		label := html.UnescapeString(m[3])
		if m[2] != "" {
			label += "*"
		}
		out = append(out, label)
	}
	return out
}

func wantOptions(t *testing.T, body string, want ...string) {
	t.Helper()
	if got := parentOptions(t, body); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("options %q, want %q", got, want)
	}
}

func ticketCount(t *testing.T, s *store.Store) int {
	t.Helper()
	all, err := s.ActiveTickets()
	if err != nil {
		t.Fatal(err)
	}
	return len(all)
}

func TestNewTicketParentList(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	other, _ := s.CreateProject("autre", "u", "main")
	body := do(h, "GET", "/projets/1", nil).Body.String()
	wantOptions(t, body, "Aucun")
	if !strings.Contains(body, "Ticket parent (facultatif)") || !strings.Contains(body, "Le ticket reste au Backlog tant que son parent n&#39;est pas terminé ou annulé.") &&
		!strings.Contains(body, "Le ticket reste au Backlog tant que son parent n'est pas terminé ou annulé.") {
		t.Fatal("label or hint missing")
	}

	waiting(t, s, p.ID, "Un", "backlog", "idle", "")
	two := waiting(t, s, p.ID, "Deux", "specification", "question", "analyste")
	waiting(t, s, p.ID, "Trois <x>", "integration", "ci", "")
	waiting(t, s, p.ID, "Fini", "termine", "idle", "")
	gone := waiting(t, s, p.ID, "Annulé", "revue", "idle", "relecteur")
	s.UpdateTicket(gone.ID, func(x *store.Ticket) { x.Archived = true })
	waiting(t, s, p.ID, "Idée", store.StepPropositions, "idle", "")
	waiting(t, s, other.ID, "Ailleurs", "backlog", "idle", "")
	s.UpdateTicket(two.ID, func(x *store.Ticket) { x.Paused = true })
	s.MoveFirst(two.ID) // the list follows the numbers, not the board order
	body = do(h, "GET", "/projets/1", nil).Body.String()
	wantOptions(t, body, "Aucun", "#3 · Trois <x> (Intégration)", "#2 · Deux (Spécification)", "#1 · Un (Backlog)")
}

func TestCreateTicketWithParent(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	waiting(t, s, p.ID, "Un", "backlog", "idle", "")
	for parent, want := range map[string]int64{"": 0, "1": 1} {
		rec := do(h, "POST", "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"t"}, "parent": {parent}})
		if rec.Code != 303 {
			t.Fatal(parent, rec.Code, rec.Body.String())
		}
		to, err := url.Parse(rec.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		id, err := strconv.ParseInt(to.Query().Get("ticket"), 10, 64)
		if err != nil {
			t.Fatal(parent, to)
		}
		if tk, _ := s.Ticket(id); tk.Parent != want {
			t.Fatalf("parent %q: %+v", parent, tk)
		}
	}
}

func TestCreateTicketRefusesBadParent(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	other, _ := s.CreateProject("autre", "u", "main")
	waiting(t, s, p.ID, "Un", "backlog", "idle", "")
	done := waiting(t, s, p.ID, "Fini", "termine", "idle", "")
	gone := waiting(t, s, p.ID, "Annulé", "backlog", "idle", "")
	s.UpdateTicket(gone.ID, func(x *store.Ticket) { x.Archived = true })
	idea := waiting(t, s, p.ID, "Idée", store.StepPropositions, "idle", "")
	away := waiting(t, s, other.ID, "Ailleurs", "backlog", "idle", "")
	before := ticketCount(t, s)
	id := func(tk store.Ticket) string { return strconv.FormatInt(tk.ID, 10) }
	for _, parent := range []string{"999", id(done), id(gone), id(idea), id(away), "0", "-1", "abc", "1.5"} {
		rec := do(h, "POST", "/projets/1/tickets", url.Values{"kind": {"bug"}, "title": {"Mon titre"}, "description": {"Ma description"}, "parent": {parent}})
		body := rec.Body.String()
		if rec.Code != 422 || !strings.Contains(html.UnescapeString(body), badParentMsg) {
			t.Fatal(parent, rec.Code, body)
		}
		for _, kept := range []string{`value="bug" selected`, `value="Mon titre"`, ">Ma description</textarea>"} {
			if !strings.Contains(body, kept) {
				t.Errorf("parent %q: %q lost", parent, kept)
			}
		}
		wantOptions(t, body, "Aucun", "#1 · Un (Backlog)")
	}
	if got := ticketCount(t, s); got != before {
		t.Fatal("tickets created:", got-before)
	}
}

func TestRefusedTicketKeepsChosenParent(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	waiting(t, s, p.ID, "Un", "backlog", "idle", "")
	waiting(t, s, p.ID, "Deux", "backlog", "idle", "")
	rec := do(h, "POST", "/projets/1/tickets", url.Values{"kind": {"bug"}, "title": {" "}, "parent": {"1"}})
	if rec.Code != 422 {
		t.Fatal(rec.Code)
	}
	wantOptions(t, rec.Body.String(), "Aucun", "#2 · Deux (Backlog)", "#1 · Un (Backlog)*")
	rec = postMultipart(h, "/projets/1/tickets", url.Values{"kind": {"bug"}, "title": {"t"}, "parent": {"1"}}, []part{{"virus.exe", []byte("MZ")}})
	if rec.Code != 422 {
		t.Fatal(rec.Code)
	}
	wantOptions(t, rec.Body.String(), "Aucun", "#2 · Deux (Backlog)", "#1 · Un (Backlog)*")
}

// childTicket creates a child in the Backlog of project 1.
func childTicket(t *testing.T, s *store.Store, parent int64, title string) store.Ticket {
	t.Helper()
	tk, err := s.CreateChildTicket(1, parent, "feature", title, "")
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

var card = regexp.MustCompile(`(?s)<a class="card" href="/tickets/2\?de=kanban"[^>]*>.*?</a>`)

func childCard(t *testing.T, body string) string {
	t.Helper()
	c := card.FindString(body)
	if c == "" {
		t.Fatal("card of #2 missing")
	}
	return c
}

func TestKanbanSaysChildWaitsForParent(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	s.CreateSubscription("a", "tok")
	p, _ := s.CreateProject("boutique", "u", "main")
	parent := waiting(t, s, p.ID, "Un", "developpement", "question", "developpeur")
	child := childTicket(t, s, parent.ID, "Deux")

	check := func(label string) {
		t.Helper()
		c := childCard(t, do(h, "GET", "/projets/1", nil).Body.String())
		if !strings.Contains(c, `<span class="s parent">`+label+`</span>`) || strings.Contains(c, "⏳") {
			t.Fatal(c)
		}
	}
	check("attend le parent #1")
	// Neither the agent limit nor an exhausted quota is the reason.
	s.SetExhaustedUntil(1, time.Now().Add(time.Hour).Unix())
	check("attend le parent #1")
	s.SetExhaustedUntil(1, 0)
	s.SetMaxAgents(1)
	waiting(t, s, p.ID, "Occupe", "revue", "running", "relecteur")
	check("attend le parent #1")
	s.UpdateTicket(child.ID, func(x *store.Ticket) { x.Paused = true })
	check("en pause · attend le parent #1")

	s.UpdateTicket(child.ID, func(x *store.Ticket) { x.Paused = false })
	for _, fn := range []func(*store.Ticket){
		func(x *store.Ticket) { x.Step, x.State = "termine", "idle" },
		func(x *store.Ticket) { x.Step, x.Archived = "developpement", true },
	} {
		s.UpdateTicket(parent.ID, fn)
		if c := childCard(t, do(h, "GET", "/projets/1", nil).Body.String()); strings.Contains(c, "parent") {
			t.Fatal(c)
		}
	}
}

func TestOverviewDoesNotCountBlockedTicketAsWaitingForAgent(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	s.CreateSubscription("a", "tok")
	p, _ := s.CreateProject("boutique", "u", "main")
	parent := waiting(t, s, p.ID, "Un", "developpement", "question", "developpeur")
	childTicket(t, s, parent.ID, "Deux")
	s.SetExhaustedUntil(1, time.Now().Add(time.Hour).Unix())
	got := row(t, main(t, do(h, "GET", "/projets", nil).Body.String()), "boutique")
	// Still counted in the Backlog column, but nothing waits for an agent: only the parent's question shows.
	if !strings.Contains(got, "boutique 1 0 1 0 0 0 1 à traiter") {
		t.Fatal(got)
	}
}

var waitBox = regexp.MustCompile(`(?s)<section class="callout" id="attente">.*?</section>`)

const backlogTurn = "Ce ticket attend son tour au Backlog. Il partira tout seul."

func TestSheetShowsParent(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	s.CreateProject("boutique", "u", "main")
	parent := waiting(t, s, 1, "Un <x>", "backlog", "idle", "")
	child := childTicket(t, s, parent.ID, "Deux")
	sheetOf := func() string {
		t.Helper()
		rec := do(h, "GET", "/tickets/2", nil)
		if rec.Code != 200 {
			t.Fatal(rec.Code)
		}
		return strings.ReplaceAll(main(t, rec.Body.String()), "&#39;", "'")
	}
	const link = `Ticket parent : <a href="/tickets/1">#1 · Un &lt;x&gt;</a> · `
	const detail = "Ce ticket reste au Backlog tant que #1 n'est pas terminé ou annulé. Ensuite il partira tout seul, depuis la branche principale."

	body := sheetOf()
	box := waitBox.FindString(body)
	if !strings.Contains(body, link+`<span class="s parent">pas encore terminé</span>`) || !strings.Contains(box, "En attente du ticket parent") ||
		!strings.Contains(box, detail) || strings.Contains(box, "en pause") || strings.Contains(body, backlogTurn) {
		t.Fatal(body)
	}
	s.UpdateTicket(child.ID, func(x *store.Ticket) { x.Paused = true })
	if box := waitBox.FindString(sheetOf()); !strings.Contains(box, detail+" Il est aussi en pause : il faudra le reprendre.") {
		t.Fatal(box)
	}
	s.UpdateTicket(child.ID, func(x *store.Ticket) { x.Paused = false })

	s.UpdateTicket(parent.ID, func(x *store.Ticket) { x.Step = "termine" })
	body = sheetOf()
	if !strings.Contains(body, link+`<span class="s done">terminé</span>`) || waitBox.MatchString(body) || !strings.Contains(body, backlogTurn) {
		t.Fatal(body)
	}

	s.UpdateTicket(parent.ID, func(x *store.Ticket) { x.Step, x.Archived = "backlog", true })
	body = sheetOf()
	if !strings.Contains(body, "Ticket parent : #1 · Un &lt;x&gt; · annulé, plus attendu") || strings.Contains(body, `href="/tickets/1"`) ||
		waitBox.MatchString(body) || !strings.Contains(body, backlogTurn) {
		t.Fatal(body)
	}

	if body := do(h, "GET", "/tickets/3", nil).Body.String(); strings.Contains(body, "Ticket parent :") {
		t.Fatal("unexpected parent line")
	}
	waiting(t, s, 1, "Seul", "backlog", "idle", "")
	if body := do(h, "GET", "/tickets/3", nil).Body.String(); strings.Contains(body, "Ticket parent :") {
		t.Fatal("unexpected parent line")
	}
}
