package web_test

import (
	"net/http"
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
	h, s := proposalApp(t, nil)
	_, tk := newtonProject(t, s)
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Paused = true })
	b := pausedSheet(t, h, "")
	if strings.Contains(b, `id="pause"`) || strings.Contains(b, "/pause") {
		t.Fatal("une proposition n'a ni encadré ni entrée de pause", b)
	}
}
