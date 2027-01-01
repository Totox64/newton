package mesures

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
	"newton/internal/store/storetest"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := storetest.Open(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func ptr[T any](v T) *T { return &v }

type world struct {
	s              *store.Store
	p1, p2         store.Project
	r1, r2, r3, sc store.Run
}

// seed pose un jeu connu avec les seules API publiques : tout est daté de maintenant.
func seed(t *testing.T) world {
	t.Helper()
	s := openStore(t)
	w := world{s: s}
	w.p1, _ = s.CreateProject("p1", "u1", "main")
	w.p2, _ = s.CreateProject("p2", "u2", "main")
	s.CreateSubscription("a", "tok")
	tk1, _ := s.CreateTicket(w.p1.ID, "bug", "t", "d")
	tk2, _ := s.CreateTicket(w.p2.ID, "feature", "t", "d")
	w.r1, _ = s.StartRun(tk1.ID, 1, "developpeur", "opus")
	w.r2, _ = s.StartRun(tk1.ID, 1, "relecteur", "sonnet")
	w.r3, _ = s.StartRun(tk2.ID, 1, "developpeur", "opus")
	w.sc, _ = s.StartProjectRun(w.p1.ID, 1, "eclaireur", "haiku")
	s.FinishRun(w.r1.ID, "done", store.RunOutcome{InputTokens: 10, OutputTokens: 20, CacheReadTokens: 30, CacheCreationTokens: 60, CostUSD: 1.5})
	s.FinishRun(w.r2.ID, "failed", store.RunOutcome{Error: "boom", Verdict: "retour"})
	s.FinishRun(w.r3.ID, "done", store.RunOutcome{InputTokens: 100, OutputTokens: 5, CostUSD: 2})
	s.FinishRun(w.sc.ID, "done", store.RunOutcome{InputTokens: 1})
	s.AddEvent(store.Event{Kind: store.EventEchec, Message: "m", RunID: w.r2.ID})
	s.AddEvent(store.Event{Kind: store.EventRelance, Message: "m", RunID: w.r1.ID})
	s.AddReturn(tk1.ID, store.ReturnRelecteur, w.r2.ID)
	s.AddReturn(tk2.ID, store.ReturnCI, 0)
	if err := s.AddCommandMeasure(store.CommandMeasure{RunID: w.r1.ID, Command: "go test", StartedAt: time.Now(), DurationMS: 5, PeakBytes: ptr(int64(7)), CPUMS: ptr(int64(0)), OOMKills: ptr(0)}); err != nil {
		t.Fatal(err)
	}
	s.AddCommandMeasure(store.CommandMeasure{RunID: w.r2.ID, Command: "ls", StartedAt: time.Now(), DurationMS: 1})
	s.AddUsage(store.Usage{Screen: store.ScreenKanban, Action: store.ActValider, Result: store.UsageAcceptee, Rank: store.UsageUnknown, Clicks: 2})
	s.AddUsage(store.Usage{Screen: store.ScreenKanban, Action: store.ActValider, Result: store.UsageRefusee, Rank: store.UsageUnknown, Clicks: store.UsageUnknown})
	return w
}

func run(t *testing.T, w world, args ...string) (string, string, int) {
	t.Helper()
	// La base compte à la milliseconde : « maintenant » est pris un peu après le jeu de données.
	return Answer(w.s, args, Caller{ProjectID: w.p1.ID}, time.Now().Add(time.Second))
}

func decode(t *testing.T, out string) Report {
	t.Helper()
	if !json.Valid([]byte(out)) || strings.Contains(strings.TrimSuffix(out, "\n"), "\n") || strings.Contains(out, "\n ") {
		t.Fatalf("JSON invalide ou non compact : %q", out)
	}
	var r Report
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestAnswerExecutions(t *testing.T) {
	w := seed(t)
	out, errMsg, code := run(t, w, "executions", "--json")
	r := decode(t, out)
	if code != 0 || errMsg != "" || r.Total != 4 || len(r.Executions) != 4 || r.Tronque {
		t.Fatalf("%d %q %+v", code, errMsg, r)
	}
	states := fmt.Sprint(r.Comptes)
	if !strings.Contains(states, "{done 3}") || !strings.Contains(states, "{failed 1}") {
		t.Fatal(states)
	}
	// Le plus récent d'abord ; les échecs se reconnaissent à leur état.
	if r.Executions[0].ID != w.sc.ID || r.Executions[0].Ticket != nil {
		t.Fatalf("%+v", r.Executions[0])
	}
	for _, x := range r.Executions {
		if x.ID == w.r2.ID && (x.Etat != "failed" || x.Verdict != "retour") {
			t.Fatalf("%+v", x)
		}
	}
	text, _, _ := run(t, w, "executions", "--agent", "relecteur")
	if !strings.Contains(text, "failed") || !strings.Contains(text, "exécutions par état : failed=1") || strings.Contains(text, "developpeur") {
		t.Fatal(text)
	}
	if !strings.Contains(text, "période du ") || !strings.Contains(text, "agent relecteur") {
		t.Fatal(text)
	}
}

func TestAnswerTruncationKeepsTotals(t *testing.T) {
	w := seed(t)
	out, _, _ := run(t, w, "executions", "--limite", "1", "--json")
	r := decode(t, out)
	if len(r.Executions) != 1 || r.Total != 4 || r.Omises != 3 || !r.Tronque || fmt.Sprint(r.Comptes) != "[{done 3} {failed 1}]" {
		t.Fatalf("%+v", r)
	}
	text, _, _ := run(t, w, "executions", "--limite", "1")
	if !strings.Contains(text, "3 omises") {
		t.Fatal(text)
	}
}

func TestAnswerCommandsKeepUnknown(t *testing.T) {
	w := seed(t)
	out, _, _ := run(t, w, "commandes", "--json")
	if !strings.Contains(out, `"pic_ram_octets":null`) || !strings.Contains(out, `"pic_ram_octets":7`) || !strings.Contains(out, `"cpu_ms":0`) {
		t.Fatal(out)
	}
	text, _, _ := run(t, w, "commandes")
	if !strings.Contains(text, "pic_ram_octets=inconnu") || !strings.Contains(text, "cpu_ms=0 ") || !strings.Contains(text, "attente_ms=inconnu") {
		t.Fatal(text)
	}
}

func TestAnswerJournalAndUsage(t *testing.T) {
	w := seed(t)
	r := decode(t, func() string { o, _, _ := run(t, w, "journal", "--json"); return o }())
	if r.Total != 2 || len(r.Evenements) != 2 || fmt.Sprint(r.Comptes) != "[{echec 1} {relance 1}]" {
		t.Fatalf("%+v", r)
	}
	if r.Evenements[0].Execution == nil || r.Evenements[0].Abonnement == nil || r.Evenements[0].Projet == nil {
		t.Fatalf("%+v", r.Evenements[0])
	}
	u := decode(t, func() string { o, _, _ := run(t, w, "usage", "--json"); return o }())
	if len(u.Usage) != 1 || u.Usage[0].N != 2 || u.Usage[0].Refusees != 1 || u.Usage[0].PartRefusees != 0.5 || *u.Usage[0].ClicsMoyen != 2 || u.Usage[0].ClicsInconnus != 1 || u.ClicsInconnus != 1 {
		t.Fatalf("%+v", u)
	}
	text, _, _ := run(t, w, "usage")
	if !strings.Contains(text, "kanban/valider n=2 refusees=1") || !strings.Contains(text, "clics inconnus") {
		t.Fatal(text)
	}
}

func TestAnswerTokens(t *testing.T) {
	w := seed(t)
	get := func(args ...string) Report {
		out, e, c := run(t, w, append([]string{"tokens", "--json"}, args...)...)
		if c != 0 {
			t.Fatal(e)
		}
		return decode(t, out)
	}
	byKey := func(r Report) map[string]TokenGroup {
		m := map[string]TokenGroup{}
		for _, g := range r.Groupes {
			m[g.Cle] = g
		}
		return m
	}
	a := byKey(get())
	d := a["developpeur"]
	if d.Executions != 2 || d.Entree != 110 || d.Sortie != 25 || d.CacheLu != 30 || d.CacheCree != 60 || d.CoutUSD != 3.5 || d.Relances != 1 {
		t.Fatalf("%+v", d)
	}
	// Part de cache : 30 / (110 + 30 + 60).
	if d.PartCache == nil || *d.PartCache != 0.15 {
		t.Fatalf("%v", d.PartCache)
	}
	if a["analyste"].Cle != "" || a["relecteur"].ParOrigine["relecteur"] != 1 || a["relecteur"].Retours != 1 || a["relecteur"].PartCache != nil {
		t.Fatalf("%+v", a)
	}
	if a[noRun].ParOrigine["ci"] != 1 {
		t.Fatalf("retour sans exécution : %+v", a)
	}
	etape := byKey(get("--par", "etape"))
	if etape["developpement"].Executions != 2 || etape["revue"].Executions != 1 || etape[noStage].Executions != 1 {
		t.Fatalf("%+v", etape)
	}
	if m := byKey(get("--par", "modele")); m["opus"].Executions != 2 || m["haiku"].Executions != 1 {
		t.Fatalf("%+v", m)
	}
	pr := byKey(get("--par", "projet"))
	if pr[fmt.Sprint(w.p1.ID)].Executions != 3 || pr[fmt.Sprint(w.p2.ID)].Executions != 1 || pr[fmt.Sprint(w.p2.ID)].ParOrigine["ci"] != 1 {
		t.Fatalf("%+v", pr)
	}
	tot := get().Totaux
	if tot == nil || tot.Executions != 4 || tot.Retours != 2 || tot.Relances != 1 {
		t.Fatalf("%+v", tot)
	}
	text, _, _ := run(t, w, "tokens", "--par", "agent")
	if !strings.Contains(text, "developpeur : executions=2") || !strings.Contains(text, "part_cache=15.0 %") {
		t.Fatal(text)
	}
}

func TestAnswerProjectFilter(t *testing.T) {
	w := seed(t)
	out, _, _ := run(t, w, "executions", "--json", "--projet", fmt.Sprint(w.p2.ID))
	if r := decode(t, out); r.Total != 1 || *r.Projet != w.p2.ID {
		t.Fatalf("%+v", r)
	}
	out, _, _ = run(t, w, "executions", "--json", "--projet", "courant")
	if r := decode(t, out); r.Total != 3 || *r.Projet != w.p1.ID {
		t.Fatalf("%+v", r)
	}
	out, errMsg, code := run(t, w, "executions", "--projet", "99")
	if out != "" || code == 0 || !strings.Contains(errMsg, "projet 99") {
		t.Fatalf("%q %q %d", out, errMsg, code)
	}
}

func TestAnswerErrorsAndEmpty(t *testing.T) {
	w := seed(t)
	for _, args := range [][]string{nil, {"zzz"}, {"journal", "--depuis", "hier"}, {"usage", "--agent", "analyste"}, {"tokens", "--par", "x"}} {
		out, errMsg, code := run(t, w, args...)
		if out != "" || errMsg == "" || code == 0 {
			t.Errorf("%v : %q %q %d", args, out, errMsg, code)
		}
	}
	if _, errMsg, _ := run(t, w); !strings.Contains(errMsg, "usage : newton mesures") {
		t.Fatal(errMsg)
	}
	out, _, code := run(t, w, "--aide")
	if code != 0 || !strings.HasPrefix(out, "usage : newton mesures") {
		t.Fatal(out)
	}
	// Période sans donnée : le dit, code 0.
	out, errMsg, code := run(t, w, "journal", "--depuis", "2020-01-01", "--jusqu-a", "2020-02-01")
	if code != 0 || errMsg != "" || !strings.Contains(out, "aucune donnée sur la période") {
		t.Fatalf("%q %q %d", out, errMsg, code)
	}
	if r := decode(t, func() string {
		o, _, _ := run(t, w, "tokens", "--json", "--jusqu-a", "2020-02-01", "--depuis", "2020-01-01")
		return o
	}()); !r.Vide {
		t.Fatal(r)
	}
}

// Une valeur repère dans chaque colonne interdite : elle n'apparaît dans aucune sortie ni aucun message d'erreur.
func TestAnswerNeverLeaksMarkers(t *testing.T) {
	s := openStore(t)
	mk := func(col string) string { return "REPERE_" + col + "_Zq9" }
	sub, _ := s.CreateSubscription(mk("subscriptions.name"), mk("subscriptions.token"))
	p, _ := s.CreateProject(mk("projects.name"), mk("projects.remote_url"), "main")
	s.SetLaunch(p.ID, "ready", mk("projects.launch_sheet"), mk("projects.launch_error"))
	tk, _ := s.CreateTicket(p.ID, "bug", mk("tickets.title"), mk("tickets.description"))
	s.UpdateTicket(tk.ID, func(t *store.Ticket) {
		t.Feedback, t.Error, t.Branch = mk("tickets.feedback"), mk("tickets.error"), mk("tickets.branch")
		t.PRTitle, t.PRURL = mk("tickets.pr_title"), mk("tickets.pr_url")
	})
	s.PutSection(tk.ID, "spec", mk("sections.content"))
	run1, _ := s.StartRun(tk.ID, sub.ID, "developpeur", "opus")
	q, _ := s.AskQuestion(tk.ID, run1.ID, mk("questions.text"))
	s.AnswerQuestion(q.ID, mk("questions.answer"))
	s.FinishRun(run1.ID, "failed", store.RunOutcome{Error: mk("runs.error"), SessionID: mk("runs.session_id"), InputTokens: 5})
	s.AddEvent(store.Event{Kind: store.EventErreurServeur, Message: mk("events.message"), RunID: run1.ID})
	s.AddEvent(store.Event{Kind: store.EventRelance, Message: mk("events.message"), RunID: run1.ID})
	s.AddReturn(tk.ID, store.ReturnTesteur, run1.ID)
	s.AddCommandMeasure(store.CommandMeasure{RunID: run1.ID, Command: mk("command_measures.command"), StartedAt: time.Now(), DurationMS: 1})
	s.AddUsage(store.Usage{Screen: store.ScreenFiche, Action: store.ActRepondre, Result: store.UsageAcceptee, TicketID: tk.ID, Journey: "ab", Rank: 1, Clicks: 1})

	idp := fmt.Sprint(p.ID)
	var cases [][]string
	for _, v := range []string{"journal", "executions", "commandes", "usage", "tokens"} {
		cases = append(cases, []string{v}, []string{v, "--json"}, []string{v, "--limite", "1", "--depuis", "30j", "--projet", idp},
			[]string{v, "--json", "--projet", "courant", "--agent", "developpeur"}, []string{v, "--agent", "robot"}, []string{v, "--projet", "98765"},
			[]string{v, "--depuis", "FILTRE"}, []string{v, "--par", "agent"}, []string{v, "--aide"})
	}
	for _, par := range []string{"agent", "etape", "modele", "projet", "cause", "motif"} {
		cases = append(cases, []string{"tokens", "--par", par}, []string{"tokens", "--par", par, "--json"})
	}
	cases = append(cases, nil, []string{"inconnue"})
	for _, args := range cases {
		out, errMsg, _ := Answer(s, args, Caller{ProjectID: p.ID}, time.Now().Add(time.Second))
		if strings.Contains(out+errMsg, "REPERE_") {
			t.Errorf("%v : repère trouvé dans %q %q", args, out, errMsg)
		}
	}
	// Sans repère, les vues donnent bien des données : le test ne passe pas à vide.
	if out, _, _ := Answer(s, []string{"executions"}, Caller{ProjectID: p.ID}, time.Now().Add(time.Second)); !strings.Contains(out, "failed") {
		t.Fatal(out)
	}
}

func TestAnswerAuditeurRuns(t *testing.T) {
	w := seed(t)
	a, _ := w.s.StartProjectRun(w.p1.ID, 1, "auditeur", "opus")
	w.s.FinishRun(a.ID, "done", store.RunOutcome{InputTokens: 7})
	out, e, c := run(t, w, "executions", "--agent", "auditeur", "--json")
	if r := decode(t, out); c != 0 || r.Total != 1 || r.Executions[0].Agent != "auditeur" {
		t.Fatal(e, out)
	}
	out, _, _ = run(t, w, "tokens", "--agent", "auditeur", "--par", "etape", "--json")
	if r := decode(t, out); len(r.Groupes) != 1 || r.Groupes[0].Cle != noStage || r.Groupes[0].Executions != 1 {
		t.Fatal(out)
	}
}

// The usage view gives both click numbers: journey clicks under their current names, screen clicks under
// "clics_ecran_*". An unknown average is "-" or null, never zero.
func TestAnswerUsageScreenClicks(t *testing.T) {
	s := openStore(t)
	w := world{s: s}
	w.p1, _ = s.CreateProject("p1", "u1", "main")
	for _, u := range []store.Usage{
		{Screen: store.ScreenReglages, Action: store.ActOuvrirEcran, Journey: "a", Rank: 1, Clicks: 45},
		{Screen: store.ScreenReglages, Action: store.ActReglerMajAuto, Journey: "a", Rank: 2, Clicks: 46},
		{Screen: store.ScreenKanban, Action: store.ActValider, Journey: "b", Rank: 4, Clicks: 3},
		{Screen: store.ScreenKanban, Action: store.ActValider, Journey: "c", Rank: 4, Clicks: 5},
	} {
		u.Result = store.UsageAcceptee
		if err := s.AddUsage(u); err != nil {
			t.Fatal(err)
		}
	}
	text, _, _ := run(t, w, "usage")
	for _, want := range []string{
		"reglages/regler_maj_auto n=1 refusees=0 (0.0 %) clics_moyen=46.00 clics_inconnus=0 clics_ecran_moyen=1.00 clics_ecran_inconnus=0",
		"kanban/valider n=2 refusees=0 (0.0 %) clics_moyen=4.00 clics_inconnus=0 clics_ecran_moyen=- clics_ecran_inconnus=2",
		"clics_ecran_inconnus (écartés de la moyenne sur l'écran) : 2\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("absent : %q dans\n%s", want, text)
		}
	}
	out, _, _ := run(t, w, "usage", "--json", "--limite", "1")
	if r := decode(t, out); r.ClicsEcranInconnus == nil || *r.ClicsEcranInconnus != 2 || len(r.Usage) != 1 {
		t.Fatal(out)
	}
	out, _, _ = run(t, w, "usage", "--json")
	for _, want := range []string{
		`"clics_moyen":46,"clics_inconnus":0,"clics_ecran_moyen":1,"clics_ecran_inconnus":0`,
		`"clics_moyen":4,"clics_inconnus":0,"clics_ecran_moyen":null,"clics_ecran_inconnus":2`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("absent : %q dans %s", want, out)
		}
	}
	// Zero rows left out is still shown, and other views do not gain the field.
	out, _, _ = run(t, w, "usage", "--json", "--projet", fmt.Sprint(w.p1.ID))
	if !strings.Contains(out, `"clics_ecran_inconnus":0`) {
		t.Fatal(out)
	}
	if out, _, _ = run(t, w, "journal", "--json"); strings.Contains(out, "clics_ecran") {
		t.Fatal(out)
	}
	help, _, _ := run(t, w, "--aide")
	for _, want := range []string{
		"clics_moyen : clics de parcours, tout ce qui a été cliqué depuis l'action précédente.",
		"clics_ecran_moyen : clics sur l'écran, depuis la dernière ouverture d'écran.",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("mode d'emploi sans %q", want)
		}
	}
}

