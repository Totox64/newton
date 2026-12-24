package mesures

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
)

type launchWorld struct {
	world
	runs map[string]store.Run
}

// seedLaunches adds, to the runs of seed (of unknown cause, and a scout), runs of known causes and motives.
func seedLaunches(t *testing.T) launchWorld {
	t.Helper()
	w := launchWorld{world: seed(t), runs: map[string]store.Run{}}
	tk, _ := w.s.CreateTicket(w.p1.ID, "bug", "t", "d")
	add := func(name, agent, cause, motive string, o store.RunOutcome) {
		w.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Cause, x.Motive = cause, motive })
		r, err := w.s.StartRun(tk.ID, 1, agent, "opus")
		if err != nil {
			t.Fatal(err)
		}
		w.s.FinishRun(r.ID, "done", o)
		w.runs[name] = r
	}
	add("conflit", "developpeur", store.CauseConflict, store.MotiveNormal, store.RunOutcome{InputTokens: 1000, OutputTokens: 1, CacheReadTokens: 2, CacheCreationTokens: 3, CostUSD: 4})
	add("question", "developpeur", store.CauseConflict, store.MotiveQuestion, store.RunOutcome{CostUSD: 1, CostKind: store.CostMinimum})
	add("revue", "relecteur", store.CauseConflict, store.MotiveNormal, store.RunOutcome{CostKind: store.CostUnknown})
	add("ci", "developpeur", store.CauseCI, store.MotiveRetry, store.RunOutcome{CostUSD: 0.5})
	// Returns of every origin, with and without a run; restarts attached to a run or not.
	w.s.AddReturn(tk.ID, store.ReturnConflit, 0)
	w.s.AddReturn(tk.ID, store.ReturnUtilisateur, 0)
	w.s.AddReturn(tk.ID, store.ReturnTesteur, w.runs["conflit"].ID)
	w.s.AddEvent(store.Event{Kind: store.EventRelance, Message: "m", RunID: w.runs["ci"].ID})
	w.s.AddEvent(store.Event{Kind: store.EventRelance, Message: "m", ProjectID: w.p1.ID})
	return w
}

func groups(t *testing.T, w launchWorld, args ...string) (map[string]TokenGroup, Report) {
	t.Helper()
	out, errMsg, code := run(t, w.world, append([]string{"tokens", "--json"}, args...)...)
	if code != 0 {
		t.Fatal(code, errMsg)
	}
	r := decode(t, out)
	m := map[string]TokenGroup{}
	for _, g := range r.Groupes {
		m[g.Cle] = g
	}
	return m, r
}

// sums adds up what every group holds: it must be the total.
func sums(g ...TokenGroup) string {
	var s TokenGroup
	for _, x := range g {
		s.Executions, s.Entree, s.Sortie = s.Executions+x.Executions, s.Entree+x.Entree, s.Sortie+x.Sortie
		s.CacheLu, s.CacheCree = s.CacheLu+x.CacheLu, s.CacheCree+x.CacheCree
		s.CoutUSD, s.CoutsIncomplets = s.CoutUSD+x.CoutUSD, s.CoutsIncomplets+x.CoutsIncomplets
		s.Retours, s.Relances = s.Retours+x.Retours, s.Relances+x.Relances
	}
	return fmt.Sprint(s.Executions, s.Entree, s.Sortie, s.CacheLu, s.CacheCree, s.CoutUSD, s.CoutsIncomplets, s.Retours, s.Relances)
}

func values(m map[string]TokenGroup) (out []TokenGroup) {
	for _, g := range m {
		out = append(out, g)
	}
	return out
}

func TestAnswerExecutionsGiveTheLaunch(t *testing.T) {
	w := seedLaunches(t)
	want := map[int64]string{w.r1.ID: "inconnue inconnu", w.sc.ID: "hors ticket normal", w.runs["conflit"].ID: "conflit normal",
		w.runs["question"].ID: "conflit question", w.runs["revue"].ID: "conflit normal", w.runs["ci"].ID: "ci relance"}
	out, _, _ := run(t, w.world, "executions", "--json")
	r := decode(t, out)
	seen := 0
	for _, x := range r.Executions {
		if w, ok := want[x.ID]; ok {
			seen++
			if x.Cause+" "+x.Motif != w {
				t.Errorf("%d : %q %q, attendu %q", x.ID, x.Cause, x.Motif, w)
			}
		}
	}
	// Both JSON shapes, with a known and with an unknown cost, carry the two fields.
	if seen != len(want) || strings.Count(out, `"cause":`) != len(r.Executions) || strings.Count(out, `"motif":`) != len(r.Executions) ||
		!strings.Contains(out, `"cout_usd":null`) {
		t.Fatal(seen, out)
	}
	text, _, _ := run(t, w.world, "executions")
	lines := 0
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, "execution ") {
			lines++
			if !strings.Contains(l, " cause=") || !strings.Contains(l, " motif=") {
				t.Error(l)
			}
		}
	}
	if lines != len(r.Executions) || !strings.Contains(text, "cause=ci motif=relance") || !strings.Contains(text, "cause=hors ticket motif=normal") {
		t.Fatal(text)
	}
}

