package web_test

import (
	"net/url"
	"strings"
	"testing"

	"newton/internal/engine"
	"newton/internal/quota"
	"newton/internal/store"
)

func (f *fakeEngine) SetShare(cpu, mem int) error { return f.log("SetShare %d %d", cpu, mem) }
func (f *fakeEngine) SetMaxAgents(n int) error    { return f.log("SetMaxAgents %d", n) }
func (f *fakeEngine) QuotaStatus() engine.QuotaState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.qs
}

func (f *fakeEngine) Sched() engine.SchedState {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := f.sched
	if st.MaxAgents == 0 { // un état vide vaut le réglage par défaut, sinon tout ticket prêt paraîtrait retenu
		st.MaxAgents = store.DefaultMaxAgents
	}
	return st
}

// capped : une machine de 8 cœurs et 16 Go où le plafond est posable.
func capped() engine.QuotaState {
	return engine.QuotaState{Status: quota.Status{Applied: true, NCPU: 8, MemTotal: 16 << 30}}
}

func storeOutcome(kills int, msg string) store.RunOutcome {
	return store.RunOutcome{OOMKills: kills, Error: msg}
}

// Critères 1 et 2 : sans réglage, 50 et 50 ; chaque pourcentage est traduit en cœurs et en Go ; le texte dit que
// le changement s'applique tout de suite, exécutions en cours comprises.
func TestMachineSectionDefaults(t *testing.T) {
	t.Parallel()
	h, _, fe, _ := app(t)
	fe.qs = capped()
	body := main(t, do(h, "GET", "/reglages", nil).Body.String())
	for _, want := range []string{"Part de machine", `name="cpu"`, `name="ram"`, `value="50"`, "= 4 cœurs sur 8", "= 8 Go sur 16 Go",
		"tout de suite", "exécutions en cours comprises", "plafond appliqué", `min="10"`, `max="90"`, "partagé"} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %q", want)
		}
	}
	if strings.Count(body, `value="50"`) < 2 {
		t.Error("50 et 50 attendus")
	}
	if strings.Contains(body, "plafond non appliqué") || strings.Contains(body, "conteneurs non plafonnés") {
		t.Error("avertissement à tort")
	}
	if i, j := strings.Index(body, `id="part-de-machine"`), strings.Index(body, `id="docker"`); i < 0 || j < 0 || i > j {
		t.Errorf("la section doit précéder Docker réservé (%d, %d)", i, j)
	}
}

// Le réglage enregistré est celui qui s'affiche.
func TestMachineSectionShowsSavedShare(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	fe.qs = capped()
	s.SetMachineShare(30, 40)
	body := main(t, do(h, "GET", "/reglages", nil).Body.String())
	if !strings.Contains(body, `value="30"`) || !strings.Contains(body, `value="40"`) || !strings.Contains(body, "= 2,4 cœurs sur 8") || !strings.Contains(body, "= 6,4 Go sur 16 Go") {
		t.Fatal(body)
	}
}

// Critère 3 : hors de 10–90, non entier ou vide : refusé avec un message clair ; le réglage précédent reste, la base
// est inchangée et le moteur n'est pas appelé.
func TestMachineShareRefused(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ cpu, ram, field string }{
		{"9", "50", "cpu"}, {"91", "50", "cpu"}, {"50.5", "50", "cpu"}, {"", "50", "cpu"},
		{"50", "9", "ram"}, {"50", "91", "ram"}, {"50", "50.5", "ram"}, {"50", "", "ram"}, {"abc", "50", "cpu"},
	} {
		h, s, fe, _ := app(t)
		fe.qs = capped()
		s.SetMachineShare(30, 40)
		fe.reset()
		rec := do(h, "POST", "/reglages/part-machine", url.Values{"cpu": {c.cpu}, "ram": {c.ram}})
		body := rec.Body.String()
		if rec.Code != 422 || !strings.Contains(body, `aria-invalid="true"`) || !strings.Contains(body, "10 à 90") ||
			!strings.Contains(body, "Le réglage précédent (CPU 30 %, RAM 40 %) reste en place") {
			t.Errorf("%+v : %d %s", c, rec.Code, body)
		}
		if cpu, mem, _ := s.MachineShare(); cpu != 30 || mem != 40 {
			t.Errorf("%+v : base modifiée %d %d", c, cpu, mem)
		}
		for _, call := range fe.got() {
			if strings.HasPrefix(call, "SetShare") {
				t.Errorf("%+v : appliqué malgré le refus", c)
			}
		}
	}
}

