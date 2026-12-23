package web_test

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"newton/internal/store"
)

func (f *fakeEngine) SetTicketPrio(id int64, on bool) error {
	return f.log("SetTicketPrio %d %t", id, on)
}

const prioBadge = `<span class="badge prio" title="Passe devant tous les autres tickets">PRIO</span>`

func TestPrioRoute(t *testing.T) {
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
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("p", "u", "main")
	s.SetNewton(p.ID, true)
	plain := waiting(t, s, p.ID, "ordinaire", "backlog", "idle", "")
	urgent, err := s.CreatePrioTicket(p.ID, 0, "bug", "urgent", "d")
	if err != nil {
		t.Fatal(err)
	}
	proposal := waiting(t, s, p.ID, "idée", store.StepPropositions, "idle", "")
	s.UpdateTicket(proposal.ID, func(x *store.Ticket) { x.Prio = true })

	board := do(h, "GET", "/projets/1", nil).Body.String()
	if n := strings.Count(board, prioBadge); n != 2 {
		t.Errorf("%d marks on the board", n)
	}
	for _, want := range []string{`<div class="card proposition prio"`, `<a class="card prio" href="/tickets/` + strconv.FormatInt(urgent.ID, 10) + `"`,
		`<a class="card" href="/tickets/` + strconv.FormatInt(plain.ID, 10) + `"`} {
		if !strings.Contains(board, want) {
			t.Errorf("board lacks %q", want)
		}
	}
	cards := board[strings.Index(board, `<div class="board">`):] // the parent list of the modal names them too
	if strings.Index(cards, "ordinaire") > strings.Index(cards, "urgent") {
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
