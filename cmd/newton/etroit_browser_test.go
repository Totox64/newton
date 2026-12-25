package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/quota"
	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/web"
)

// narrowPage est une page à mesurer dans une fenêtre étroite.
type narrowPage struct {
	Name     string `json:"nom"`
	URL      string `json:"url"`
	Expected string `json:"attendu"`            // sélecteur qui prouve qu'on mesure le bon écran
	Columns  int    `json:"colonnes,omitempty"` // colonnes du tableau, qui doivent toutes rester
}

// seedNarrow fills a database with what the measured screens of a project of this name need, and returns their pages.
func seedNarrow(t *testing.T, st *store.Store, base, label, name string) []narrowPage {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	p, err := st.CreateProject(name, "u", "main")
	must(err)
	must(st.SetLaunch(p.ID, "done", "", ""))
	sub, err := st.CreateSubscription("essai", "jeton")
	must(err)

	ticket := func(title, step, state string, sections ...string) store.Ticket {
		t.Helper()
		tk, err := st.CreateTicket(p.ID, "bug", title, "Demande.")
		must(err)
		tk, err = st.UpdateTicket(tk.ID, func(x *store.Ticket) {
			if step != "" {
				x.Step, x.State = step, state
			}
		})
		must(err)
		for _, part := range sections {
			must(st.PutSection(tk.ID, part, "Un texte à lire."))
		}
		return tk
	}
	run := func(tk store.Ticket, agent string) store.Run {
		t.Helper()
		r, err := st.StartRun(tk.ID, sub.ID, agent, "claude-opus-5-6")
		must(err)
		must(st.FinishRun(r.ID, "done", store.RunOutcome{DurationMS: 754000, InputTokens: 1234567, OutputTokens: 45678, CostUSD: 3.21}))
		return r
	}

	waiting := []struct {
		kind string
		tk   store.Ticket
	}{
		{"spec", ticket("Spec", "specification", "validation", "spec", "architecture")},
		{"recette", ticket("Recette", "recette", "validation", "spec", "recette")},
		{"question", ticket("Question", "developpement", "question")},
		{"proposition", ticket("Proposition", store.StepPropositions, "")},
		{"arrete", ticket("Arrêté", "developpement", "failed")},
	}
	_, err = st.AskQuestion(waiting[2].tk.ID, run(waiting[2].tk, "developpeur").ID, "Laquelle ?")
	must(err)

	audit, _, err := st.CreateAudit(p.ID, false, time.Now())
	must(err)
	_, err = st.ClaimAudit(audit.ID)
	must(err)
	must(st.FailPass(audit.ID, "la passe a échoué", false, time.Now()))

	plain := ticket("Court", "", "")
	long := ticket(strings.Repeat("T", 80), "developpement", "idle", "spec")
	for _, tk := range []store.Ticket{plain, long, waiting[0].tk} {
		r := run(tk, "analyste")
		must(st.AddEvent(store.Event{Kind: store.EventEchec, Message: "Exécution en échec.", TicketID: tk.ID, RunID: r.ID}))
	}
	for _, screen := range []string{store.ScreenFiche, store.ScreenATraiter} {
		for _, action := range []string{store.ActDemanderModification, store.ActOuvrirEcran} {
			must(st.AddUsage(store.Usage{Screen: screen, Action: action, Result: store.UsageAcceptee, ProjectID: p.ID,
				Rank: store.UsageUnknown, Clicks: 3}))
		}
	}

	// Weighed commands over many weeks, one of them very long and without any space: the trend of the whole history
	// and the list of the most misweighed actions of the weights tab.
	weighed := run(plain, "developpeur")
	weight, peak, cpu := 3, int64(1<<20), int64(0)
	for week := range 40 {
		for _, command := range []string{"go test ./...", "make " + strings.Repeat("x", 400)} {
			must(st.AddCommandMeasure(store.CommandMeasure{RunID: weighed.ID, Command: command, StartedAt: time.Now().AddDate(0, 0, -7*week),
				DurationMS: 1000, PeakBytes: &peak, CPUMS: &cpu, Weight: &weight, Origin: "appris"}))
		}
	}

	// A complete journey, so that an action with a long label shows two known two-digit averages.
	for i, action := range []string{store.ActOuvrirEcran, store.ActReglerMajAuto} {
		must(st.AddUsage(store.Usage{Screen: store.ScreenReglages, Action: action, Result: store.UsageAcceptee,
			Journey: "etroit", Rank: i + 1, Clicks: 45 + 45*i}))
	}

	// A sheet with several passes: a line for the current one and folded blocks for the others.
	passes := ticket("Passes", "developpement", "idle", "spec", "spec", "spec")
	must(st.PutSection(passes.ID, "spec", "Un texte à lire."))

	// A paused ticket with a run still going: the longest text of the pause box.
	paused := ticket("En pause", "developpement", "running")
	_, err = st.UpdateTicket(paused.ID, func(x *store.Ticket) { x.Paused = true })
	must(err)

	// Finished tickets for their list: more than the column shows, with a long title without any space, a PRIO
	// ticket, and one whose merge date is unknown.
	for i := range 11 {
		title, mergedAt := "Fini", time.Now().Unix()
		switch i {
		case 0:
			title = strings.Repeat("T", 80)
		case 1:
			mergedAt = 0
		}
		done := ticket(title, "termine", "idle")
		_, err = st.UpdateTicket(done.ID, func(x *store.Ticket) { x.MergedAt, x.Prio = mergedAt, i == 0 })
		must(err)
	}

	var pages []narrowPage
	add := func(title, path, expected string, columns int) {
		pages = append(pages, narrowPage{label + " · " + title, base + path, expected, columns})
	}
	id := func(n int64) string { return strconv.FormatInt(n, 10) }
	for _, w := range waiting {
		add("À traiter, "+w.kind, "/a-traiter?ticket="+id(w.tk.ID), ".item.on .k."+w.kind, 0)
	}
	add("À traiter, audit arrêté", "/a-traiter?audit="+id(audit.ID), ".item.on .k.audit-arrete", 0)
	add("fiche sans partie", "/tickets/"+id(plain.ID), "#ticket details.menu", 0)
	add("fiche en pause", "/tickets/"+id(paused.ID), "#pause button", 0)
	add("fiche avec partie", "/tickets/"+id(waiting[0].tk.ID)+"?partie=spec", "#ticket .part", 0)
	add("fiche à plusieurs passes", "/tickets/"+id(passes.ID)+"?partie=spec", "#ticket .passes-old", 0)
	add("tickets terminés", "/projets/"+id(p.ID)+"/termines", "main .done-list", 4)
	add("journal", "/tickets/"+id(plain.ID)+"/journal", "main .journal", 8)
	add("journal, titre long", "/tickets/"+id(long.ID)+"/journal", "main .journal", 8)
	for _, axis := range []string{store.AxisProject, store.AxisAgent, store.AxisModel, store.AxisSubscription} {
		add("Mesures, exécutions par "+axis, "/mesures?axe="+axis, "table.axis", 13)
	}
	add("Mesures, exécutions d'un projet", "/mesures?axe="+store.AxisProject+"&valeur="+id(p.ID), "main table.journal", 11)
	add("Mesures, technique", "/mesures/technique", "table.ev", 6)
	add("Mesures, usage", "/mesures/usage", ".usage > div:nth-child(2) .rank li", 0)
	add("Mesures, poids", "/mesures/poids", "table.worst .cmdline", 9)
	add("Mesures, poids, tout l'historique", "/mesures/poids?periode=tout", ".trend li:nth-child(30)", 9)
	return pages
}