// CI reruns are counted apart from the reruns of a failed run.
func TestAnswerJournalCountsCIRerunApart(t *testing.T) {
	w := seed(t)
	if err := w.s.AddEvent(store.Event{Kind: store.EventRelanceCI, Message: "m", RunID: w.r1.ID}); err != nil {
		t.Fatal(err)
	}
	out, _, _ := run(t, w, "journal", "--json")
	if got := fmt.Sprint(decode(t, out).Comptes); !strings.Contains(got, "{relance 1}") || !strings.Contains(got, "{relance_ci 1}") {
		t.Fatal(got)
	}
}

// A run that asked several questions at once counts each of them.
func TestAnswerExecutionsCountEveryQuestion(t *testing.T) {
	s := openStore(t)
	p, _ := s.CreateProject("p", "u", "main")
	sub, err := s.CreateSubscription("a", "tok")
	if err != nil {
		t.Fatal(err)
	}
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	want := map[int64]int{}
	for _, texts := range [][]string{{"A ?", "B ?", "C ?"}, {"D ?"}} {
		r, err := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.AskQuestions(tk.ID, r.ID, texts); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishRun(r.ID, "question", store.RunOutcome{}); err != nil {
			t.Fatal(err)
		}
		want[r.ID] = len(texts)
	}
	out, errMsg, code := Answer(s, []string{"executions", "--json"}, Caller{ProjectID: p.ID}, time.Now().Add(time.Second))
	if code != 0 || errMsg != "" {
		t.Fatal(errMsg, code)
	}
	r := decode(t, out)
	if len(r.Executions) != len(want) {
		t.Fatalf("%+v", r.Executions)
	}
	for _, x := range r.Executions {
		if x.Questions != want[x.ID] {
			t.Errorf("run %d: %d questions, want %d", x.ID, x.Questions, want[x.ID])
		}
	}
}
