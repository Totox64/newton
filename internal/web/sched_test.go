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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

// Un ticket prêt que seule la limite d'agents retient le dit ; une raison d'abonnement passe avant.
func TestReadyTicketHeldByAgentLimit(t *testing.T) {
	t.Parallel()
	h, s, fe, _, ready := schedScene(t)
	fe.setSched(engine.SchedState{Capacity: 10, Used: 0, Free: 10, Agents: 5, MaxAgents: 5})
	const why = "attend un agent libre : 5 agents en cours, limite 5"
	raw := do(h, "GET", "/projets/2", nil).Body.String()
	if !strings.Contains(raw, `class="ic queue"`) || !strings.Contains(raw, `title="`+why+`"`) || !strings.Contains(raw, `aria-label="`+why+`"`) {
		t.Errorf("icône : %s", raw)
	}
	if !strings.Contains(raw, `<span class="s points">`+why+`</span>`) {
		t.Errorf("ligne d'état de la carte : %s", raw)
	}
	sheet := sheetOf(h, ready)
	if !strings.Contains(sheet, "En attente d'un agent libre") || !strings.Contains(sheet, "5 agents sont en cours pour une limite de 5") ||
		strings.Contains(sheet, "points libres") {
		t.Errorf("fiche : %s", sheet)
	}
	if !strings.Contains(do(h, "GET", "/tickets/"+strconv.FormatInt(ready.ID, 10), nil).Body.String(), `href="/reglages#agents"`) {
		t.Error("lien vers le réglage absent")
	}
	if !strings.Contains(page(h, "/projets"), "en attente d'un agent libre") {
		t.Error("vue d'ensemble")
	}
	// Des points tous pris par des commandes ne retiennent pas un ticket : les agents n'en occupent aucun.
	fe.setSched(engine.SchedState{Capacity: 10, Used: 10, Free: 0, Agents: 2, MaxAgents: 5,
		Running: []engine.SchedCmd{{TicketID: 99, Command: "x", Weight: 4}, {TicketID: 98, Command: "y", Weight: 4}}})
	if raw := do(h, "GET", "/projets/2", nil).Body.String(); strings.Contains(raw, `class="ic queue"`) {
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
	t.Parallel()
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
	t.Parallel()
	h, _, _, _ := app(t)
	body := page(h, "/reglages")
	if strings.Contains(body, "deux agents") {
		t.Error("« deux agents » est resté")
	}
	if !strings.Contains(body, "10 points") || strings.Contains(body, "5 agents au plus") {
		t.Errorf("la règle des points manque : %s", body)
	}
}

// Critères 15 et 16 : « max N » suit le réglage, une limite dépassée n'alerte pas, la jauge ignore les agents.
func TestMachineBlockShowsSetAgentLimit(t *testing.T) {
	t.Parallel()
	h, _, fe, _, _ := schedScene(t)
	fe.setSched(engine.SchedState{Capacity: 10, Free: 10, Agents: 2, MaxAgents: 8})
	if body := page(h, "/projets"); !strings.Contains(body, "2 agents (max 8)") {
		t.Error(body)
	}
	fe.setSched(engine.SchedState{Capacity: 10, Free: 10, Agents: 7, MaxAgents: 3})
	raw := do(h, "GET", "/projets", nil).Body.String()
	if body := page(h, "/projets"); !strings.Contains(body, "7 agents (max 3)") || strings.Contains(body, "capacité dépassée") {
		t.Error(body)
	}
	if strings.Contains(raw, `class="msg warn over-msg"`) {
		t.Error("alerte à tort")
	}
	fe.setSched(engine.SchedState{Capacity: 10, Free: 10, Agents: 5, MaxAgents: 5})
	raw = do(h, "GET", "/projets", nil).Body.String()
	if n := strings.Count(raw, "<i></i>"); n != 10 {
		t.Errorf("%d cases vides sur 10", n)
	}
	if strings.Contains(raw, `class="a"`) || strings.Contains(raw, "1 point chacun") {
		t.Error("la jauge ou la légende parle encore des agents")
	}
}

// Critère 17 : la classe « points » colore aussi un motif d'attente ; le cadre reste celui du bloc « Machine ».
func TestPointsFrameOnlyOnMachineBlock(t *testing.T) {
	t.Parallel()
	h, _, _, _ := app(t)
	css := do(h, "GET", "/static/newton.css", nil).Body.String()
	rules := regexp.MustCompile(`(?m)^([^{}\n]+)\{([^}]*)\}`).FindAllStringSubmatch(css, -1)
	framed := false
	for _, r := range rules {
		if !regexp.MustCompile(`(^|[;\s])(border|padding|margin|background)\s*:`).MatchString(r[2]) {
			continue
		}
		for _, sel := range strings.Split(r[1], ",") {
			switch strings.TrimSpace(sel) {
			case ".points", ".s.points", "td.points", "span.points":
				t.Errorf("le motif d'attente est encadré par %q", strings.TrimSpace(sel))
			case "section.points":
				framed = true
			}
		}
	}
	if !framed {
		t.Error("le bloc « Machine » a perdu son cadre")
	}
}

var cmdButton = regexp.MustCompile(`(?s)<button type="button" class="cmdline" id="([^"]+)" aria-expanded="false"><code>(.*?)</code></button>`)

// Chaque commande du bloc « Machine » est un bouton qui porte son texte complet, avec un id stable et unique.
func TestMachineCommandsAreFoldableButtons(t *testing.T) {
	t.Parallel()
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

var queueLine = regexp.MustCompile(`(?s)<li><span class="what">.*?</li>`)

// Chaque commande en attente dit pourquoi, et la protégée porte son badge (scènes de la maquette).
func TestQueueReasonsAndProtectedBadge(t *testing.T) {
	t.Parallel()
	h, _, fe, _, _ := schedScene(t)
	cmd := func(command string, weight int, protected bool) engine.SchedCmd {
		return engine.SchedCmd{TicketID: 98, ProjectID: 2, Command: command, Weight: weight, Since: time.Now(), Protected: protected}
	}
	type line struct {
		why       string // "" : aucune raison affichée
		protected bool
	}
	scenes := map[string]struct {
		queue []engine.SchedCmd
		want  []line
	}{
		"dépassement": {[]engine.SchedCmd{cmd("a", 5, false), cmd("b", 4, false)},
			[]line{{"Il manque 2 points.", false}, {"Il manque 1 point.", false}}},
		"première protégée": {[]engine.SchedCmd{cmd("a", 5, true), cmd("b", 2, false), cmd("c", 4, false)},
			[]line{{"Il manque 2 points.", true}, {"Retenue par la n° 1.", false}, {"Il manque 1 point.", false}}},
		"protégée en 2e": {[]engine.SchedCmd{cmd("a", 4, false), cmd("b", 5, true), cmd("c", 1, false), cmd("d", 1, true)},
			[]line{{"Il manque 1 point.", false}, {"Il manque 2 points.", true}, {"Retenue par la n° 2.", false}, {"Retenue par la n° 2.", true}}},
		"points tout juste libérés": {[]engine.SchedCmd{cmd("a", 3, false)}, []line{{"", false}}},
	}
	for name, s := range scenes {
		fe.setSched(engine.SchedState{Capacity: 10, Used: 7, Free: 3, Queue: s.queue})
		raw := html.UnescapeString(do(h, "GET", "/projets", nil).Body.String())
		lines := queueLine.FindAllString(raw, -1)
		if len(lines) != len(s.want) {
			t.Fatalf("%s : %d lignes, attendu %d", name, len(lines), len(s.want))
		}
		for i, w := range s.want {
			got := lines[i]
			if w.why == "" && strings.Contains(got, `class="why"`) || w.why != "" && !strings.Contains(got, `<span class="why">`+w.why+`</span>`) {
				t.Errorf("%s, ligne %d : raison attendue %q dans %s", name, i+1, w.why, got)
			}
			if strings.Contains(got, `<span class="badge pause next">seules les plus prioritaires passent devant</span>`) != w.protected {
				t.Errorf("%s, ligne %d : badge attendu %v dans %s", name, i+1, w.protected, got)
			}
		}
		if !strings.Contains(raw, "En attente · dans l'ordre de priorité") || strings.Contains(raw, "ordre strict") {
			t.Errorf("%s : %s", name, raw)
		}
	}
}

// La page du ticket d'une commande qui tiendrait, mais qu'une protégée retient, le dit.
//
// Not parallel: the expected "1 min 05 s" only holds if the page is rendered less than half a second
// after Since is set, which the load of the parallel tests does not guarantee.
func TestSheetOfCommandHeldByProtectedOne(t *testing.T) {
	h, _, fe, running, _ := schedScene(t)
	fe.setSched(engine.SchedState{Capacity: 10, Used: 7, Free: 3, Queue: []engine.SchedCmd{
		{TicketID: 98, ProjectID: 2, Command: "docker compose up", Weight: 5, Since: time.Now().Add(-11 * time.Minute), Protected: true},
		{TicketID: running.ID, ProjectID: running.ProjectID, Command: "npm run lint", Weight: 2, Since: time.Now().Add(-65 * time.Second)},
	}})
	sheet := sheetOf(h, running)
	const want = "L'agent a lancé « npm run lint » (poids 2). Retenue par une commande qui attend depuis plus de 10 min. 2e de la file, depuis 1 min 05 s."
	if !strings.Contains(sheet, want) {
		t.Errorf("fiche : %s", sheet)
	}
}

// Le motif « agent libre » s'affiche quel que soit le nombre de tickets en cours du projet.
func TestReadyTicketHeldByAgentLimitWhateverInProgress(t *testing.T) {
	t.Parallel()
	h, s, fe, _, ready := schedScene(t)
	for i := range 3 {
		waiting(t, s, ready.ProjectID, fmt.Sprint("en cours ", i), "developpement", "running", "developpeur")
	}
	fe.setSched(engine.SchedState{Capacity: 10, Free: 10, Agents: 5, MaxAgents: 5})
	const why = "attend un agent libre : 5 agents en cours, limite 5"
	if raw := do(h, "GET", "/projets/2", nil).Body.String(); !strings.Contains(raw, `<span class="s points">`+why+`</span>`) {
		t.Errorf("carte : %s", raw)
	}
	if sheet := sheetOf(h, ready); !strings.Contains(sheet, "En attente d'un agent libre") {
		t.Errorf("fiche : %s", sheet)
	}
}

// What a command has left behind is listed with the running commands, with its ticket and points, and a badge tells it
// apart from a foreground command, in the running table and in the stalled queue warning.
func TestMachineBlockMarksProcessesLeftBehind(t *testing.T) {
	t.Parallel()
	h, _, fe, running, _ := schedScene(t)
	st := scheduled(running)
	st.Used, st.Free, st.Stalled = 7, 3, 12*time.Minute
	st.Running = []engine.SchedCmd{
		{TicketID: 99, ProjectID: 1, Command: "npm test", Weight: 4, Since: time.Now().Add(-time.Minute)},
		{TicketID: running.ID, ProjectID: running.ProjectID, Command: "serveur &", Weight: 3, Since: time.Now(), Rest: true},
	}
	fe.setSched(st)
	raw := do(h, "GET", "/projets", nil).Body.String()
	const badge = `<span class="badge t-info">laissée en arrière-plan</span>`
	if n := strings.Count(raw, badge); n != 2 {
		t.Fatalf("badges : %d, attendu 2", n)
	}
	rows := regexp.MustCompile(`(?s)<tr><td>.*?</tr>`).FindAllString(raw, -1)
	var marked []string
	for _, row := range rows {
		if strings.Contains(row, badge) {
			marked = append(marked, row)
		}
	}
	if len(marked) != 1 || !strings.Contains(marked[0], "serveur &amp;") || !strings.Contains(marked[0], fmt.Sprintf("boutique #%d", running.ID)) ||
		!strings.Contains(marked[0], `<span class="w w3">3</span>`) {
		t.Errorf("ligne du reste : %q", marked)
	}
	if body := page(h, "/projets"); !strings.Contains(body, "7 points utilisés") {
		t.Errorf("total : %s", body)
	}
}
