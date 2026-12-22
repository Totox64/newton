package mesures

import (
	"math"
	"testing"

	"newton/internal/store"
)

// Critère 10 : après deux reprises, les vues executions et tokens totalisent les coûts propres.
func TestResumedSessionTotals(t *testing.T) {
	w := world{s: openStore(t)}
	w.p1, _ = w.s.CreateProject("p1", "u1", "main")
	w.s.CreateSubscription("a", "tok")
	tk, _ := w.s.CreateTicket(w.p1.ID, "bug", "t", "d")
	// Ce que le moteur enregistre quand le CLI rend les cumuls 0,60 $, 0,70 $ puis 1,00 $.
	for _, c := range []struct{ own, total float64 }{{0.6, 0.6}, {0.1, 0.7}, {0.3, 1.0}} {
		r, err := w.s.StartRun(tk.ID, 1, "analyste", "opus")
		if err != nil {
			t.Fatal(err)
		}
		if err := w.s.FinishRun(r.ID, "done", store.RunOutcome{SessionID: "s", CostUSD: c.own, SessionCostUSD: c.total}); err != nil {
			t.Fatal(err)
		}
	}
	out, errMsg, code := run(t, w, "executions", "--json")
	if code != 0 {
		t.Fatal(errMsg)
	}
	sum := 0.0
	for _, x := range decode(t, out).Executions {
		sum += x.CoutUSD
	}
	if math.Abs(sum-1.0) > 1e-9 {
		t.Fatal("executions :", sum)
	}
	out, errMsg, code = run(t, w, "tokens", "--json")
	if code != 0 {
		t.Fatal(errMsg)
	}
	if tot := decode(t, out).Totaux; tot == nil || math.Abs(tot.CoutUSD-1.0) > 1e-9 {
		t.Fatalf("tokens : %+v", tot)
	}
}
