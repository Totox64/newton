package actweight

import (
	"testing"
	"time"

	"newton/internal/store"
)

const wt = "/data/worktrees/newton/9"
const gb = 1 << 30

func TestConstants(t *testing.T) {
	if History != 10 || StartWeight != 3 || Capacity != 10 {
		t.Fatal("constantes inattendues")
	}
}

func TestUnweighed(t *testing.T) {
	for s, want := range map[string]bool{"ls -la": true, "git status -s": true, "git commit -m x": false, "go test ./...": false, "git": false,
		"newton mesures tokens --par modele": true, "newton mesures": true, "newton serve --test": false, "newton": false} {
		if isUnweighed(s) != want {
			t.Errorf("isUnweighed(%q) != %v", s, want)
		}
	}
}

func TestNormalize(t *testing.T) {
	for _, c := range []struct {
		in, want string
		ok       bool
	}{
		{"go test ./...", "go test ./...", true},
		{"cd " + wt + " && go   test ./... 2>&1 | tail -20", "go test ./... 2>&1", true},
		{"go test ./... 2>&1 | tail -50", "go test ./... 2>&1", true},
		{"go test ./internal/web -run TestX", "go test ./internal/web -run TestX", true},
		{"git status && ls -la", "", false},
		{`echo "a && b"`, "", false},
		{"cd " + wt + "/sub && go test ./...", "go test ./...", true},
		{"go test " + wt + "/x " + wt + "1", "go test ./x " + wt + "1", true},
		{"go test ./...\n  -v", "go test ./... -v", true},
		{`go test -run "a  b" ; ls`, `go test -run "a  b"`, true},
		{"go build && go vet", "go build && go vet", true},
	} {
		got, ok := Normalize(c.in, wt)
		if got != c.want || ok != c.ok {
			t.Errorf("Normalize(%q) = %q,%v ; attendu %q,%v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func ram(peak int64) store.CommandMeasure {
	return store.CommandMeasure{Command: "go test ./...", DurationMS: 1000, PeakBytes: &peak, CPUMS: new(int64)}
}

var share = Share{RAMBytes: 8 * gb, CPUCores: 4}

func TestLoadBands(t *testing.T) {
	for _, c := range []struct {
		peak  float64
		band  int
		heavy bool
	}{{0.5, 1, false}, {1.6, 2, false}, {2, 3, false}, {3, 4, false}, {4, 5, false}, {5, 5, true}} {
		l, ok := Load(ram(int64(c.peak*gb)), share)
		if !ok || Band(l) != c.band {
			t.Errorf("%v Go : tranche %d, ok=%v", c.peak, Band(l), ok)
		}
		if w, _, h := Learn([]float64{l}); w != c.band || h != c.heavy {
			t.Errorf("%v Go : Learn = %d,%v", c.peak, w, h)
		}
	}
}

func TestLoadMaxOfResources(t *testing.T) {
	peak, cpu := int64(gb/10*4/10*10), int64(1400) // 5 % de RAM ; 1,4 cœur sur 4 = 35 %
	l, ok := Load(store.CommandMeasure{DurationMS: 1000, PeakBytes: &peak, CPUMS: &cpu}, share)
	if !ok || Band(l) != 4 {
		t.Fatalf("charge %v, tranche %d", l, Band(l))
	}
}

func TestLoadUnusable(t *testing.T) {
	one := int64(1)
	if _, ok := Load(store.CommandMeasure{CPUMS: &one, DurationMS: 5}, share); ok {
		t.Error("pic inconnu")
	}
	if _, ok := Load(store.CommandMeasure{PeakBytes: &one, DurationMS: 5}, share); ok {
		t.Error("CPU inconnu")
	}
	cpu := int64(9999)
	l, ok := Load(store.CommandMeasure{PeakBytes: new(int64), CPUMS: &cpu}, share)
	if !ok || l != 0 {
		t.Error("durée nulle : seule la RAM compte")
	}
}

func rep(v float64, n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = v
	}
	return out
}

func TestLearn(t *testing.T) {
	if w, n, h := Learn(nil); w != 3 || n != 0 || h {
		t.Errorf("départ : %d %d %v", w, n, h)
	}
	if w, _, _ := Learn(append([]float64{0.45}, rep(0.15, 9)...)); w != 2 {
		t.Errorf("valeur isolée ancienne : %d", w)
	}
	up := append(rep(0.15, 9), 0.45)
	if w, _, h := Learn(up); w != 5 || h {
		t.Errorf("remontée : %d %v", w, h)
	}
	if w, _, _ := Learn(append(up, 0.15)); w != 2 {
		t.Errorf("redescente : %d", w)
	}
	w, n, _ := Learn(append([]float64{0.9}, rep(0.15, 10)...))
	if w != 2 || n != 10 {
		t.Errorf("onzième mesure : %d %d", w, n)
	}
}

func TestActions(t *testing.T) {
	dir := func(m store.CommandMeasure) string { return wt + map[int64]string{1: "", 2: "0"}[m.TicketID] }
	a, b := ram(1*gb), ram(1*gb)
	a.TicketID, b.TicketID = 1, 2
	a.Command = "cd " + wt + " && go test ./..."
	b.Command = "go test ./... | tail -3"
	unk := store.CommandMeasure{Command: "go test ./..."}
	ls := store.CommandMeasure{Command: "ls", PeakBytes: new(int64), CPUMS: new(int64)}
	only := store.CommandMeasure{Command: "make lint"}
	got := Actions([]store.CommandMeasure{a, b, unk, ls, only}, dir, share)
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	if got[0] != (Action{"go test ./...", 2, 2, false}) {
		t.Errorf("%+v", got[0])
	}
	if got[1].Command != "make lint" || got[1].Weight != 3 || got[1].Learned() {
		t.Errorf("%+v", got[1])
	}
	small := Actions([]store.CommandMeasure{a, b}, dir, Share{RAMBytes: 2 * gb, CPUCores: 4})
	if small[0].Weight <= got[0].Weight {
		t.Errorf("part plus petite : %+v", small[0])
	}
}

func TestWeigh(t *testing.T) {
	known := []Action{{Command: "go test ./...", Weight: 4, Samples: 3}}
	cases := []struct {
		cmd  string
		want int
	}{
		{"ls && cat x", 0},
		{"cd " + wt + " && go test ./...", 4},
		{"make lint", StartWeight},
	}
	for _, c := range cases {
		if got := Weigh(known, c.cmd, wt); got != c.want {
			t.Errorf("%q : %d, attendu %d", c.cmd, got, c.want)
		}
	}
	if MaxWeight != 5 {
		t.Errorf("MaxWeight = %d", MaxWeight)
	}
}

// weightOf is the weight learnt from a single measure: a command lasting ms milliseconds, with this peak of RAM,
// keeping this many cores busy on average.
func weightOf(t *testing.T, ms, peak int64, cores float64) int {
	t.Helper()
	cpu := int64(cores * float64(ms))
	l, ok := Load(store.CommandMeasure{DurationMS: ms, PeakBytes: &peak, CPUMS: &cpu}, share)
	if !ok {
		t.Fatalf("mesure inexploitable : %d ms, %d octets, %v cœurs", ms, peak, cores)
	}
	w, _, _ := Learn([]float64{l})
	if w != Band(l) {
		t.Fatalf("poids %d, tranche %d", w, Band(l))
	}
	return w
}

func TestShortHeavyCommandWeighsHigh(t *testing.T) {
	if w := weightOf(t, 5_000, 5*gb, 0.1); w != 5 {
		t.Errorf("RAM : poids %d", w)
	}
	if w := weightOf(t, 5_000, gb/10, 3); w != 5 {
		t.Errorf("CPU : poids %d", w)
	}
}

func TestLongLightCommandWeighsLow(t *testing.T) {
	if w := weightOf(t, 45*60_000, 400<<20, 0.2); w != 1 {
		t.Errorf("poids %d", w)
	}
}

func TestDurationDoesNotChangeWeight(t *testing.T) {
	for name, c := range map[string]struct {
		peak  int64
		cores float64
		want  int
	}{"RAM dominante": {3 * gb, 0.2, 4}, "CPU dominant": {gb / 10, 1, 3}} {
		short, long := weightOf(t, 5_000, c.peak, c.cores), weightOf(t, 3_600_000, c.peak, c.cores)
		if short != c.want || long != c.want {
			t.Errorf("%s : %d sur 5 s, %d sur 1 h, attendu %d", name, short, long, c.want)
		}
	}
}

// A process left behind weighs nothing up to 5 % of the machine share, then the usual bands on the highest of its RAM
// and its average CPU since the previous reading.
func TestRestPoints(t *testing.T) {
	sh := Share{RAMBytes: 1000, CPUCores: 4}
	ram := func(n int64) *int64 { return &n }
	cpu := func(d time.Duration) *time.Duration { return &d }
	const elapsed = 5 * time.Second // 4 cores: 20 s of CPU is the whole share
	for _, c := range []struct {
		name string
		ram  *int64
		cpu  *time.Duration
		want int
	}{
		{"rien", ram(0), cpu(0), 0},
		{"RAM à 5 %", ram(50), cpu(0), 0},
		{"RAM juste au-dessus", ram(51), cpu(0), 1},
		{"RAM à 10 %", ram(100), nil, 1},
		{"RAM à 10,1 %", ram(101), nil, 2},
		{"RAM à plus de 50 %", ram(501), nil, 5},
		{"RAM au-delà de la part", ram(3000), nil, 5},
		{"CPU à 5 %", nil, cpu(time.Second), 0},
		{"CPU juste au-dessus", nil, cpu(1010 * time.Millisecond), 1},
		{"CPU à 10,1 %", nil, cpu(2020 * time.Millisecond), 2},
		{"CPU plus haut que la RAM", ram(101), cpu(10 * time.Second), 5},
		{"RAM plus haute que le CPU", ram(301), cpu(2 * time.Second), 4},
		{"les deux illisibles", nil, nil, 0},
	} {
		if got := RestPoints(c.ram, c.cpu, elapsed, sh); got != c.want {
			t.Errorf("%s : %d, attendu %d", c.name, got, c.want)
		}
	}
	if got := RestPoints(ram(900), cpu(time.Second), elapsed, Share{}); got != 0 {
		t.Error("part de machine inconnue :", got)
	}
	if got := RestPoints(nil, cpu(time.Second), 0, sh); got != 0 {
		t.Error("durée nulle :", got)
	}
}
