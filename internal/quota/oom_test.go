package quota

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestEventField(t *testing.T) {
	events := "low 0\nmax 12\noom 3\noom_kill 2\noom_group_kill 7\n"
	for name, want := range map[string]int{"oom": 3, "oom_kill": 2, "absent": 0} {
		if got := eventField(events, name); got != want {
			t.Fatalf("%s = %d, attendu %d", name, got, want)
		}
	}
}

// reading est un relevé avec memory.events.local lisible : processus tués, plafonds atteints sous l'exécution,
// plafond de l'instance atteint.
func reading(kills, below, own int) oomSample {
	return oomSample{kills: kills, below: below, own: own, local: true}
}

func TestOOMTally(t *testing.T) {
	for _, c := range []struct {
		name     string
		base     int // oom local de l'instance au départ de l'exécution
		readings []oomSample
		want     int
	}{
		{"imbriqué seul", 0, []oomSample{reading(1, 3, 0)}, 0},
		{"notre plafond seul", 0, []oomSample{reading(2, 0, 3)}, 2},
		{"déjà atteint avant le départ", 5, []oomSample{reading(1, 3, 5)}, 0},
		{"imbriqué puis le nôtre", 0, []oomSample{reading(1, 3, 0), reading(2, 3, 2)}, 1},
		{"le nôtre puis imbriqué", 0, []oomSample{reading(1, 0, 2), reading(2, 3, 2)}, 1},
		{"notre cause vue un relevé avant l'arrêt", 0, []oomSample{reading(0, 0, 2), reading(1, 0, 2)}, 1},
		{"cause imbriquée vue un relevé avant l'arrêt", 0, []oomSample{reading(0, 3, 0), reading(1, 3, 0)}, 0},
		{"les deux dans la même fenêtre", 0, []oomSample{reading(3, 4, 1)}, 1},
		{"les deux, plus de causes que d'arrêts", 0, []oomSample{reading(1, 4, 6)}, 1},
		{"notre plafond sans arrêt dans cette exécution", 0, []oomSample{reading(0, 0, 3)}, 0},
		{"voisine tuée puis arrêt imbriqué ici", 0, []oomSample{reading(0, 0, 3), reading(1, 3, 3)}, 0},
		{"fichier local illisible", 0, []oomSample{{kills: 2, below: 2}}, 2},
		{"valeur qui baisse puis remonte", 0, []oomSample{reading(2, 0, 2), reading(0, 0, 0), reading(2, 0, 2)}, 2},
	} {
		tally := newOOMTally(c.base)
		for _, r := range c.readings {
			tally.add(r)
		}
		if tally.total != c.want {
			t.Errorf("%s : %d arrêts, attendu %d", c.name, tally.total, c.want)
		}
	}
}

// cgroups est un faux cgroup : la slice de l'instance et celle d'une exécution de celle-ci.
type cgroups struct {
	t             *testing.T
	m             *Manager
	instance, run string // dossiers
}

func fakeCgroups(t *testing.T) *cgroups {
	t.Helper()
	o := opts(t, newFake(), "cpu memory")
	m := New(o)
	root := filepath.Join(o.Sysfs, "user.slice/user-1.slice/user@1.service")
	name := "newton-" + dirHash("/data/x") + "-r7.slice"
	c := &cgroups{t: t, m: m, instance: filepath.Join(root, SlicePath(m.instance)), run: filepath.Join(root, SlicePath(name))}
	if err := os.MkdirAll(c.run, 0o755); err != nil {
		t.Fatal(err)
	}
	return c
}

// replace écrit un fichier d'un seul coup, comme le voit un lecteur du noyau : jamais à moitié.
func (c *cgroups) replace(dir, name, content string) {
	c.t.Helper()
	tmp := filepath.Join(dir, name+".tmp")
	put(dir, name+".tmp", content)
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		c.t.Fatal(err)
	}
}

// limit écrit le compteur local de l'instance ; events, ceux de l'exécution.
func (c *cgroups) limit(own int) {
	c.replace(c.instance, "memory.events.local", fmt.Sprintf("low 0\noom %d\noom_kill 0\n", own))
}

func (c *cgroups) events(below, kills int) {
	c.replace(c.run, "memory.events", fmt.Sprintf("low 0\noom %d\noom_kill %d\n", below, kills))
}

func (c *cgroups) start() string {
	c.t.Helper()
	slice, err := c.m.StartRun(7)
	if err != nil {
		c.t.Fatal(err)
	}
	return slice
}

