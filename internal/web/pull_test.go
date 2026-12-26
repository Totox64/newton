package web_test

import (
	"html"
	"regexp"
	"strings"
	"testing"

	"newton/internal/store"
)

// linkedCard matches the card of ticket 1 when it holds the link of its pull request.
var linkedCard = regexp.MustCompile(`(?s)<div class="card linked" draggable="true" data-carte="1">.*?</span>\s*</div>`)

// What the card and the sheet of a ticket waiting at integration say, according to what Newton knows of its PR.
func TestPullRequestWait(t *testing.T) {
	t.Parallel()
	const (
		refusal = "Auto merge is <b>not</b> allowed"
		escaped = "Auto merge is &lt;b&gt;not&lt;/b&gt; allowed"
		thread  = "Un nouveau message dans un fil non résolu de la PR renvoie le ticket au Développeur."
		open    = "Ouvrir la PR #3 sur GitHub ↗"
	)
	cases := []struct {
		name, ready, refusal string
		rerun                store.CIRerunChecks
		card, class, status  string
		block, absent        []string // block is empty when the sheet has no waiting block
	}{
		{name: "CI running", card: "⏳ CI en cours", class: "run", status: "CI en cours"},
		{name: "checks rerun", rerun: `[{"name":"go","id":"1"}]`, card: "⏳ CI en cours", class: "run", status: "CI relancée"},
		{name: "merge by GitHub", ready: "verte", card: "⏳ fusion par GitHub", class: "run", status: "attend la fusion par GitHub",
			block: []string{`class="callout info"`, "En attente : fusion par GitHub", "La CI est verte. GitHub fusionnera la PR",
				"Le ticket attend sans limite de durée.", thread, open}},
		{name: "merge by hand", ready: "verte", refusal: refusal, card: "⏸ à fusionner à la main", class: "wait", status: "à fusionner à la main",
			block: []string{`class="callout"`, "À toi : fusionner la PR sur GitHub", "La CI est verte, mais GitHub a refusé la fusion automatique",
				"Réponse de GitHub : " + escaped, thread, open}},
		{name: "no CI", ready: "sans ci", card: "⏳ fusion par GitHub", class: "run", status: "attend la fusion par GitHub",
			block: []string{"La PR n'a aucun contrôle de CI. GitHub fusionnera la PR"}, absent: []string{"La CI est verte"}},
		{name: "no CI, by hand", ready: "sans ci", refusal: refusal, card: "⏸ à fusionner à la main", class: "wait", status: "à fusionner à la main",
			block: []string{"La PR n'a aucun contrôle de CI, mais GitHub a refusé la fusion automatique"}, absent: []string{"La CI est verte"}},
		{name: "refusal known during the CI", refusal: refusal, card: "⏳ CI en cours", class: "run", status: "CI en cours",
			block: []string{`class="callout info"`, "En attente : la CI, puis une fusion à la main",
				"Quand la CI sera verte, ce sera à toi de fusionner la PR.", "Réponse de GitHub : " + escaped, open}, absent: []string{thread}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h, s, _, _ := app(t)
			p, _ := s.CreateProject("boutique", "u", "main")
			tk := waiting(t, s, p.ID, "T", "integration", "ci", "")
			s.UpdateTicket(tk.ID, func(x *store.Ticket) {
				x.PRNumber, x.PRURL = 3, "https://github.com/a/b/pull/3"
				x.PRReady, x.AutoMergeRefusal, x.CIRerunChecks = c.ready, c.refusal, c.rerun
			})
			board := main(t, do(h, "GET", "/projets/1", nil).Body.String())
			card := linkedCard.FindString(board)
			for _, want := range []string{
				`<a class="t" href="/tickets/1?de=kanban" draggable="false">`,
				`<span class="s ` + c.class + `">` + c.card + `</span>`,
				`<a class="pr" href="https://github.com/a/b/pull/3" draggable="false" rel="noopener noreferrer" data-usage="ouvrir_pr" aria-label="PR #3 sur GitHub">PR #3 ↗</a>`,
			} {
				if !strings.Contains(html.UnescapeString(card), want) {
					t.Errorf("carte : %q absent de %q", want, card)
				}
			}
			sheet := main(t, do(h, "GET", "/tickets/1", nil).Body.String())
			if want := `<span class="s ` + c.class + `">` + c.status + `</span>`; !strings.Contains(html.UnescapeString(sheet), want) {
				t.Errorf("fiche : %q absent", want)
			}
			i := strings.Index(sheet, `id="attente"`)
			if c.block == nil {
				if i >= 0 {
					t.Error("fiche : bloc d'attente sans objet")
				}
				return
			}
			if i < 0 {
				t.Fatal("fiche : bloc d'attente absent")
			}
			block := sheet[strings.LastIndex(sheet[:i], "<section"):]
			block = block[:strings.Index(block, "</section>")]
			if strings.Contains(block, "<b>") {
				t.Error("message de GitHub non échappé")
			}
			// The expected texts hold the message of GitHub escaped, the rest as read.
			read := strings.NewReplacer("&#39;", "'", "&#34;", `"`).Replace(block)
			for _, want := range c.block {
				if !strings.Contains(read, want) {
					t.Errorf("bloc : %q absent de %q", want, read)
				}
			}
			for _, absent := range c.absent {
				if strings.Contains(read, absent) {
					t.Errorf("bloc : %q en trop", absent)
				}
			}
		})
	}
}

