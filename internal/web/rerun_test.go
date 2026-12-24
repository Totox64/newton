package web_test

import (
	"html"
	"strings"
	"testing"

	"newton/internal/store"
)

// While a rerun waits for its outcome, the sheet says so; the board keeps its label.
func TestSheetSaysCIRerun(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	tk := waiting(t, s, p.ID, "T", "integration", "ci", "")
	s.UpdateTicket(tk.ID, func(x *store.Ticket) {
		x.CIRerunSHA = "a"
		x.CIRerunChecks = store.NewCIRerunChecks([]store.CIRerunCheck{{Name: "test", Link: "l"}})
	})
	sheet := func() string { return html.UnescapeString(main(t, do(h, "GET", "/tickets/1", nil).Body.String())) }
	if got := sheet(); !strings.Contains(got, "CI relancée") || strings.Contains(got, "CI en cours") {
		t.Fatal(got)
	}
	if board := html.UnescapeString(main(t, do(h, "GET", "/projets/1", nil).Body.String())); !strings.Contains(board, "⏳ CI en cours") {
		t.Fatal("libellé du Kanban changé")
	}
	// The rerun has its outcome: the commit stays noted, the label goes.
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.CIRerunChecks = "" })
	if got := sheet(); !strings.Contains(got, "CI en cours") || strings.Contains(got, "CI relancée") {
		t.Fatal(got)
	}
}

func TestMesuresTechniqueCIRerun(t *testing.T) {
	t.Parallel()
	h, s, _ := mesData(t)
	kinds := map[string][2]string{
		store.EventRelanceCI:           {"Relance CI", "t-info"},
		store.EventRelanceCIVerte:      {"CI verte après relance", "t-ok"},
		store.EventRelanceCIEchec:      {"CI en échec après relance", "t-err"},
		store.EventRelanceCIImpossible: {"Relance CI impossible", "t-warn"},
	}
	for kind := range kinds {
		if err := s.AddEvent(store.Event{Kind: kind, Message: "m", TicketID: 1}); err != nil {
			t.Fatal(err)
		}
	}
	body := getPage(h, "/mesures/technique").Body.String()
	for kind, want := range kinds {
		if !strings.Contains(body, `<span class="badge `+want[1]+`">`+html.EscapeString(want[0])+`</span>`) || strings.Contains(body, ">"+kind+"<") {
			t.Errorf("%s : libellé ou ton absent", kind)
		}
	}
	if css := getPage(h, "/static/newton.css").Body.String(); !strings.Contains(css, ".badge.t-ok{color:var(--ok);background:var(--ok-bg)}") {
		t.Error("ton « ok » sans style")
	}
}
