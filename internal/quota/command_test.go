package quota

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWrapAgentExactForm(t *testing.T) {
	m := New(opts(t, newFake(), "cpu memory"))
	if m.WrapAgent("") != nil {
		t.Fatal("sans slice : nil")
	}
	got := m.WrapAgent("newton-ab-r3.slice")
	want := []string{"systemd-run", "--user", "--scope", "--quiet", "--collect", "-p", "OOMPolicy=continue", "-p", "Delegate=yes",
		"--unit=newton-ab-r3-agent", "--slice=newton-ab-r3.slice", "--", "sh", "-c", agentScript, "newton-agent"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("%q", got)
	}
	// Le CLI garde son pid (exec) et reste dans le scope même si une étape de préparation échoue.
	if !strings.Contains(agentScript, `exec "$@"`) || strings.Contains(agentScript, "set -e") {
		t.Fatal(agentScript)
	}
	// Wrap ne change pas.
	if w := m.Wrap("s.slice"); strings.Join(w, " ") != "systemd-run --user --scope --quiet --collect -p OOMPolicy=continue --slice=s.slice --" {
		t.Fatal(w)
	}
}

// groupOn construit un groupe de commande dans un faux sysfs.
func groupOn(t *testing.T) (*Group, string) {
	t.Helper()
	m := New(opts(t, newFake(), "cpu memory"))
	if m.CommandGroup("", "cmd-x") != nil {
		t.Fatal("sans slice : nil")
	}
	g := &Group{dir: filepath.Join(t.TempDir(), "cmd-x")}
	os.MkdirAll(g.dir, 0o755)
	return g, g.dir
}

func put(dir, name, content string) { os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644) }

func TestGroupWaitReadsUsage(t *testing.T) {
	g, dir := groupOn(t)
	put(dir, "cgroup.events", "populated 0\nfrozen 0\n")
	put(dir, "memory.peak", "209715200\n")
	put(dir, "cpu.stat", "usage_usec 1234567\nuser_usec 1000000\nsystem_usec 234567\n")
	put(dir, "memory.events", "low 0\nmax 4\noom 1\noom_kill 1\n")
	u, err := g.Wait(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if u.PeakBytes == nil || *u.PeakBytes != 209715200 || u.CPUMS == nil || *u.CPUMS != 1234 || u.OOMKills == nil || *u.OOMKills != 1 {
		t.Fatalf("%+v", u)
	}
}

func TestGroupWaitUnknownPeak(t *testing.T) {
	g, dir := groupOn(t)
	put(dir, "cgroup.events", "populated 0\n")
	put(dir, "cpu.stat", "usage_usec 0\n")
	put(dir, "memory.events", "oom_kill 0\n")
	u, err := g.Wait(context.Background())
	if err != nil || u.PeakBytes != nil {
		t.Fatalf("memory.peak absent : inconnu, pas 0 : %+v %v", u, err)
	}
	if u.CPUMS == nil || *u.CPUMS != 0 || u.OOMKills == nil || *u.OOMKills != 0 {
		t.Fatalf("zéro connu : %+v", u)
	}
}

func TestGroupWaitVanishedAndCanceled(t *testing.T) {
	g, dir := groupOn(t)
	os.RemoveAll(dir)
	if _, err := g.Wait(context.Background()); err == nil {
		t.Fatal("dossier disparu : une erreur est attendue")
	}
	g, dir = groupOn(t)
	put(dir, "cgroup.events", "populated 1\n")
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := g.Wait(ctx); err == nil {
		t.Fatal("groupe jamais vidé : une erreur est attendue")
	}
	// Illisible : pas de mesure.
	g, dir = groupOn(t)
	put(dir, "cgroup.events", "populated 0\n")
	if _, err := g.Wait(context.Background()); err == nil {
		t.Fatal("cpu.stat absent : une erreur est attendue")
	}
}

// CPU reads the CPU time of a group while its command runs; unreadable is unknown, not zero.
func TestGroupCPU(t *testing.T) {
	g, dir := groupOn(t)
	if _, ok := g.CPU(); ok {
		t.Fatal("cpu.stat absent : inconnu")
	}
	put(dir, "cpu.stat", "nr_periods 0\n")
	if _, ok := g.CPU(); ok {
		t.Fatal("sans usage_usec : inconnu")
	}
	put(dir, "cpu.stat", "usage_usec 1500000\nuser_usec 1000000\n")
	if d, ok := g.CPU(); !ok || d != 1500*time.Millisecond {
		t.Fatal(d, ok)
	}
}

// Kill writes into cgroup.kill, which the kernel creates: an absent file is an error, never created.
func TestGroupKill(t *testing.T) {
	g, dir := groupOn(t)
	if err := g.Kill(); err == nil {
		t.Fatal("cgroup.kill absent : une erreur est attendue")
	}
	if _, err := os.Stat(filepath.Join(dir, "cgroup.kill")); !os.IsNotExist(err) {
		t.Fatal("fichier créé", err)
	}
	put(dir, "cgroup.kill", "")
	if err := g.Kill(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "cgroup.kill")); string(b) != "1" {
		t.Fatalf("%q", b)
	}
}

// RAM is the memory the group holds now, without the file cache the kernel can take back.
func TestGroupRAM(t *testing.T) {
	g, dir := groupOn(t)
	if _, ok := g.RAM(); ok {
		t.Fatal("memory.current absent : inconnu")
	}
	put(dir, "memory.current", "illisible\n")
	if _, ok := g.RAM(); ok {
		t.Fatal("memory.current illisible : inconnu")
	}
	put(dir, "memory.current", "500000000\n")
	if n, ok := g.RAM(); !ok || n != 500000000 {
		t.Fatal("sans memory.stat : memory.current", n, ok)
	}
	put(dir, "memory.stat", "anon 1000\nfile 400000000\ninactive_anon 5\nactive_anon 6\ninactive_file 300000000\nactive_file 100000000\n")
	if n, ok := g.RAM(); !ok || n != 100000000 {
		t.Fatal("sans le cache de fichiers", n, ok)
	}
	// The two files are not read at the same instant: never negative.
	put(dir, "memory.current", "1000\n")
	if n, ok := g.RAM(); !ok || n != 0 {
		t.Fatal(n, ok)
	}
}

// Populated tells whether processes are left in the group; an absent group has none.
func TestGroupPopulated(t *testing.T) {
	sfs := t.TempDir()
	g := &Group{dir: sfs}
	if g.Populated() {
		t.Error("sans cgroup.events")
	}
	for content, want := range map[string]bool{"populated 1\nfrozen 0\n": true, "populated 0\n": false} {
		os.WriteFile(filepath.Join(sfs, "cgroup.events"), []byte(content), 0o644)
		if g.Populated() != want {
			t.Errorf("%q : %v", content, !want)
		}
	}
}

// Peak is unknown, not zero, when memory.peak cannot be read.
func TestGroupPeak(t *testing.T) {
	g, dir := groupOn(t)
	if p := g.Peak(); p != nil {
		t.Fatal("memory.peak absent: unknown", *p)
	}
	put(dir, "memory.peak", "unreadable\n")
	if p := g.Peak(); p != nil {
		t.Fatal("memory.peak unreadable: unknown", *p)
	}
	put(dir, "memory.peak", "31457280\n")
	if p := g.Peak(); p == nil || *p != 31457280 {
		t.Fatal(p)
	}
}
