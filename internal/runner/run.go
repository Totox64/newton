package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

var (
	// ErrTimeout : l'exécution a dépassé sa durée maximale et a été arrêtée.
	ErrTimeout = errors.New("durée maximale de l'exécution dépassée")
	// ErrCanceled : l'exécution a été arrêtée parce que Newton s'arrête.
	ErrCanceled = errors.New("exécution interrompue par l'arrêt de Newton")
	// ErrKilled : le CLI a été tué par SIGKILL sans que Newton l'ait demandé (le système, au plafond mémoire).
	ErrKilled = errors.New("le CLI a été tué (SIGKILL)")
)

const stderrTail = 2000

// Run lance le CLI et attend son résultat. Un code de sortie non nul accompagné d'un résultat
// lisible n'est pas une erreur : le résultat porte IsError. La durée du résultat est mesurée ici, du lancement
// du CLI à sa fin, attente dans la file comprise, y compris quand l'exécution échoue ou est coupée.
func Run(ctx context.Context, s Spec) (Result, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	if s.Timeout > 0 {
		go watchDeadline(ctx, cancel, s.Timeout, s.Waited)
	}

	cmd := Command(ctx, s, os.Environ())
	// Groupe de processus propre, pour arrêter aussi ce que l'agent a lancé.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	errOut := &tail{max: stderrTail}
	cmd.Stderr = errOut
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, fmt.Errorf("lancement du CLI : %w", err)
	}
	begin := time.Now()
	if err := cmd.Start(); err != nil {
		return Result{}, fmt.Errorf("lancement du CLI %q : %w", s.Binary, err)
	}
	out := &counter{r: stdout}
	res, parseErr := parseStream(out, s.OnContext)
	waitErr := cmd.Wait()
	if out.n == 0 && notExecuted(waitErr) {
		res.CostKind = "" // the CLI never ran: it cost nothing
	}
	res.DurationMS = time.Since(begin).Milliseconds()
	// Rien de ce que l'agent a lancé ne lui survit : son groupe de processus, puis tout ce qui porte son marqueur,
	// puis tout ce qui a son /tmp privé.
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	KillMarked(s.Mark)
	if s.TmpDir != "" {
		KillTmp(s.TmpDir) // a survivor is reported when the directory is removed
	}

	if errors.Is(context.Cause(ctx), errDeadline) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return res, fmt.Errorf("%w (%s)", ErrTimeout, s.Timeout)
	}
	if ctx.Err() != nil {
		return res, ErrCanceled
	}
	if parseErr != nil {
		detail := strings.TrimSpace(errOut.String())
		if waitErr != nil {
			detail = strings.TrimSpace(waitErr.Error() + " " + detail)
		}
		if killedBySIGKILL(waitErr) {
			return res, fmt.Errorf("%w : %w : %s", ErrKilled, parseErr, detail)
		}
		return res, fmt.Errorf("%w : %s", parseErr, detail)
	}
	return res, nil
}

var errDeadline = errors.New("durée maximale")

// watchDeadline annule ctx quand la durée maximale est dépassée. L'échéance est début + timeout + temps d'attente
// dans la file : elle glisse tant que des commandes attendent.
func watchDeadline(ctx context.Context, cancel context.CancelCauseFunc, timeout time.Duration, waited func() time.Duration) {
	begin := time.Now()
	for {
		left := timeout - time.Since(begin)
		if waited != nil {
			left += waited()
		}
		if left <= 0 {
			cancel(errDeadline)
			return
		}
		// Pendant une attente l'échéance recule : on revérifie au plus tard toutes les 250 ms.
		timer := time.NewTimer(min(left, 250*time.Millisecond))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// notExecuted reports the exit codes of a shell that could not run a command: 126 (not executable) and 127 (not
// found). Behind a wrapper the start succeeds, so this is the only sign that the CLI did not run.
func notExecuted(err error) bool {
	var ee *exec.ExitError
	return errors.As(err, &ee) && (ee.ExitCode() == 126 || ee.ExitCode() == 127)
}

// counter counts the bytes read from r.
type counter struct {
	r io.Reader
	n int
}

func (c *counter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

// killedBySIGKILL dit si le processus s'est terminé sur un signal SIGKILL.
func killedBySIGKILL(err error) bool {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return false
	}
	ws, ok := ee.Sys().(syscall.WaitStatus)
	return ok && ws.Signaled() && ws.Signal() == syscall.SIGKILL
}

// tail garde les derniers octets écrits.
type tail struct {
	max int
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = t.buf[len(t.buf)-t.max:]
	}
	return len(p), nil
}

func (t *tail) String() string { return string(t.buf) }