// Une valeur valide est enregistrée et appliquée tout de suite ; la confirmation donne les valeurs concrètes.
func TestMachineShareSavedAndApplied(t *testing.T) {
	t.Parallel()
	h, _, fe, _ := app(t)
	fe.qs = capped()
	rec := do(h, "POST", "/reglages/part-machine", url.Values{"cpu": {"30"}, "ram": {" 40 "}})
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "Enregistré : CPU 30 % (2,4 cœurs), RAM 40 % (6,4 Go)") ||
		!strings.Contains(body, "Appliqué tout de suite, y compris aux exécutions en cours") {
		t.Fatal(rec.Code, body)
	}
	if got := fe.got(); len(got) == 0 || got[len(got)-1] != "SetShare 30 40" {
		t.Fatalf("%v", got)
	}
}

// Critère 21 : sans plafond posable, la section le dit avec la raison ; le réglage reste modifiable et enregistré.
func TestMachineSectionNotApplied(t *testing.T) {
	t.Parallel()
	h, _, fe, _ := app(t)
	fe.qs = engine.QuotaState{Status: quota.Status{Reason: "systemd utilisateur absent", NCPU: 8, MemTotal: 16 << 30}}
	body := main(t, do(h, "GET", "/reglages", nil).Body.String())
	for _, want := range []string{"plafond non appliqué", "systemd utilisateur absent", "sans plafond", `name="cpu"`, "= 4 cœurs sur 8"} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %q", want)
		}
	}
	if strings.Contains(body, "plafond appliqué") {
		t.Error("plafond annoncé appliqué")
	}
	rec := do(h, "POST", "/reglages/part-machine", url.Values{"cpu": {"20"}, "ram": {"20"}})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "pas appliqué") {
		t.Fatal(rec.Code, rec.Body.String())
	}
}

// Critère 22 : une erreur de systemd est visible, avec l'exécution concernée.
func TestMachineSectionShowsSystemdError(t *testing.T) {
	t.Parallel()
	h, _, fe, _ := app(t)
	fe.qs = capped()
	fe.qs.LastErr, fe.qs.LastErrRun = "démarrage de la slice x : Access denied", 14
	body := main(t, do(h, "GET", "/reglages", nil).Body.String())
	for _, want := range []string{"plafond impossible à poser", "exécution n° 14", "sans plafond", "Access denied"} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %q", want)
		}
	}
}

// Docker réservé : plafonné, ou bandeau avec la commande à relancer.
func TestMachineDockerStates(t *testing.T) {
	t.Parallel()
	h, _, fe, _ := app(t)
	fe.qs = capped()
	fe.qs.DockerPresent, fe.qs.DockerCapped = true, true
	body := main(t, do(h, "GET", "/reglages", nil).Body.String())
	if !strings.Contains(body, "Docker plafonné") || strings.Contains(body, "conteneurs non plafonnés") {
		t.Error("Docker plafonné attendu")
	}
	fe.qs.DockerCapped, fe.qs.DockerWhy = false, "le Docker réservé a le pilote cgroup « cgroupfs » au lieu de « systemd »"
	body = main(t, do(h, "GET", "/reglages", nil).Body.String())
	for _, want := range []string{"conteneurs non plafonnés", "systemctl --user restart newton-docker", "native.cgroupdriver=systemd", "README", "cgroupfs"} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %q", want)
		}
	}
	if strings.Contains(body, "Docker plafonné") {
		t.Error("Docker annoncé plafonné")
	}
}

