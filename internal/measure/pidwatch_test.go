package measure_test

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"newton/internal/measure"
)

func TestWaitPid(t *testing.T) {
	// Lancé par un autre processus (sh, qui se détache) : ce n'est pas un fils du test.
	out, err := exec.Command("sh", "-c", "sleep 0.3 </dev/null >/dev/null 2>&1 & echo $!").Output()
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	start := time.Now()
	if err := measure.WaitPid(context.Background(), pid); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 150*time.Millisecond || d > 3*time.Second {
		t.Fatal(d)
	}
}

func TestWaitPidAlreadyDead(t *testing.T) {
	c := exec.Command("true")
	c.Run()
	start := time.Now()
	if err := measure.WaitPid(context.Background(), c.Process.Pid); err != nil || time.Since(start) > 200*time.Millisecond {
		t.Fatal(err, time.Since(start))
	}
}

func TestWaitPidCanceled(t *testing.T) {
	c := exec.Command("sleep", "5")
	c.Start()
	defer func() { c.Process.Kill(); c.Wait() }()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := measure.WaitPid(ctx, c.Process.Pid); err == nil {
		t.Fatal("attendu : une erreur")
	}
}
