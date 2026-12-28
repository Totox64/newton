package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/web"
)

// schedStub est un moteur réel dont l'état des points est choisi par l'essai.
type schedStub struct {
	*engine.Engine
	mu sync.Mutex
	st engine.SchedState
}

func (s *schedStub) Sched() engine.SchedState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st
}

func (s *schedStub) set(st engine.SchedState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st.Version = s.st.Version + 1
	s.st = st
}

// longCommand rend une commande de n caractères, avec des guillemets et des chevrons à conserver.
func longCommand(tag string, n int) string {
	head := "cd /tmp/" + tag + " && echo '<b>&\"' "
	return head + strings.Repeat("go test ./... ; ", n/16+1)[:n-len(head)]
}

// Les commandes du bloc « Machine » et la largeur du Kanban, mesurées dans un vrai Chrome.
// NEWTON_CAPTURES=<dossier> garde en plus des captures d'écran.
func TestLayoutInBrowser(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("essai de navigateur sauté en mode court")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
	}
	chrome := ""
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
		if path, err := exec.LookPath(name); err == nil {
			chrome = path
			break
		}
	}
	if chrome == "" {
		t.Skip("Chrome absent")
	}
	data := t.TempDir()
	st, err := storetest.Open(data + "/newton.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	p, err := st.CreateProject("newton", "u", "main")
	if err != nil {
		t.Fatal(err)
	}
	st.SetLaunch(p.ID, "done", "", "")
	st.SetNewton(p.ID, true)
	// Un ticket par colonne, sauf « Revue » et « Recette », laissées vides.
	var last int64
	for _, step := range []string{"developpement", store.StepPropositions, "backlog", "specification", "integration", "termine"} {
		tk, err := st.CreateTicket(p.ID, "feature", "Ouvrir le kanban d'un projet directement depuis la barre du haut, sans passer par « Projets »", "d")
		if err != nil {
			t.Fatal(err)
		}
		st.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step = step })
		last = tk.ID
	}
	// The finished ticket gets all six parts, so that every tab of its sheet is a link.
	for _, part := range []string{"spec", "design", "architecture", "developpement", "revue", "recette"} {
		if err := st.PutSection(last, part, "Contenu de la partie "+part+"."); err != nil {
			t.Fatal(err)
		}
	}

	// Cards at risk of overflowing a narrow column: every mark, a title without any space, and each kind of card.
	// They come after the tickets above, whose numbers the scenarios rely on.
	longTitle := "InternationalisationDuTableauDeBordSansLeMoindreEspacePourVerifierLaCesureDesCartes"
	for _, step := range []string{store.StepPropositions, "developpement", "integration"} {
		tk, err := st.CreatePrioTicket(p.ID, 0, "bug", longTitle, "d", nil)
		if err != nil {
			t.Fatal(err)
		}
		st.UpdateTicket(tk.ID, func(x *store.Ticket) {
			x.Step = step
			if step == "integration" {
				x.State, x.PRNumber, x.PRURL = "ci", 1234, "https://github.invalid/a/b/pull/1234"
				x.PRReady, x.AutoMergeRefusal = "verte", "Auto merge is not allowed for this repository"
			}
		})
	}
	// Enough finished tickets for the « Voir les N terminés » link.
	for range 11 {
		tk, err := st.CreateTicket(p.ID, "feature", "Terminé", "d")
		if err != nil {
			t.Fatal(err)
		}
		st.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step = "termine" })
	}
	// A second, ordinary project: its board has no « Propositions » column.
	plain, err := st.CreateProject("atelier", "v", "main")
	if err != nil {
		t.Fatal(err)
	}
	st.SetLaunch(plain.ID, "done", "", "")
	if _, err := st.CreateTicket(plain.ID, "bug", longTitle, "d"); err != nil {
		t.Fatal(err)
	}

	stub := &schedStub{Engine: engine.New(engine.Deps{Store: st, DataDir: data})}
	since := time.Now().Add(-283 * time.Second)
	cmd := func(ticket int64, command string, weight int) engine.SchedCmd {
		return engine.SchedCmd{TicketID: ticket, ProjectID: p.ID, Command: command, Weight: weight, Since: since}
	}
	// cases : les états proposés à l'essai. Chacun a les mêmes nombres de commandes, sauf « passage ».
	state := func(running []engine.SchedCmd, queue []engine.SchedCmd) engine.SchedState {
		return engine.SchedState{Capacity: 10, Used: 8, Free: 2, Agents: 3, MaxAgents: 5, Stalled: 12 * time.Minute,
			Running: running, Queue: queue}
	}
	sized := func(n int) engine.SchedState {
		forced := cmd(1, longCommand("cours", n), 5)
		forced.Forced = true
		return state([]engine.SchedCmd{forced, {ProjectID: p.ID, Scout: true, Command: longCommand("eclaireur", n), Weight: 1, Since: since}},
			[]engine.SchedCmd{cmd(2, longCommand("un", n), 5), cmd(3, longCommand("deux", n), 3)})
	}
	short := state([]engine.SchedCmd{cmd(1, "npm test", 5), cmd(2, "cd /tmp\nls", 1)},
		[]engine.SchedCmd{cmd(3, "make check", 5), cmd(4, "cd /srv\nmake", 3)})
	long := sized(3000)
	passed := state([]engine.SchedCmd{long.Running[0], long.Queue[0]}, long.Queue[1:])
	passed.Running[1].Since = since.Add(time.Minute)
	cases := map[string]engine.SchedState{"300": sized(300), "3000": long, "courtes": short, "passage": passed}
	stub.set(cases["3000"])

	srv := httptest.NewServer(web.New(web.Deps{Store: st, Engine: stub, DataDir: data, Version: "aaa"}))
	defer srv.Close()
	drive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, ok := cases[r.URL.Query().Get("cas")]
		if !ok {
			http.Error(w, "cas inconnu", http.StatusNotFound)
			return
		}
		stub.set(c)
		texts := map[string][]string{}
		for _, x := range c.Running {
			texts["cours"] = append(texts["cours"], x.Command)
		}
		for _, x := range c.Queue {
			texts["attente"] = append(texts["attente"], x.Command)
		}
		json.NewEncoder(w).Encode(texts)
	}))
	defer drive.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	out, err := browserCommand(t, ctx, node, "testdata/affichage.mjs", srv.URL, drive.URL, chrome, os.Getenv("NEWTON_CAPTURES")).CombinedOutput()
	t.Logf("\n%s", out)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("l'affichage n'est pas celui attendu :", err)
	}
}
