package web_test

import (
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/quota"
	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/web"
)

// weightsApp is an instance whose machine share is 1000 bytes of RAM, with the projects "alpha" and "beta".
type weightsApp struct {
	t    *testing.T
	h    http.Handler
	s    *store.Store
	runs map[string]int64
}

func newWeightsApp(t *testing.T) *weightsApp {
	t.Helper()
	return newWeightsAppAt(t, time.Now)
}

// newWeightsAppAt is newWeightsApp whose pages read the clock now.
func newWeightsAppAt(t *testing.T, now func() time.Time) *weightsApp {
	t.Helper()
	data := t.TempDir()
	s, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	fake := &fakeEngine{data: data, qs: engine.QuotaState{Status: quota.Status{MemTotal: 2000, NCPU: 2}}}
	if err := s.SetMachineShare(50, 50); err != nil {
		t.Fatal(err)
	}
	a := &weightsApp{t: t, h: web.New(web.Deps{Store: s, Engine: fake, DataDir: data, Now: now}), s: s, runs: map[string]int64{}}
	sub, err := s.CreateSubscription("perso", "tok-perso-0123456789")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alpha", "beta"} {
		p, err := s.CreateProject(name, "u", "main")
		if err != nil {
			t.Fatal(err)
		}
		tk, err := s.CreateTicket(p.ID, "bug", "t", "d")
		if err != nil {
			t.Fatal(err)
		}
		r, err := s.StartRun(tk.ID, sub.ID, "developpeur", "opus")
		if err != nil {
			t.Fatal(err)
		}
		a.runs[name] = r.ID
	}
	return a
}

// add records n commands of counted weight counted whose measured load is in the band real (0: unknown load).
func (a *weightsApp) add(n int, project, command string, counted, real int, origin string, at time.Time) {
	a.t.Helper()
	m := store.CommandMeasure{RunID: a.runs[project], Command: command, StartedAt: at, DurationMS: 10000, Weight: &counted, Origin: origin}
	if real > 0 {
		peak, cpu := int64(real*100-50), int64(0)
		m.PeakBytes, m.CPUMS = &peak, &cpu
	}
	for range n {
		if err := a.s.AddCommandMeasure(m); err != nil {
			a.t.Fatal(err)
		}
	}
}