// poll laisse le suivi faire plusieurs relevés.
func poll() { time.Sleep(4 * groupPoll) }

func TestFinishRunIgnoresNestedCap(t *testing.T) {
	c := fakeCgroups(t)
	c.limit(0)
	slice := c.start()
	c.events(3, 1)
	poll()
	if n := c.m.FinishRun(slice); n != 0 {
		t.Fatalf("arrêt d'une instance imbriquée compté : %d", n)
	}
}

func TestFinishRunCountsOwnCapJustBeforeTheEnd(t *testing.T) {
	c := fakeCgroups(t)
	c.limit(0)
	slice := c.start()
	c.limit(3)
	c.events(0, 1)
	if n := c.m.FinishRun(slice); n != 1 {
		t.Fatalf("arrêts = %d, attendu 1", n)
	}
}

// Les deux sortes d'arrêts à des moments différents : le suivi les distingue, une lecture finale ne le pourrait pas.
func TestFinishRunSeparatesBothCaps(t *testing.T) {
	c := fakeCgroups(t)
	c.limit(0)
	slice := c.start()
	c.events(3, 1)
	poll()
	c.limit(2)
	c.events(3, 2)
	poll()
	if n := c.m.FinishRun(slice); n != 1 {
		t.Fatalf("arrêts = %d, attendu 1", n)
	}
}

func TestFinishRunIgnoresEarlierOwnCap(t *testing.T) {
	c := fakeCgroups(t)
	c.limit(5)
	slice := c.start()
	c.events(3, 1)
	if n := c.m.FinishRun(slice); n != 0 {
		t.Fatalf("un arrêt antérieur de l'instance compte encore : %d", n)
	}
}

// Sans FinishRun, l'arrêt de Newton termine le suivi.
func TestStopEndsTracking(t *testing.T) {
	c := fakeCgroups(t)
	slice := c.start()
	c.m.mu.Lock()
	tr := c.m.runs[slice]
	c.m.mu.Unlock()
	if tr == nil {
		t.Fatal("aucun suivi")
	}
	c.m.Stop()
	select {
	case <-tr.done:
	case <-time.After(5 * time.Second):
		t.Fatal("le suivi tourne encore")
	}
}

// commandGroup creates the group of a command of the run, as Join does.
func (c *cgroups) commandGroup() *Group {
	c.t.Helper()
	g := c.m.CommandGroup(c.start(), "cmd-x")
	if g == nil {
		c.t.Fatal("no group")
	}
	if err := os.MkdirAll(g.dir, 0o755); err != nil {
		c.t.Fatal(err)
	}
	return g
}

// groupEvents writes the memory.events of the group of a command.
func (c *cgroups) groupEvents(g *Group, below, kills int) {
	c.replace(g.dir, "memory.events", fmt.Sprintf("low 0\noom %d\noom_kill %d\n", below, kills))
}

func TestTrackKills(t *testing.T) {
	// A step is one state of the counters, left long enough to be read.
	type step struct{ own, below, kills int }
	for _, c := range []struct {
		name  string
		base  int // local oom of the instance when the tracking starts
		steps []step
		want  int
	}{
		{"cap of the instance", 0, []step{{1, 0, 2}}, 2},
		{"cap set under the command", 0, []step{{0, 3, 1}}, 0},
		{"both, at different times", 0, []step{{0, 3, 1}, {2, 3, 2}}, 1},
		{"cap of the instance without a stop in this group", 0, []step{{3, 0, 0}}, 0},
		{"instance counter already raised at the start", 5, []step{{5, 3, 1}}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := fakeCgroups(t)
			f.limit(c.base)
			g := f.commandGroup()
			tr := g.TrackKills()
			for _, s := range c.steps {
				f.limit(s.own)
				f.groupEvents(g, s.below, s.kills)
				poll()
			}
			if n := tr.Stop(); n != c.want {
				t.Fatalf("stops = %d, want %d", n, c.want)
			}
		})
	}
}

func TestTrackKillsCountsAStopJustBeforeTheEnd(t *testing.T) {
	f := fakeCgroups(t)
	f.limit(0)
	g := f.commandGroup()
	tr := g.TrackKills()
	f.limit(1)
	f.groupEvents(g, 0, 1)
	if n := tr.Stop(); n != 1 {
		t.Fatalf("stops = %d, want 1", n)
	}
}
