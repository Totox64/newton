package web_test

import (
	"strings"
	"testing"

	"newton/internal/store"
)

func TestDonePausedTicketShowsMerged(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Paused = "termine", "idle", true })
	b := pausedSheet(t, h, "")
	if !strings.Contains(b, ">fusionné</span>") || strings.Contains(b, ">en pause</span>") {
		t.Error("fiche : statut « fusionné » attendu", b)
	}
	card, _, _ := colonne(t, h, tk.ProjectID, "termine")
	if !strings.Contains(card, "✓ fusionné") || strings.Contains(card, "en pause") {
		t.Error("carte : « ✓ fusionné » attendu", card)
	}
}

func TestDoneSheetHidesActions(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	yes := true
	for _, c := range []struct {
		name       string
		autonomous *bool
		paused     bool
	}{{"project mode", nil, false}, {"own mode", &yes, false}, {"project mode, paused", nil, true}, {"own mode, paused", &yes, true}} {
		s.UpdateTicket(tk.ID, func(x *store.Ticket) {
			x.Step, x.State, x.PRNumber, x.PRURL = "termine", "idle", 50, "https://github.com/x/boutique/pull/50"
			x.Autonomous, x.Paused = c.autonomous, c.paused
		})
		b := pausedSheet(t, h, "")
		for _, no := range []string{"/autonome", "/pause", "/premier", "/annuler", `class="menu"`, `id="pause"`, "Reprendre"} {
			if strings.Contains(b, no) {
				t.Errorf("%s : %q présent", c.name, no)
			}
		}
		for _, want := range []string{`href="https://github.com/x/boutique/pull/50"`, `<a href="/tickets/1/journal">Journal</a>`} {
			if !strings.Contains(b, want) {
				t.Errorf("%s : %q absent", c.name, want)
			}
		}
		if rec := do(h, "GET", "/tickets/1/journal", nil); rec.Code != 200 {
			t.Errorf("%s : journal %d", c.name, rec.Code)
		}
	}
}
