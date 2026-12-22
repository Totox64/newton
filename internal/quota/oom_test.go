package quota

import "testing"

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
