// Package claudecli garde le CLI Claude de la machine à jour.
package claudecli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"newton/internal/runner"
	"newton/internal/store"
)

// Interval sépare deux vérifications de mise à jour.
const Interval = 2 * time.Hour

const (
	updateTimeout  = 15 * time.Minute
	versionTimeout = 10 * time.Second
	errorMax       = 2000 // octets gardés d'une erreur
)

// Status est le dernier état connu du CLI.
type Status struct {
	Version   string    // version en service, "" si elle est illisible
	CheckedAt time.Time // fin de la dernière vérification ; zéro : la première est en cours
	Err       string    // erreur de la dernière vérification, tokens masqués ; "" si elle a réussi
}

// Keeper met le CLI à jour et garde le résultat en mémoire.
type Keeper struct {
	Bin    string                   // exécutable du CLI
	Tokens func() ([]string, error) // tokens à masquer dans les erreurs
	// Exec lance le CLI (nil : la vraie commande).
	Exec func(ctx context.Context, name string, args ...string) (stdout, stderr []byte, err error)
	Log  *slog.Logger

	interval time.Duration // zéro : Interval ; réduit dans les tests

	mu       sync.Mutex // jamais tenu pendant une commande
	status   Status
	revision int64
}

// Status rend l'état courant.
func (k *Keeper) Status() Status {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.status
}

// Revision change à chaque nouveau résultat.
func (k *Keeper) Revision() int64 {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.revision
}

// Run vérifie tout de suite, puis à chaque intervalle, jusqu'à l'annulation de ctx.
func (k *Keeper) Run(ctx context.Context) {
	k.CheckNow(ctx)
	ticker := time.NewTicker(k.every())
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			k.CheckNow(ctx)
		}
	}
}

func (k *Keeper) every() time.Duration {
	if k.interval > 0 {
		return k.interval
	}
	return Interval
}

// CheckNow installe la dernière version publiée et relit la version en service. Un arrêt (ctx annulé)
// n'enregistre rien.
func (k *Keeper) CheckNow(ctx context.Context) {
	k.mu.Lock()
	unknown := k.status.Version == ""
	k.mu.Unlock()
	if unknown {
		// Pour l'afficher pendant la vérification.
		if version, err := k.version(ctx); err == nil {
			k.mu.Lock()
			k.setVersion(version)
			k.mu.Unlock()
		}
	}
	updateCtx, cancel := context.WithTimeout(ctx, updateTimeout)
	defer cancel()
	stdout, stderr, updateErr := k.exec(updateCtx, k.Bin, "update")
	version, versionErr := k.version(ctx)
	if ctx.Err() != nil {
		return
	}
	message := ""
	switch {
	case updateErr != nil:
		message = k.describe("claude update", updateErr, append(stdout, stderr...))
	case versionErr != nil:
		message = k.describe("claude --version", versionErr, nil)
	}
	if message != "" && k.Log != nil {
		k.Log.Warn("mise à jour du CLI Claude en échec", "erreur", message)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.status = Status{Version: version, CheckedAt: time.Now(), Err: message}
	k.revision++
}

// setVersion est appelée verrou tenu.
func (k *Keeper) setVersion(version string) {
	if version != k.status.Version {
		k.status.Version = version
		k.revision++
	}
}

// version rend le premier mot de « <Bin> --version ».
func (k *Keeper) version(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	stdout, _, err := k.exec(ctx, k.Bin, "--version")
	if err != nil {
		return "", err
	}
	words := strings.Fields(string(stdout))
	if len(words) == 0 {
		return "", errors.New("sortie vide")
	}
	return words[0], nil
}

// describe compose l'erreur affichée et journalisée. Les tokens sont masqués avant la coupure : un token coupé
// en deux ne serait plus reconnu. Sans la liste des tokens, la sortie du CLI n'est pas montrée.
func (k *Keeper) describe(command string, err error, output []byte) string {
	var tokens []string
	var tokensErr error
	if k.Tokens != nil {
		tokens, tokensErr = k.Tokens()
	}
	text := fmt.Sprintf("%s : %v", command, err)
	if out := strings.TrimSpace(string(output)); tokensErr != nil {
		text += "\n(sortie du CLI non montrée : tokens illisibles)"
	} else if out != "" {
		text += "\n" + out
	}
	text = store.MaskTokens(text, tokens)
	if len(text) > errorMax {
		start := len(text) - errorMax
		for start < len(text) && !utf8.RuneStart(text[start]) {
			start++
		}
		text = text[start:]
	}
	return text
}

func (k *Keeper) exec(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
	if k.Exec != nil {
		return k.Exec(ctx, name, args...)
	}
	return run(ctx, name, args...)
}

// run lance le CLI sans token ni configuration d'abonnement, entrée vide.
func run(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = runner.CleanEnv(os.Environ())
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = 2 * time.Second // un processus laissé par le CLI garde ses sorties ouvertes
	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil // le CLI, lui, a réussi
	}
	return stdout.Bytes(), stderr.Bytes(), err
}
