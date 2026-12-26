package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"newton/internal/config"
	"newton/internal/store"
	"newton/internal/store/storetest"
)

// buildFake returns the fake CLI. With environment variables ("NAME=value"), it returns a script of the test that
// exports them then runs it: parallel tests cannot change the environment of the process.
func buildFake(t *testing.T, env ...string) string {
	t.Helper()
	bin, err := fakeBinary()
	if err != nil {
		t.Fatal(err)
	}
	if len(env) == 0 {
		return bin
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	script := "#!/bin/sh\n"
	for _, e := range env {
		name, value, _ := strings.Cut(e, "=")
		script += "export " + name + "=" + quote(value) + "\n"
	}
	path := filepath.Join(t.TempDir(), "fakeclaude")
	writeExec(t, path, script+"exec "+quote(bin)+" \"$@\"\n")
	return path
}

// remote crée un dépôt nu avec un commit sur main et renvoie son chemin.
func remote(t *testing.T) string {
	t.Helper()
	src, bare := t.TempDir(), filepath.Join(t.TempDir(), "remote.git")
	run := func(dir string, args ...string) {
		c := exec.Command("git", args...)
		c.Dir = dir
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", args, out)
		}
	}
	run(src, "init", "-b", "main")
	os.WriteFile(filepath.Join(src, "README.md"), []byte("x"), 0o644)
	run(src, "add", ".")
	run(src, "commit", "-m", "init")
	run(src, "clone", "--bare", src, bare)
	return bare
}

// seed puts a migrated database in data, so that Newton does not replay the migrations at startup.
func seed(t *testing.T, data string) {
	t.Helper()
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := storetest.Seed(filepath.Join(data, "newton.db")); err != nil {
		t.Fatal(err)
	}
}

// start démarre Newton et renvoie son adresse et de quoi l'arrêter en attendant sa fin.
func start(t *testing.T, cfg config.Config) (base string, stop func()) {
	t.Helper()
	if !cfg.TempData {
		seed(t, cfg.DataDir)
	}
	if cfg.Test {
		// prepareTest sets these variables: restore them so that the parallel tests do not inherit them.
		for _, name := range []string{"FAKECLAUDE_SCRIPT_DIR", "FAKECLAUDE_RECORD_DIR"} {
			t.Setenv(name, os.Getenv(name))
		}
	}
	startMu.Lock()
	defer startMu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan string, 1), make(chan error, 1)
	go func() { done <- run(ctx, cfg, ready) }()
	stopped := false
	stop = func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("Newton ne s'est pas arrêté")
		}
	}
	t.Cleanup(stop)
	select {
	case addr, ok := <-ready:
		// run ferme ready en sortant : sans adresse, le démarrage a échoué et done dit pourquoi.
		if !ok {
			t.Fatal("démarrage :", <-done)
		}
		return "http://" + addr, stop
	case err := <-done:
		t.Fatal("démarrage :", err)
	case <-time.After(5 * time.Second):
		t.Fatal("Newton n'a pas démarré")
	}
	return "", stop
}

func serve(t *testing.T, cfg config.Config) string {
	base, _ := start(t, cfg)
	return base
}

func get(t *testing.T, u string) string {
	t.Helper()
	r, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return string(b)
}

func post(t *testing.T, base, path string, v url.Values) {
	t.Helper()
	r, err := http.PostForm(base+path, v)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatalf("%s: %d", path, r.StatusCode)
	}
}

// scripts écrit un script par agent : tous réussissent, sans interface.
func scripts(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	line := func(extra string) []byte {
		return []byte(`{"type":"system","subtype":"init","session_id":"s"}` + "\n" +
			`{"type":"result","is_error":false,"result":"ok","structured_output":{"status":"done","section":"PARTIE"` + extra + `},"session_id":"s","duration_ms":10,"total_cost_usd":0.01,"usage":{"input_tokens":1,"output_tokens":2}}` + "\n")
	}
	for _, a := range []string{"analyste", "designer", "architecte", "developpeur", "eclaireur"} {
		os.WriteFile(filepath.Join(dir, a+".jsonl"), line(""), 0o644)
	}
	for _, a := range []string{"relecteur", "testeur"} {
		os.WriteFile(filepath.Join(dir, a+".jsonl"), line(`,"verdict":"ok"`), 0o644)
	}
	// Le faux Développeur commite un fichier : sans commit, l'intégration s'arrêterait.
	// Every ticket writes the same file: the fake integrates the main branch first, as a conflict is sent back for as
	// long as it lasts.
	os.WriteFile(filepath.Join(dir, "developpeur.sh"), []byte(`git -c user.name=dev -c user.email=dev@newton.invalid merge -q --no-edit -X ours origin/main >/dev/null 2>&1
echo "ticket $NEWTON_TICKET $(date +%s%N)" >> livre.txt
git add livre.txt && git -c user.name=dev -c user.email=dev@newton.invalid commit -qm "dev du ticket $NEWTON_TICKET"
`), 0o644)
	return dir
}

