package engine

import (
	"testing"
	"time"
)

func TestIdleStreak(t *testing.T) {
	const s, m = time.Second, time.Minute
	// done is a finished command, running one the agent is still waiting for. Both have a read CPU.
	done := func(start, end, cpu time.Duration) *idleCmd {
		return &idleCmd{start: start, end: end, cpu: cpu, known: true}
	}
	running := func(start, cpu time.Duration) *idleCmd {
		return &idleCmd{start: start, awaited: true, cpu: cpu, known: true}
	}
	var serial, parallel []*idleCmd
	for i := range 10 {
		serial = append(serial, done(time.Duration(i)*3*m, time.Duration(i)*3*m+2*m, 5*time.Millisecond))
		parallel = append(parallel, done(0, 10*m, 5*time.Millisecond))
	}
	for _, c := range []struct {
		name string
		cmds []*idleCmd
		now  time.Duration
		want time.Duration
	}{
		{"nothing", nil, m, 0},
		{"in a row, gaps not counted", serial, 30 * m, 20 * m},
		{"in parallel, counted once", parallel, 10 * m, 10 * m},
		{"partial overlap", []*idleCmd{done(0, 5*m, 0), done(3*m, 8*m, 0)}, 9 * m, 8 * m},
		{"still running", []*idleCmd{done(0, 5*m, 0), running(6*m, 0)}, 10 * m, 9 * m},
		{"short command does not reset", []*idleCmd{done(0, 5*m, 0), done(5*m, 5*m+s, 0), done(6*m, 8*m, 0)}, 8 * m, 7 * m},
		{"active command resets", []*idleCmd{done(0, 5*m, 0), done(5*m, 6*m, s), done(6*m, 8*m, 0)}, 8 * m, 2 * m},
		{"short active command resets", []*idleCmd{done(0, 5*m, 0), done(5*m, 5*m+2*s, 2*s)}, 9 * m, 0},
		{"active in parallel: zero while awaited", []*idleCmd{running(0, 0), running(2*m, 3*s)}, 10 * m, 0},
		{"idle beside active counts after its end", []*idleCmd{running(0, 0), done(2*m, 4*m, 3*s)}, 10 * m, 6 * m},
		{"under one minute", []*idleCmd{done(0, 59*s, 0), running(60*s, 0)}, 119 * s, 0},
		{"unknown CPU ignored", []*idleCmd{{start: 0, end: 5 * m}, {start: 5 * m, awaited: true}}, 9 * m, 0},
		{"unknown CPU does not reset", []*idleCmd{done(0, 5*m, 0), {start: 5 * m, end: 8 * m}}, 8 * m, 5 * m},
	} {
		if got := idleStreak(c.cmds, c.now, m); got != c.want {
			t.Errorf("%s : %s, voulu %s", c.name, got, c.want)
		}
	}
}
