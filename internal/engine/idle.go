package engine

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"newton/internal/quota"
	"newton/internal/store"
)

const (
	// IdleAfter is the idle wait in a row from which a run is reported.
	IdleAfter = 20 * time.Minute
	// idleMin is the time from which an awaited command without activity counts.
	idleMin = time.Minute
	// idlePoll is the interval between two readings of the CPU of the awaited commands.
	idlePoll = 5 * time.Second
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
	group      *quota.Group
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

// idleRun follows the idle wait of one run. Guarded by measurer.mu.
type idleRun struct {
	registered time.Time
	cmds       []*idleCmd
	reported   bool          // the event has been logged
	longest    time.Duration // longest wait in a row observed
	current    time.Duration // wait in a row at the last reading
	ongoing    bool          // the current wait is over the threshold
}

// IdleRun is a run that has waited without activity for at least IdleAfter.
type IdleRun struct {
	TicketID int64 // 0: project run
	// For is the current wait in a row when Ongoing, else the longest one observed.
	For     time.Duration
	Ongoing bool
}

// shown is the duration the pages display for a reported run.
func (t *idleRun) shown() time.Duration {
	if t.ongoing {
		return t.current
	}
	return t.longest
}

// runClock is the run clock at now: time since the run was registered, queue time deducted. Under m.mu.
func runClock(r measuredRun, now time.Time) time.Duration {
	return now.Sub(r.idle.registered) - r.wait.elapsed(now)
}

// idleStart follows a command the agent is waiting for, which has its own process group.
func (m *measurer) idleStart(r measuredRun, g *quota.Group) *idleCmd {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := &idleCmd{start: runClock(r, time.Now()), awaited: true, group: g}
	r.idle.cmds = append(r.idle.cmds, c)
	return c
}

// idleStop ends the wait of the agent for a command: end of its shell, or delay of the Bash call. The CPU is read one
// last time, so that an active command finished between two readings is not missed. No effect the second time.
func (m *measurer) idleStop(r measuredRun, c *idleCmd) {
	cpu, ok := c.group.CPU()
	m.mu.Lock()
	defer m.mu.Unlock()
	if !c.awaited {
		return
	}
	if ok {
		c.cpu, c.known = cpu, true
	}
	c.end, c.awaited = runClock(r, time.Now()), false
}

// idleLoop reads the CPU of the awaited commands until the service stops.
func (m *measurer) idleLoop(ctx context.Context) {
	for {
		m.mu.Lock()
		poll := m.idlePoll
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(poll):
			m.idleCheck()
		}
	}
}

// idleCheck reads the CPU outside m.mu, computes the idle wait of each run and logs those that reach the threshold.
func (m *measurer) idleCheck() {
	m.mu.Lock()
	var awaited []*idleCmd
	for _, r := range m.runs {
		for _, c := range r.idle.cmds {
			if c.awaited {
				awaited = append(awaited, c)
			}
		}
	}
	m.mu.Unlock()
	cpus := make([]time.Duration, len(awaited))
	read := make([]bool, len(awaited))
	for i, c := range awaited {
		cpus[i], read[i] = c.group.CPU()
	}

	var events []store.Event
	m.mu.Lock()
	for i, c := range awaited {
		if c.awaited && read[i] {
			c.cpu, c.known = cpus[i], true
		}
	}
	for _, r := range m.runs {
		t := r.idle
		before := t.shown()
		t.current = idleStreak(t.cmds, runClock(r, time.Now()), m.idleMin)
		ongoing := t.current >= m.idleAfter
		changed := ongoing != t.ongoing
		t.ongoing = ongoing
		t.longest = max(t.longest, t.current)
		// A new whole minute of the displayed duration changes what the pages show.
		changed = changed || t.shown()/time.Minute != before/time.Minute
		if ongoing && !t.reported {
			t.reported, changed = true, true
			// The text of the commands is never written: only the duration.
			events = append(events, store.Event{Kind: store.EventAttenteInactive, RunID: r.id,
				Message: fmt.Sprintf("L'agent attend depuis %d min sans activité", int(t.current.Minutes()))})
		}
		if changed && t.reported {
			m.version++
		}
	}
	m.mu.Unlock()
	for _, ev := range events {
		m.e.event(ev)
	}
}

// idleLocked lists the reported runs, by ticket. Under m.mu.
func (m *measurer) idleLocked() []IdleRun {
	var out []IdleRun
	for _, r := range m.runs {
		if t := r.idle; t.reported {
			out = append(out, IdleRun{TicketID: r.info.TicketID, For: t.shown(), Ongoing: t.ongoing})
		}
	}
	slices.SortFunc(out, func(a, b IdleRun) int { return cmp.Compare(a.TicketID, b.TicketID) })
	return out
}
