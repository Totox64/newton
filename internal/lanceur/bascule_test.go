package lanceur_test

// Les faux Newton sont de vrais processus : un script par version, qui exécute le binaire de test avec le
// comportement voulu. Le lanceur reste leur parent.

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"newton/internal/lanceur"
	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/update"
	"newton/internal/verrou"
)

const (
	envMode   = "FAUX_NEWTON_MODE"
	envCommit = "FAUX_NEWTON_COMMIT"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv(envMode); mode != "" {
		os.Exit(fakeNewton(mode, os.Getenv(envCommit), os.Args[1:]))
	}
	os.Exit(m.Run())
}

// fakeNewton joue Newton. Il note sa vie dans <données>/faux.log.
func fakeNewton(mode, commit string, args []string) int {
	var data, addr string
	for i := 1; i+1 < len(args); i += 2 {
		switch args[i] {
		case "--data":
			data = args[i+1]
		case "--addr":
			addr = args[i+1]
		}
	}
	control := os.Getenv(update.EnvControl) == "1"
	note := func(what string) {
		f, err := os.OpenFile(filepath.Join(data, "faux.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprintf(f, "%s %s\n", commit, what)
			f.Close()
		}
	}
	unlock, err := verrou.DataDir(data)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer unlock()
	note("start control=" + strconv.FormatBool(control))
	if mode == "crash" {
		fmt.Fprintln(os.Stderr, "panic: la version "+commit+" ne démarre pas")
		return 2
	}
	stop := make(chan struct{})
	var once sync.Once
	quit := func() { once.Do(func() { close(stop) }) }
	go func() {
		s := bufio.NewScanner(os.Stdin)
		for s.Scan() {
			note(s.Text())
		}
		quit()
	}()
	sig := make(chan os.Signal, 1)
	notify(sig)
	go func() { <-sig; quit() }()
	if mode == "hang" {
		<-stop
		return 0
	}
	path := filepath.Join(data, "newton.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)")
	if err != nil {
		return 1
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	st, err := storetest.Open(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer st.Close()
	switch mode {
	case "tickets": // une migration qui perd les tickets
		db.Exec(`DELETE FROM tickets`)
	case "schema": // une migration passée, mais pas jusqu'au schéma attendu
		db.Exec(`PRAGMA user_version = 3`)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /controle", func(w http.ResponseWriter, _ *http.Request) {
		h, err := st.Health()
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		r := update.ControlReport{Commit: commit, Health: h}
		switch mode {
		case "commit":
			r.Commit = "autre"
		case "schema":
			r.Expected = h.Expected
		case "corrupt":
			r.Sound = false
		}
		json.NewEncoder(w).Encode(r)
	})
	mux.HandleFunc("GET /projets", func(w http.ResponseWriter, _ *http.Request) {
		if mode == "pages" {
			http.Error(w, "boum", 500)
			return
		}
		io.WriteString(w, "ok")
	})
	go http.Serve(ln, mux)
	// La version en service demande la bascule quand le test a posé le fichier « demande ».
	for {
		select {
		case <-stop:
			note("stop")
			return 0
		case <-time.After(20 * time.Millisecond):
		}
		if mode == "crashlater" {
			return 3
		}
		target, err := os.ReadFile(filepath.Join(data, "demande"))
		if err != nil || control {
			continue
		}
		os.Remove(filepath.Join(data, "demande"))
		d := update.DirOf(data)
		s, _ := d.State()
		s.Pending = &update.Pending{Attempt: "t-" + string(target), Commit: string(target), From: commit, Started: time.Now()}
		if err := d.SaveState(s); err != nil {
			return 1
		}
		note("stop")
		return update.ExitUpdate
	}
}

type rig struct {
	t      *testing.T
	data   string
	d      update.Dir
	addr   string
	cancel context.CancelFunc
	done   chan int
}

// newRig installe la version « vieux » avec une base contenant un projet Newton et un ticket.
func newRig(t *testing.T) *rig {
	t.Helper()
	data := t.TempDir()
	r := &rig{t: t, data: data, d: update.DirOf(data)}
	st, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	p, _ := st.CreateProject("newton", "u", "main")
	st.SetNewton(p.ID, true)
	if _, err := st.CreateTicket(p.ID, "feature", "Créé juste avant", "d"); err != nil {
		t.Fatal(err)
	}
	st.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r.addr = ln.Addr().String()
	ln.Close()
	r.version("vieux", "ok")
	if err := r.d.Switch("vieux"); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rig) version(commit, mode string) {
	r.t.Helper()
	self, err := os.Executable()
	if err != nil {
		r.t.Fatal(err)
	}
	script := filepath.Join(r.t.TempDir(), "newton")
	content := fmt.Sprintf("#!/bin/sh\n%s=%s %s=%s exec '%s' \"$@\"\n", envMode, mode, envCommit, commit, self)
	if err := os.WriteFile(script, []byte(content), 0o700); err != nil {
		r.t.Fatal(err)
	}
	if err := r.d.Add(commit, script); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) start(timeout time.Duration) {
	r.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	r.cancel, r.done = cancel, done
	go func() {
		code, err := lanceur.Run(ctx, lanceur.Options{DataDir: r.data, Addr: r.addr, Stdout: io.Discard, Stderr: io.Discard, ControlTimeout: timeout})
		if err != nil {
			r.t.Log(err)
		}
		done <- code
	}()
	r.t.Cleanup(cancel)
}

func (r *rig) stop() int {
	r.t.Helper()
	r.cancel()
	select {
	case code := <-r.done:
		return code
	case <-time.After(20 * time.Second):
		r.t.Fatal("le lanceur ne s'arrête pas")
		return 0
	}
}

func (r *rig) log() string {
	b, _ := os.ReadFile(filepath.Join(r.data, "faux.log"))
	return string(b)
}

func (r *rig) wait(what string, cond func() bool) {
	r.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !cond(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			r.t.Fatalf("délai dépassé : %s\n%s", what, r.log())
		}
	}
}

func (r *rig) state() update.State {
	r.t.Helper()
	s, err := r.d.State()
	if err != nil {
		r.t.Fatal(err)
	}
	return s
}

func (r *rig) tickets() int {
	r.t.Helper()
	c, err := store.Backup(filepath.Join(r.data, "newton.db"), filepath.Join(r.t.TempDir(), "lecture.db"))
	if err != nil {
		r.t.Fatal(err)
	}
	return c.Tickets
}

// request asks the running version to switch to commit. The rename makes the file appear already filled:
// the fake Newton polls it and must never read it empty.
func (r *rig) request(commit string) {
	r.t.Helper()
	path := filepath.Join(r.data, "demande")
	if err := os.WriteFile(path+".tmp", []byte(commit), 0o600); err != nil {
		r.t.Fatal(err)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		r.t.Fatal(err)
	}
}

// update demande la bascule à la version en service et attend son résultat.
func (r *rig) update(commit string) store.Update {
	r.t.Helper()
	r.wait("version en service prête", func() bool { return strings.Contains(r.log(), "vieux start") && responds(r.addr) })
	r.request(commit)
	r.wait("résultat", func() bool { s := r.state(); return s.Result != nil && s.Pending == nil })
	return *r.state().Result
}

func responds(addr string) bool {
	resp, err := http.Get("http://" + addr + "/controle")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return true
}

func TestSuccessfulSwitch(t *testing.T) {
	r := newRig(t)
	r.version("neuf", "ok")
	r.start(20 * time.Second)
	res := r.update("neuf")
	if !res.OK || res.Commit != "neuf" || res.From != "vieux" || res.RolledBack || r.d.Current() != "neuf" || r.state().Previous != "vieux" {
		t.Fatalf("%+v %s", res, r.d.Current())
	}
	r.wait("confirmation", func() bool { return strings.Contains(r.log(), "neuf confirme") })
	if !strings.Contains(r.log(), "neuf start control=true") || r.tickets() != 1 {
		t.Fatal(r.log())
	}
	saved, _ := os.ReadDir(r.d.Backups())
	if len(saved) != 1 {
		t.Fatal(saved)
	}
	if info, _ := saved[0].Info(); info.Mode().Perm() != 0o600 {
		t.Fatal(info.Mode())
	}
	if code := r.stop(); code != 0 || !strings.Contains(r.log(), "neuf stop") {
		t.Fatal(code, r.log())
	}
}

func TestBrokenVersionsAreRolledBack(t *testing.T) {
	for mode, want := range map[string]struct{ stage, text string }{
		"crash":   {store.StageDemarrage, "ne démarre pas"},
		"hang":    {store.StageDemarrage, "aucune réponse"},
		"commit":  {store.StageControle, "version « autre »"},
		"schema":  {store.StageControle, "schéma 3"},
		"corrupt": {store.StageControle, "abîmée"},
		"tickets": {store.StageControle, "1 tickets attendus, 0 retrouvés"},
		"pages":   {store.StageControle, "/projets : HTTP 500"},
	} {
		t.Run(mode, func(t *testing.T) {
			// Not parallel: each case writes and runs its own scripts. A process started by another case meanwhile
			// briefly holds a copy of the open files: "text file busy" on a script, or a data directory still locked.
			r := newRig(t)
			r.version("neuf", mode)
			timeout := 20 * time.Second
			if mode == "hang" {
				timeout = 2 * time.Second
			}
			r.start(timeout)
			res := r.update("neuf")
			if res.OK || !res.RolledBack || res.Stage != want.stage || !strings.Contains(res.Error, want.text) {
				t.Fatalf("%+v", res)
			}
			if r.d.Current() != "vieux" || r.tickets() != 1 {
				t.Fatal(r.d.Current(), r.tickets())
			}
			// L'ancienne version repart, hors contrôle, et répond.
			r.wait("ancienne version relancée", func() bool {
				return strings.Count(r.log(), "vieux start control=false") == 2 && responds(r.addr)
			})
			if code := r.stop(); code != 0 {
				t.Fatal(code)
			}
		})
	}
}

// Sauvegarde impossible : c'est un échec, sans retour arrière, et l'ancienne version repart.
func TestBackupFailure(t *testing.T) {
	r := newRig(t)
	r.version("neuf", "ok")
	r.start(20 * time.Second)
	r.wait("prête", func() bool { return responds(r.addr) })
	if err := os.Remove(r.d.Backups()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(r.data, "nulle", "part"), r.d.Backups()); err != nil {
		t.Fatal(err)
	}
	res := r.update("neuf")
	if res.OK || res.RolledBack || res.Stage != store.StageSauvegarde || r.d.Current() != "vieux" {
		t.Fatalf("%+v", res)
	}
	r.wait("relancée", func() bool { return strings.Count(r.log(), "vieux start") == 2 && responds(r.addr) })
	r.stop()
}

// interrupted prépare l'état laissé par un arrêt du lanceur ou de la machine au milieu d'une mise à jour.
func (r *rig) interrupted(backedUp bool) {
	r.t.Helper()
	r.version("neuf", "ok")
	p := &update.Pending{Attempt: "t1", Commit: "neuf", From: "vieux", Started: time.Now()}
	if backedUp {
		p.Backup = filepath.Join(r.d.Backups(), "t1.db")
		counts, err := store.Backup(filepath.Join(r.data, "newton.db"), p.Backup)
		if err != nil {
			r.t.Fatal(err)
		}
		p.Counts = counts
		// La nouvelle version a déjà écrit dans la base.
		st, err := storetest.Open(filepath.Join(r.data, "newton.db"))
		if err != nil {
			r.t.Fatal(err)
		}
		if _, err := st.CreateTicket(1, "bug", "Écrit par la version non confirmée", "d"); err != nil {
			r.t.Fatal(err)
		}
		st.Close()
	}
	if err := r.d.SaveState(update.State{Pending: p}); err != nil {
		r.t.Fatal(err)
	}
}

func TestInterruptedSwitch(t *testing.T) {
	for _, backedUp := range []bool{false, true} {
		r := newRig(t)
		r.interrupted(backedUp)
		r.start(20 * time.Second)
		r.wait("démarrage", func() bool { return responds(r.addr) })
		res := r.state().Result
		if res == nil || res.OK || res.Stage != store.StageInterruption || res.RolledBack != backedUp || r.state().Pending != nil {
			t.Fatalf("%v %+v", backedUp, res)
		}
		if r.d.Current() != "vieux" || r.tickets() != 1 || strings.Contains(r.log(), "neuf start") {
			t.Fatal(r.d.Current(), r.tickets(), r.log())
		}
		r.stop()
	}
}

// Le lien a déjà changé : la mise à jour était confirmée.
func TestInterruptedAfterConfirmation(t *testing.T) {
	r := newRig(t)
	r.interrupted(true)
	if err := r.d.Switch("neuf"); err != nil {
		t.Fatal(err)
	}
	r.start(20 * time.Second)
	r.wait("démarrage", func() bool { return responds(r.addr) })
	res := r.state().Result
	if res == nil || !res.OK || r.state().Previous != "vieux" || r.tickets() != 2 || !strings.Contains(r.log(), "neuf start control=false") {
		t.Fatal(res, r.log())
	}
	r.stop()
}

// Arrêter le lanceur pendant le contrôle laisse la bascule en attente : retour arrière au démarrage suivant.
func TestStopDuringControl(t *testing.T) {
	r := newRig(t)
	r.version("neuf", "hang")
	r.start(time.Minute)
	r.wait("prête", func() bool { return responds(r.addr) })
	r.request("neuf")
	r.wait("contrôle", func() bool { return strings.Contains(r.log(), "neuf start control=true") })
	r.stop()
	if s := r.state(); s.Pending == nil || s.Pending.Backup == "" || s.Result != nil {
		t.Fatalf("%+v", s)
	}
	r.start(time.Minute)
	r.wait("retour", func() bool { return r.state().Result != nil && responds(r.addr) })
	if res := r.state().Result; res.Stage != store.StageInterruption || !res.RolledBack || r.d.Current() != "vieux" {
		t.Fatalf("%+v", res)
	}
	r.stop()
}

// Hors mise à jour, le code de sortie de Newton est celui du lanceur.
func TestExitCodeIsPassedOn(t *testing.T) {
	r := newRig(t)
	r.version("vieux", "crashlater")
	r.start(time.Second)
	select {
	case code := <-r.done:
		if code != 3 {
			t.Fatal(code)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("le lanceur ne sort pas")
	}
}