// waitState attend que l'état du ticket 1 contienne want.
func waitState(t *testing.T, base, want string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		b := get(t, base+"/tickets/1/etat")
		if strings.Contains(b, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("état attendu %s, obtenu %s", want, b)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func setup(t *testing.T, base string) {
	t.Helper()
	post(t, base, "/reglages/abonnements", url.Values{"name": {"perso"}, "token": {"tok"}, "expires": {time.Now().AddDate(1, 0, 0).Format("2006-01-02")}})
	post(t, base, "/projets", url.Values{"name": {"boutique"}, "remote_url": {remote(t)}})
}

func TestWorkflowEndToEnd(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	base := serve(t, config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: buildFake(t, "FAKECLAUDE_SCRIPT_DIR="+scripts(t))})
	setup(t, base)
	post(t, base, "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"Filtre"}, "description": {"d"}})
	waitState(t, base, `"step":"specification","state":"validation"`) // démarré tout seul, arrêté au premier point d'arrêt
	post(t, base, "/tickets/1/valider", nil)
	waitState(t, base, `"step":"recette","state":"validation"`)
	post(t, base, "/tickets/1/valider", nil)
	waitState(t, base, `"step":"termine"`)
	b := get(t, base+"/tickets/1")
	for _, s := range []string{"Spec", "Architecture", "Développement", "Revue", "Recette", "PARTIE"} {
		if !strings.Contains(b, s) {
			t.Errorf("%s absent de la fiche", s)
		}
	}
	if fi, err := os.Stat(data); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatal("dossier de données :", err)
	}
}

func TestAutonomousEndToEnd(t *testing.T) {
	t.Parallel()
	base := serve(t, config.Config{DataDir: t.TempDir(), Addr: "127.0.0.1:0", ClaudeBin: buildFake(t, "FAKECLAUDE_SCRIPT_DIR="+scripts(t))})
	setup(t, base)
	post(t, base, "/projets/1/autonome", url.Values{"on": {"1"}})
	post(t, base, "/projets/1/tickets", url.Values{"kind": {"bug"}, "title": {"Total faux"}, "description": {"d"}})
	waitState(t, base, `"step":"termine"`) // aucune validation demandée
}

// Un ticket autonome va jusqu'à la fusion dans le dépôt distant (local : sans plateforme ni CI).
func TestE2EToTermine(t *testing.T) {
	t.Parallel()
	data, bare := t.TempDir(), remote(t)
	base := serve(t, config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: buildFake(t, "FAKECLAUDE_SCRIPT_DIR="+scripts(t)), GhBin: "gh-absent"})
	post(t, base, "/reglages/abonnements", url.Values{"name": {"perso"}, "token": {"tok"}, "expires": {time.Now().AddDate(1, 0, 0).Format("2006-01-02")}})
	post(t, base, "/projets", url.Values{"name": {"boutique"}, "remote_url": {bare}})
	post(t, base, "/projets/1/autonome", url.Values{"on": {"1"}})
	post(t, base, "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"Livre"}, "description": {"d"}})
	waitState(t, base, `"step":"termine"`)
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", bare}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", args, out)
		}
		return strings.TrimSpace(string(out))
	}
	if msg := git("log", "-1", "--format=%s", "main"); msg != "feat: livre" {
		t.Fatal(msg)
	}
	if got := git("show", "main:livre.txt"); !strings.HasPrefix(got, "ticket 1") {
		t.Fatal(got)
	}
	// Le nettoyage (branche distante, puis worktree) suit le passage à « Terminé » dans le même travail :
	// on lui laisse quelques secondes.
	for i := 0; ; i++ {
		if _, err := os.Stat(filepath.Join(data, "worktrees", "boutique", "1")); err != nil {
			break
		}
		if i == 100 {
			t.Fatal("worktree resté")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if branches := git("branch", "--list", "newton/*"); branches != "" {
		t.Fatal("branche du ticket restée sur le dépôt distant :", branches)
	}
}

// L'arrêt de Newton arrête l'agent en cours ; au redémarrage, le ticket repart tout seul.
func TestRestartResumesWorkflow(t *testing.T) {
	t.Parallel()
	data, recDir := t.TempDir(), t.TempDir()
	env := []string{"FAKECLAUDE_SCRIPT_DIR=" + scripts(t), "FAKECLAUDE_RECORD_DIR=" + recDir}
	// Un enregistrement par agent : l'Éclaireur du projet tourne en même temps que l'Analyste du ticket.
	fake := buildFake(t, append(env, "FAKECLAUDE_SLEEP_MS=60000")...)
	base, stop := start(t, config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: fake})
	setup(t, base)
	post(t, base, "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"Filtre"}, "description": {"d"}})
	var got struct{ Pid int }
	deadline := time.Now().Add(10 * time.Second)
	for got.Pid == 0 {
		if recs, _ := filepath.Glob(filepath.Join(recDir, "analyste.*.json")); len(recs) > 0 {
			if b, err := os.ReadFile(recs[0]); err == nil {
				json.Unmarshal(b, &got)
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("l'agent n'a pas démarré")
		}
		time.Sleep(50 * time.Millisecond)
	}
	stop()
	if err := syscall.Kill(got.Pid, 0); err == nil {
		syscall.Kill(got.Pid, syscall.SIGKILL)
		t.Fatal("l'agent tourne encore après l'arrêt de Newton")
	}
	s, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	tk, _ := s.Ticket(1)
	runs, _ := s.RunsByTicket(1)
	s.Close()
	if tk.State != "idle" || tk.Retries != 0 || len(runs) != 1 || runs[0].Status != "interrupted" {
		t.Fatalf("%+v %+v", tk, runs)
	}

	base = serve(t, config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: buildFake(t, append(env, "FAKECLAUDE_SLEEP_MS=0")...)})
	waitState(t, base, `"step":"specification","state":"validation"`)
}

// Un arrêt brutal laisse une exécution « en cours » dans la base : au redémarrage, le ticket repart.
func TestRecoverAtBoot(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	s, _ := storetest.Open(filepath.Join(data, "newton.db"))
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, _ := s.CreateSubscription("a", "tok")
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Paused = true }) // en pause : il ne doit pas repartir pendant le test
	s.Claim(tk.ID, "idle")
	s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	s.Close()
	base := serve(t, config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: "claude"})
	if b := get(t, base+"/tickets/1/etat"); !strings.Contains(b, `"state":"idle"`) {
		t.Fatal(b)
	}
}

