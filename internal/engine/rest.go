package engine

import (
	"context"
	"time"

	"newton/internal/actweight"
	"newton/internal/quota"
)

// restPoll is the interval between two readings of what a command has left behind.
const restPoll = 5 * time.Second

// leaveBehind turns a command whose shell has ended, and whose group is still populated, into a rest: it keeps its
// points until the first reading. A command without weight gets a state of 0 point, so that its server is counted too.
// False when there is nothing to follow: the run is over, or the points of the command are already back.
func (m *measurer) leaveBehind(tok string, p pendingCmd) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.runs[p.run.mark]; !ok {
		return false
	}
	c := m.counted[tok]
	if c == nil {
		if p.state != nil {
			return false
		}
		c = &cmdState{mark: p.run.mark, info: p.run.info, command: p.command, since: time.Now()}
		m.counted[tok] = c
	}
	c.rest = true
	m.version++
	m.admitLocked() // it no longer holds back the queue as a foreground command
	return true
}

// followRest reads what the processes left behind by a command use, and gives the command the matching points, until
// its group is empty (gone is closed), its run ends or the service stops.
func (m *measurer) followRest(ctx context.Context, tok string, g *quota.Group, gone <-chan struct{}) {
	cpu, known := g.CPU()
	at := time.Now()
	for {
		m.mu.Lock()
		poll := m.restPoll
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-gone:
			m.release(tok)
			return
		case <-time.After(poll):
		}
		// Everything is read outside m.mu.
		var used *time.Duration
		var elapsed time.Duration
		if total, ok := g.CPU(); ok {
			now := time.Now()
			if known {
				d := total - cpu
				used, elapsed = &d, now.Sub(at)
			}
			cpu, known, at = total, true, now
		}
		var ram *int64
		if n, ok := g.RAM(); ok {
			ram = &n
		}
		// Not QuotaStatus, which asks Docker.
		share, err := Share(m.e.d.Store, QuotaState{Status: m.e.d.Quota.Status()})
		if err != nil {
			m.e.logErr("lecture de la part de machine", err)
			continue
		}
		if !m.weighRest(tok, actweight.RestPoints(ram, used, elapsed, share)) {
			return
		}
	}
}

// weighRest gives a rest its points of the moment and examines the queue again when they change. False when the rest is
// no longer counted.
func (m *measurer) weighRest(tok string, points int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.counted[tok]
	if c == nil {
		return false
	}
	if c.weight != points {
		c.weight = points
		m.version++
		m.admitLocked()
	}
	return true
}
