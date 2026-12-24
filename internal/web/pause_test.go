package web_test

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"newton/internal/store"
)

const (
	pauseIdle    = "Ce ticket n'avancera plus avant la reprise."
	pauseRunning = "L'exécution en cours se termine, et la pause prendra effet après elle."
)

var (
	pauseBox = regexp.MustCompile(`(?s)<section class="callout paused" id="pause">.*?</section>`)
	menuBody = regexp.MustCompile(`(?s)<div class="menu-body">.*?</div>`)
)

// pausedSheet returns the content of ticket 1's sheet, with apostrophes unescaped.
func pausedSheet(t *testing.T, h http.Handler, query string) string {
	t.Helper()
	return strings.ReplaceAll(main(t, do(h, "GET", "/tickets/1"+query, nil).Body.String()), "&#39;", "'")
}

func TestPausedSheetShowsResumeBox(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	s.PutSection(tk.ID, "spec", "contenu spec")
	s.PutSection(tk.ID, "recette", "contenu recette")
	for _, step := range []string{"backlog", "specification", "developpement", "revue", "recette", "integration", "termine"} {
		s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Paused = step, "idle", true })
		for _, q := range []string{"", "?partie=spec", "?partie=recette"} {
			b := pausedSheet(t, h, q)
			box := pauseBox.FindString(b)
			for _, want := range []string{"Ticket en pause", pauseIdle, `action="/tickets/1/pause"`, `name="on" value="0"`, ">Reprendre</button>"} {
				if !strings.Contains(box, want) {
					t.Errorf("%s%s : %q absent de l'encadré %q", step, q, want, box)
				}
			}
			if n := strings.Count(b, "Reprendre"); n != 1 {
				t.Errorf("%s%s : « Reprendre » présent %d fois", step, q, n)
			}
			if strings.Contains(b, "exécution en cours se termine, et") {
				t.Errorf("%s%s : exécution en cours annoncée à tort", step, q)
			}
		}
	}
}

func TestPausedSheetAnnouncesRunningRun(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	for _, c := range []struct{ step, agent string }{{"developpement", "developpeur"}, {"integration", ""}} {
		s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent, x.Paused = c.step, "running", c.agent, true })
		box := pauseBox.FindString(pausedSheet(t, h, ""))
		if !strings.Contains(box, pauseRunning) || !strings.Contains(box, ">Reprendre</button>") {
			t.Errorf("%s : encadré inattendu %q", c.step, box)
		}
	}
}

func TestPauseMenuEntry(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	b := pausedSheet(t, h, "")
	menu := menuBody.FindString(b)
	if !strings.Contains(menu, `name="on" value="1"`) || !strings.Contains(menu, "Mettre en pause") || strings.Contains(b, `id="pause"`) {
		t.Fatal("hors pause : « Mettre en pause » dans le menu et aucun encadré", b)
	}
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Paused = true })
	menu = menuBody.FindString(pausedSheet(t, h, ""))
	if menu == "" || strings.Contains(menu, "Reprendre") || strings.Contains(menu, "/pause") {
		t.Fatal("en pause : le menu n'a plus d'entrée de pause", menu)
	}
}

func TestProposalSheetHasNoPause(t *testing.T) {
	t.Parallel()
	h, s := proposalApp(t, nil)
	_, tk := newtonProject(t, s)
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Paused = true })
	b := pausedSheet(t, h, "")
	if strings.Contains(b, `id="pause"`) || strings.Contains(b, "/pause") {
		t.Fatal("une proposition n'a ni encadré ni entrée de pause", b)
	}
}

func TestPauseBoxStaysApartFromDecision(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, step, state, agent, title, route string }{
		{"question", "specification", "question", "analyste", "Question de l'Analyste", "/repondre"},
		{"spec", "specification", "validation", "", "la spécification est prête", "/valider"},
		{"recette", "recette", "validation", "", "la recette est prête", "/valider"},
		{"cifiles", "revue", "cifiles", "relecteur", "Fichiers de CI modifiés", "/autoriser-ci"},
		{"stopped", "developpement", "failed", "developpeur", "Ticket arrêté", "/relancer"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, s, _, _ := app(t)
			tk := sheet(t, s)
			if c.state == "question" {
				sub, _ := s.CreateSubscription("a", "tok")
				r, _ := s.StartRun(tk.ID, sub.ID, c.agent, "opus")
				s.AskQuestion(tk.ID, r.ID, "Laquelle ?")
			}
			s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent, x.Paused = c.step, c.state, c.agent, true })
			b := pausedSheet(t, h, "")
			loc := pauseBox.FindStringIndex(b)
			if loc == nil {
				t.Fatal("encadré de pause absent", b)
			}
			box, rest := b[loc[0]:loc[1]], b[loc[1]:]
			if strings.Contains(box, c.route+`"`) || strings.Count(box, "<section") != 1 {
				t.Fatal("la décision est dans l'encadré de pause", box)
			}
			if !strings.Contains(rest, c.title) || !strings.Contains(rest, `action="/tickets/1`+c.route+`"`) {
				t.Fatal("bloc de décision absent après l'encadré", rest)
			}
			if strings.Contains(rest, "Reprendre") || strings.Contains(rest, " disabled") {
				t.Fatal("bloc de décision modifié par la pause", rest)
			}
		})
	}
}

func TestPauseBoxStaysApartFromWaitBox(t *testing.T) {
	t.Parallel()
	h, s, fe, running, _ := schedScene(t)
	fe.setSched(scheduled(running))
	s.UpdateTicket(running.ID, func(x *store.Ticket) { x.Paused = true })
	b := main(t, do(h, "GET", fmt.Sprintf("/tickets/%d", running.ID), nil).Body.String())
	pause, wait := strings.Index(b, `id="pause"`), strings.Index(b, `id="attente"`)
	if pause < 0 || wait < pause {
		t.Fatal("deux encadrés attendus, la pause d'abord", pause, wait, b)
	}
	if end := pause + strings.Index(b[pause:], "</section>"); end > wait {
		t.Fatal("les encadrés sont imbriqués", b)
	}
}

func TestResumeFromSheetUnpausesTicket(t *testing.T) {
	t.Parallel()
	h, s := proposalApp(t, nil)
	tk := sheet(t, s)
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Paused = true })
	rec := do(h, "POST", "/tickets/1/pause", url.Values{"on": {"0"}})
	if rec.Code != 303 || rec.Header().Get("Location") != "/tickets/1" {
		t.Fatal(rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if got, _ := s.Ticket(tk.ID); got.Paused {
		t.Fatal("le ticket est resté en pause")
	}
	if b := pausedSheet(t, h, ""); strings.Contains(b, `id="pause"`) {
		t.Fatal("l'encadré de pause reste affiché", b)
	}
}
