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
