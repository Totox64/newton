package web_test

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
)

func (f *fakeEngine) SetTicketPrio(id int64, on bool) error {
	return f.log("SetTicketPrio %d %t", id, on)
}

const prioBadge = `<span class="badge prio" title="Passe devant tous les autres tickets">PRIO</span>`

func TestPrioRoute(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateTicket(p.ID, "feature", "t", "d")
	for value, call := range map[string]string{"1": "SetTicketPrio 1 true", "0": "SetTicketPrio 1 false"} {
		fe.reset()
		rec := do(h, "POST", "/tickets/1/prio", url.Values{"on": {value}})
		if rec.Code != 303 || rec.Header().Get("Location") != "/tickets/1" || !slices.Equal(fe.got(), []string{call}) {
			t.Errorf("on=%s: %d %q", value, rec.Code, fe.got())
		}
	}
	fe.reset()
	rec := do(h, "POST", "/tickets/1/prio", url.Values{"on": {"2"}})
	if rec.Code == 303 || len(fe.got()) != 0 || !strings.Contains(rec.Body.String(), "Valeur invalide.") {
		t.Errorf("invalid value: %d %q", rec.Code, fe.got())
	}
}

func TestPrioShownOnBoardAndSheet(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("p", "u", "main")
	s.SetNewton(p.ID, true)
	plain := waiting(t, s, p.ID, "ordinaire", "backlog", "idle", "")
	urgent, err := s.CreatePrioTicket(p.ID, 0, "bug", "urgent", "d", nil)
	if err != nil {
		t.Fatal(err)
	}
	proposal := waiting(t, s, p.ID, "idée", store.StepPropositions, "idle", "")
	s.UpdateTicket(proposal.ID, func(x *store.Ticket) { x.Prio = true })

	full := do(h, "GET", "/projets/1", nil).Body.String()
	board := full[strings.Index(full, `<div class="board">`):] // the creation window has its own mark
	if n := strings.Count(board, prioBadge); n != 2 {
		t.Errorf("%d marks on the board", n)
	}
	for _, want := range []string{`<div class="card proposition prio"`, `<a class="card prio" href="/tickets/` + strconv.FormatInt(urgent.ID, 10) + `?de=kanban"`,
		`<a class="card" href="/tickets/` + strconv.FormatInt(plain.ID, 10) + `?de=kanban"`} {
		if !strings.Contains(board, want) {
			t.Errorf("board lacks %q", want)
		}
	}
	if strings.Index(board, "ordinaire") > strings.Index(board, "urgent") {
		t.Error("the tag moved the card in its column")
	}

	sheet := func(id int64) string { return do(h, "GET", "/tickets/"+strconv.FormatInt(id, 10), nil).Body.String() }
	body := sheet(urgent.ID)
	for _, want := range []string{prioBadge, `action="/tickets/2/prio"`, `name="on" value="0"`, `class="toggle prio on" role="switch" aria-checked="true"`} {
		if !strings.Contains(body, want) {
			t.Errorf("PRIO sheet lacks %q", want)
		}
	}
	body = sheet(plain.ID)
	if strings.Contains(body, prioBadge) || !strings.Contains(body, `class="toggle prio" role="switch" aria-checked="false"`) || !strings.Contains(body, `name="on" value="1"`) {
		t.Error("ordinary sheet")
	}
	s.UpdateTicket(urgent.ID, func(x *store.Ticket) { x.Step = "termine" })
	body = sheet(urgent.ID)
	if !strings.Contains(body, prioBadge) || strings.Contains(body, "/prio") {
		t.Error("done sheet keeps the mark without the switch")
	}
}

func TestPrioAtCreation(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("p", "u", "main")
	s.SetLaunch(p.ID, "done", "", "")
	const box = `<input type="checkbox" name="prio" value="1">`
	if body := do(h, "GET", "/projets/1", nil).Body.String(); !strings.Contains(body, box) || !strings.Contains(body, "Ticket prioritaire") {
		t.Fatal("unticked box absent from the creation window")
	}
	create := func(title string, form url.Values) int {
		form.Set("kind", "bug")
		form.Set("title", title)
		return do(h, "POST", "/projets/1/tickets", form).Code
	}
	if create("urgent", url.Values{"prio": {"1"}}) != 303 || create("ordinaire", url.Values{}) != 303 {
		t.Fatal("creation refused")
	}
	for id, want := range map[int64]bool{1: true, 2: false} {
		if tk, err := s.Ticket(id); err != nil || tk.Prio != want {
			t.Errorf("ticket %d: %+v %v", id, tk, err)
		}
	}
	rec := do(h, "POST", "/projets/1/tickets", url.Values{"kind": {"bug"}, "title": {""}, "prio": {"1"}})
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), `<input type="checkbox" name="prio" value="1" checked>`) {
		t.Errorf("the box is not kept after a refusal: %d", rec.Code)
	}
}

