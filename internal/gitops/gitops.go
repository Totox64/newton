// Package gitops pilote git pour les clones et les worktrees de Newton.
package gitops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Timeout est la durée maximale d'une commande git. Un réseau bloqué ne doit pas bloquer un ticket.
var Timeout = 5 * time.Minute

// gitEnv prépare l'environnement de git pour qu'il n'attende jamais de saisie :
// une demande d'identifiants, de phrase secrète ou de clé d'hôte doit échouer tout de suite.
func gitEnv(environ []string) []string {
	env := append([]string{}, environ...)
	env = append(env, "GIT_TERMINAL_PROMPT=0")
	for _, kv := range environ {
		if strings.HasPrefix(kv, "GIT_SSH_COMMAND=") && kv != "GIT_SSH_COMMAND=" {
			return env // réglage de l'utilisateur respecté
		}
	}
	return append(env, "GIT_SSH_COMMAND=ssh -oBatchMode=yes")
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = gitEnv(os.Environ())
	// Groupe de processus propre : au dépassement du délai, ssh et les autres enfants de git sont arrêtés aussi.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("git %s : délai de %s dépassé", args[0], Timeout)
		}
		return strings.TrimSpace(stdout.String()), fmt.Errorf("git %s : %w : %s", args[0], err, strings.TrimSpace(stderr.String()))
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

// Mirror copie le dépôt src en dépôt nu dans dst (instance de test : on pousse dans la copie, jamais dans src).
func Mirror(ctx context.Context, src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if _, err := git(ctx, "", "clone", "--bare", "--no-hardlinks", "--quiet", "--", src, dst); err != nil {
		os.RemoveAll(dst)
		return err
	}
	return nil
}

// Fetch met à jour les branches distantes du clone.
func Fetch(ctx context.Context, repoDir string) error {
	_, err := git(ctx, repoDir, "fetch", "--prune", "origin")
	return err
}

// AddWorktree crée le worktree worktreeDir sur une nouvelle branche partant de origin/baseBranch.
// Si le worktree existe déjà sur cette branche, il est gardé tel quel. A worktree left on another branch, by a start
// cut before the ticket was renamed, is removed first, with that branch.
func AddWorktree(ctx context.Context, repoDir, worktreeDir, branch, baseBranch string) error {
	// The .git file tells a worktree from a plain directory, where git would answer for an enclosing repository.
	if _, err := os.Stat(filepath.Join(worktreeDir, ".git")); err == nil {
		current, err := git(ctx, worktreeDir, "branch", "--show-current")
		if err == nil && current == branch {
			return nil
		}
		if err == nil {
			if err := RemoveWorktree(ctx, repoDir, worktreeDir, current); err != nil {
				return err
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(worktreeDir), 0o755); err != nil {
		return err
	}
	// -B : la branche est (re)créée, ce qui permet de relancer après un échec à mi-chemin.
	_, err := git(ctx, repoDir, "worktree", "add", "-B", branch, worktreeDir, "origin/"+baseBranch)
	return err
}

// RemoveWorktree supprime le worktree puis sa branche locale. Ce qui est déjà supprimé n'est pas une erreur.
func RemoveWorktree(ctx context.Context, repoDir, worktreeDir, branch string) error {
	if _, err := os.Stat(worktreeDir); err == nil {
		if _, err := git(ctx, repoDir, "worktree", "remove", "--force", worktreeDir); err != nil {
			return err
		}
	} else if _, err := git(ctx, repoDir, "worktree", "prune"); err != nil {
		return err
	}
	if _, err := git(ctx, repoDir, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
		return nil // branche déjà supprimée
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