func (a *weightsApp) get(path string) string {
	a.t.Helper()
	rec := getPage(a.h, path)
	if rec.Code != 200 {
		a.t.Fatal(path, rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func (a *weightsApp) text(path string) string {
	a.t.Helper()
	body := a.get(path)
	m := mesuresMain.FindStringSubmatch(body)
	if m == nil {
		a.t.Fatal(path, "no content")
	}
	return plain(m[1])
}

func wantParts(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("%q missing: %s", want, text)
		}
	}
}

func TestWeightsTabAndPeriods(t *testing.T) {
	t.Parallel()
	a := newWeightsApp(t)
	a.add(1, "alpha", "go test", 3, 3, "appris", time.Now())
	for _, p := range []string{"/mesures", "/mesures/technique", "/mesures/usage"} {
		wantParts(t, a.get(p), `href="/mesures/poids">Apprentissage des poids</a>`)
	}
	// The page reads the clock itself: read it again if midnight passed meanwhile, so that the expected dates are its own.
	const f = "02/01/2006"
	var body, note string
	for {
		now := time.Now()
		body = a.get("/mesures/poids")
		note = "Du " + now.AddDate(0, 0, -6).Format(f) + " au " + now.Format(f) + "."
		if time.Now().Format(f) == now.Format(f) {
			break
		}
	}
	wantParts(t, body, `class="on" href="/mesures/poids">Apprentissage des poids</a>`, `class="on" href="/mesures/poids?periode=7j"`,
		`href="/mesures/poids?periode=jour"`, `href="/mesures/poids?periode=30j"`, `href="/mesures/poids?periode=90j"`, `href="/mesures/poids?periode=tout"`,
		note)
	wantParts(t, a.get("/mesures/poids?periode=zzz"), `class="on" href="/mesures/poids?periode=7j"`)
	wantParts(t, plain(body), "juste", "sous-estimée", "surestimée", "part de machine réglée aujourd'hui")
}

func TestWeightsScore(t *testing.T) {
	t.Parallel()
	a := newWeightsApp(t)
	now := time.Now()
	a.add(180, "alpha", "go test", 3, 3, "appris", now)
	a.add(33, "alpha", "go build", 2, 3, "appris", now)
	a.add(12, "alpha", "make", 3, 5, "départ", now)
	a.add(25, "alpha", "go vet", 4, 2, "estimé", now)
	a.add(14, "alpha", "go run", 3, 0, "appris", now)
	text := a.text("/mesures/poids")
	wantParts(t, text, "Commandes correctement pondérées 72 %", "180 sur 250 évaluables", "14 commandes pesées à charge inconnue",
		"Sous-estimées 45 · 18 % dont 12 de poids réel 4 ou 5", "Justes 180 · 72 %", "Surestimées 25 · 10 %")
}

func TestWeightsUnknownAndEmpty(t *testing.T) {
	t.Parallel()
	a := newWeightsApp(t)
	wantParts(t, a.text("/mesures/poids"), "Rien à montrer pour l'instant")

	a.add(3, "alpha", "go test", 3, 0, "appris", time.Now().AddDate(0, 0, -20))
	body := a.get("/mesures/poids")
	wantParts(t, plain(body), "Aucune commande pesée sur cette période (7 jours)")
	wantParts(t, body, `href="/mesures/poids?periode=30j"`, `href="/mesures/poids?periode=tout"`)

	text := a.text("/mesures/poids?periode=30j")
	wantParts(t, text, "Commandes correctement pondérées inconnu", "0 sur 0 évaluable", "3 commandes pesées à charge inconnue", "Justes 0 · inconnu")
	// The score block has no evaluable command: no percentage there, not even 0 %.
	if score, _, _ := strings.Cut(text, "Par origine du poids"); strings.Contains(score, "0 %") {
		t.Error("unknown shown as 0 %:", score)
	}
	// In the table the share of the weighed commands is known, the share of right ones is not.
	wantParts(t, text, "Appris 3 100 % 0 inconnu 0 0 0 0")
}

func TestWeightsFollowMachineShare(t *testing.T) {
	t.Parallel()
	a := newWeightsApp(t)
	a.add(4, "alpha", "go test", 3, 3, "appris", time.Now())
	wantParts(t, a.text("/mesures/poids"), "100 %", "4 sur 4 évaluables")
	if err := a.s.SetMachineShare(50, 100); err != nil {
		t.Fatal(err)
	}
	wantParts(t, a.text("/mesures/poids"), "0 sur 4 évaluables", "Surestimées 4 · 100 %")
}

// addLight records a light command of counted weight counted.
func (a *weightsApp) addLight(project, command string, counted int) {
	a.t.Helper()
	peak, cpu := int64(50), int64(0)
	if err := a.s.AddCommandMeasure(store.CommandMeasure{RunID: a.runs[project], Command: command, StartedAt: time.Now(),
		DurationMS: 100, PeakBytes: &peak, CPUMS: &cpu, Weight: &counted, Origin: "appris"}); err != nil {
		a.t.Fatal(err)
	}
}

func TestWeightsZeroWeight(t *testing.T) {
	t.Parallel()
	a := newWeightsApp(t)
	a.addLight("alpha", "go test", 0)                       // right
	a.add(1, "alpha", "go vet", 0, 1, "appris", time.Now()) // under
	a.addLight("alpha", "go run", 2)                        // over
	a.add(1, "alpha", "go env", 0, 1, "estimé", time.Now()) // estimated at 0, under
	a.add(1, "alpha", "ls", 0, 1, "aucune", time.Now())     // not weighed
	wantParts(t, a.text("/mesures/poids"),
		"Le poids réel va de 0 à 5. Il vaut 0 si la commande est légère : durée ≤ 2 s, pic de RAM ≤ 100 Mo et temps CPU ≤ 1 s.",
		"1 sur 4 évaluables", "Sous-estimées 2 · 50 % dont 0 de poids réel 4 ou 5", "Justes 1 · 25 %", "Surestimées 1 · 25 %")
}

// rows returns the text of each row of the table with this caption heading.
func rows(t *testing.T, body, heading string) []string {
	t.Helper()
	i := strings.Index(body, "<h2>"+heading+"</h2>")
	if i < 0 {
		t.Fatalf("heading %q missing", heading)
	}
	table := body[i:]
	table = table[:strings.Index(table, "</table>")]
	var out []string
	for _, row := range strings.Split(table, "<tr>")[1:] {
		out = append(out, plain(row))
	}
	return out
}

func wantRows(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestWeightsByOriginAndProject(t *testing.T) {
	t.Parallel()
	a := newWeightsApp(t)
	now := time.Now()
	a.add(3, "alpha", "go test", 3, 3, "appris", now)
	a.add(1, "alpha", "go vet", 2, 5, "estimé", now)
	a.add(1, "alpha", "make", 3, 1, "départ", now)
	a.add(1, "alpha", "go run", 3, 3, "", now)
	a.add(2, "beta", "go test", 3, 0, "appris", now)
	if _, err := a.s.CreateProject("gamma", "u", "main"); err != nil {
		t.Fatal(err)
	}
	body := a.get("/mesures/poids")
	wantRows(t, rows(t, body, "Par origine du poids"),
		"Origine Pesées Part Évaluables % justes Justes Sous-estimées dont réel 4-5 Surestimées",
		"Appris 5 63 % 3 100 % 3 0 0 0",
		"Estimé 1 13 % 1 0 % 0 1 1 0",
		"Départ 1 13 % 1 0 % 0 0 0 1",
		"Inconnue 1 13 % 1 100 % 1 0 0 0",
		"Total 8 100 % 6 67 % 4 1 1 1")
	wantRows(t, rows(t, body, "Par projet"),
		"Projet Évaluables % justes Justes Sous-estimées dont réel 4-5 Surestimées",
		"alpha 6 67 % 4 1 1 1",
		"beta 0 inconnu 0 0 0 0",
		"Total 6 67 % 4 1 1 1")
	wantParts(t, body, `<a href="/projets/1">alpha</a>`)
}

func TestWeightsTrend(t *testing.T) {
	t.Parallel()
	a := newWeightsApp(t)
	y, m, d := time.Now().Date()
	today := time.Date(y, m, d, 0, 0, 1, 0, time.Local)
	before := today.AddDate(0, 0, -2).Add(12 * time.Hour)
	a.add(2, "alpha", "go test", 3, 3, "appris", today)
	a.add(1, "alpha", "go test", 3, 3, "appris", before)
	a.add(1, "alpha", "go test", 2, 3, "appris", before)
	a.add(1, "alpha", "go test", 2, 0, "appris", today.AddDate(0, 0, -1).Add(12*time.Hour))

	body := a.get("/mesures/poids")
	trend := func(body string) string {
		t.Helper()
		_, rest, found := strings.Cut(body, `<ol class="trend">`)
		if !found {
			t.Fatal("no trend")
		}
		list, _, _ := strings.Cut(rest, "</ol>")
		return plain(list)
	}
	format := "02/01"
	if today.AddDate(0, 0, -6).Year() != today.Year() {
		format = "02/01/06" // the page adds the year when the period spans two
	}
	day := func(n int) string { return today.AddDate(0, 0, -n).Format(format) }
	got := trend(body)
	wantParts(t, got, "50 % "+day(2)+" n = 2 — "+day(1)+" aucune 100 % "+day(0)+" n = 2", "— "+day(6)+" aucune")
	wantParts(t, body, "<h2>Évolution par jour</h2>")
	if got := strings.Count(trend(a.get("/mesures/poids?periode=30j")), "aucune"); got != 28 {
		t.Error("30 days: empty days", got)
	}
	for _, period := range []string{"90j", "tout"} {
		wantParts(t, a.get("/mesures/poids?periode="+period), "<h2>Évolution par semaine</h2>", `<ol class="trend">`)
	}
	if body := a.get("/mesures/poids?periode=jour"); strings.Contains(body, "Évolution") || strings.Contains(body, `class="trend"`) {
		t.Error("today has no trend")
	}
}

const worstHeading = "Actions les plus mal pesées"

func TestWeightsWorstActions(t *testing.T) {
	t.Parallel()
	a := newWeightsApp(t)
	now := time.Now()
	a.add(5, "alpha", "go test", 3, 3, "appris", now) // always right: absent
	a.add(1, "alpha", "make once", 3, 4, "appris", now)
	a.add(2, "beta", "make <b>twice</b>", 3, 1, "appris", now)
	a.add(1, "beta", "make <b>twice</b>", 3, 3, "appris", now)
	a.add(1, "beta", "make <b>twice</b>", 3, 0, "appris", now)

	body := a.get("/mesures/poids")
	wantRows(t, rows(t, body, worstHeading),
		"Projet Action Évaluables Sous-est. Surest. % justes",
		"beta make &lt;b&gt;twice&lt;/b&gt; 3 0 2 33 %",
		"alpha make once 1 1 0 0 %")
	if strings.Contains(body, "<b>twice") {
		t.Error("command not escaped")
	}
	wantParts(t, body, `class="cmdline" id="cmd-poids-`, `aria-expanded="false"><code>make once</code></button>`, "Page 1 sur 1")
	// The text of a command only appears in this list.
	before, _, _ := strings.Cut(body, "<h2>"+worstHeading)
	if strings.Contains(before, "make") || strings.Contains(before, "go test") {
		t.Error("command text outside the list")
	}
	// The identifier of a row is stable and says nothing of the command.
	ids := regexp.MustCompile(`id="cmd-poids-([0-9a-f]{16})"`)
	first := ids.FindAllString(body, -1)
	if len(first) != 2 || first[0] == first[1] || strings.Join(first, " ") != strings.Join(ids.FindAllString(a.get("/mesures/poids"), -1), " ") {
		t.Error("identifiers", first)
	}
}

func TestWeightsNoMisweighedAction(t *testing.T) {
	t.Parallel()
	a := newWeightsApp(t)
	a.add(1, "alpha", "go test", 3, 3, "appris", time.Now())
	body := a.get("/mesures/poids")
	wantParts(t, body, "Aucune action mal pesée sur cette période.")
	if strings.Contains(body, "go test") || strings.Contains(body, `class="pager"`) {
		t.Error("no list expected")
	}
}

func TestWeightsWorstActionsPages(t *testing.T) {
	t.Parallel()
	a := newWeightsApp(t)
	for i := range 51 {
		a.add(1, "alpha", fmt.Sprintf("make target-%02d", i), 3, 1, "appris", time.Now())
	}
	first := a.get("/mesures/poids")
	wantParts(t, first, "Page 1 sur 2", "target-00", "target-49", `href="/mesures/poids?page=2&amp;periode=7j"`)
	for _, path := range []string{"/mesures/poids?page=2", "/mesures/poids?page=99"} {
		body := a.get(path)
		wantParts(t, body, "Page 2 sur 2", "target-50", `href="/mesures/poids?periode=7j"`)
		if strings.Contains(body, "target-49") {
			t.Error(path, "row of page 1")
		}
	}
}

func TestWeightsMaskTokens(t *testing.T) {
	t.Parallel()
	a := newWeightsApp(t)
	// The first token is the one of the subscription; the second has been replaced: the database no longer knows it.
	a.add(1, "alpha", "TOKEN=tok-perso-0123456789 make one", 3, 1, "appris", time.Now())
	a.add(1, "alpha", "CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-AbC_dEf-123 make two", 3, 1, "appris", time.Now())
	body := a.get("/mesures/poids")
	wantParts(t, body, "TOKEN="+store.Masque+" make one", "CLAUDE_CODE_OAUTH_TOKEN="+store.Masque+" make two")
	for _, secret := range []string{"tok-perso", "0123456789 make", "sk-ant-", "AbC_dEf"} {
		if strings.Contains(body, secret) {
			t.Error("token shown:", secret)
		}
	}
}

func TestWeightsLiveUpdateAndReadOnly(t *testing.T) {
	t.Parallel()
	a := newWeightsAppAt(t, fixedClock)
	for i := range 51 {
		a.add(1, "alpha", fmt.Sprintf("make target-%02d", i), 3, 1, "appris", fixedClock())
	}
	before, err := a.s.Changes()
	if err != nil {
		t.Fatal(err)
	}
	for _, period := range []string{"jour", "7j", "30j", "90j", "tout"} {
		path := "/mesures/poids?periode=" + period
		keepsView(t, a.h, path, path)
	}
	keepsView(t, a.h, "/mesures/poids?page=2&periode=30j", "/mesures/poids?page=2&periode=30j")
	keepsView(t, a.h, "/mesures/poids?page=99&periode=30j", "/mesures/poids?page=2&periode=30j")
	keepsView(t, a.h, "/mesures/poids", "/mesures/poids?periode=7j")
	keepsView(t, a.h, "/mesures/poids?periode=zzz&page=abc", "/mesures/poids?periode=7j")
	if after, _ := a.s.Changes(); after != before {
		t.Error("opening the tab wrote in the database:", before, after)
	}
}
