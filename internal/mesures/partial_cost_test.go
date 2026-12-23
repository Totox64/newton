package mesures

import (
	"strings"
	"testing"

	"newton/internal/store"
)

// partial seeds: developer runs with a minimum (opus) cost and a known one, two tester runs of unknown cost.
func partial(t *testing.T) world {
	t.Helper()
	w := world{s: openStore(t)}
	w.p1, _ = w.s.CreateProject("p1", "u1", "main")
	w.s.CreateSubscription("a", "tok")
	tk, _ := w.s.CreateTicket(w.p1.ID, "bug", "t", "d")
	add := func(agent string, o store.RunOutcome) store.Run {
		r, err := w.s.StartRun(tk.ID, 1, agent, "opus")
		if err != nil {
			t.Fatal(err)
		}
		if err := w.s.FinishRun(r.ID, "done", o); err != nil {
			t.Fatal(err)
		}
		return r
	}
	w.r1 = add("developpeur", store.RunOutcome{CostUSD: 0.35, CostKind: store.CostMinimum})
	w.r2 = add("developpeur", store.RunOutcome{CostUSD: 1})
	w.r3 = add("testeur", store.RunOutcome{CostKind: store.CostUnknown})
	add("testeur", store.RunOutcome{CostKind: store.CostUnknown})
	return w
}

func TestAnswerRunsIncompleteCosts(t *testing.T) {
	w := partial(t)
	out, _, _ := run(t, w, "executions", "--json")
	for _, want := range []string{`"cout_usd":null`, `"cout_usd":0.35`, `"cout_minimum":true`, `"cout_usd":1,`} {
		if !strings.Contains(out, want) {
			t.Fatalf("%s absent : %s", want, out)
		}
	}
	if strings.Count(out, `"cout_usd":null`) != 2 || strings.Count(out, "cout_minimum") != 1 {
		t.Fatal(out)
	}
	decode(t, out)
	text, _, _ := run(t, w, "executions")
	for _, want := range []string{"cout_usd=inconnu arrets", "cout_usd=0.35 cout_minimum=oui arrets", "cout_usd=1 arrets"} {
		if !strings.Contains(text, want) {
			t.Fatalf("%s absent : %s", want, text)
		}
	}
}

func TestAnswerTokensIncompleteCosts(t *testing.T) {
	w := partial(t)
	text, _, _ := run(t, w, "tokens")
	for _, want := range []string{
		"total : ", "cout_usd=1.3500 couts_incomplets=3 retours",
		"developpeur : ", "cout_usd=1.3500 couts_incomplets=1 retours",
		"cout_usd=inconnu couts_incomplets=2 retours",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("%s absent : %s", want, text)
		}
	}
	out, _, _ := run(t, w, "tokens", "--json")
	r := decode(t, out)
	if r.Totaux.CoutsIncomplets != 3 || r.Totaux.CoutUSD != 1.35 || len(r.Groupes) != 2 ||
		!strings.Contains(out, `"cout_usd":null`) || strings.Count(out, `"cout_usd":null`) != 1 {
		t.Fatal(out)
	}
}

// Without an incomplete cost, nothing changes; a group without any run keeps a cost of 0.
func TestAnswerCompleteCostsUnchanged(t *testing.T) {
	w := seed(t)
	for _, args := range [][]string{{"executions"}, {"executions", "--json"}, {"tokens"}, {"tokens", "--json"}} {
		out, _, _ := run(t, w, args...)
		for _, bad := range []string{"cout_minimum", "couts_incomplets", "cout_usd=inconnu", `"cout_usd":null`} {
			if strings.Contains(out, bad) {
				t.Fatalf("%v : %s", args, out)
			}
		}
	}
}
