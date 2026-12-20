// Commande fakegh : faux CLI GitHub pour les tests de Newton.
//
// La clé d'un appel est faite de ses deux premiers arguments : « gh pr checks 7 » a la clé pr-checks.
//
// Variables d'environnement :
//
//	FAKEGH_DIR         dossier des réponses : <clé>.<n>.out pour le n-ième appel de cette clé s'il existe,
//	                   sinon <clé>.out ; .code donne le code de sortie, .err le texte de la sortie d'erreur
//	FAKEGH_RECORD_DIR  dossier où écrire un enregistrement par appel : <n>.json (n compté sur tous les appels)
//	FAKEGH_SLEEP_MS    attente avant de répondre
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func main() {
	stdin := ""
	if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice == 0 {
		b, _ := io.ReadAll(os.Stdin)
		stdin = string(b)
	}
	var words []string
	for _, a := range os.Args[1:] {
		if !strings.HasPrefix(a, "-") {
			words = append(words, a)
		}
		if len(words) == 2 {
			break
		}
	}
	key := strings.Join(words, "-")
	dir := os.Getenv("FAKEGH_DIR")
	n := 0
	if dir != "" {
		n = next(filepath.Join(dir, ".compte-"+key))
	}
	if rec := os.Getenv("FAKEGH_RECORD_DIR"); rec != "" {
		cwd, _ := os.Getwd()
		b, _ := json.Marshal(map[string]any{"args": os.Args[1:], "cwd": cwd, "stdin": stdin, "pid": os.Getpid(),
			"prompt_disabled": os.Getenv("GH_PROMPT_DISABLED")})
		os.WriteFile(filepath.Join(rec, fmt.Sprintf("%d.json", next(filepath.Join(rec, ".compte")))), b, 0o600)
	}
	if ms, _ := strconv.Atoi(os.Getenv("FAKEGH_SLEEP_MS")); ms > 0 {
		time.Sleep(time.Duration(ms) * time.Millisecond)
	}
	if dir == "" {
		return
	}
	base := filepath.Join(dir, fmt.Sprintf("%s.%d", key, n))
	if _, err := os.Stat(base + ".out"); err != nil {
		if _, err := os.Stat(base + ".code"); err != nil {
			base = filepath.Join(dir, key)
		}
	}
	if b, err := os.ReadFile(base + ".out"); err == nil {
		os.Stdout.Write(b)
	}
	if b, err := os.ReadFile(base + ".err"); err == nil {
		os.Stderr.Write(b)
	}
	if b, err := os.ReadFile(base + ".code"); err == nil {
		code, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		os.Exit(code)
	}
}

// next incrémente un compteur gardé dans un fichier, sous verrou.
func next(path string) int {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return 1
	}
	defer f.Close()
	syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	b, _ := io.ReadAll(f)
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	n++
	f.Truncate(0)
	f.Seek(0, 0)
	fmt.Fprint(f, n)
	return n
}
