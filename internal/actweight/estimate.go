package actweight

import (
	"math"
	"slices"
)

// The settings of the estimate, chosen by replaying the recorded commands.
const (
	// neighbours is the number of closest measured pieces an estimate is read from.
	neighbours = 10
	// coverage is the share of the total score of the neighbours that the estimated weight must cover: the higher,
	// the more cautious. For a piece measured before, it is the share of its own latest measures.
	coverage = 0.70
	// window is the number of latest pieces of a program compared with: it bounds the cost of an estimate, which
	// would otherwise grow with the history.
	window = 2000
	// scoreFloor keeps the total score of pieces sharing no word above zero.
	scoreFloor = 1e-6
)

// index holds the measured pieces of a project, by program.
type index struct {
	programs map[string]*programPieces
	scores   []float64 // scratch of estimate
}

// programPieces holds the measured pieces of one program, from the oldest to the most recent.
type programPieces struct {
	weights  []int
	norms    []float64          // 1/√(number of words + 1): a long piece shares words more easily
	postings map[string][]int32 // word to the positions of the pieces holding it, in order
	texts    map[string][]int32 // piece to the positions of its own measures, in order
}

func newIndex() *index { return &index{programs: map[string]*programPieces{}} }

// add records a piece measured at a weight from 0 to MaxWeight.
func (x *index) add(piece string, weight int) {
	name := program(piece)
	p := x.programs[name]
	if p == nil {
		p = &programPieces{postings: map[string][]int32{}, texts: map[string][]int32{}}
		x.programs[name] = p
	}
	ws, pos := words(piece), int32(len(p.weights))
	for _, w := range ws {
		p.postings[w] = append(p.postings[w], pos)
	}
	p.weights = append(p.weights, weight)
	p.norms = append(p.norms, 1/math.Sqrt(float64(len(ws)+1)))
	p.texts[piece] = append(p.texts[piece], pos)
}

// seen reports whether this very piece has been measured.
func (x *index) seen(piece string) bool {
	p := x.programs[program(piece)]
	return p != nil && len(p.texts[piece]) > 0
}

// estimate returns the weight of a piece: the lowest one covering the share coverage of its own latest History
// measures or, if it has none, of the total score of the measured pieces of its program which look the most like it.
// A shared word counts more the rarer it is. Only the last window pieces of the program count. known is false if no
// piece of the program has been measured.
func (x *index) estimate(piece string) (weight int, known bool) {
	p := x.programs[program(piece)]
	if p == nil {
		return 0, false
	}
	first := max(0, len(p.weights)-window)
	// Other pieces must not outvote what this one has measured, however often they ran.
	own := p.texts[piece]
	from, _ := slices.BinarySearch(own, int32(first))
	if own = own[from:]; len(own) > 0 {
		var byWeight [MaxWeight + 1]float64
		for _, pos := range own[max(0, len(own)-History):] {
			byWeight[p.weights[pos]]++
		}
		return covering(byWeight), true
	}
	n := len(p.weights) - first
	x.scores = slices.Grow(x.scores[:0], n)[:n]
	clear(x.scores)
	for _, w := range words(piece) {
		positions := p.postings[w]
		from, _ := slices.BinarySearch(positions, int32(first))
		positions = positions[from:]
		if len(positions) == 0 {
			continue
		}
		rarity := math.Log(1 + float64(n)/float64(len(positions)))
		for _, pos := range positions {
			x.scores[int(pos)-first] += rarity * rarity
		}
	}
	// The best neighbours, from the highest score. Read from the most recent piece: at equal score, it stays ahead.
	type neighbour struct {
		score  float64
		weight int
	}
	var best [neighbours]neighbour
	kept := 0
	for i := n - 1; i >= 0; i-- {
		score := x.scores[i]*p.norms[first+i] + scoreFloor
		if kept == neighbours && score <= best[kept-1].score {
			continue
		}
		at := min(kept, neighbours-1)
		for ; at > 0 && best[at-1].score < score; at-- {
			best[at] = best[at-1]
		}
		best[at] = neighbour{score, p.weights[first+i]}
		kept = min(kept+1, neighbours)
	}
	var byWeight [MaxWeight + 1]float64
	for _, b := range best[:kept] {
		byWeight[b.weight] += b.score
	}
	return covering(byWeight), true
}

// covering returns the lowest weight which, with the lighter ones, covers the share coverage of the scores by weight.
func covering(byWeight [MaxWeight + 1]float64) int {
	total := 0.0
	for _, s := range byWeight {
		total += s
	}
	covered := 0.0
	for w, s := range byWeight {
		// The margin absorbs rounding: 7 equal scores out of 10 cover 70 %.
		if covered += s; covered >= total*(coverage-1e-9) {
			return w
		}
	}
	return MaxWeight
}
