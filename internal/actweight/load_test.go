package actweight_test

import (
	"testing"

	"newton/internal/actweight"
	"newton/internal/store"
)

// loadShare is 8 GB of RAM and 4 cores.
var loadShare = actweight.Share{RAMBytes: 8 << 30, CPUCores: 4}

// measure builds a measure from its duration, peak RAM (fraction of the share) and busy cores.
func measure(durationMS int64, ram, cores float64) store.CommandMeasure {
	peak, cpu := int64(ram*loadShare.RAMBytes), int64(cores*float64(durationMS))
	return store.CommandMeasure{DurationMS: durationMS, PeakBytes: &peak, CPUMS: &cpu}
}

func TestLoadShortMeasureCountsRAMOnly(t *testing.T) {
	for _, c := range []struct {
		name string
		m    store.CommandMeasure
		band int
	}{
		{"300 ms on 4 cores, little RAM", measure(300, 0.01, 4), 1},
		{"under 1 s with more than 40 % of the RAM", measure(300, 0.45, 0), 5},
		{"999 ms", measure(999, 0.01, 4), 1},
		{"1000 ms", measure(1000, 0.01, 4), 5},
	} {
		l, ok := actweight.Load(c.m, loadShare)
		if !ok || actweight.Band(l) != c.band {
			t.Errorf("%s: band %d, ok=%v, want %d", c.name, actweight.Band(l), ok, c.band)
		}
	}
	// Without a known RAM share, a short measure has no load at all.
	if _, ok := actweight.Load(measure(300, 0.01, 4), actweight.Share{CPUCores: 4}); ok {
		t.Error("short measure without RAM share must be unknown")
	}
}

func TestLoadIgnoresDurationFromOneSecond(t *testing.T) {
	for _, c := range []struct {
		name       string
		ram, cores float64
	}{{"RAM", 0.6, 0.1}, {"CPU", 0.01, 3}, {"both", 0.6, 3}} {
		for _, d := range []int64{60_000, 7_200_000} {
			b := actweight.NewBook()
			l, ok := actweight.Load(measure(d, c.ram, c.cores), loadShare)
			b.Add("make x", "/w/9", l, ok)
			if w, o := b.Weigh("make x", "/w/9"); w != 5 || o != actweight.OriginLearned {
				t.Errorf("%s, %d ms: %d %q", c.name, d, w, o)
			}
		}
	}
}

func TestHeavyMeasureOfOneSecondIsLearned(t *testing.T) {
	b := actweight.NewBook()
	l, ok := actweight.Load(measure(1000, 0.01, 4), loadShare)
	b.Add("make x", "/w/9", l, ok)
	check(t, b, "make x", 5, actweight.OriginLearned)
}

func TestShortMeasureDoesNotRaiseFamily(t *testing.T) {
	b := actweight.NewBook()
	add := func(cmd string, m store.CommandMeasure) {
		l, ok := actweight.Load(m, loadShare)
		b.Add(cmd, "/w/9", l, ok)
	}
	add("python3 a.py", measure(5000, 0.01, 0.2))
	check(t, b, "python3 new.py", 1, actweight.OriginEstimated)
	add("python3 b.py", measure(300, 0.01, 4))
	check(t, b, "python3 new.py", 1, actweight.OriginEstimated)
}
