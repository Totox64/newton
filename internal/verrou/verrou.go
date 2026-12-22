// Package verrou tient les verrous de fichiers de Newton. Un verrou tombe tout seul si son processus meurt,
// et les processus lancés n'en héritent pas.
package verrou

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// Lock prend le verrou exclusif du fichier path, créé au besoin, et renvoie de quoi le rendre.
func Lock(path string) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// DataDir prend le verrou du dossier de données : une seule instance, et le lanceur pendant qu'il touche à la base.
func DataDir(dir string) (unlock func(), err error) {
	unlock, err = Lock(filepath.Join(dir, "newton.lock"))
	if err != nil {
		return nil, fmt.Errorf("Newton tourne déjà sur le dossier de données %s", dir)
	}
	return unlock, nil
}
