package web_test

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
)

var (
	dataPath = regexp.MustCompile(`data-path="([^"]*)"`)
	dataPart = regexp.MustCompile(`data-partie="([^"]*)"`)
)

func firstGroup(re *regexp.Regexp, body string) string {
	if m := re.FindStringSubmatch(body); m != nil {
		return strings.ReplaceAll(m[1], "&amp;", "&")
	}
	return ""
}

func TestSheetOpensOnLastWrittenPart(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name               string
		written, redo      []string
		step, state, agent string
		query              string
		tab, part          string
	}{
		{"revue en attente", []string{"spec", "design", "architecture", "developpement"}, nil, "revue", "idle", "relecteur", "", "Développement", "developpement"},
		{"développeur au travail", []string{"spec", "design", "architecture"}, nil, "developpement", "running", "developpeur", "", "Architecture", "architecture"},
		{"partie à refaire", []string{"spec", "architecture", "developpement"}, []string{"developpement"}, "developpement", "idle", "developpeur", "", "Architecture", "architecture"},
		{"partie inconnue demandée", []string{"spec"}, nil, "revue", "idle", "relecteur", "partie=nimporte", "Spec", "spec"},
		{"rien d'écrit", nil, nil, "specification", "question", "analyste", "", "Spec", "spec"},
		{"partie vide demandée", []string{"spec"}, nil, "revue", "idle", "relecteur", "partie=recette", "Recette", "recette"},
		{"backlog", []string{"spec"}, nil, "backlog", "idle", "", "", "", ""},
		{"proposition", []string{"spec"}, nil, store.StepPropositions, "idle", "", "partie=spec", "", ""},
	} {
		for _, origin := range []string{"", "de=kanban"} {
			t.Run(c.name+" "+origin, func(t *testing.T) {
				h, s, _, _ := app(t)
				tk := sheet(t, s)
				for _, part := range c.written {
					s.PutSection(tk.ID, part, "contenu "+part)
				}
				for _, part := range c.redo {
					s.DeleteSections(tk.ID, part)
				}
				s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = c.step, c.state, c.agent })
				url := "/tickets/1"
				if q := strings.Trim(c.query+"&"+origin, "&"); q != "" {
					url += "?" + q
				}
				b := do(h, "GET", url, nil).Body.String()
				if got := shown(main(t, b)); got != c.tab {
					t.Errorf("onglet %q, attendu %q", got, c.tab)
				}
				path := "/tickets/1"
				switch {
				case c.part != "" && origin != "":
					path += "?partie=" + c.part + "&" + origin
				case c.part != "":
					path += "?partie=" + c.part
				case origin != "":
					path += "?" + origin
				}
				if got := firstGroup(dataPath, b); got != path {
					t.Errorf("data-path %q, attendu %q", got, path)
				}
				if got := firstGroup(dataPart, b); got != c.part {
					t.Errorf("data-partie %q, attendu %q", got, c.part)
				}
				if origin != "" && c.part != "" && strings.Contains(main(t, b), `?partie=spec"`) {
					t.Error("les onglets perdent l'origine Kanban")
				}
			})
		}
	}
}

func TestSheetUnfoldsRequestWhenNothingIsWritten(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	unfolded := regexp.MustCompile(`<details id="demande-1"[^>]*\sopen`)
	check := func(name, query string, want bool) {
		t.Helper()
		if got := unfolded.MatchString(main(t, do(h, "GET", "/tickets/1"+query, nil).Body.String())); got != want {
			t.Errorf("%s : demande dépliée %v, attendu %v", name, got, want)
		}
	}
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = "specification", "question", "analyste" })
	check("rien d'écrit", "", true)
	check("rien d'écrit, depuis le Kanban", "?de=kanban", true)
	check("rien d'écrit, partie inconnue", "?partie=nimporte", true)
	check("partie demandée", "?partie=spec", false)
	s.PutSection(tk.ID, "spec", "contenu")
	check("une partie écrite", "", false)
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = "backlog", "idle", "" })
	check("backlog", "", true)
}

var stepLine = regexp.MustCompile(`(?s)<p class="step-line">(.*?)</p>`)

