package actweight

import (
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
