package actweight

import (
	"fmt"
	"testing"
)

func expect(t *testing.T, x *index, piece string, weight int, known bool) {
	t.Helper()
	if w, ok := x.estimate(piece); w != weight || ok != known {
		t.Errorf("%q: %d %v, want %d %v", piece, w, ok, weight, known)
	}
}

func TestEstimateCanBeZero(t *testing.T) {
	x := newIndex()
	x.add("go vet ./a", 0)
	expect(t, x, "go vet ./b", 0, true)
}

// Two texts of the same program get the weight of the pieces they look like.
func TestEstimateByResemblance(t *testing.T) {
	x := newIndex()
	for i := range 10 {
		x.add(fmt.Sprintf("python3 scripts/format.py file%d", i), 0)
		x.add(fmt.Sprintf("python3 bench/train.py --epochs %d", i), 5)
	}
	expect(t, x, "python3 scripts/format.py other", 0, true)
	expect(t, x, "python3 bench/train.py --epochs 99", 5, true)
}

func TestEstimateUnknownProgram(t *testing.T) {
	x := newIndex()
	expect(t, x, "go test", 0, false)
	x.add("go test", 2)
	expect(t, x, "make test", 0, false)
	// The program is the base name of the first word, assignments skipped.
	expect(t, x, "A=1 /usr/bin/go build", 2, true)
}

// The estimate is the lowest weight covering 70 % of the score of the neighbours.
func TestEstimateCoverage(t *testing.T) {
	for _, c := range []struct{ light, heavy, want int }{{7, 3, 0}, {6, 4, 5}, {10, 0, 0}} {
		x := newIndex()
		for i := range c.light + c.heavy {
			w := 0
			if i >= c.light {
				w = 5
			}
			x.add(fmt.Sprintf("make t%d", i), w)
		}
		expect(t, x, "make other", c.want, true)
	}
}

// At equal score, the most recent pieces are kept.
func TestEstimateTieKeepsTheMostRecent(t *testing.T) {
	x := newIndex()
	for i := range neighbours {
		x.add(fmt.Sprintf("make old%d", i), 5)
	}
	for i := range neighbours {
		x.add(fmt.Sprintf("make new%d", i), 1)
	}
	expect(t, x, "make other", 1, true)
}

// Only the last window pieces of a program are compared.
func TestEstimateWindow(t *testing.T) {
	x := newIndex()
	x.add("make heavy target", 5)
	for range window - 1 {
		x.add("make x", 1)
	}
	expect(t, x, "make heavy target", 5, true)
	x.add("make x", 1)
	expect(t, x, "make heavy target", 1, true)
}

func TestIndexSeen(t *testing.T) {
	x := newIndex()
	x.add("make a", 1)
	if !x.seen("make a") || x.seen("make b") || x.seen("go a") {
		t.Error("seen")
	}
}

// A piece measured before is estimated from its own latest measures, whatever the other pieces of its program.
func TestEstimateMeasuredPieceUsesItsOwnMeasures(t *testing.T) {
	x := newIndex()
	x.add("make fmt", 0)
	for range neighbours {
		x.add("make test", 5)
	}
	expect(t, x, "make fmt", 0, true)
	// Its own measures are covered at 70 % too, over the last History ones.
	for range History {
		x.add("make fmt", 2)
	}
	for range History * 3 / 10 {
		x.add("make fmt", 4)
	}
	expect(t, x, "make fmt", 2, true)
	x.add("make fmt", 4)
	expect(t, x, "make fmt", 4, true)
}