// cappedEngine is the real engine on a machine of known size, so that the measured commands can be judged.
type cappedEngine struct{ *engine.Engine }

func (cappedEngine) QuotaStatus() engine.QuotaState {
	return engine.QuotaState{Status: quota.Status{MemTotal: 2 << 30, NCPU: 2}}
}

// Dans une fenêtre de 420 px, aucun écran ne défile horizontalement, quel que soit le nom du projet : essayé dans un
// vrai Chrome.
func TestNarrowInBrowser(t *testing.T) {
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

	// Une base par nom de projet : la liste d'« À traiter » montre tous les projets, un nom long fausserait les autres.
	var pages []narrowPage
	for _, c := range []struct{ label, name string }{
		{"8 caractères", "Boutique"},
		{"40 « m »", strings.Repeat("m", 40)},
		{"80 « m »", strings.Repeat("m", 80)},
	} {
		data := t.TempDir()
		st, err := storetest.Open(filepath.Join(data, "newton.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		srv := httptest.NewServer(web.New(web.Deps{Store: st, Engine: cappedEngine{engine.New(engine.Deps{Store: st, DataDir: data})}, DataDir: data}))
		t.Cleanup(srv.Close)
		pages = append(pages, seedNarrow(t, st, srv.URL, c.label, c.name)...)
	}
	list, err := json.Marshal(pages)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, node, "testdata/etroit.mjs", chrome, string(list)).CombinedOutput()
	t.Logf("\n%s", out)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("un écran ne tient pas dans une fenêtre étroite :", err)
	}
}
