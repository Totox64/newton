package engine

// What Newton removes from the files of a closed ticket: its working folders at once, the rest a while later.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"newton/internal/runner"
	"newton/internal/store"
)

// cleanClosedPieces removes, from the pieces folder dir of a closed ticket, the working folders of the agents and
// that of Newton. The files at its root and the folders of the pieces of the user and of the Auditor stay, since the
// ticket page shows them. A link to a folder goes, never its target. A removal which fails does not stop the others.
func cleanClosedPieces(dir string) error {
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s n'est pas un dossier", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	// All sorted out before any removal: a link to a folder removed first would no longer lead to one.
	var folders []string
	for _, entry := range entries {
		name := entry.Name()
		if name == UserPiecesSub || name == store.CaptureSub {
			continue
		}
		path := filepath.Join(dir, name)
		isDir := entry.IsDir()
		if entry.Type()&fs.ModeSymlink != 0 {
			target, err := os.Stat(path)
			isDir = err == nil && target.IsDir()
		}
		if isDir {
			folders = append(folders, path)
		}
	}
	var errs []error
	for _, path := range folders {
		errs = append(errs, runner.RemoveTree(path))
	}
	return errors.Join(errs...)
}
