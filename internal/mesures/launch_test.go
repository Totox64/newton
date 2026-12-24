package mesures

import (
	"strings"
	"testing"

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

