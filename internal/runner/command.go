package runner

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// DefaultTimeout est la durée maximale d'une exécution quand Spec.Timeout vaut zéro.
const DefaultTimeout = 60 * time.Minute

// Spec décrit une exécution du CLI Claude.
type Spec struct {
	Binary    string // exécutable du CLI
	WorkDir   string // dossier de travail (worktree du ticket)
	ConfigDir string // dossier de configuration de l'abonnement
	Token     string // token de l'abonnement

	Model        string
	Prompt       string
	SystemPrompt string // consignes de l'agent, ajoutées aux consignes par défaut du CLI
	Schema       string // schéma JSON du résultat attendu
	Resume       string // session à reprendre, vide pour une nouvelle session

	Tools   []string      // outils intégrés disponibles ; aucun si vide
	AddDirs []string      // dossiers accessibles en plus du dossier de travail
	Env     []string      // variables d'environnement ajoutées, "CLE=valeur"
	Timeout time.Duration // 0 = DefaultTimeout
	Mark    string        // marqueur de l'exécution (NEWTON_RUN) : tout ce qui le porte est arrêté à la fin
	// Settings : fichier de réglages du CLI (règles d'accès des outils), vide pour aucun.
	Settings string
}

// removedPrefixes liste les variables héritées qui changeraient le compte ou la configuration utilisés.
var removedPrefixes = []string{"ANTHROPIC_API_KEY=", "ANTHROPIC_AUTH_TOKEN=", "CLAUDECODE=", "CLAUDE_CODE_", "CLAUDE_CONFIG_"}

// Command construit la commande sans la lancer. environ est l'environnement hérité (os.Environ()).
// La consigne passe par l'entrée standard : ni sa taille ni son premier caractère ne touchent les arguments.
func Command(ctx context.Context, s Spec, environ []string) *exec.Cmd {
	args := []string{"-p", "--model", s.Model,
		"--output-format", "stream-json", "--verbose",
		"--setting-sources", "project", "--strict-mcp-config",
		"--permission-mode", "acceptEdits", "--permission-prompts", "none",
		"--allowedTools", "Bash", "--tools", strings.Join(s.Tools, ",")}
	if s.Settings != "" {
		args = append(args, "--settings", s.Settings)
	}
	for _, dir := range s.AddDirs {
		args = append(args, "--add-dir", dir)
	}
	if s.SystemPrompt != "" {
		args = append(args, "--append-system-prompt", s.SystemPrompt)
	}
	if s.Schema != "" {
		args = append(args, "--json-schema", s.Schema)
	}
	if s.Resume != "" {
		args = append(args, "--resume", s.Resume)
	}
	cmd := exec.CommandContext(ctx, s.Binary, args...)
	cmd.Dir = s.WorkDir
	cmd.Stdin = strings.NewReader(s.Prompt)
	cmd.Env = []string{}
	for _, kv := range environ {
		if !hasAnyPrefix(kv, removedPrefixes) {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "CLAUDE_CONFIG_DIR="+s.ConfigDir, "CLAUDE_CODE_OAUTH_TOKEN="+s.Token)
	cmd.Env = append(cmd.Env, s.Env...)
	if s.Mark != "" {
		cmd.Env = append(cmd.Env, "NEWTON_RUN="+s.Mark)
	}
	return cmd
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}
