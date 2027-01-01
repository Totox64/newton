package quota

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// eventField lit un compteur d'un fichier memory.events, 0 s'il est absent.
func eventField(events, name string) int {
	for _, line := range strings.Split(events, "\n") {
		if rest, ok := strings.CutPrefix(line, name+" "); ok {
			n, _ := strconv.Atoi(strings.TrimSpace(rest))
			return n
		}
	}
	return 0
}

// oomSample est un relevé des compteurs cumulatifs d'une exécution.
type oomSample struct {
	kills int  // oom_kill de la slice de l'exécution : processus tués, toutes causes
	below int  // oom du même fichier : un plafond posé sous l'exécution a été atteint
	own   int  // oom de memory.events.local de l'instance : notre plafond a été atteint
	local bool // ce dernier fichier est lisible
}

// oomTally attribue les processus tués d'une exécution, relevé après relevé, et ne retient que ceux dus au
// plafond de l'instance : ceux d'une instance imbriquée ont leur propre plafond, ils ne sont pas comptés.
type oomTally struct {
	last                 oomSample
	causeOwn, causeBelow int // hausses du dernier relevé où un plafond a été atteint
	total                int
}

// newOOMTally part d'une slice d'exécution neuve ; own est le compteur de l'instance à cet instant.
func newOOMTally(own int) *oomTally { return &oomTally{last: oomSample{own: own}} }

// add prend en compte un relevé. Une valeur plus basse que la dernière retenue est ignorée (fichier lu en pleine
// réécriture) : elle ne fait rien compter deux fois.
func (t *oomTally) add(s oomSample) {
	kills := max(0, s.kills-t.last.kills)
	own := max(0, s.own-t.last.own)
	below := max(0, s.below-t.last.below)
	t.last.kills += kills
	t.last.own += own
	t.last.below += below
	// La cause peut être vue un relevé avant l'arrêt : on la garde.
	if own > 0 || below > 0 {
		t.causeOwn, t.causeBelow = own, below
	}
	switch {
	case kills == 0:
	case !s.local: // rien ne permet de trancher : tout est compté
		t.total += kills
	case t.causeOwn == 0:
	case t.causeBelow == 0:
		t.total += kills
	default: // les deux plafonds dans la même fenêtre
		t.total += min(kills, t.causeOwn)
	}
}

// oomTracker suit une exécution de StartRun à FinishRun : une lecture unique à la fin ne dirait pas quel plafond a
// causé quel arrêt quand les deux ont été atteints.
type oomTracker struct {
	run, instance string // dossiers des slices de l'exécution et de l'instance
	tally         *oomTally
	stop, done    chan struct{}
}

// newOOMTracker prépare le suivi d'une exécution qui part de zéro, sans le lancer.
func newOOMTracker(run, instance string, own int) *oomTracker {
	return &oomTracker{run: run, instance: instance, tally: newOOMTally(own), stop: make(chan struct{}), done: make(chan struct{})}
}

// ownOOM lit le nombre de fois où le plafond posé sur la slice elle-même a été atteint.
func ownOOM(dir string) (int, bool) {
	b, err := os.ReadFile(filepath.Join(dir, "memory.events.local"))
	if err != nil {
		return 0, false
	}
	return eventField(string(b), "oom"), true
}

// sample lit les processus tués d'abord, les causes ensuite : la cause d'un arrêt déjà vu est ainsi visible.
func (t *oomTracker) sample() {
	read := func() string {
		b, _ := os.ReadFile(filepath.Join(t.run, "memory.events"))
		return string(b)
	}
	s := oomSample{kills: parseOOMKills(read())}
	s.own, s.local = ownOOM(t.instance)
	s.below = eventField(read(), "oom")
	t.tally.add(s)
}

func (t *oomTracker) follow() {
	defer close(t.done)
	tick := time.NewTicker(groupPoll)
	defer tick.Stop()
	for {
		select {
		case <-t.stop:
			return
		case <-tick.C:
			t.sample()
		}
	}
}

// halt arrête le suivi lancé par follow et attend sa fin.
func (t *oomTracker) halt() {
	close(t.stop)
	<-t.done
}

// KillTracker follows the processes of one command stopped by the memory cap of the instance, with the same rule as
// the count of a run.
type KillTracker struct{ t *oomTracker }

// TrackKills starts following the group of a command, which has had no stop yet. Stop ends the tracking.
func (g *Group) TrackKills() *KillTracker {
	own, _ := ownOOM(g.instance)
	t := newOOMTracker(g.dir, g.instance, own)
	go t.follow()
	return &KillTracker{t}
}

// Stop ends the tracking with a last reading, while the group still exists, and returns the number of processes
// stopped by the cap of the instance. It must be called once.
func (k *KillTracker) Stop() int {
	k.t.halt()
	k.t.sample()
	return k.t.tally.total
}