// A paused ticket and a local remote have no waiting block.
func TestNoPullRequestWaitBlock(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		remote string
		paused bool
	}{"paused": {"u", true}, "local remote": {"/srv/depots/boutique.git", false}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, s, _, _ := app(t)
			p, _ := s.CreateProject("boutique", c.remote, "main")
			tk := waiting(t, s, p.ID, "T", "integration", "ci", "")
			s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.PRReady, x.AutoMergeRefusal, x.Paused = "verte", "refus", c.paused })
			if strings.Contains(main(t, do(h, "GET", "/tickets/1", nil).Body.String()), `id="attente"`) {
				t.Error("bloc d'attente sans objet")
			}
		})
	}
}

// Only a card of the integration column with a pull request in https holds a second link.
func TestPlainCards(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ step, url string }{
		"not https":    {"integration", "javascript:alert(1)"},
		"another step": {"developpement", "https://github.com/a/b/pull/3"},
		"finished":     {"termine", "https://github.com/a/b/pull/3"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, s, _, _ := app(t)
			p, _ := s.CreateProject("boutique", "u", "main")
			tk := waiting(t, s, p.ID, "T", c.step, "idle", "")
			s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.PRNumber, x.PRURL = 3, c.url })
			board := main(t, do(h, "GET", "/projets/1", nil).Body.String())
			if strings.Contains(board, "card linked") || !strings.Contains(board, `<a class="card" href="/tickets/1?de=kanban"`) {
				t.Error("carte liée sans objet")
			}
		})
	}
}

// A ticket back at the Developer for the fourth time looks like any ticket being developed.
func TestFourthReturnSheet(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	tk := waiting(t, s, p.ID, "T", "developpement", "running", "developpeur")
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.PRNumber, x.PRURL = 3, "https://github.com/a/b/pull/3" })
	for range 4 {
		if err := s.AddReturn(tk.ID, store.ReturnDiscussion, 0); err != nil {
			t.Fatal(err)
		}
	}
	sheet := main(t, do(h, "GET", "/tickets/1", nil).Body.String())
	for _, absent := range []string{`id="attente"`, "callout", "Ticket arrêté"} {
		if strings.Contains(sheet, absent) {
			t.Errorf("%q en trop", absent)
		}
	}
}

func TestMergeTooltips(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	s.SetNoCI(p.ID, true)
	for path, want := range map[string][]string{
		"/projets": {"Aucun contrôle de CI n'a été vu sur la dernière PR de ce projet."},
		"/projets/1": {"Aucun contrôle de CI n'a été vu sur la dernière PR de ce projet.",
			"Méthode que Newton demande à GitHub pour fusionner les PR de ce projet."},
	} {
		body := html.UnescapeString(main(t, do(h, "GET", path, nil).Body.String()))
		for _, w := range want {
			if !strings.Contains(body, `title="`+w+`"`) {
				t.Errorf("%s : %q absent", path, w)
			}
		}
	}
}
