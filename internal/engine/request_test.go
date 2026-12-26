package engine_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"newton/internal/gitops"
	"newton/internal/store"
)

// The first agent after an edit gets the whole new request, and the branch is named after the new title, even when an
// interrupted start left a worktree on the old one.
func TestFirstAgentGetsTheEditedRequest(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "Ancien titre")
	dir := b.e.UserPiecesDir(tk.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "retiree.txt"), []byte("x"), 0o444)
	wt := filepath.Join(b.data, "worktrees", "boutique", itoa(tk.ID))
	if err := gitops.AddWorktree(context.Background(), filepath.Join(b.data, "repos", "boutique"), wt,
		gitops.BranchName(tk.ID, tk.Title), "main"); err != nil {
		t.Fatal(err)
	}
	swap := func() error {
		if err := os.Remove(filepath.Join(dir, "retiree.txt")); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, "ajoutee.txt"), []byte("y"), 0o444)
	}
	if err := b.s.EditRequest(tk.ID, store.Request{Kind: "bug", Title: "Nouveau titre", Description: "Nouvelle description"}, swap); err != nil {
		t.Fatal(err)
	}
	b.drain()
	calls := b.f.all()
	if len(calls) == 0 {
		t.Fatal("aucun agent lancé : " + b.reload(t, tk.ID).Error)
	}
	p := calls[0].Prompt
	for _, want := range []string{"(bug)", "Nouveau titre", "Nouvelle description", "ajoutee.txt"} {
		if !strings.Contains(p, want) {
			t.Error("absent de la consigne : " + want)
		}
	}
	for _, gone := range []string{"Ancien titre", "description de", "retiree.txt"} {
		if strings.Contains(p, gone) {
			t.Error("resté dans la consigne : " + gone)
		}
	}
	if got := b.reload(t, tk.ID); got.Branch != gitops.BranchName(tk.ID, "Nouveau titre") {
		t.Fatal(got.Branch)
	}
}
