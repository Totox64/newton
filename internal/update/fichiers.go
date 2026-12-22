package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"newton/internal/store"
)

const (
	// KeptBackups est le nombre de sauvegardes de la base gardées.
	KeptBackups = 5
	// KeptVersions est le nombre d'exécutables installés gardés, version en service et précédente comprises.
	KeptVersions = 5
)

// Dir est le dossier maj/ du dossier de données : exécutables installés, sauvegardes, source et état.
type Dir string

// DirOf rend le dossier de mise à jour d'un dossier de données.
func DirOf(dataDir string) Dir { return Dir(filepath.Join(dataDir, "maj")) }

// Link est le point d'entrée fixe du service : un lien vers la version en service.
func (d Dir) Link() string { return filepath.Join(string(d), "newton") }

// Exe est l'exécutable installé d'une version.
func (d Dir) Exe(commit string) string { return filepath.Join(string(d), "versions", commit, "newton") }

// Source est le clone où Newton construit.
func (d Dir) Source() string { return filepath.Join(string(d), "source") }

// Backups est le dossier des bases sauvegardées.
func (d Dir) Backups() string { return filepath.Join(string(d), "sauvegardes") }

// LauncherLock est le verrou tenu par le lanceur : un seul par dossier de données.
func (d Dir) LauncherLock() string { return filepath.Join(string(d), "lanceur.lock") }

// Create crée le dossier, lisible par l'utilisateur seul.
func (d Dir) Create() error {
	for _, dir := range []string{string(d), d.Backups()} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// Current rend le commit de la version en service, d'après le lien ; "" si rien n'est installé.
func (d Dir) Current() string {
	target, err := os.Readlink(d.Link())
	if err != nil {
		return ""
	}
	return filepath.Base(filepath.Dir(target))
}

// Add copie l'exécutable exe comme version commit, sans la mettre en service.
func (d Dir) Add(commit, exe string) error {
	if err := d.Create(); err != nil {
		return err
	}
	dst := d.Exe(commit)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	in, err := os.Open(exe)
	if err != nil {
		return err
	}
	defer in.Close()
	// Fichier temporaire puis renommage : jamais d'exécutable à moitié écrit, et un exécutable en cours reste intact.
	out, err := os.CreateTemp(filepath.Dir(dst), "newton-*")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	_, err = io.Copy(out, in)
	if err := errors.Join(err, out.Chmod(0o700), out.Sync(), out.Close()); err != nil {
		return err
	}
	if err := os.Rename(out.Name(), dst); err != nil {
		return err
	}
	now := time.Now()
	return os.Chtimes(filepath.Dir(dst), now, now)
}

// Switch met la version commit en service en remplaçant le lien d'un seul geste.
func (d Dir) Switch(commit string) error {
	if _, err := os.Stat(d.Exe(commit)); err != nil {
		return fmt.Errorf("version %s non installée : %w", commit, err)
	}
	tmp := d.Link() + ".tmp"
	os.Remove(tmp)
	if err := os.Symlink(filepath.Join("versions", commit, "newton"), tmp); err != nil {
		return err
	}
	return os.Rename(tmp, d.Link())
}

// Pending est une bascule décidée par Newton et non encore confirmée par le lanceur.
type Pending struct {
	Attempt string       `json:"tentative"`
	Commit  string       `json:"commit"`
	From    string       `json:"depuis"`
	Started time.Time    `json:"debut"`
	Backup  string       `json:"sauvegarde,omitempty"` // "" tant que la base n'est pas sauvegardée, donc pas touchée
	Counts  store.Counts `json:"nombres"`              // relevés à la sauvegarde
}

// State est le fichier etat.json.
type State struct {
	Pending  *Pending      `json:"bascule,omitempty"`
	Result   *store.Update `json:"resultat,omitempty"` // à enregistrer en base par Newton
	Previous string        `json:"precedente,omitempty"`
}

func (d Dir) statePath() string { return filepath.Join(string(d), "etat.json") }

// State lit l'état ; vide tant que rien n'a été écrit.
func (d Dir) State() (State, error) {
	var s State
	b, err := os.ReadFile(d.statePath())
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return State{}, fmt.Errorf("état de la mise à jour illisible (%s) : %w", d.statePath(), err)
	}
	return s, nil
}

// SaveState écrit l'état par fichier temporaire puis renommage.
func (d Dir) SaveState(s State) error {
	// Le dossier seul : une panne des sauvegardes ne doit pas empêcher de noter l'échec.
	if err := os.MkdirAll(string(d), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "\t")
	if err != nil {
		return err
	}
	tmp := d.statePath() + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(tmp, d.statePath())
}

// Prune supprime les exécutables et les sauvegardes les plus anciens. La version en service et previous ne sont
// jamais supprimées.
func (d Dir) Prune(previous string) error {
	return errors.Join(
		prune(filepath.Join(string(d), "versions"), KeptVersions, d.Current(), previous),
		prune(d.Backups(), KeptBackups),
	)
}

// prune garde dans dir keep entrées : celles nommées dans always, puis les plus récentes.
func prune(dir string, keep int, always ...string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	type entry struct {
		name   string
		at     time.Time
		always bool
	}
	var all []entry
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			return err
		}
		all = append(all, entry{e.Name(), info.ModTime(), slices.Contains(always, e.Name())})
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].always != all[j].always {
			return all[i].always
		}
		return all[i].at.After(all[j].at)
	})
	for _, e := range all[min(keep, len(all)):] {
		if err := os.RemoveAll(filepath.Join(dir, e.name)); err != nil {
			return err
		}
	}
	return nil
}
