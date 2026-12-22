package lanceur

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"newton/internal/store"
	"newton/internal/update"
	"newton/internal/verrou"
)

func (l *lanceur) database() string { return filepath.Join(l.o.DataDir, "newton.db") }

// recoverPending traite une bascule restée en attente au démarrage du lanceur : confirmée si le lien a déjà
// changé, sinon c'est un échec avec retour à l'ancienne version.
func (l *lanceur) recoverPending() error {
	s, err := l.d.State()
	if err != nil || s.Pending == nil {
		return err
	}
	if l.d.Current() == s.Pending.Commit {
		return l.succeed(s)
	}
	return l.rollBack(s, store.StageInterruption, "Le lanceur ou la machine s'est arrêté pendant la mise à jour.", s.Pending.Backup != "")
}

// switchVersion joue la bascule demandée par Newton, qui vient de s'arrêter. Il rend le Newton à surveiller
// ensuite : la nouvelle version confirmée, ou l'ancienne relancée. nil sans erreur : ctx annulé, la bascule
// reste en attente.
func (l *lanceur) switchVersion(ctx context.Context, s update.State) (*child, error) {
	p := s.Pending
	l.log.Info("mise à jour", "depuis", p.From, "vers", p.Commit)
	if err := l.backup(s); err != nil {
		if err := l.rollBack(s, store.StageSauvegarde, err.Error(), false); err != nil {
			return nil, err
		}
		return l.start(l.d.Current(), false)
	}
	stage := store.StageDemarrage
	c, err := l.start(p.Commit, true)
	if err == nil {
		stage, err = l.control(ctx, c, *p)
		if ctx.Err() != nil {
			c.stop()
			return nil, nil
		}
		if err == nil {
			// Confirmée : le lien d'abord, pour qu'un arrêt juste après ne la défasse pas.
			if err := l.d.Switch(p.Commit); err != nil {
				c.stop()
				return nil, err
			}
			if err := l.succeed(s); err != nil {
				c.stop()
				return nil, err
			}
			if _, err := io.WriteString(c.lines, update.ConfirmLine+"\n"); err != nil {
				l.log.Error("confirmation", "erreur", err) // sorti juste après le contrôle : un plantage ordinaire
			}
			return c, nil
		}
		c.stop()
		if tail := string(c.output.b); tail != "" {
			err = fmt.Errorf("%s\ncontrôle : %w", tail, err)
		}
	}
	l.log.Error("mise à jour en échec, retour à l'ancienne version", "étape", stage, "erreur", err)
	if err := l.rollBack(s, stage, err.Error(), true); err != nil {
		return nil, err
	}
	return l.start(l.d.Current(), false)
}

// backup sauvegarde la base, l'ancienne version arrêtée, et le note : à partir de là elle peut être modifiée.
func (l *lanceur) backup(s update.State) error {
	unlock, err := verrou.DataDir(l.o.DataDir)
	if err != nil {
		return err
	}
	defer unlock()
	p := s.Pending
	path := filepath.Join(l.d.Backups(), time.Now().UTC().Format("20060102T150405")+"-"+p.Attempt+".db")
	counts, err := store.Backup(l.database(), path)
	if err != nil {
		return err
	}
	p.Backup, p.Counts = path, counts
	return l.d.SaveState(s)
}

func (l *lanceur) result(p update.Pending) *store.Update {
	return &store.Update{Attempt: p.Attempt, Commit: p.Commit, From: p.From, Started: p.Started, At: time.Now()}
}

func (l *lanceur) succeed(s update.State) error {
	p := *s.Pending
	res := l.result(p)
	res.OK = true
	if err := l.d.SaveState(update.State{Result: res, Previous: p.From}); err != nil {
		return err
	}
	l.prune(p.From)
	return nil
}

// prune borne les sauvegardes et les versions gardées. Son échec ne change pas le résultat de la mise à jour.
func (l *lanceur) prune(previous string) {
	if err := l.d.Prune(previous); err != nil {
		l.log.Error("ménage des anciennes versions", "erreur", err)
	}
}

// rollBack remet la base sauvegardée et note l'échec. Une restauration impossible laisse la bascule en attente :
// relancer l'ancienne version sur la base migrée échouerait, et le lanceur réessaiera à son prochain démarrage.
func (l *lanceur) rollBack(s update.State, stage, text string, rolledBack bool) error {
	p := *s.Pending
	if p.Backup != "" {
		unlock, err := verrou.DataDir(l.o.DataDir)
		if err != nil {
			return err
		}
		defer unlock()
		if err := store.Restore(p.Backup, l.database()); err != nil {
			return errors.Join(errors.New("retour arrière impossible"), err)
		}
	}
	res := l.result(p)
	res.Stage, res.Error, res.RolledBack = stage, text, rolledBack
	if err := l.d.SaveState(update.State{Result: res, Previous: s.Previous}); err != nil {
		return err
	}
	l.prune(s.Previous)
	return nil
}
