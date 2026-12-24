package web_test

import (
	"html"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/mesures"
	"newton/internal/store"
)

// The idle wait event has a French label on the Mesures page and is counted by « newton mesures journal ».
func TestIdleWaitEventIsLabelled(t *testing.T) {
	t.Parallel()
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

// The sheet of a ticket whose run waits without activity says so, and nothing else changes.
func TestIdleWaitWarningOnSheet(t *testing.T) {
	t.Parallel()
	h, _, fe, running, ready := schedScene(t)
	const title = "L'agent ne fait qu'attendre"
	inbox := main(t, do(h, "GET", "/a-traiter", nil).Body.String())

	fe.setSched(engine.SchedState{Capacity: 10, Free: 10, MaxAgents: 5, Version: 1,
		Idle: []engine.IdleRun{{TicketID: running.ID, For: 24*time.Minute + 30*time.Second, Ongoing: true}}})
	sheet := sheetOf(h, running)
	for _, want := range []string{title, "L'agent attend depuis 24 min sans activité. Newton ne l'arrête pas : tu peux le laisser finir ou annuler le ticket."} {
		if !strings.Contains(sheet, want) {
			t.Errorf("manque %q dans %s", want, sheet)
		}
	}
	raw := do(h, "GET", "/tickets/"+itoa(running.ID), nil).Body.String()
	if !strings.Contains(raw, `<section class="callout" id="attente-inactive" role="status">`) {
		t.Errorf("encadré absent : %s", raw)
	}
	if strings.Contains(sheetOf(h, ready), title) {
		t.Error("signalé sur un autre ticket")
	}
	if got := main(t, do(h, "GET", "/a-traiter", nil).Body.String()); got != inbox {
		t.Error("« À traiter » a changé")
	}

	// It coexists with the command waiting in the queue, and the run that resumed keeps its warning.
	st := scheduled(running)
	st.Idle = []engine.IdleRun{{TicketID: running.ID, For: 24 * time.Minute}}
	fe.setSched(st)
	sheet = sheetOf(h, running)
	for _, want := range []string{title, "L'agent a attendu 24 min d'affilée sans activité, puis a repris.", "Commande en attente"} {
		if !strings.Contains(sheet, want) {
			t.Errorf("manque %q dans %s", want, sheet)
		}
	}

	st.Idle = nil // the run is over
	fe.setSched(st)
	if strings.Contains(sheetOf(h, running), title) {
		t.Error("avertissement gardé après l'exécution")
	}
}
