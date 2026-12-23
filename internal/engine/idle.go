package engine

import (
	"cmp"
	"slices"
	"time"
)

const (
	// idleCPU is the CPU time from which a command is active: it resets the idle wait.
	idleCPU = time.Second
)

// idleCmd is a command the agent waits or waited for. Times are on the run clock: time since the run was registered,
// queue time deducted.
type idleCmd struct {
	start, end time.Duration // end is set once the command is no longer awaited
	awaited    bool
	cpu        time.Duration
	known      bool // the CPU has been read
}

// idleStreak returns how long the agent has been waiting in a row without activity at now: the time covered by idle
// commands (awaited at least minDur, CPU read and under idleCPU) since the last moment an active command was awaited.
// Commands running together count once; gaps neither count nor reset.
func idleStreak(cmds []*idleCmd, now, minDur time.Duration) time.Duration {
	until := func(c *idleCmd) time.Duration {
		if c.awaited {
			return now
		}
		return c.end
	}
	var reset time.Duration
	var idle []*idleCmd
	for _, c := range cmds {
		switch {
		case !c.known:
		case c.cpu >= idleCPU:
			reset = max(reset, until(c))
		case until(c)-c.start >= minDur:
			idle = append(idle, c)
		}
	}
	slices.SortFunc(idle, func(a, b *idleCmd) int { return cmp.Compare(a.start, b.start) })
	total, covered := time.Duration(0), reset
	for _, c := range idle {
		if end := until(c); end > covered {
			total += end - max(c.start, covered)
			covered = end
		}
	}
	return total
}