func TestSheetStepLine(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name               string
		written            []string
		step, state, agent string
		paused, quota      bool
		query              string
		want               string // "" when there is no line
	}{
		{name: "développeur au travail", step: "developpement", state: "running", agent: "developpeur",
			want: `<span class="run" aria-hidden="true">● </span>Le Développeur travaille sur la partie Développement`},
		{name: "analyste au travail", step: "specification", state: "running", agent: "analyste",
			want: `<span class="run" aria-hidden="true">● </span>L&#39;Analyste travaille sur la partie Spec`},
		{name: "en attente", step: "revue", state: "idle", agent: "relecteur", want: `Revue : <span>pas encore commencée</span>`},
		{name: "question", step: "specification", state: "question", agent: "analyste", want: `Spec : <span class="s wait">question</span>`},
		{name: "arrêté", step: "developpement", state: "failed", agent: "developpeur", want: `Développement : <span class="s stop">arrêté</span>`},
		{name: "en pause", step: "revue", state: "idle", agent: "relecteur", paused: true, want: `en pause</span>`},
		{name: "quota", step: "revue", state: "idle", agent: "relecteur", quota: true, want: `⏳ quota atteint, reprise `},
		{name: "autre onglet", written: []string{"spec"}, step: "revue", state: "idle", agent: "relecteur", query: "?partie=spec", want: `pas encore commencée`},
		{name: "partie écrite", written: []string{"revue"}, step: "revue", state: "idle", agent: "relecteur"},
		{name: "partie écrite, autre onglet", written: []string{"spec", "revue"}, step: "revue", state: "running", agent: "relecteur", query: "?partie=spec"},
		{name: "backlog", step: "backlog", state: "idle"},
		{name: "proposition", step: store.StepPropositions, state: "idle"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, s, _, _ := app(t)
			tk := sheet(t, s)
			for _, part := range c.written {
				s.PutSection(tk.ID, part, "contenu "+part)
			}
			if c.quota {
				s.CreateSubscription("perso", "tok")
				s.SetExhaustedUntil(1, time.Now().Add(time.Hour).Unix())
			}
			s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent, x.Paused = c.step, c.state, c.agent, c.paused })
			b := main(t, do(h, "GET", "/tickets/1"+c.query, nil).Body.String())
			lines := stepLine.FindAllStringSubmatch(b, -1)
			switch {
			case c.want == "" && len(lines) != 0:
				t.Fatal("ligne d'état inattendue :", lines[0][1])
			case c.want != "" && (len(lines) != 1 || !strings.Contains(lines[0][1], c.want)):
				t.Fatalf("ligne d'état %q, attendue %q", lines, c.want)
			}
		})
	}
}

func TestSheetStepLineReplacesTheEmptyPartMessage(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	page := func(q string) string { return main(t, do(h, "GET", "/tickets/1"+q, nil).Body.String()) }
	both := []string{"Pas encore écrite", "y travaille"}
	without := func(name, body string) {
		t.Helper()
		for _, bad := range both {
			if strings.Contains(body, bad) {
				t.Errorf("%s : %q redit la ligne d'état", name, bad)
			}
		}
	}
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = "revue", "idle", "relecteur" })
	without("en attente", page(""))
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.State = "running" })
	without("au travail", page("?partie=revue"))
	// Another empty part keeps its own message.
	if b := page("?partie=recette"); !strings.Contains(b, "Pas encore écrite.") {
		t.Error("partie vide hors de l'étape en cours : message attendu")
	}
	// Older passes of a part to redo stay under the line.
	s.PutSection(tk.ID, "revue", "ancienne revue")
	s.DeleteSections(tk.ID, "revue")
	b := page("?partie=revue")
	inOrder(t, b, `<p class="step-line">`, `id="passe-1-revue-1"`, "ancienne revue")
	without("à refaire", b)
}

