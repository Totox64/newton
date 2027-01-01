package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"newton/internal/store"
	"newton/internal/workflow"
)

// designStop is a ticket with a design waiting at one of its stops: "maquette" or "architecture".
func designStop(t *testing.T, s *store.Store, kind string) store.Ticket {
	t.Helper()
	p, _ := s.CreateProject("boutique", "u", "main")
	tk := waiting(t, s, p.ID, "Filtre par date", "specification", "validation", "")
	parts := []string{"spec", "design"}
	if kind == "architecture" {
		parts = append(parts, "architecture")
	}
	for _, part := range parts {
		s.PutSection(tk.ID, part, "Texte de la partie "+part+".")
	}
	tk, err := s.UpdateTicket(tk.ID, func(x *store.Ticket) {
		x.TouchesUI = true
		if kind == "maquette" {
			x.Agent = "designer"
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

var stopTexts = map[string]struct{ label, card, link, title, intro, button, toast, help string }{
	"maquette": {"Maquette à valider", "⏸ maquette à valider", "À toi : valider la maquette",
		"À toi : la spec et la maquette sont prêtes",
		"Tu les valides ensemble. L&#39;Architecte écrira ensuite l&#39;architecture, que tu valideras avant le développement.",
		"Valider et lancer l&#39;Architecte", "Maquette validée", "Refaire le design garde la spec. Refaire la spec efface le design."},
	"architecture": {"Architecture à valider", "⏸ architecture à valider", "À toi : valider l&#39;architecture",
		"À toi : l&#39;architecture est prête",
		"Cet arrêt porte sur l&#39;architecture, écrite à partir de la spec et du design. La valider lance le développement.",
		"Valider et lancer le développement", "Architecture validée",
		"Les parties qui suivent celle-ci seront refaites aussi. Si tu choisis la spec ou le design, tu valideras la nouvelle maquette avant l&#39;architecture."},
}

func selected(value string) string { return `<option value="` + value + `" selected>` }

func TestEachStopIsNamed(t *testing.T) {
	t.Parallel()
	for kind, want := range stopTexts {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			h, s, _, _ := app(t)
			tk := designStop(t, s, kind)
			id := itoa(tk.ID)
			inbox := main(t, do(h, "GET", "/a-traiter?ticket="+id, nil).Body.String())
			sheet := main(t, do(h, "GET", "/tickets/"+id, nil).Body.String())
			for name, body := range map[string]string{"à traiter": inbox, "fiche": sheet} {
				for _, w := range []string{want.link, "<h2>" + want.title + "</h2>", want.intro, "<button>" + want.button + "</button>", want.help, selected(map[string]string{"maquette": "design", "architecture": "architecture"}[kind])} {
					if !strings.Contains(body, w) {
						t.Errorf("%s : %q absent", name, w)
					}
				}
				if got := strings.Contains(body, `value="architecture"`); got != (kind == "architecture") {
					t.Errorf("%s : choix « Architecture » proposé = %v", name, got)
				}
				for _, value := range []string{"spec", "design"} {
					if !strings.Contains(body, `<option value="`+value+`"`) {
						t.Errorf("%s : choix %q absent", name, value)
					}
				}
			}
			if !strings.Contains(inbox, want.label+" · boutique") {
				t.Error("libellé absent de « À traiter »")
			}
			if b := do(h, "GET", "/projets/1", nil).Body.String(); !strings.Contains(b, want.card) {
				t.Errorf("carte : %q absent", want.card)
			}
		})
	}
}

func TestValidationOfEachStopIsConfirmed(t *testing.T) {
	t.Parallel()
	for kind, want := range stopTexts {
		h, s, _, _ := app(t)
		tk := designStop(t, s, kind)
		rec := do(h, "POST", "/tickets/"+itoa(tk.ID)+"/valider", url.Values{"de": {"kanban"}})
		if loc := rec.Header().Get("Location"); loc != "/projets/1?fait=valider-"+kind+"&ticket="+itoa(tk.ID) {
			t.Fatal(kind, loc)
		}
		if b := do(h, "GET", rec.Header().Get("Location"), nil).Body.String(); !strings.Contains(b, want.toast) {
			t.Errorf("%s : %q absent", kind, want.toast)
		}
	}
}

// What a stop engages is shown open, and the parts validated before stay folded.
func TestStopOpensWhatItValidates(t *testing.T) {
	t.Parallel()
	open := func(part, id string) string { return `<details class="lire" id="lire-` + part + `-` + id + `" open>` }
	folded := func(part, id string) string { return `<details class="lire" id="lire-` + part + `-` + id + `">` }
	for kind, c := range map[string]struct {
		open, folded []string
		absent, tab  string
	}{
		"maquette":     {[]string{"spec", "design"}, nil, "architecture", "Design"},
		"architecture": {[]string{"architecture"}, []string{"spec", "design"}, "", "Architecture"},
	} {
		h, s, fe, _ := app(t)
		tk := designStop(t, s, kind)
		id := itoa(tk.ID)
		writePieces(t, fe, tk.ID, "maquette.html")
		d := detailOf(t, h, tk.ID)
		for _, part := range c.open {
			if !strings.Contains(d, open(part, id)) {
				t.Errorf("%s : %s pas déplié", kind, part)
			}
		}
		for _, part := range c.folded {
			if !strings.Contains(d, folded(part, id)) {
				t.Errorf("%s : %s pas replié", kind, part)
			}
		}
		if c.absent != "" && strings.Contains(d, "lire-"+c.absent) {
			t.Errorf("%s : %s affiché", kind, c.absent)
		}
		if !strings.Contains(d, `title="Maquette maquette.html"`) {
			t.Errorf("%s : maquette absente", kind)
		}
		// No agent works at a stop: the line under the title names none.
		if strings.Contains(d, "· Designer") {
			t.Errorf("%s : agent affiché", kind)
		}
		if got := shown(main(t, do(h, "GET", "/tickets/"+id, nil).Body.String())); got != c.tab {
			t.Errorf("%s : onglet %q", kind, got)
		}
	}
}

func TestRefusedRequestAtTheMockupStop(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ part, comment, error, chosen string }{
		"sans commentaire": {"spec", "", "Le commentaire est vide.", "spec"},
		"architecture": {"architecture", "Autre découpage",
			"L&#39;architecture n&#39;est pas encore écrite : demande une modification de la spec ou du design.", "design"},
	} {
		h, s, fe, _ := app(t)
		tk := designStop(t, s, "maquette")
		if name == "architecture" {
			fe.next = workflow.ErrNoArchitecture // the empty comment is refused before the engine
		}
		rec := do(h, "POST", "/tickets/"+itoa(tk.ID)+"/modifier", url.Values{"part": {c.part}, "comment": {c.comment}})
		b := main(t, rec.Body.String())
		if rec.Code == http.StatusSeeOther {
			t.Fatal(name, "demande acceptée")
		}
		wants := []string{`<details id="modifier-` + itoa(tk.ID) + `" open>`, selected(c.chosen)}
		if c.comment != "" {
			wants = append(wants, c.comment+"</textarea>")
		}
		for _, w := range wants {
			if !strings.Contains(b, w) {
				t.Errorf("%s : %q absent\n%s", name, w, b)
			}
		}
	}
}

func TestAutonomousTooltip(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := designStop(t, s, "maquette")
	const want = `title="Un ticket autonome saute toutes tes validations, de la spec à la recette. Il s&#39;arrête toujours pour une question."`
	for _, path := range []string{"/tickets/" + itoa(tk.ID), "/projets/1"} {
		b := do(h, "GET", path, nil).Body.String()
		if !strings.Contains(b, want) && !strings.Contains(b, strings.ReplaceAll(want, "&#39;", "'")) || strings.Contains(b, "deux validations") {
			t.Error(path)
		}
	}
}
