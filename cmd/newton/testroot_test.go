package main

// The tests of this package run under a root of their own, which leaves nothing behind even when they are
// interrupted. The test binary started by « go test » is the supervisor: it creates the root in the temporary
// directory, locks it, runs itself again with TMPDIR set to the root, waits, then removes the root.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"syscall"
)

// rootEnv marks the child of the supervisor and gives it its root.
const rootEnv = "NEWTON_TESTS_ROOT"

// rootPrefix is short on purpose: Unix sockets are created below the root, and their path is limited to 107
// characters.
const rootPrefix = "nct-"

var rootName = regexp.MustCompile(`^nct-[0-9]+$`)

// lockDir locks dir without waiting. The lock is held until the file is closed; the processes started do not
// inherit it.
func lockDir(dir string) (*os.File, error) {
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// newRoot creates and locks the root of this run. Another run can remove it before it is locked: the path must
// still designate the locked directory, else another root is created.
func newRoot() (string, *os.File, error) {
	var last error
	for range 10 {
		root, err := os.MkdirTemp("", rootPrefix)
		if err != nil {
			return "", nil, err
		}
		lock, err := lockDir(root)
		if err != nil {
			last = err
			continue
		}
		held, err1 := lock.Stat()
		named, err2 := os.Lstat(root)
		if err1 == nil && err2 == nil && os.SameFile(held, named) {
			return root, lock, nil
		}
		lock.Close()
		last = errors.Join(err1, err2)
	}
	return "", nil, fmt.Errorf("aucune racine de test n'a pu être verrouillée : %w", last)
}

// prepareRoot fills the root and returns the environment of the child.
func prepareRoot(root string) ([]string, error) {
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		return nil, err
	}
	// Le vrai exécutable de Newton, lancé hors --test, met à jour le « claude » qu'il trouve : les tests qui le
	// démarrent (lanceur compris) ne doivent jamais atteindre celui de la machine.
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		return nil, err
	}
	env := append(os.Environ(), rootEnv+"="+root, "TMPDIR="+root,
		"GOTMPDIR=", // t.TempDir() prefers it to TMPDIR
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if os.Getenv("XDG_RUNTIME_DIR") == "" {
		x := filepath.Join(root, "x")
		if err := os.Mkdir(x, 0o700); err != nil {
			return nil, err
		}
		env = append(env, "XDG_RUNTIME_DIR="+x)
	}
	return env, nil
}

// supervise runs the tests in a child process under a new root and returns the exit code.
func supervise() int {
	root, lock, err := newRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer lock.Close()
	defer os.RemoveAll(root)
	env, err := prepareRoot(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr, cmd.Env = os.Stdin, os.Stdout, os.Stderr, env
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	cmd.Wait()
	return exitCode(cmd.ProcessState)
}

// exitCode is the code of the child, or 128 plus the signal which killed it.
func exitCode(state *os.ProcessState) int {
	if ws, ok := state.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return state.ExitCode()
}