func TestRunFailsOnBusyAddress(t *testing.T) {
	t.Parallel()
	base := serve(t, config.Config{DataDir: t.TempDir(), Addr: "127.0.0.1:0", ClaudeBin: "claude"})
	err := run(context.Background(), config.Config{DataDir: t.TempDir(), Addr: strings.TrimPrefix(base, "http://"), ClaudeBin: "claude"}, make(chan string, 1))
	if err == nil {
		t.Fatal("erreur attendue quand l'adresse est déjà prise")
	}
}

// Une seconde instance sur le même dossier de données est refusée avant d'avoir touché à quoi que ce soit.
func TestSecondInstanceIsRefused(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	fake := buildFake(t, "FAKECLAUDE_SCRIPT_DIR="+scripts(t), "FAKECLAUDE_SLEEP_MS=60000")
	base := serve(t, config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: fake})
	setup(t, base)
	post(t, base, "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"Filtre"}, "description": {"d"}})
	waitState(t, base, `"state":"running"`)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := run(ctx, config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: fake}, make(chan string, 1))
	if err == nil || !strings.Contains(err.Error(), "déjà") {
		t.Fatal("seconde instance acceptée sur le même dossier de données :", err)
	}
	// L'agent de la première instance n'a pas été rendu relançable.
	if b := get(t, base+"/tickets/1/etat"); !strings.Contains(b, `"state":"running"`) {
		t.Fatal(b)
	}
}

func buildNewton(t *testing.T) string {
	t.Helper()
	bin, err := newtonBinary()
	if err != nil {
		t.Fatal(err)
	}
	return bin
}

