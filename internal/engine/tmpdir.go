package engine

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"newton/internal/runner"
	"newton/internal/store"
)

// Each agent has its own /tmp: a directory under <data>/tmp, mounted over /tmp for it alone. It is named
// t<ticket>, kept from one run to the next only for a run that will resume its session, or p<run> for a project
// run, which never resumes.

func (e *Engine) tmpRoot() string {
	root := filepath.Join(e.d.DataDir, "tmp")
	if abs, err := filepath.Abs(root); err == nil {
		return abs
	}
	return root
}

func (e *Engine) ticketTmp(id int64) string {
	return filepath.Join(e.tmpRoot(), "t"+strconv.FormatInt(id, 10))
}

func (e *Engine) runTmp(runID int64) string {
	return filepath.Join(e.tmpRoot(), "p"+strconv.FormatInt(runID, 10))
}

// prepareTmp creates dir for a run and returns it, or "" when the agent keeps the /tmp of the machine.
func (e *Engine) prepareTmp(dir string) string {
	if !e.privateTmp() {
		return ""
	}
	if err := runner.PrepareTmp(dir); err != nil {
		e.logErr("dossier temporaire de l'agent", err)
		return ""
	}
	return dir
}

// privateTmp reports whether agents can have their own /tmp. It is found out once, and the reason why not is
// logged then.
func (e *Engine) privateTmp() bool {
	e.tmpOnce.Do(func() {
		if err := e.probeTmp(); err != nil {
			e.d.Log.Warn("les agents partagent le /tmp de la machine", "raison", err)
			return
		}
		e.tmpPrivate = true
	})
	return e.tmpPrivate
}

func (e *Engine) probeTmp() error {
	// What is under /tmp would disappear from the agent's sight.
	cli := e.d.ClaudeBin
	if path, err := exec.LookPath(cli); err == nil {
		cli = path
	}
	for _, path := range []string{e.d.DataDir, e.d.RunDir, cli, e.d.Self} {
		if underTmp(path) {
			return errors.New(path + " est sous /tmp")
		}
	}
	probe := filepath.Join(e.tmpRoot(), "essai-"+e.instance)
	if err := runner.PrepareTmp(probe); err != nil {
		return err
	}
	defer os.Remove(probe)
	return runner.ProbeTmp(probe)
}

// underTmp reports whether path, or what it links to, is under /tmp. A bare command name is not.
func underTmp(path string) bool {
	if !strings.ContainsRune(path, filepath.Separator) {
		return false
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		real = abs
	}
	for _, p := range []string{abs, real} {
		if p == "/tmp" || strings.HasPrefix(p, "/tmp/") {
			return true
		}
	}
	return false
}

// removeTmp stops what still runs on this /tmp and deletes it. A failure is logged: it changes neither the result
// of the agent nor the ticket, and is tried again at the next end or start.
func (e *Engine) removeTmp(dir string) {
	e.logErr("suppression des fichiers temporaires de l'agent", runner.RemoveTmp(dir))
}

// keepTmp reports whether the next run of the ticket will resume the session of its last one, and so needs its
// temporary files: the same agent, stopped by Newton, by the quota or by a question.
func (e *Engine) keepTmp(t store.Ticket) (bool, error) {
	last, ok, err := e.d.Store.LastRun(t.ID)
	if err != nil || !ok || t.Archived || last.Agent != t.Agent {
		return false, err
	}
	return last.Status == "interrupted" || last.Status == "quota" || last.Status == "question", nil
}

// settleTicketTmp deletes the temporary files of a ticket once no run will resume on them. In doubt, they are kept.
func (e *Engine) settleTicketTmp(ticketID int64) {
	t, err := e.d.Store.Ticket(ticketID)
	if errors.Is(err, store.ErrNotFound) {
		e.removeTmp(e.ticketTmp(ticketID))
		return
	}
	if err == nil {
		var keep bool
		if keep, err = e.keepTmp(t); err == nil && !keep {
			e.removeTmp(e.ticketTmp(ticketID))
		}
	}
	e.logErr("fichiers temporaires du ticket", err)
}

// tmpDirs lists the temporary directories of the agents.
func (e *Engine) tmpDirs() []string {
	entries, err := os.ReadDir(e.tmpRoot())
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			e.logErr("lecture des dossiers temporaires", err)
		}
		return nil
	}
	var dirs []string
	for _, en := range entries {
		dirs = append(dirs, filepath.Join(e.tmpRoot(), en.Name()))
	}
	return dirs
}

// killTmps stops what a previous instance left running on the /tmp of its agents. KillOrphans does not see a
// Chrome, which erases its environment.
func (e *Engine) killTmps() {
	for _, dir := range e.tmpDirs() {
		_, err := runner.KillTmp(dir)
		e.logErr("arrêt des processus restés d'un agent", err)
	}
}

// cleanTmps deletes the temporary directories that no run will resume on. Call it once the cut runs are recorded.
func (e *Engine) cleanTmps() {
	for _, dir := range e.tmpDirs() {
		if name, ok := strings.CutPrefix(filepath.Base(dir), "t"); ok {
			if id, err := strconv.ParseInt(name, 10, 64); err == nil {
				e.settleTicketTmp(id)
				continue
			}
		}
		e.removeTmp(dir)
	}
}
