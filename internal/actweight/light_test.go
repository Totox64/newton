package actweight

import (
	"slices"
	"testing"

	"newton/internal/store"
)

// measured builds a measure with a known peak and CPU time.
func measured(durationMS, peak, cpu int64) store.CommandMeasure {
	return store.CommandMeasure{DurationMS: durationMS, PeakBytes: &peak, CPUMS: &cpu}
}

func TestLight(t *testing.T) {
	const mo = 1 << 20
	sh := Share{RAMBytes: 8 << 30, CPUCores: 4}
	for name, c := range map[string]struct {
		m     store.CommandMeasure
		light bool
	}{
		"at the thresholds": {measured(2000, 100*mo, 1000), true},
		"too long":          {measured(2001, 100*mo, 1000), false},
		"too much RAM":      {measured(2000, 100*mo+1, 1000), false},
		"too much CPU":      {measured(2000, 100*mo, 1001), false},
		"long but small":    {measured(3000, 10*mo, 100), false},
	} {
		if got := Light(c.m); got != c.light {
			t.Errorf("%s: light %v", name, got)
		}
		real, known := RealWeight(c.m, sh)
		load, _ := Load(c.m, sh)
		want := Band(load)
		if c.light {
			want = 0
		}
		if !known || real != want {
			t.Errorf("%s: real weight %d %v, want %d", name, real, known, want)
		}
	}
	noPeak, noCPU := measured(10, 0, 0), measured(10, 0, 0)
	noPeak.PeakBytes, noCPU.CPUMS = nil, nil
	for name, m := range map[string]store.CommandMeasure{"unknown peak": noPeak, "unknown CPU": noCPU} {
		if _, known := RealWeight(m, sh); Light(m) || known {
			t.Errorf("%s: light or known", name)
		}
	}
}

func TestBookZeroWeight(t *testing.T) {
	const mo = 1 << 20
	sh := Share{RAMBytes: 1000 * mo, CPUCores: 4}
	light, heavy := measured(100, 50*mo, 10), measured(3000, 250*mo, 10)
	unknown := measured(100, 0, 0)
	unknown.PeakBytes = nil
	repeat := func(m store.CommandMeasure, n int) []store.CommandMeasure {
		return slices.Repeat([]store.CommandMeasure{m}, n)
	}
	for name, c := range map[string]struct {
		measures []store.CommandMeasure
		weight   int
		origin   Origin
	}{
		"one light":                {repeat(light, 1), 0, OriginLearned},
		"all light":                {repeat(light, 12), 0, OriginLearned},
		"unknown only":             {repeat(unknown, 3), StartWeight, OriginStart},
		"unknown ignored":          {append(repeat(light, 1), unknown), 0, OriginLearned},
		"one old heavy of ten":     {append(repeat(heavy, 1), repeat(light, 9)...), 0, OriginLearned},
		"two heavy of ten":         {append(repeat(heavy, 2), repeat(light, 8)...), 3, OriginLearned},
		"latest heavy":             {append(repeat(light, 9), heavy), 3, OriginLearned},
		"one heavy of nine":        {append(repeat(heavy, 1), repeat(light, 8)...), 3, OriginLearned},
		"old heavy out of history": {append(repeat(heavy, 5), repeat(light, 10)...), 0, OriginLearned},
	} {
		b := NewBook()
		var loads []float64
		for _, m := range c.measures {
			m.Command = "go test ./a"
			b.AddMeasure(m, "/w", sh)
			if load, ok := Load(m, sh); ok {
				loads = append(loads, load)
			}
		}
		weight, origin := b.Weigh("go test ./a", "/w")
		if weight != c.weight || origin != c.origin {
			t.Errorf("%s: %d %q, want %d %q", name, weight, origin, c.weight, c.origin)
		}
		if learned, _, _ := Learn(loads); weight != 0 && weight != learned {
			t.Errorf("%s: %d differs from Learn %d", name, weight, learned)
		}
		// A close command may be estimated at 0: at most 2 of its 10 neighbours are heavy.
		if len(loads) > 0 {
			if weight, origin := b.Weigh("go test ./b", "/w"); weight != 0 || origin != OriginEstimated {
				t.Errorf("%s: close command %d %q", name, weight, origin)
			}
		}
	}
}
