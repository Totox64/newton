// Commande fakeclaude : faux CLI Claude pour les tests de Newton.
//
// Variables d'environnement :
//
//	FAKECLAUDE_SCRIPT    fichier recopié sur la sortie standard
//	FAKECLAUDE_RECORD    fichier où écrire les arguments, le dossier courant, l'environnement reçus et le pid
//	FAKECLAUDE_SLEEP_MS  attente avant d'écrire
//	FAKECLAUDE_STDERR    texte écrit sur la sortie d'erreur
//	FAKECLAUDE_EXIT      code de sortie
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"
)

func main() {
	if path := os.Getenv("FAKECLAUDE_RECORD"); path != "" {
		cwd, _ := os.Getwd()
		env := map[string]string{}
		for _, k := range []string{"CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"} {
			if v, ok := os.LookupEnv(k); ok {
				env[k] = v
			}
		}
		b, _ := json.Marshal(map[string]any{"args": os.Args[1:], "cwd": cwd, "env": env, "pid": os.Getpid()})
		os.WriteFile(path, b, 0o600)
	}
	if ms, _ := strconv.Atoi(os.Getenv("FAKECLAUDE_SLEEP_MS")); ms > 0 {
		time.Sleep(time.Duration(ms) * time.Millisecond)
	}
	if path := os.Getenv("FAKECLAUDE_SCRIPT"); path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, "fakeclaude :", err)
			os.Exit(64)
		}
		os.Stdout.Write(b)
	}
	if msg := os.Getenv("FAKECLAUDE_STDERR"); msg != "" {
		fmt.Fprintln(os.Stderr, msg)
	}
	code, _ := strconv.Atoi(os.Getenv("FAKECLAUDE_EXIT"))
	os.Exit(code)
}
