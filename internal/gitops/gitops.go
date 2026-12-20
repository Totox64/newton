// Package gitops pilote git pour les clones et les worktrees de Newton.
package gitops

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	// Jamais de question posée au terminal : une demande d'identifiants doit échouer tout de suite.
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s : %w : %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

// Clone clone remoteURL dans dir et renvoie la branche par défaut du dépôt distant.
// En cas d'échec, dir n'existe pas.
func Clone(ctx context.Context, remoteURL, dir string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return "", err
	}
	if _, err := git(ctx, "", "clone", "--", remoteURL, dir); err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	ref, err := git(ctx, dir, "symbolic-ref", "--short", "refs/remotes/origin/HEAD")
	if err != nil {
		os.RemoveAll(dir)
		return "", fmt.Errorf("branche par défaut introuvable (dépôt vide ?) : %w", err)
	}
	return strings.TrimPrefix(ref, "origin/"), nil
}

// Fetch met à jour les branches distantes du clone.
func Fetch(ctx context.Context, repoDir string) error {
	_, err := git(ctx, repoDir, "fetch", "--prune", "origin")
	return err
}

// AddWorktree crée le worktree worktreeDir sur une nouvelle branche partant de origin/baseBranch.
// Si le worktree existe déjà sur cette branche, il est gardé tel quel.
func AddWorktree(ctx context.Context, repoDir, worktreeDir, branch, baseBranch string) error {
	if current, err := git(ctx, worktreeDir, "branch", "--show-current"); err == nil && current == branch {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(worktreeDir), 0o755); err != nil {
		return err
	}
	// -B : la branche est (re)créée, ce qui permet de relancer après un échec à mi-chemin.
	_, err := git(ctx, repoDir, "worktree", "add", "-B", branch, worktreeDir, "origin/"+baseBranch)
	return err
}

// RemoveWorktree supprime le worktree puis sa branche locale.
func RemoveWorktree(ctx context.Context, repoDir, worktreeDir, branch string) error {
	if _, err := git(ctx, repoDir, "worktree", "remove", "--force", worktreeDir); err != nil {
		return err
	}
	_, err := git(ctx, repoDir, "branch", "-D", branch)
	return err
}

var accents = strings.NewReplacer(
	"à", "a", "â", "a", "ä", "a", "ç", "c", "é", "e", "è", "e", "ê", "e", "ë", "e",
	"î", "i", "ï", "i", "ô", "o", "ö", "o", "ù", "u", "û", "u", "ü", "u", "ÿ", "y", "œ", "oe", "æ", "ae")

const maxSlug = 40

// BranchName renvoie le nom de branche d'un ticket : newton/<id>-<titre simplifié>.
func BranchName(ticketID int64, title string) string {
	var b strings.Builder
	dash := false
	for _, r := range accents.Replace(strings.ToLower(title)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		} else {
			dash = true
		}
	}
	slug := b.String()
	if len(slug) > maxSlug {
		slug = strings.TrimRight(slug[:maxSlug], "-")
	}
	if slug == "" {
		return fmt.Sprintf("newton/%d", ticketID)
	}
	return fmt.Sprintf("newton/%d-%s", ticketID, slug)
}