// The PRIO box and the « Autonome » box of the creation window both apply to the same ticket.
func TestPrioAndAutonomousAtCreation(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("p", "u", "main")
	s.SetLaunch(p.ID, "done", "", "")
	rec := do(h, "POST", "/projets/1/tickets", url.Values{"kind": {"bug"}, "title": {"t"}, "prio": {"1"}, "autonome": {"1"}, "autonome_defaut": {"0"}})
	tk, err := s.Ticket(1)
	if rec.Code != 303 || err != nil || !tk.Prio || tk.Autonomous == nil || !*tk.Autonomous {
		t.Fatalf("%d %+v %v", rec.Code, tk, err)
	}
}

// prioQueue is a queue where the PRIO command of urgent has just arrived and does not fit, and holds the command of
// other, which would fit.
func prioQueue(urgent, other store.Ticket) engine.SchedState {
	return engine.SchedState{Capacity: 10, Used: 8, Free: 2, Agents: 6, MaxAgents: 5,
		Queue: []engine.SchedCmd{
			{TicketID: urgent.ID, ProjectID: urgent.ProjectID, Command: "go test -race", Weight: 5, Prio: true, Since: time.Now()},
			{TicketID: other.ID, ProjectID: other.ProjectID, Command: "go vet", Weight: 2, Since: time.Now().Add(-time.Minute)},
		}}
}

func TestPrioCommandInQueue(t *testing.T) {
	t.Parallel()
	h, _, fe, running, ready := schedScene(t)
	fe.setSched(prioQueue(running, ready))
	raw := do(h, "GET", "/projets", nil).Body.String()
	queue := raw[strings.Index(raw, `<div class="queue">`):]
	first, second, _ := strings.Cut(queue[strings.Index(queue, "<li>")+len("<li>"):], "<li>")
	for _, want := range []string{prioBadge + ` <a href="/tickets/` + strconv.FormatInt(running.ID, 10) + `"`, "seules les plus prioritaires passent devant", "Il manque 3 points."} {
		if !strings.Contains(first, want) {
			t.Errorf("first command lacks %q: %s", want, first)
		}
	}
	if !strings.Contains(second, "Retenue par la n° 1.") || strings.Contains(second, "PRIO") || strings.Contains(second, "seules les plus prioritaires") {
		t.Errorf("second command: %s", second)
	}
	body := page(h, "/projets")
	if !strings.Contains(body, "6 agents (max 5)") {
		t.Error("real number of agents absent")
	}
	sheet := sheetOf(h, ready)
	if !strings.Contains(sheet, "Retenue par la commande d'un ticket PRIO.") || strings.Contains(sheet, "10 min") {
		t.Errorf("wait reason of the held ticket: %s", sheet)
	}
}

// Between PRIO commands, only the usual 10 minute protection holds.
func TestPrioCommandHeldByProtectedPrio(t *testing.T) {
	t.Parallel()
	h, _, fe, running, ready := schedScene(t)
	st := prioQueue(running, ready)
	st.Queue[1].Prio = true
	fe.setSched(st)
	if body := page(h, "/projets"); strings.Contains(body, "Retenue par") {
		t.Error("a PRIO command does not hold another PRIO command")
	}
	st.Queue[0].Protected = true
	fe.setSched(st)
	if body := page(h, "/projets"); !strings.Contains(body, "Retenue par la n° 1.") {
		t.Error("protected PRIO command")
	}
	if sheet := sheetOf(h, ready); !strings.Contains(sheet, "Retenue par une commande qui attend depuis plus de 10 min.") {
		t.Error(sheet)
	}
}

// A ready PRIO ticket never waits for a free agent.
func TestPrioTicketDoesNotWaitForAnAgent(t *testing.T) {
	t.Parallel()
	h, s, fe, _, ready := schedScene(t)
	fe.setSched(engine.SchedState{Capacity: 10, Free: 10, Agents: 5, MaxAgents: 5})
	if sheet := sheetOf(h, ready); !strings.Contains(sheet, "En attente d'un agent libre") {
		t.Fatal(sheet)
	}
	s.UpdateTicket(ready.ID, func(x *store.Ticket) { x.Prio = true })
	for _, body := range []string{sheetOf(h, ready), page(h, "/projets/2")} {
		if strings.Contains(body, "agent libre") {
			t.Error(body)
		}
	}
}
