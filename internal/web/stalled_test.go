package web_test

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
)

// Critères 14 à 17 : la file bloquée est signalée sur la page Projets avec les commandes qui tiennent les points, et
// rien ne s'ajoute à « À traiter ».
func TestStalledQueueWarning(t *testing.T) {
	t.Parallel()
	h, _, fe, running, _ := schedScene(t)
	st := scheduled(running)
	st.Running = []engine.SchedCmd{{TicketID: running.ID, ProjectID: running.ProjectID, Command: "grep -r lent /", Weight: 3, Since: time.Now()}}
	fe.setSched(st)
	if body := page(h, "/projets"); strings.Contains(body, "n'avance plus") {
		t.Error("blocage signalé à tort")
	}
	counter := regexp.MustCompile(`À traiter · \d+`)
	inbox, top := main(t, do(h, "GET", "/a-traiter", nil).Body.String()), counter.FindString(bar(t, do(h, "GET", "/a-traiter", nil).Body.String()))

	st.Stalled = 12*time.Minute + 5*time.Second
	fe.setSched(st)
	raw := do(h, "GET", "/projets", nil).Body.String()
	i := strings.Index(raw, "La file n'avance plus")
	if i < 0 {
		i = strings.Index(raw, "La file n&#39;avance plus")
	}
	if i < 0 {
		t.Fatalf("avertissement absent : %s", raw)
	}
	warning := raw[strings.LastIndex(raw[:i], "<p"):]
	warning = warning[:strings.Index(warning, "</p>")]
	for _, want := range []string{`class="msg warn over-msg"`, `role="status"`, "12 min 05 s", "grep -r lent /", "poids 3",
		`<a href="/tickets/` + itoa(running.ID) + `">boutique #` + itoa(running.ID) + `</a>`} {
		if !strings.Contains(warning, want) {
			t.Errorf("manque %q dans %s", want, warning)
		}
	}
	if got := main(t, do(h, "GET", "/a-traiter", nil).Body.String()); got != inbox {
		t.Error("« À traiter » a changé")
	}
	if got := counter.FindString(bar(t, do(h, "GET", "/a-traiter", nil).Body.String())); got == "" || got != top {
		t.Errorf("le compteur a changé : %s", got)
	}

	st.Running = nil
	fe.setSched(st)
	if body := page(h, "/projets"); !strings.Contains(body, "Aucune commande en cours ne tient de points") {
		t.Errorf("aucune commande en cours : %s", body)
	}
}
