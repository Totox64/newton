package main

import (
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
	"newton/internal/store/storetest"
)

func TestReplayCommand(t *testing.T) {
	t.Parallel()
	bin := buildNewton(t)
	data, tmp := t.TempDir(), t.TempDir()
	path := filepath.Join(data, "newton.db")
	s, err := storetest.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateSubscription("a", "tok")
	r, _ := s.StartProjectRun(p.ID, 1, "eclaireur", "haiku")
	peak, cpu := int64(1), int64(1)
	for i, cmd := range []string{"go test ./secret-a", "go test ./secret-b"} {
		if err := s.AddCommandMeasure(store.CommandMeasure{RunID: r.ID, Command: cmd, StartedAt: time.Now().Add(time.Duration(i) * time.Minute),
			DurationMS: 10, PeakBytes: &peak, CPUMS: &cpu}); err != nil {
			t.Fatal(err)
		}
	}
	before, _ := s.Snapshot()
	s.Close()
	version := func() (v int) {
		db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	v := version()

	run := func(dir string) (string, int) {
		c := exec.Command(bin, "rejeu", "--data", dir)
		c.Env = append(os.Environ(), "TMPDIR="+tmp)
		out, _ := c.CombinedOutput()
		return string(out), c.ProcessState.ExitCode()
	}
	out, code := run(data)
	// La seconde commande est estimée d'après la première.
	row := func(name string, old, new int) string { return fmt.Sprintf("%-30s %9d %9d\n", name, old, new) }
	for _, want := range []string{"commandes pesées à charge connue : 2", row("poids estimé", 1, 1), row("poids de départ", 1, 1), row("moins de 1 s à 3 ou plus", 1, 1)} {
		if !strings.Contains(out, want) {
			t.Errorf("il manque %q :\n%s", want, out)
		}
	}
	if code != 0 || strings.Contains(out, "secret") {
		t.Fatal(code, out)
	}
	s, err = storetest.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if after, _ := s.Snapshot(); !reflect.DeepEqual(before, after) || version() != v {
		t.Error("la base a changé")
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Errorf("dossier temporaire resté : %v", left)
	}

	empty := t.TempDir()
	out, code = run(empty)
	if code != 1 || !strings.Contains(out, "newton : ouverture de la base") {
		t.Error(code, out)
	}
	if left, _ := os.ReadDir(empty); len(left) != 0 {
		t.Errorf("fichiers créés : %v", left)
	}
}
