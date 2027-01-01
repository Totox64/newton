package runner

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"time"
)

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
	Resume       string // session à reprendre (identifiant ou chemin du transcript), vide pour une nouvelle session
	// AllowAccountSwitch : la session reprise a été commencée sous un autre abonnement (--allow-account-switch).
	AllowAccountSwitch bool

	Tools   []string      // outils intégrés disponibles ; aucun si vide
	AddDirs []string      // dossiers accessibles en plus du dossier de travail
	Env     []string      // variables d'environnement ajoutées, "CLE=valeur"
	Timeout time.Duration // maximum duration of the run, 0 = no limit
	// Waited returns the time already spent waiting in Newton's queue: it is added to Timeout, which is pushed back
	// accordingly. nil = no waiting. No effect when Timeout is 0.
	Waited func() time.Duration
	// OnContext receives, while the run goes on, the context of the last turn of the main thread: the tokens the model
	// read (input, cache read and cache created). nil = nothing to tell.
	OnContext func(tokens int64)
	Mark      string // marqueur de l'exécution (NEWTON_RUN) : tout ce qui le porte est arrêté à la fin
	// Settings : fichier de réglages du CLI (règles d'accès des outils), vide pour aucun.
	Settings string
	// Wrap : préfixe de commande placé devant le binaire (lancement dans le groupe plafonné), vide pour aucun.
	// Le préfixe doit exécuter la suite sans changer de pid, comme systemd-run --scope.
	Wrap []string
	// TmpDir is the directory the run sees as /tmp, in its own mount namespace; empty: the /tmp of the machine.
	// It must be absolute, and nothing the run needs may be under /tmp. See ProbeTmp.
	// When set, the file tools of the run are given access to /tmp.
	TmpDir string
}

// removedPrefixes liste les variables héritées qui changeraient le compte ou la configuration utilisés,
// et les réglages de l'instance réelle de Newton (NEWTON_*), qui n'ont rien à faire chez un agent.
var removedPrefixes = []string{"ANTHROPIC_API_KEY=", "ANTHROPIC_AUTH_TOKEN=", "CLAUDECODE=", "CLAUDE_CODE_", "CLAUDE_CONFIG_", "NEWTON_"}

// Command construit la commande sans la lancer. environ est l'environnement hérité (os.Environ()).
// La consigne passe par l'entrée standard : ni sa taille ni son premier caractère ne touchent les arguments.
func Command(ctx context.Context, s Spec, environ []string) *exec.Cmd {
	// --permission-prompts none leaves nobody to approve a tool: Artifact, which publishes a page, is allowed up front.
	// In -p mode, the CLI only offers it when CLAUDE_CODE_ARTIFACT is set, below.
	artifact := slices.Contains(s.Tools, "Artifact")
	allowed := "Bash"
	if artifact {
		allowed += ",Artifact"
	}
	args := []string{"-p", "--model", s.Model,
		"--output-format", "stream-json", "--verbose", "--include-partial-messages",
		"--setting-sources", "project", "--strict-mcp-config",
		"--permission-mode", "acceptEdits", "--permission-prompts", "none",
		"--allowedTools", allowed, "--tools", strings.Join(s.Tools, ",")}
	if s.Settings != "" {
		args = append(args, "--settings", s.Settings)
	}
	for _, dir := range s.AddDirs {
		args = append(args, "--add-dir", dir)
	}
	// The file tools only reach the declared directories: the run reads there what it wrote in its own /tmp.
	// The /tmp of the machine stays closed.
	if s.TmpDir != "" {
		args = append(args, "--add-dir", "/tmp")
	}
	if s.SystemPrompt != "" {
		args = append(args, "--append-system-prompt", s.SystemPrompt)
	}
	if s.Schema != "" {
		args = append(args, "--json-schema", s.Schema)
	}
	if s.Resume != "" {
		args = append(args, "--resume", s.Resume)
		if s.AllowAccountSwitch {
			args = append(args, "--allow-account-switch")
		}
	}
	argv := append([]string(nil), s.Wrap...)
	if s.TmpDir != "" {
		argv = append(argv, tmpPrefix(s.TmpDir)...)
	}
	argv = append(argv, s.Binary)
	argv = append(argv, args...)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = s.WorkDir
	cmd.Stdin = strings.NewReader(s.Prompt)
	cmd.Env = CleanEnv(environ)
	inherited := ""
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, "NEWTON_RUN="); ok {
			inherited = v
		}
	}
	cmd.Env = append(cmd.Env, "CLAUDE_CONFIG_DIR="+s.ConfigDir, "CLAUDE_CODE_OAUTH_TOKEN="+s.Token)
	// The ticket sheet is an agent's only memory: no auto memory carried from one run or ticket to another.
	cmd.Env = append(cmd.Env, "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1")
	if artifact {
		cmd.Env = append(cmd.Env, "CLAUDE_CODE_ARTIFACT=1")
	}
	cmd.Env = append(cmd.Env, s.Env...)
	if s.TmpDir != "" {
		cmd.Env = append(cmd.Env, "TMPDIR=/tmp")
	}
	// Le marqueur de l'exécution englobante (instance de test lancée par un agent) reste transmis :
	// NEWTON_RUN est une liste séparée par des virgules.
	switch {
	case s.Mark != "" && inherited != "":
		cmd.Env = append(cmd.Env, "NEWTON_RUN="+inherited+","+s.Mark)
	case s.Mark != "":
		cmd.Env = append(cmd.Env, "NEWTON_RUN="+s.Mark)
	case inherited != "":
		cmd.Env = append(cmd.Env, "NEWTON_RUN="+inherited)
	}
	return cmd
}

// CleanEnv rend environ sans les tokens, sans la configuration d'un abonnement et sans les réglages de Newton :
// l'environnement de tout CLI Claude lancé par Newton, avant d'y ajouter ce qui lui est propre.
func CleanEnv(environ []string) []string {
	env := []string{}
	for _, kv := range environ {
		if !hasAnyPrefix(kv, removedPrefixes) {
			env = append(env, kv)
		}
	}
	return env
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}