// Critères 16 et 19 : le badge « mémoire ×N » n'apparaît que s'il y a eu des arrêts forcés.
func TestRunLineShowsMemoryKills(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	sub, _ := s.AddSubscription("perso", "tok", day(300))
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "feature", "t", "d")
	a, _ := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	s.FinishRun(a.ID, "done", storeOutcome(0, ""))
	b, _ := s.StartRun(tk.ID, sub.ID, "designer", "opus")
	s.FinishRun(b.ID, "done", storeOutcome(2, ""))
	c, _ := s.StartRun(tk.ID, sub.ID, "architecte", "opus")
	s.FinishRun(c.ID, "failed", storeOutcome(1, "CLI tué : plafond mémoire atteint (RAM 50 % = 7,8 Go)"))
	body := main(t, do(h, "GET", "/tickets/1/journal", nil).Body.String())
	if n := strings.Count(body, "badge stopf"); n != 2 {
		t.Fatalf("%d badges : %s", n, body)
	}
	for _, want := range []string{"mémoire ×2", "mémoire ×1", "processus tués par le plafond mémoire", "CLI tué : plafond mémoire atteint (RAM 50 % = 7,8 Go)"} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %q", want)
		}
	}
}

// Critère 8 : le champ, sa valeur et ses bornes sont à côté de la part de machine.
func TestAgentLimitShownInSettings(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	for _, want := range []string{"5", "12"} {
		if want == "12" {
			s.SetMaxAgents(12)
		}
		raw := do(h, "GET", "/reglages", nil).Body.String()
		for _, w := range []string{`<section id="agents">`, `action="/reglages/agents"`,
			`name="agents" type="number" min="1" max="20" step="1" required value="` + want + `"`, "(1 à 20)"} {
			if !strings.Contains(raw, w) {
				t.Errorf("manque %q", w)
			}
		}
		if strings.Index(raw, `id="part-de-machine"`) > strings.Index(raw, `<section id="agents">`) {
			t.Error("la section doit suivre la part de machine")
		}
	}
	body := page(h, "/reglages")
	if strings.Contains(body, "1 point par agent") || !strings.Contains(body, "réservés aux commandes") {
		t.Error("aide des points")
	}
}

// Critère 9 : une valeur valide est transmise au moteur et confirmée.
func TestAgentLimitSaved(t *testing.T) {
	t.Parallel()
	h, _, fe, _ := app(t)
	rec := do(h, "POST", "/reglages/agents", url.Values{"agents": {" 8 "}})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Enregistré : 8 agents en même temps. Appliqué tout de suite.") {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if got := fe.got(); len(got) == 0 || got[len(got)-1] != "SetMaxAgents 8" {
		t.Fatalf("%v", got)
	}
}

// Critère 10 : hors bornes, non entière ou vide, la valeur est refusée et l'ancienne conservée.
func TestAgentLimitRefused(t *testing.T) {
	t.Parallel()
	for _, in := range []string{"", "0", "25", "2.5", "abc"} {
		h, s, fe, _ := app(t)
		s.SetMaxAgents(7)
		fe.reset()
		rec := do(h, "POST", "/reglages/agents", url.Values{"agents": {in}})
		raw := rec.Body.String()
		for _, want := range []string{`value="` + in + `" inputmode="numeric" aria-invalid="true" aria-describedby="agents-err"`,
			`id="agents-err">un nombre entier de 1 à 20 est attendu`,
			"Nombre d&#39;agents refusé : un nombre entier de 1 à 20 est attendu. Le réglage précédent (7) reste en place."} {
			if !strings.Contains(raw, want) {
				t.Errorf("%q : manque %q", in, want)
			}
		}
		if rec.Code != 422 {
			t.Errorf("%q : %d", in, rec.Code)
		}
		for _, call := range fe.got() {
			if strings.HasPrefix(call, "SetMaxAgents") {
				t.Errorf("%q : appliqué malgré le refus", in)
			}
		}
		if n, _ := s.MaxAgents(); n != 7 {
			t.Errorf("%q : base modifiée %d", in, n)
		}
	}
}
