package web_test

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
)

func (f *fakeEngine) setSched(s engine.SchedState) {
	f.mu.Lock()
	f.sched = s
	f.mu.Unlock()
}

// schedScene : deux projets, un ticket en développement dont une commande attend, un ticket prêt dans l'autre.
func schedScene(t *testing.T) (h http.Handler, s *store.Store, fe *fakeEngine, running, ready store.Ticket) {
	t.Helper()
	h, s, fe, _ = app(t)
	s.AddSubscription("perso", "tok", day(100))
	pa, _ := s.CreateProject("boutique", "u", "main")
	pb, _ := s.CreateProject("api", "u", "main")
	s.SetLaunch(pa.ID, "done", "", "")
	s.SetLaunch(pb.ID, "done", "", "")
	running = waiting(t, s, pa.ID, "paiement", "developpement", "running", "developpeur")
	ready = waiting(t, s, pb.ID, "export", "backlog", "idle", "")
	return
}

func scheduled(running store.Ticket) engine.SchedState {
	return engine.SchedState{Capacity: 10, Used: 8, Free: 2, Agents: 3, MaxAgents: 5, Version: 4,
		Running: []engine.SchedCmd{{TicketID: 99, ProjectID: 1, Command: "npm test", Weight: 4, Since: time.Now()}},
		Queue: []engine.SchedCmd{
			{TicketID: running.ID, ProjectID: running.ProjectID, Command: "docker compose up", Weight: 4, Since: time.Now().Add(-130 * time.Second)},
			{TicketID: 98, ProjectID: 2, Command: "pytest", Weight: 3, Since: time.Now().Add(-45 * time.Second)},
		}}
}

// Critères 25 et 26 : points, en cours et file dans l'ordre, avec durées.
func TestMachineBlockShowsPointsRunningAndQueue(t *testing.T) {
	h, _, fe, running, _ := schedScene(t)
	fe.setSched(scheduled(running))
	body := page(h, "/projets")
	for _, want := range []string{"Machine", "8 points utilisés · 2 libres sur 10", "3 agents (max 5)", "npm test", "docker compose up", "pytest", "2 commandes en attente", "prochaine"} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %q dans %s", want, body)
		}
	}
	if strings.Index(body, "docker compose up") > strings.Index(body, "pytest") {
		t.Error("la file n'est pas dans l'ordre de passage")
	}
	if !strings.Contains(body, "2 min 1") && !strings.Contains(body, "2 min 0") {
		t.Errorf("durée d'attente absente : %s", body)
	}
	if strings.Contains(body, "capacité dépassée") {
		t.Error("dépassement signalé à tort")
	}
}

// Critère 29 : un dépassement après passage forcé est signalé.
func TestMachineBlockShowsOverCapacity(t *testing.T) {
	h, _, fe, running, _ := schedScene(t)
	fe.setSched(engine.SchedState{Capacity: 10, Used: 12, Free: 0, Agents: 2, MaxAgents: 5, Over: true,
		Running: []engine.SchedCmd{{TicketID: running.ID, ProjectID: 1, Command: "npm run e2e", Weight: 5, Forced: true, Since: time.Now()}}})
	raw := do(h, "GET", "/projets", nil).Body.String()
	body := page(h, "/projets")
	for _, want := range []string{"12 points utilisés · 0 libre sur 10", "capacité dépassée", "npm run e2e", "de force"} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %q", want)
		}
	}
	if !strings.Contains(raw, `class="msg warn`) {
		t.Error("message d'avertissement absent")
	}
}

// Critère 27 : la carte d'un ticket dont une commande attend porte l'icône et le détail ; la ligne d'état reste.
func TestCardAndSheetForWaitingCommand(t *testing.T) {
	h, _, fe, running, _ := schedScene(t)
	fe.setSched(scheduled(running))
	raw := do(h, "GET", "/projets/1", nil).Body.String()
	if !strings.Contains(raw, `class="ic queue"`) || !strings.Contains(raw, `title="commande en attente : poids 4, 2 points libres"`) ||
		!strings.Contains(raw, `aria-label="commande en attente : poids 4, 2 points libres"`) {
		t.Errorf("icône absente : %s", raw)
	}
	if !strings.Contains(page(h, "/projets/1"), "● Développeur") {
		t.Error("la ligne d'état de la carte a changé")
	}
	sheet := sheetOf(h, running)
	for _, want := range []string{"Commande en attente", "docker compose up", "poids 4", "2 points libres", "1re de la file"} {
		if !strings.Contains(sheet, want) {
			t.Errorf("fiche : manque %q dans %s", want, sheet)
		}
	}
	if !strings.Contains(do(h, "GET", "/tickets/"+strconv.FormatInt(running.ID, 10), nil).Body.String(), `href="/projets#machine"`) {
		t.Error("lien vers le bloc Machine absent")
	}
	if !strings.Contains(page(h, "/projets"), "1 commande en attente") {
		t.Error("libellé de la vue d'ensemble absent")
	}
}

