package main

import (
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"testing"

	"newton/internal/config"
	"newton/internal/store"
	"newton/internal/store/storetest"
)

// cloneOf clone un dépôt nu : le clone a ce dépôt pour origin.
func cloneOf(t *testing.T, bare string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "clone")
	if out, err := exec.Command("git", "clone", "-q", bare, dir).CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	return dir
}

// newtonState relit la base d'une instance arrêtée : reconnaissance et propositions de chaque projet, par nom.
func newtonState(t *testing.T, data string) (known map[string]bool, proposals map[string][]store.Ticket) {
	t.Helper()
	st, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	projects, err := st.Projects()
	if err != nil {
		t.Fatal(err)
	}
	known, proposals = map[string]bool{}, map[string][]store.Ticket{}
	for _, p := range projects {
		known[p.Name] = p.IsNewton
		tickets, err := st.TicketsByProject(p.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, tk := range tickets {
			if tk.Step == store.StepPropositions {
				proposals[p.Name] = append(proposals[p.Name], tk)
			}
		}
	}
	return known, proposals
}

func TestTestInstanceRecognizesNewton(t *testing.T) {
	// Not parallel: prepareTest changes the environment of the process.
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("FAKECLAUDE_SCRIPT_DIR", "")
	bare := remote(t)
	source := cloneOf(t, bare)
	cfg := config.Config{Test: true, DataDir: t.TempDir(), Addr: "127.0.0.1:0", ClaudeBin: buildFake(t), GhBin: "gh-absent", SourceDir: source}
	base, stop := start(t, cfg)
	post(t, base, "/projets", url.Values{"name": {"source"}, "remote_url": {source}})
	post(t, base, "/projets", url.Values{"name": {"autre-clone"}, "remote_url": {"file://" + cloneOf(t, bare)}})
	post(t, base, "/projets", url.Values{"name": {"etranger"}, "remote_url": {remote(t)}})
	stop()

	check := func() {
		t.Helper()
		known, proposals := newtonState(t, cfg.DataDir)
		for name, want := range map[string]bool{"source": true, "autre-clone": true, "etranger": false} {
			if known[name] != want {
				t.Error(name, "reconnu :", known[name])
			}
			if n := len(proposals[name]); n != map[bool]int{true: 1}[want] {
				t.Error(name, "propositions :", n)
			}
		}
		if p := proposals["source"]; len(p) == 1 && (p[0].Origin.Audit == "" || p[0].Origin.Pass == "") {
			t.Errorf("exemple sans origine : %+v", p[0])
		}
	}
	check()
	_, stop = start(t, cfg)
	stop()
	check()
}

func TestRealInstanceRecognizesNewtonAtStartup(t *testing.T) {
	t.Parallel()
	bare := remote(t)
	data := t.TempDir()
	st, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.CreateProject("newton", bare, "main")
	st.CreateProject("autre", remote(t), "main")
	st.Close()
	_, stop := start(t, config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: buildFake(t), GhBin: "gh-absent", SourceDir: cloneOf(t, bare)})
	stop()
	known, proposals := newtonState(t, data)
	if !known["newton"] || known["autre"] || len(proposals) != 0 {
		t.Fatal(known, proposals)
	}
	// Sans dossier source, la reconnaissance disparaît et les pages répondent.
	base, stop := start(t, config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: buildFake(t), GhBin: "gh-absent"})
	for _, path := range []string{"/", "/projets", "/projets/1", "/a-traiter"} {
		r, err := http.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != 200 {
			t.Error(path, r.StatusCode)
		}
	}
	stop()
	if known, _ := newtonState(t, data); known["newton"] {
		t.Fatal("reconnu sans dossier source")
	}
}