func TestAnswerTokensByCause(t *testing.T) {
	w := seedLaunches(t)
	m, r := groups(t, w, "--par", "cause")
	if r.Par != "cause" || len(m) != 8 {
		t.Fatalf("%d %+v", len(m), r.Groupes)
	}
	c := m["conflit"]
	if c.Executions != 3 || c.Entree != 1000 || c.Sortie != 1 || c.CacheLu != 2 || c.CacheCree != 3 || c.CoutUSD != 5 ||
		c.CoutsIncomplets != 2 || c.PartCache == nil || c.Retours != 1 || c.ParOrigine["conflit"] != 1 {
		t.Fatalf("%+v", c)
	}
	// Runs of unknown cause, among them those recorded before causes.
	if m["inconnue"].Executions != 3 || m["hors ticket"].Executions != 1 || m["ci"].Executions != 1 {
		t.Fatalf("%+v", r.Groupes)
	}
	// Each return goes to the group of its origin, with or without a run: none is « hors exécution ».
	for _, origin := range []string{"conflit", "ci", "utilisateur", "relecteur", "testeur"} {
		if g := m[origin]; g.Retours != 1 || g.ParOrigine[origin] != 1 {
			t.Errorf("%s : %+v", origin, g)
		}
	}
	// A restart follows the cause of its run; without one it stays « hors exécution ».
	if m["ci"].Relances != 1 || m["inconnue"].Relances != 1 || m[noRun].Relances != 1 || m[noRun].Retours != 0 || m[noRun].Executions != 0 {
		t.Fatalf("%+v", r.Groupes)
	}
	if got, want := sums(values(m)...), sums(*r.Totaux); got != want {
		t.Fatal(got, want)
	}
	// The total is that of the other groupings.
	if _, agent := groups(t, w); sums(*agent.Totaux) != sums(*r.Totaux) {
		t.Fatal(sums(*agent.Totaux), sums(*r.Totaux))
	}
	text, _, _ := run(t, w.world, "tokens", "--par", "cause")
	if !strings.Contains(text, "par cause") || !strings.Contains(text, "\nconflit : executions=3 ") || !strings.Contains(text, "couts_incomplets=2") {
		t.Fatal(text)
	}
}

func TestAnswerTokensByMotive(t *testing.T) {
	w := seedLaunches(t)
	m, r := groups(t, w, "--par", "motif")
	// seed: three runs of unknown motive; its scout and the normal runs.
	if r.Par != "motif" || m["normal"].Executions != 3 || m["question"].Executions != 1 || m["relance"].Executions != 1 || m["inconnu"].Executions != 3 {
		t.Fatalf("%+v", r.Groupes)
	}
	if m["question"].CoutUSD != 1 || m["question"].CoutsIncomplets != 1 || m["relance"].Relances != 1 ||
		m["normal"].ParOrigine["testeur"] != 1 || m[noRun].Retours != 3 || m[noRun].Relances != 1 {
		t.Fatalf("%+v", r.Groupes)
	}
	if got, want := sums(values(m)...), sums(*r.Totaux); got != want {
		t.Fatal(got, want)
	}
}

// The new groupings take the same options as the others.
func TestAnswerTokensByLaunchOptions(t *testing.T) {
	w := seedLaunches(t)
	for _, by := range []string{"cause", "motif"} {
		p2, _ := groups(t, w, "--par", by, "--projet", fmt.Sprint(w.p2.ID))
		if got := sums(values(p2)...); got != sums(p2[map[string]string{"cause": "inconnue", "motif": "inconnu"}[by]], p2[noRun], p2["ci"]) ||
			p2[map[string]string{"cause": "inconnue", "motif": "inconnu"}[by]].Executions != 1 {
			t.Fatalf("%s : %+v", by, p2)
		}
		if m, _ := groups(t, w, "--par", by, "--agent", "relecteur"); sums(values(m)...)[0] != '2' {
			t.Fatalf("%s : %+v", by, m)
		}
		if _, r := groups(t, w, "--par", by, "--jusqu-a", "1h"); !r.Vide {
			t.Fatalf("%s : %+v", by, r)
		}
		if _, r := groups(t, w, "--par", by, "--depuis", "1h"); r.Vide {
			t.Fatalf("%s : %+v", by, r)
		}
		if _, r := groups(t, w, "--par", by, "--limite", "1"); len(r.Groupes) != 1 || !r.Tronque || r.Omises != r.Total-1 || r.Totaux.Executions != 8 {
			t.Fatalf("%s : %+v", by, r)
		}
	}
	_, errMsg, code := run(t, w.world, "tokens", "--par", "x")
	if code != CodeUsage || !strings.Contains(errMsg, "cause") || !strings.Contains(errMsg, "motif") {
		t.Fatal(code, errMsg)
	}
}

func TestAnswerHelpDescribesTheLaunch(t *testing.T) {
	out, _, code := Answer(nil, []string{"--aide"}, Caller{}, time.Now())
	if code != 0 || !strings.Contains(out, "--par agent|etape|modele|projet|cause|motif") {
		t.Fatal(out)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "  executions") && strings.Contains(line, "cause") && strings.Contains(line, "motif") {
			return
		}
	}
	t.Fatal("la vue executions ne dit pas qu'elle donne la cause et le motif :\n" + out)
}
