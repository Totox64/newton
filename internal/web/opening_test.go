package web_test

import (
	"regexp"
	"strings"
	"testing"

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
