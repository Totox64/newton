package workflow

import (
	"slices"
	"testing"
)

func seqs(q []Cmd) (out []int64) {
	for _, c := range q {
		out = append(out, c.Seq)
	}
	return out
}

func TestPrioCommandsGoFirst(t *testing.T) {
	q := []Cmd{
		{Seq: 1, Weight: 1, Scout: true},
		{Seq: 2, Weight: 1, Step: "recette", ProjectID: 1},
		{Seq: 3, Weight: 1, Step: "backlog", ProjectID: 2, Position: 9, Prio: true},
		{Seq: 4, Weight: 1, Step: "revue", ProjectID: 2, Prio: true},
	}
	// Project 2 has just been served: it does not matter against non PRIO commands.
	if got := seqs(Order(q, map[int64]int64{2: 10})); !slices.Equal(got, []int64{4, 3, 1, 2}) {
		t.Fatal(got)
	}
}

func TestPrioAdmission(t *testing.T) {
	cases := []struct {
		name string
		used int
		q    []Cmd
		want []int64
	}{
		{"a PRIO that fits passes a protected command", 7,
			[]Cmd{{Seq: 1, Weight: 5, Protected: true}, {Seq: 2, Weight: 3, Prio: true}}, []int64{2}},
		{"a PRIO that does not fit holds the others at once", 7,
			[]Cmd{{Seq: 1, Weight: 2}, {Seq: 2, Weight: 5, Prio: true}}, nil},
		{"a small PRIO passes a big PRIO", 7,
			[]Cmd{{Seq: 1, Weight: 5, Prio: true}, {Seq: 2, Weight: 2, Prio: true, Position: 1}, {Seq: 3, Weight: 1}}, []int64{2}},
		{"unless the big PRIO is protected", 7,
			[]Cmd{{Seq: 1, Weight: 5, Prio: true, Protected: true}, {Seq: 2, Weight: 2, Prio: true, Position: 1}}, nil},
		{"an unweighed command always passes", 7,
			[]Cmd{{Seq: 1, Weight: 5, Prio: true}, {Seq: 2, Weight: 0}}, []int64{2}},
	}
	for _, c := range cases {
		if got := seqs(Admit(c.q, c.used, nil)); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
