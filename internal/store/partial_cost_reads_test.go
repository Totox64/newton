package store

import (
	"testing"
	"time"
)

// Three runs of one agent with the three kinds of cost, and one of another agent with a known cost.
func TestReadsCountIncompleteCosts(t *testing.T) {
	s, tk, sub := partialFixture(t)
	add := func(agent string, o RunOutcome) {
		r, err := s.StartRun(tk, sub, agent, "opus")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.FinishRun(r.ID, "failed", o); err != nil {
			t.Fatal(err)
		}
	}
	add("testeur", RunOutcome{CostUSD: 0.5})
	add("testeur", RunOutcome{CostKind: CostUnknown})
	add("testeur", RunOutcome{CostUSD: 0.25, CostKind: CostMinimum})
	add("analyste", RunOutcome{CostUSD: 1})
	from, to := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	f := MesuresFilter{From: from, To: to, Limit: 10}

	for _, axis := range []string{AxisProject, AxisAgent, AxisModel, AxisSubscription} {
		rows, err := s.RunSummary(axis, from, to)
		if err != nil {
			t.Fatal(err)
		}
		if tot := SumRows(rows); tot.Runs != 4 || tot.CostUSD != 1.75 || tot.CostsUnknown != 1 || tot.CostsMinimum != 1 {
			t.Fatalf("%s: %+v", axis, tot)
		}
		if axis == AxisAgent {
			if a, b := rows[0], rows[1]; a.Key != "testeur" || a.CostsUnknown != 1 || a.CostsMinimum != 1 || b.CostsUnknown+b.CostsMinimum != 0 {
				t.Fatalf("%+v", rows)
			}
		}
	}

	kinds := []string{"", CostMinimum, CostUnknown, ""} // most recent first
	lines, _, err := s.AxisRuns(AxisProject, "1", from, to, 10, 0)
	if err != nil || len(lines) != 4 {
		t.Fatal(lines, err)
	}
	_, rows, _, err := s.MesuresRuns(f)
	if err != nil || len(rows) != 4 {
		t.Fatal(rows, err)
	}
	for i, k := range kinds {
		if lines[i].CostKind != k || rows[i].CostKind != k {
			t.Fatalf("%d: %q %q, want %q", i, lines[i].CostKind, rows[i].CostKind, k)
		}
	}

	tokens, err := s.MesuresTokenRows(f)
	if err != nil || len(tokens) != 2 {
		t.Fatal(tokens, err)
	}
	if a, x := tokens[0], tokens[1]; a.CostsUnknown+a.CostsMinimum != 0 || x.Runs != 3 || x.CostUSD != 0.75 || x.CostsUnknown != 1 || x.CostsMinimum != 1 {
		t.Fatalf("%+v", tokens)
	}
}
