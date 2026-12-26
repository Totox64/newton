package web_test

import (
	"html"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
)

// The journal of a ticket lists its technical events between its runs and its questions, oldest first.
func TestJournalListsTheEventsOfTheTicket(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	s.CreateSubscription("a", "sk-ant-secret")
	tk := waiting(t, s, p.ID, "T", "integration", "ci", "")
	other := waiting(t, s, p.ID, "Autre", "integration", "ci", "")
	journal := func() string { return main(t, do(h, "GET", "/tickets/1/journal", nil).Body.String()) }
	if strings.Contains(journal(), "Événements") {
		t.Fatal("section vide affichée")
	}
	for _, e := range []store.Event{
		{Kind: store.EventRetourDiscussion, Message: "second <b> sk-ant-secret", TicketID: tk.ID, At: time.Now()},
		{Kind: store.EventFusionAutoRefusee, Message: "premier", TicketID: tk.ID, At: time.Now().Add(-time.Hour)},
		{Kind: store.EventRelanceCI, Message: "elsewhere", TicketID: other.ID},
	} {
		if err := s.AddEvent(e); err != nil {
			t.Fatal(err)
		}
	}
	body := journal()
	order := []string{"<h2>Exécutions</h2>", "<h2>Événements</h2>", "Gardés 90 jours.", `<span class="badge t-warn">Fusion automatique refusée</span>`,
		"premier", `<span class="badge t-info">Retour pour discussion</span>`, "second &lt;b&gt;"}
	at := 0
	for _, want := range order {
		i := strings.Index(body[at:], want)
		if i < 0 {
			t.Fatalf("%q absent ou mal placé : %s", want, body)
		}
		at += i + len(want)
	}
	if strings.Contains(body, "sk-ant-secret") || strings.Contains(html.UnescapeString(body), "elsewhere") {
		t.Fatal("token non masqué, ou événement d'un autre ticket :", body)
	}
}

// The two events of a pull request have their label on the technical tab of the measures.
func TestMesuresTechniquePullRequestEvents(t *testing.T) {
	t.Parallel()
	h, s, _ := mesData(t)
	for _, kind := range []string{store.EventRetourDiscussion, store.EventFusionAutoRefusee} {
		if err := s.AddEvent(store.Event{Kind: kind, Message: "m", TicketID: 1}); err != nil {
			t.Fatal(err)
		}
	}
	body := html.UnescapeString(getPage(h, "/mesures/technique").Body.String())
	for _, want := range []string{`<span class="badge t-info">Retour pour discussion</span>`, `<span class="badge t-warn">Fusion automatique refusée</span>`} {
		if !strings.Contains(body, want) {
			t.Errorf("%q absent", want)
		}
	}
}

// The note under the tables by axis names every return that no run carries.
func TestMesuresReturnsNoteNamesTheDiscussion(t *testing.T) {
	t.Parallel()
	h, _, _ := mesData(t)
	body := html.UnescapeString(getPage(h, "/mesures?axe=agent&periode=tout").Body.String())
	if !strings.Contains(body, "Ceux venant de la CI, d'un conflit, d'une discussion de PR ou de toi n'y figurent pas.") {
		t.Fatal(body)
	}
}
