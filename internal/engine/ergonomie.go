package engine

import (
	"bytes"
	"errors"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strconv"

	"newton/internal/navigateur"
	"newton/internal/runner"
	"newton/internal/store"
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
	remove := func() { e.logErr("suppression du dossier de l'audit", navigateur.Remove(root)) }
	if err := navigateur.Remove(root); err != nil {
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

// maxCapture borne la taille d'une capture ; maxPixels, les dimensions d'une image à décoder.
const (
	maxCapture = 10 << 20
	maxPixels  = 40_000_000
)

var errCapture = errors.New("capture absente ou qui n'est pas une image PNG prise pendant la passe")

// readCapture contrôle la capture nommée et la lit tant que le dossier de l'audit existe. Elle rend de quoi la
// ranger dans les pièces de la proposition, quand son numéro est connu.
func (e *Engine) readCapture(name string) (func(ticketID int64) error, error) {
	if !navigateur.CaptureName.MatchString(name) {
		return nil, errCapture
	}
	path := filepath.Join(e.captureDir(), name)
	// Lstat : l'agent écrit dans ce dossier, un lien vers un autre fichier n'est pas suivi.
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxCapture {
		return nil, errCapture
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, errCapture
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(content))
	if err != nil || cfg.Width*cfg.Height > maxPixels {
		return nil, errCapture
	}
	if _, err := png.Decode(bytes.NewReader(content)); err != nil {
		return nil, errCapture
	}
	return func(ticketID int64) error {
		dir := filepath.Join(e.PiecesDir(ticketID), store.CaptureSub)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, store.CaptureName), content, 0o644)
	}, nil
}
