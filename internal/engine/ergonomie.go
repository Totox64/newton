package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"newton/internal/navigateur"
	"newton/internal/runner"
)

// Passe ergonomie : l'Auditeur parcourt une copie isolée de l'instance, sur un port de son exécution, avec
// « newton navigateur ». Tout ce qu'elle écrit est sous <données>/audit, jetable : un seul audit tourne à la fois
// et le dossier de données est verrouillé.

// auditRoot est le dossier jetable de la passe ergonomie.
func (e *Engine) auditRoot() string { return filepath.Join(e.d.DataDir, "audit") }

// captureDir est le dossier où « newton navigateur » écrit les captures.
func (e *Engine) captureDir() string { return filepath.Join(e.auditRoot(), navigateur.CaptureDir) }

// prepareErgonomie ouvre la copie et donne à l'agent de quoi la parcourir. stop l'arrête et supprime le dossier.
func (e *Engine) prepareErgonomie(portBase int, spec *runner.Spec) (stop func(), err error) {
	chrome, err := navigateur.Find(e.d.ChromeBin)
	if err != nil {
		return nil, err
	}
	if e.d.OpenCopy == nil {
		return nil, errors.New("copie isolée indisponible")
	}
	root := e.auditRoot()
	remove := func() { e.logErr("suppression du dossier de l'audit", os.RemoveAll(root)) }
	if err := os.RemoveAll(root); err != nil {
		return nil, fmt.Errorf("dossier de l'audit : %w", err)
	}
	if err := os.MkdirAll(e.captureDir(), 0o700); err != nil {
		return nil, fmt.Errorf("dossier de l'audit : %w", err)
	}
	addr := "127.0.0.1:" + strconv.Itoa(portBase)
	stopCopy, err := e.d.OpenCopy(filepath.Join(root, "donnees"), addr)
	if err != nil {
		remove()
		return nil, fmt.Errorf("copie isolée de l'instance : %w", err)
	}
	spec.Env = append(spec.Env, navigateur.EnvCopy+"=http://"+addr, navigateur.EnvDir+"="+root, navigateur.EnvChrome+"="+chrome)
	spec.AddDirs = append(spec.AddDirs, e.captureDir())
	spec.Prompt += fmt.Sprintf("\n## Copie isolée à parcourir\n\nAdresse : http://%s (déjà démarrée : ne la lance pas, n'ouvre aucune autre adresse ; son port est pris).\n"+
		"Parcours-la avec `newton navigateur` (mode d'emploi : `newton navigateur --aide`).\nTes captures sont écrites dans : %s\n", addr, e.captureDir())
	return func() {
		stopCopy()
		remove()
	}, nil
}
