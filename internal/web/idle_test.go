package web_test

import (
	"html"
	"strings"
	"testing"
	"time"

	"newton/internal/mesures"
	"newton/internal/store"
)

// The idle wait event has a French label on the Mesures page and is counted by « newton mesures journal ».
func TestIdleWaitEventIsLabelled(t *testing.T) {
	h, s, _ := mesData(t)
	if err := s.AddEvent(store.Event{Kind: store.EventAttenteInactive, Message: "message-attente", TicketID: 1}); err != nil {
		t.Fatal(err)
	}
	body := getPage(h, "/mesures/technique").Body.String()
	if !strings.Contains(body, `<span class="badge t-warn">`+html.EscapeString("Attente sans activité")+`</span>`) {
		t.Errorf("libellé absent : %s", body)
	}
	if strings.Contains(body, ">"+store.EventAttenteInactive+"<") {
		t.Error("identifiant technique montré")
	}
	out, errMsg, code := mesures.Answer(s, []string{"journal"}, mesures.Caller{ProjectID: 1}, time.Now())
	if code != 0 || !strings.Contains(out, store.EventAttenteInactive) {
		t.Errorf("journal : %d %s %s", code, errMsg, out)
	}
}
