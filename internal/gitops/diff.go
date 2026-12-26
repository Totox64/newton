package gitops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// Change est un fichier changé par le ticket.
type Change struct {
	Status  byte   // 'A', 'M', 'D', 'R' (renommage), 'C' (copie) ou 'T' (type)
	Path    string // chemin après le changement
	OldPath string // chemin avant un renommage ou une copie
}

// ChangedFiles liste les fichiers que les commits du ticket changent par rapport à base (par exemple origin/main).
// Les changements non commités ne comptent pas : ils ne partiraient pas avec la branche.
func ChangedFiles(ctx context.Context, worktree, base string) ([]Change, error) {
	out, err := git(ctx, worktree, "diff", "--name-status", "-M", "-z", base+"...HEAD")
	if err != nil {
		return nil, err
	}
	fields := strings.Split(strings.TrimRight(out, "\x00"), "\x00")
	var changes []Change
	for i := 0; i < len(fields) && fields[i] != ""; {
		status := fields[i]
		c := Change{Status: status[0]}
		if c.Status == 'R' || c.Status == 'C' {
			if i+2 >= len(fields) {
				return nil, fmt.Errorf("git diff : sortie illisible")
			}
			c.OldPath, c.Path = fields[i+1], fields[i+2]
			i += 3
		} else {
			if i+1 >= len(fields) {
				return nil, fmt.Errorf("git diff : sortie illisible")
			}
			c.Path = fields[i+1]
			i += 2
		}
		changes = append(changes, c)
	}
	return changes, nil
}

// DiffHash rend l'empreinte SHA-256 du diff de paths entre base et HEAD, ou "" si paths est vide.
func DiffHash(ctx context.Context, worktree, base string, paths []string) (string, error) {
	if len(paths) == 0 {
		return "", nil
	}
	out, err := git(ctx, worktree, append([]string{"diff", base + "...HEAD", "--"}, paths...)...)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(out))
	return hex.EncodeToString(sum[:]), nil
}

// AddDetached crée un worktree temporaire détaché sur ref, en remplaçant un reste éventuel au même endroit.
func AddDetached(ctx context.Context, repoDir, dir, ref string) error {
	RemoveDetached(ctx, repoDir, dir)
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	_, err := git(ctx, repoDir, "worktree", "add", "--detach", dir, ref)
	return err
}

// RemoveDetached supprime un worktree temporaire. Un worktree déjà absent n'est pas une erreur.
func RemoveDetached(ctx context.Context, repoDir, dir string) error {
	if _, err := os.Stat(dir); err == nil {
		if _, err := git(ctx, repoDir, "worktree", "remove", "--force", dir); err != nil {
			return err
		}
	}
	_, err := git(ctx, repoDir, "worktree", "prune")
	return err
}

// Ahead rend le nombre de commits de HEAD absents de base.
func Ahead(ctx context.Context, worktree, base string) (int, error) {
	out, err := git(ctx, worktree, "rev-list", "--count", base+"..HEAD")
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(out)
}

// Head rend le commit courant du worktree.
func Head(ctx context.Context, worktree string) (string, error) {
	return git(ctx, worktree, "rev-parse", "HEAD")
}

// RevParse rend le commit désigné par ref.
func RevParse(ctx context.Context, dir, ref string) (string, error) {
	return git(ctx, dir, "rev-parse", "--verify", ref+"^{commit}")
}

// Push pousse la branche du ticket, en forçant seulement si la branche distante est encore à expected
// (vide : elle ne doit pas exister). Le Développeur a pu reprendre la branche principale par rebase,
// mais un commit poussé par quelqu'un d'autre entre-temps fait échouer le push au lieu d'être écrasé.
func Push(ctx context.Context, worktree, branch, expected string) error {
	_, err := git(ctx, worktree, "push", "--force-with-lease=refs/heads/"+branch+":"+expected, "origin", branch+":refs/heads/"+branch)
	return err
}