// startBinary lance le vrai exécutable avec un agent factice qui dure, et attend qu'il réponde.
func startBinary(t *testing.T, data, rec string) (cmd *exec.Cmd, base string) {
	t.Helper()
	newton, fake := buildNewton(t), buildFake(t)
	startMu.Lock()
	defer startMu.Unlock()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	seed(t, data)
	cmd = exec.Command(newton, "serve", "--data", data, "--addr", addr)
	cmd.Env = append(os.Environ(), "NEWTON_CLAUDE_BIN="+fake, "FAKECLAUDE_SCRIPT_DIR="+scripts(t),
		"FAKECLAUDE_SLEEP_MS=60000", "FAKECLAUDE_RECORD_DIR="+rec)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill() })
	base = "http://" + addr
	deadline := time.Now().Add(10 * time.Second)
	for {
		if r, err := http.Get(base + "/healthz"); err == nil {
			r.Body.Close()
			return cmd, base
		}
		if time.Now().After(deadline) {
			t.Fatal("l'exécutable n'a pas démarré")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// agentPid crée un ticket et attend le pid de son agent.
func agentPid(t *testing.T, base, rec string) int {
	t.Helper()
	setup(t, base)
	post(t, base, "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"Filtre"}, "description": {"d"}})
	var got struct{ Pid int }
	deadline := time.Now().Add(10 * time.Second)
	for got.Pid == 0 {
		// One record per agent: the Éclaireur of the project runs at the same time as the Analyste of the ticket.
		if recs, _ := filepath.Glob(filepath.Join(rec, "analyste.*.json")); len(recs) > 0 {
			if b, err := os.ReadFile(recs[0]); err == nil {
				json.Unmarshal(b, &got)
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("l'agent n'a pas démarré")
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Cleanup(func() { syscall.Kill(-got.Pid, syscall.SIGKILL) })
	return got.Pid
}

// gone attend la fin d'un processus qui n'est pas un enfant du test.
func gone(pid int, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
	return true
}

// Fermer le terminal où tourne Newton arrête aussi ses agents.
func TestHangupStopsAgents(t *testing.T) {
	t.Parallel()
	rec := t.TempDir()
	cmd, base := startBinary(t, t.TempDir(), rec)
	pid := agentPid(t, base, rec)
	cmd.Process.Signal(syscall.SIGHUP)
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		t.Fatal("Newton ne s'est pas arrêté")
	}
	if !gone(pid, 3*time.Second) {
		t.Fatal("l'agent tourne encore après la fermeture du terminal")
	}
}

// Newton tué brutalement laisse son agent derrière lui : le démarrage suivant l'arrête avant de relancer le ticket.
func TestOrphanAgentIsStoppedAtRestart(t *testing.T) {
	t.Parallel()
	data, rec := t.TempDir(), t.TempDir()
	cmd, base := startBinary(t, data, rec)
	pid := agentPid(t, base, rec)
	cmd.Process.Kill()
	cmd.Wait()
	if gone(pid, 300*time.Millisecond) {
		t.Skip("l'agent n'a pas survécu à l'arrêt brutal : rien à vérifier")
	}
	base = serve(t, config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: buildFake(t, "FAKECLAUDE_SCRIPT_DIR="+scripts(t))})
	if !gone(pid, 3*time.Second) {
		t.Fatal("l'agent orphelin tourne encore après le redémarrage")
	}
	waitState(t, base, `"step":"specification","state":"validation"`) // le ticket est reparti avec un nouvel agent
}

// L'instance de test : faux CLI, abonnement d'essai, données temporaires supprimées à l'arrêt.
func TestTestInstanceEndToEnd(t *testing.T) {
	// Not parallel: prepareTest changes the environment of the process.
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("FAKECLAUDE_SCRIPT_DIR", "")
	base, stop := start(t, config.Config{Test: true, TempData: true, Addr: "127.0.0.1:0", ClaudeBin: buildFake(t), GhBin: "gh-absent"})
	if b := get(t, base+"/reglages"); !strings.Contains(b, "essai") || !strings.Contains(b, "Instance de test") {
		t.Fatal("abonnement d'essai ou bandeau absent")
	}
	entries, _ := os.ReadDir(tmp)
	if len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), "newton-test-") {
		t.Fatal("dossier temporaire :", entries)
	}
	src := remote(t)
	before, _ := exec.Command("git", "-C", src, "rev-parse", "main").Output()
	post(t, base, "/projets", url.Values{"name": {"boutique"}, "remote_url": {src}})
	post(t, base, "/projets/1/autonome", url.Values{"on": {"1"}})
	post(t, base, "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"Livre"}, "description": {"d"}})
	waitState(t, base, `"step":"termine"`)
	// Revue finale : la fusion a lieu dans le miroir de l'instance, le dépôt donné n'a rien reçu.
	if after, _ := exec.Command("git", "-C", src, "rev-parse", "main").Output(); string(after) != string(before) {
		t.Fatal("l'instance de test a poussé dans le dépôt donné")
	}
	if b := get(t, base+"/projets/1"); !strings.Contains(b, "Démarrer") {
		t.Fatal("fiche de lancement du scénario absente")
	}
	stop()
	if entries, _ := os.ReadDir(tmp); len(entries) != 0 {
		t.Fatal("dossier temporaire resté :", entries[0].Name())
	}
}

// Revue finale : une instance de test refuse un dossier de données dont un projet pointe hors de ce dossier
// (copie des données réelles, autre instance) : elle pousserait sur de vrais dépôts.
func TestTestInstanceRefusesForeignProjects(t *testing.T) {
	// Not parallel: prepareTest changes the environment of the process.
	t.Setenv("FAKECLAUDE_SCRIPT_DIR", "")
	t.Setenv("FAKECLAUDE_RECORD_DIR", "")
	data := t.TempDir()
	st, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.CreateProject("vrai", "git@github.com:exemple/vrai.git", "main")
	st.Close()
	err = run(context.Background(), config.Config{Test: true, DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: buildFake(t)}, make(chan string, 1))
	if err == nil || !strings.Contains(err.Error(), "vrai") {
		t.Fatal(err)
	}
}

func TestCleanTestDirs(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	mk := func(name string, lock bool) string {
		p := filepath.Join(tmp, name)
		os.MkdirAll(p, 0o700)
		if lock {
			os.WriteFile(filepath.Join(p, "newton.lock"), nil, 0o600)
		}
		return p
	}
	orphan := mk("newton-test-orphelin", true)
	held := mk("newton-test-actif", true)
	recent := mk("newton-test-recent", false)
	old := mk("newton-test-vieux", false)
	other := mk("autre-dossier", true)
	past := time.Now().Add(-2 * time.Minute)
	os.Chtimes(old, past, past)
	unlock, err := lockDataDir(held)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	cleanTestDirs(tmp)
	for dir, want := range map[string]bool{orphan: false, held: true, recent: true, old: false, other: true} {
		if _, err := os.Stat(dir); (err == nil) != want {
			t.Errorf("%s : présent=%v, attendu %v", filepath.Base(dir), err == nil, want)
		}
	}
}

// Instance de test : deux abonnements d'essai, sans doublon à la seconde préparation, appels du faux CLI enregistrés.
func TestPrepareTestTwoSubscriptions(t *testing.T) {
	// Not parallel: prepareTest changes the environment of the process.
	data := t.TempDir()
	t.Setenv("FAKECLAUDE_SCRIPT_DIR", "")
	t.Setenv("FAKECLAUDE_RECORD_DIR", "")
	st, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := config.Config{Test: true, DataDir: data, ClaudeBin: "fakeclaude"}
	for i := 0; i < 2; i++ {
		if err := prepareTest(cfg, st); err != nil {
			t.Fatal(err)
		}
	}
	subs, _ := st.Subscriptions()
	if len(subs) != 2 || subs[0].Name != "essai" || subs[1].Name != "essai 2" || subs[1].Token != "faux-2" {
		t.Fatalf("%+v", subs)
	}
	rec := os.Getenv("FAKECLAUDE_RECORD_DIR")
	if rec != filepath.Join(data, "scenario", "appels") {
		t.Fatal("enregistrements :", rec)
	}
	if fi, err := os.Stat(rec); err != nil || !fi.IsDir() {
		t.Fatal("dossier des appels absent")
	}
	// Une variable déjà définie est respectée.
	t.Setenv("FAKECLAUDE_RECORD_DIR", "/ailleurs")
	prepareTest(cfg, st)
	if os.Getenv("FAKECLAUDE_RECORD_DIR") != "/ailleurs" {
		t.Fatal("variable écrasée")
	}
}
