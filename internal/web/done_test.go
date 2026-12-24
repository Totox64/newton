package web_test

import (
	"html"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"newton/internal/engine"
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

func TestDoneTicketRefusesRequests(t *testing.T) {
	t.Parallel()
	h, s := proposalApp(t, nil) // the real engine
	tk := sheet(t, s)
	neighbour := finished(t, s, tk.ProjectID, "Voisin", 1000, 0)
	yes := true
	before, err := s.UpdateTicket(tk.ID, func(x *store.Ticket) {
		x.Step, x.State, x.MergedAt, x.Paused, x.Autonomous = "termine", "idle", 2000, true, &yes
	})
	if err != nil {
		t.Fatal(err)
	}
	refused := func(path string, form url.Values, message string) {
		t.Helper()
		rec := do(h, "POST", "/tickets/1/"+path, form)
		if rec.Code != 422 {
			t.Errorf("%s %v : code %d", path, form, rec.Code)
			return
		}
		if b := html.UnescapeString(main(t, rec.Body.String())); !strings.Contains(b, message) {
			t.Errorf("%s %v : message absent %q", path, form, b)
		}
		wantColumn(t, h, tk.ProjectID, "termine", 2, tk.ID, neighbour.ID)
		if after, err := s.Ticket(tk.ID); err != nil || !reflect.DeepEqual(after, before) {
			t.Errorf("%s %v : ticket modifié (%v)\n%+v\n%+v", path, form, err, before, after)
		}
	}
	for _, c := range []struct {
		path string
		form url.Values
	}{
		{"pause", url.Values{"on": {"1"}}},
		{"pause", url.Values{"on": {"0"}}},
		{"autonome", url.Values{"mode": {"oui"}}},
		{"autonome", url.Values{"mode": {"non"}}},
		{"autonome", url.Values{"mode": {"projet"}}},
		{"premier", nil},
		{"annuler", nil},
	} {
		refused(c.path, c.form, engine.ErrDone.Error())
	}
	refused("prio", url.Values{"on": {"1"}}, "le ticket est terminé : son tag PRIO ne se change plus")
}