func TestSheetMarksCurrentStepTab(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	s.PutSection(tk.ID, "spec", "contenu")
	marked := regexp.MustCompile(`<(a|span) class="tab[^"]*\bstep\b[^"]*"[^>]*title="Étape en cours"[^>]*>([^<]+)<span class="sr"> \(étape en cours\)</span></(?:a|span)>`)
	check := func(name, query, element, title string) {
		t.Helper()
		b := main(t, do(h, "GET", "/tickets/1"+query, nil).Body.String())
		m := marked.FindAllStringSubmatch(b, -1)
		if title == "" {
			if len(m) != 0 || strings.Contains(b, "étape en cours") {
				t.Errorf("%s : aucun repère attendu", name)
			}
			return
		}
		if len(m) != 1 || m[0][1] != element || m[0][2] != title || strings.Count(b, "(étape en cours)") != 1 {
			t.Errorf("%s : repère %q, attendu <%s> %s :\n%s", name, m, element, title, b)
		}
		if strings.Count(b, `aria-current="page"`) > 1 {
			t.Errorf("%s : un seul onglet affiché", name)
		}
	}
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = "revue", "idle", "relecteur" })
	check("non cliquable, non affiché", "", "span", "Revue")
	check("non cliquable, affiché", "?partie=revue", "span", "Revue")
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.State = "running" })
	check("agent au travail", "", "a", "Revue")
	s.PutSection(tk.ID, "revue", "écrite")
	check("écrite, autre onglet", "?partie=spec", "a", "Revue")
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = "backlog", "idle", "" })
	check("backlog", "", "", "")
}

func TestSheetMarksNoStepAfterRecette(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	s.PutSection(tk.ID, "spec", "contenu")
	s.PutSection(tk.ID, "recette", "contenu")
	stepClass := regexp.MustCompile(`class="tab[^"]*\bstep\b`)
	recetteShown := regexp.MustCompile(`<a class="tab done on"[^>]*aria-current="page"[^>]*>Recette<`)
	page := func(query string) string { return main(t, do(h, "GET", "/tickets/1"+query, nil).Body.String()) }

	for _, c := range []struct {
		name, step, state string
		paused            bool
	}{
		{"prêt pour l'intégration", "integration", "idle", false},
		{"intégration en cours", "integration", "running", false},
		{"CI en cours", "integration", "ci", false},
		{"arrêté", "integration", "failed", false},
		{"fichiers de CI à autoriser", "integration", "cifiles", false},
		{"en pause", "integration", "idle", true},
		{"terminé", "termine", "idle", false},
	} {
		s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent, x.Paused = c.step, c.state, "", c.paused })
		for _, query := range []string{"", "?partie=spec"} {
			b := page(query)
			if stepClass.MatchString(b) {
				t.Errorf("%s %q : onglet de classe step", c.name, query)
			}
			if strings.Contains(b, `title="Étape en cours"`) {
				t.Errorf("%s %q : infobulle « Étape en cours »", c.name, query)
			}
			if strings.Contains(b, "(étape en cours)") {
				t.Errorf("%s %q : texte « (étape en cours) »", c.name, query)
			}
		}
		b := page("")
		if got := shown(b); got != "Recette" {
			t.Errorf("%s : onglet affiché %q, attendu \"Recette\"", c.name, got)
		}
		if !recetteShown.MatchString(b) {
			t.Errorf("%s : onglet « Recette » sans coche ou sans aria-current :\n%s", c.name, b)
		}
	}

	marked := regexp.MustCompile(`<(?:a|span) class="tab[^"]*\bstep\b[^"]*"[^>]*title="Étape en cours"[^>]*>([^<]+)<span class="sr"> \(étape en cours\)</span>`)
	// The last two cases are a ticket sent back by the integration: the recette is still written.
	for _, c := range []struct{ step, state, agent, tab string }{
		{"recette", "running", "testeur", "Recette"},
		{"recette", "validation", "testeur", "Recette"},
		{"developpement", "idle", "developpeur", "Développement"},
		{"revue", "idle", "relecteur", "Revue"},
	} {
		s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent, x.Paused = c.step, c.state, c.agent, false })
		m := marked.FindAllStringSubmatch(page(""), -1)
		if len(m) != 1 || m[0][1] != c.tab {
			t.Errorf("%s / %s : repère %q, attendu sur %s", c.step, c.state, m, c.tab)
		}
	}
}