// Critère 28 : un ticket prêt que seuls les points retiennent porte l'icône ; une raison d'abonnement passe avant.
func TestReadyTicketHeldByPoints(t *testing.T) {
	h, s, fe, _, ready := schedScene(t)
	fe.setSched(engine.SchedState{Capacity: 10, Used: 5, Free: 5, Agents: 5, MaxAgents: 5})
	raw := do(h, "GET", "/projets/2", nil).Body.String()
	if !strings.Contains(raw, `class="ic queue"`) || !strings.Contains(raw, "5 agents en cours") {
		t.Errorf("carte : %s", raw)
	}
	if strings.Contains(page(h, "/projets/2"), "attend des points") {
		t.Error("la raison de points ne doit pas devenir une ligne d'état")
	}
	if sheet := sheetOf(h, ready); !strings.Contains(sheet, "En attente de points libres") || !strings.Contains(sheet, "5 agents en cours") {
		t.Errorf("fiche : %s", sheet)
	}
	if !strings.Contains(page(h, "/projets"), "en attente de points libres") {
		t.Error("vue d'ensemble")
	}
	// Plus de point libre avant les 5 agents.
	fe.setSched(engine.SchedState{Capacity: 10, Used: 10, Free: 0, Agents: 2, MaxAgents: 5,
		Running: []engine.SchedCmd{{TicketID: 99, Command: "x", Weight: 4}, {TicketID: 98, Command: "y", Weight: 4}}})
	if raw := do(h, "GET", "/projets/2", nil).Body.String(); !strings.Contains(raw, "10 points utilisés sur 10") {
		t.Errorf("carte : %s", raw)
	}
	// Une raison d'abonnement (poids 0) est affichée à la place.
	s.SetWeights(2, map[int64]int{1: 0})
	body := page(h, "/projets/2")
	if !strings.Contains(body, "Aucun abonnement autorisé") || strings.Contains(do(h, "GET", "/projets/2", nil).Body.String(), `class="ic queue"`) {
		t.Errorf("raison d'abonnement : %s", body)
	}
}

// Critère 30 : /version change quand la file change, sans écriture en base.
func TestVersionFollowsSched(t *testing.T) {
	h, _, fe, running, _ := schedScene(t)
	read := func() int64 {
		var v struct{ V int64 }
		json.Unmarshal(do(h, "GET", "/version", nil).Body.Bytes(), &v)
		return v.V
	}
	a := read()
	st := scheduled(running)
	st.Version = 10
	fe.setSched(st)
	if b := read(); b == a {
		t.Fatal("la version ne suit pas l'état des points")
	}
}

// Critère 31 : l'aide de la part de machine ne parle plus de deux agents.
func TestSettingsHelpNoLongerSaysTwoAgents(t *testing.T) {
	h, _, _, _ := app(t)
	body := page(h, "/reglages")
	if strings.Contains(body, "deux agents") {
		t.Error("« deux agents » est resté")
	}
	if !strings.Contains(body, "10 points") || !strings.Contains(body, "5 agents") {
		t.Errorf("la règle des points manque : %s", body)
	}
}

var cmdButton = regexp.MustCompile(`(?s)<button type="button" class="cmdline" id="([^"]+)" aria-expanded="false"><code>(.*?)</code></button>`)

// Chaque commande du bloc « Machine » est un bouton qui porte son texte complet, avec un id stable et unique.
func TestMachineCommandsAreFoldableButtons(t *testing.T) {
	h, _, fe, running, _ := schedScene(t)
	long := "  cd /tmp && echo '<a>'\n" + strings.Repeat("x", 3000) + "\nfin"
	since := time.Now().Add(-time.Minute)
	st := scheduled(running)
	st.Stalled = 12 * time.Minute
	st.Running = []engine.SchedCmd{{TicketID: running.ID, ProjectID: running.ProjectID, Command: long, Weight: 4, Since: since, Forced: true}}
	st.Queue = []engine.SchedCmd{{TicketID: running.ID, ProjectID: running.ProjectID, Command: long, Weight: 4, Since: since}}
	fe.setSched(st)

	read := func() (ids []string) {
		for _, m := range cmdButton.FindAllStringSubmatch(do(h, "GET", "/projets", nil).Body.String(), -1) {
			if got := html.UnescapeString(m[2]); got != long {
				t.Errorf("%s : texte incomplet ou modifié : %q", m[1], got)
			}
			ids = append(ids, m[1])
		}
		return ids
	}
	ids := read()
	suffix := fmt.Sprintf("%d-%d", running.ID, since.UnixNano())
	// Ordre de la page : file bloquée, passage forcé, en cours, en attente.
	want := []string{"cmd-bloquee-" + suffix, "cmd-forcee-" + suffix, "cmd-cours-" + suffix, "cmd-attente-" + suffix}
	if !slices.Equal(ids, want) {
		t.Fatalf("boutons : %v, attendu %v", ids, want)
	}
	if again := read(); !slices.Equal(again, ids) {
		t.Errorf("id instables : %v puis %v", ids, again)
	}
}
