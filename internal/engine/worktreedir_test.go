package engine_test

import (
	"testing"

	"newton/internal/engine"
)

func TestWorktreeDir(t *testing.T) {
	t.Parallel()
	if got := engine.WorktreeDir("/d", "p", 0); got != "/d/worktrees/p/eclaireur" {
		t.Fatal(got)
	}
	if got := engine.WorktreeDir("/d", "p", 9); got != "/d/worktrees/p/9" {
		t.Fatal(got)
	}
}
