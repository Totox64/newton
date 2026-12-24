package update

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"newton/internal/store"
)

// BuildTimeout borne une construction complète.
const BuildTimeout = 20 * time.Minute

// Postponed : la construction n'a pas pu être tentée. Ce n'est pas un échec de la version.
type Postponed struct {
	Reason string // montrée dans les réglages
	Err    error
}

func (p Postponed) Error() string { return p.Reason + " " + p.Err.Error() }

// BuildError : la version ne se construit pas.
type BuildError struct{ Output string }

func (e BuildError) Error() string { return "construction en échec : " + e.Output }

// Builder construit une version dans l'espace de Newton. Il ne fait que lire l'adresse du dépôt distant dans
// SourceDir, qui peut être le dépôt de l'utilisateur.
type Builder struct {
	Dir       Dir
	SourceDir string
	Timeout   time.Duration // 0 : BuildTimeout
}

// Build construit le commit donné dans maj/source et l'installe comme version, sans la mettre en service.
// L'erreur est un Postponed, un BuildError, ou celle du contexte annulé.
func (b Builder) Build(parent context.Context, commit string) error {
	timeout := b.Timeout
	if timeout == 0 {
		timeout = BuildTimeout
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	for _, tool := range []string{"git", "go", "make"} {
		if _, err := exec.LookPath(tool); err != nil {
			return Postponed{"Outil introuvable : " + tool + ".", err}
		}
	}
	if err := b.Dir.Create(); err != nil {
		return Postponed{"Dossier de mise à jour inaccessible.", err}
	}
	src := b.Dir.Source()
	// failed classe l'échec d'une commande : report avec reason, ou échec de la version si reason est vide.
	failed := func(reason, output string, err error) error {
		switch {
		case parent.Err() != nil:
			return parent.Err()
		case reason != "":
			return Postponed{reason, fmt.Errorf("%w : %s", err, output)}
		case ctx.Err() != nil:
			return BuildError{output + "\ndélai de construction dépassé (" + timeout.String() + ")"}
		}
		return BuildError{output + "\n" + err.Error()}
	}

	const unreachable = "Dépôt distant injoignable."
	url, err := originURL(ctx, b.SourceDir)
	if err != nil {
		return failed("Adresse du dépôt distant introuvable.", url, err)
	}
	if relativePath(url) {
		url = filepath.Join(b.SourceDir, url)
	}
	if _, err := os.Stat(filepath.Join(src, ".git")); err != nil {
		if err := os.RemoveAll(src); err != nil {
			return Postponed{"Dossier de mise à jour inaccessible.", err}
		}
		if out, err := command(ctx, "", "git", "clone", "--no-checkout", url, src); err != nil {
			return failed(unreachable, out, err)
		}
	}
	for _, step := range []struct {
		reason string
		args   []string
	}{
		{unreachable, []string{"git", "remote", "set-url", "origin", url}},
		{unreachable, []string{"git", "fetch", "--prune", "origin"}},
		{"Commit introuvable sur le dépôt distant.", []string{"git", "checkout", "--force", "--detach", commit}},
		{"Nettoyage de la source impossible.", []string{"git", "clean", "-ffdx"}},
		{"Téléchargement des modules Go impossible.", []string{"go", "mod", "download"}},
		{"", []string{"make", "build"}},
	} {
		if out, err := command(ctx, src, step.args[0], step.args[1:]...); err != nil {
			return failed(step.reason, out, err)
		}
	}
	exe := filepath.Join(src, "bin", "newton")
	out, err := command(ctx, src, exe, "version")
	if err != nil {
		return failed("", out, err)
	}
	if got := strings.TrimSpace(out); got != commit {
		return BuildError{fmt.Sprintf("l'exécutable construit annonce la version %q au lieu de %s", got, commit)}
	}
	if err := b.Dir.Add(commit, exe); err != nil {
		return Postponed{"Installation de la version impossible.", err}
	}
	return nil
}

// originURL reads the address of origin in the source repository. On error it returns the output of git.
func originURL(ctx context.Context, sourceDir string) (string, error) {
	out, err := command(ctx, "", "git", "-C", sourceDir, "remote", "get-url", "origin")
	if err != nil {
		return out, err
	}
	return strings.TrimSpace(out), nil
}

// relativePath says an address of remote is a path relative to the repository.
func relativePath(url string) bool { return !strings.Contains(url, ":") && !filepath.IsAbs(url) }

// command lance une commande et rend la fin de sa sortie. L'annulation arrête tout son groupe de processus.
func command(ctx context.Context, dir, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	var out tailBuffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	return strings.ToValidUTF8(string(out.b), ""), err
}

// tailBuffer garde les store.UpdateOutputKept derniers octets écrits.
type tailBuffer struct{ b []byte }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > store.UpdateOutputKept {
		t.b = t.b[len(t.b)-store.UpdateOutputKept:]
	}
	return len(p), nil
}