// RemoteHead rend le commit de la branche sur le dépôt distant, ou "" si elle n'y est pas.
func RemoteHead(ctx context.Context, repoDir, branch string) (string, error) {
	out, err := git(ctx, repoDir, "ls-remote", "--heads", "origin", "refs/heads/"+branch)
	if err != nil || out == "" {
		return "", err
	}
	return strings.Fields(out)[0], nil
}

// DeleteRemoteBranch supprime la branche du dépôt distant. Une branche déjà absente n'est pas une erreur.
func DeleteRemoteBranch(ctx context.Context, repoDir, branch string) error {
	out, err := git(ctx, repoDir, "ls-remote", "--heads", "origin", "refs/heads/"+branch)
	if err != nil {
		return err
	}
	if out == "" {
		return nil
	}
	_, err = git(ctx, repoDir, "push", "origin", "--delete", branch)
	return err
}

// Conflicts dit si la branche entre en conflit avec origin/base. Le clone doit être à jour (Fetch).
func Conflicts(ctx context.Context, repoDir, base, branch string) (bool, error) {
	// merge-tree also exits with 1 when a ref does not exist: both are checked first, so that 1 means a conflict.
	for _, ref := range []string{"origin/" + base, branch} {
		if _, err := RevParse(ctx, repoDir, ref); err != nil {
			return false, fmt.Errorf("référence %s introuvable : %w", ref, err)
		}
	}
	_, err := git(ctx, repoDir, "merge-tree", "--write-tree", "origin/"+base, branch)
	var exit *exec.ExitError
	switch {
	case err == nil:
		return false, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return true, nil
	}
	return false, err
}

// IsAncestor tells whether sha is still in the history of the worktree's HEAD. A commit that no longer exists is
// not.
func IsAncestor(ctx context.Context, worktree, sha string) (bool, error) {
	_, err := git(ctx, worktree, "merge-base", "--is-ancestor", sha, "HEAD")
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit) && (exit.ExitCode() == 1 || exit.ExitCode() == 128):
		return false, nil
	}
	return false, err
}

// ChangedSince tells whether the branch's own commits changed something since sha, leaving out what comes from base.
// A clean merge of base changes nothing; a conflict resolved by hand does.
func ChangedSince(ctx context.Context, worktree, sha, base string) (bool, error) {
	out, err := git(ctx, worktree, "log", "--cc", "--format=", sha+"..HEAD", "--not", base, "--")
	return out != "", err
}

// DiffersFrom tells whether the files of HEAD differ from those of sha, including what comes from the main branch.
func DiffersFrom(ctx context.Context, worktree, sha string) (bool, error) {
	out, err := git(ctx, worktree, "diff", "--name-only", sha+"..HEAD", "--")
	return out != "", err
}

// SquashMerge fusionne la branche en un seul commit sur base et le pousse, sans passer par une plateforme.
// Le travail se fait dans un worktree temporaire, supprimé dans tous les cas.
func SquashMerge(ctx context.Context, repoDir, base, branch, message string) (err error) {
	if err := Fetch(ctx, repoDir); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "newton-fusion-*")
	if err != nil {
		return err
	}
	os.Remove(tmp) // git worktree add veut créer le dossier lui-même
	if _, err := git(ctx, repoDir, "worktree", "add", "--detach", tmp, "origin/"+base); err != nil {
		return err
	}
	defer func() {
		if _, rmErr := git(context.Background(), repoDir, "worktree", "remove", "--force", tmp); rmErr != nil && err == nil {
			err = rmErr
		}
	}()
	if _, err := git(ctx, tmp, "merge", "--squash", branch); err != nil {
		return err
	}
	// Rien à fusionner : la branche l'a déjà été (reprise après un arrêt entre la fusion et le nettoyage).
	if _, err := git(ctx, tmp, "diff", "--cached", "--quiet"); err == nil {
		return nil
	}
	if _, err := git(ctx, tmp, "commit", "-m", message); err != nil {
		return err
	}
	_, err = git(ctx, tmp, "push", "origin", "HEAD:"+base)
	return err
}
