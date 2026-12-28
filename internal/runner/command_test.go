package runner_test

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"newton/internal/runner"
)

var spec = runner.Spec{
	Binary: "claude", WorkDir: "/wt", ConfigDir: "/data/subs/1", Token: "tok",
	Model: "fable", Prompt: "consigne", SystemPrompt: "règles", Schema: `{"type":"object"}`,
	Tools: []string{"Read", "Bash"},
}

func TestCommandArgs(t *testing.T) {
	s := spec
	s.AddDirs = []string{"/data/pieces/7"}
	s.Env = []string{"NEWTON_AGENT=analyste", "NEWTON_TICKET=7"}
	c := runner.Command(context.Background(), s, []string{"PATH=/bin"})
	want := []string{"claude", "-p", "--model", "fable",
		"--output-format", "stream-json", "--verbose", "--include-partial-messages",
		"--setting-sources", "project", "--strict-mcp-config",
		"--permission-mode", "acceptEdits", "--permission-prompts", "none",
		"--allowedTools", "Bash", "--tools", "Read,Bash", "--add-dir", "/data/pieces/7",
		"--append-system-prompt", "règles", "--json-schema", `{"type":"object"}`}
	if !slices.Equal(c.Args, want) {
		t.Fatalf("%q", c.Args)
	}
	if c.Dir != "/wt" || slices.Contains(c.Args, "--bare") {
		t.Fatalf("dir=%s args=%q", c.Dir, c.Args)
	}
	// La consigne passe par l'entrée standard, jamais par les arguments.
	b, _ := io.ReadAll(c.Stdin)
	if string(b) != "consigne" || slices.Contains(c.Args, "consigne") {
		t.Fatalf("stdin=%q", b)
	}
	for _, kv := range []string{"NEWTON_AGENT=analyste", "NEWTON_TICKET=7", "PATH=/bin", "CLAUDE_CODE_OAUTH_TOKEN=tok"} {
		if !slices.Contains(c.Env, kv) {
			t.Errorf("%s absent", kv)
		}
	}
}

// Ni la taille ni un tiret initial de la consigne ne doivent atteindre les arguments.
func TestCommandLargeDashPrompt(t *testing.T) {
	s := spec
	s.Prompt = "--dangerously-skip-permissions " + strings.Repeat("x", 300_000)
	c := runner.Command(context.Background(), s, nil)
	for _, a := range c.Args {
		if len(a) > 10_000 || strings.Contains(a, "dangerously") {
			t.Fatal("la consigne est dans les arguments")
		}
	}
	if b, _ := io.ReadAll(c.Stdin); string(b) != s.Prompt {
		t.Fatal("consigne tronquée ou modifiée")
	}
}

func TestCommandResume(t *testing.T) {
	s := spec
	s.Resume = "sess-1"
	a := runner.Command(context.Background(), s, nil).Args
	if !slices.Equal(a[len(a)-2:], []string{"--resume", "sess-1"}) {
		t.Fatalf("%q", a)
	}
}

// Sans schéma, sans outils ni consignes (essai d'un abonnement), les options correspondantes sont omises.
func TestCommandOmitsEmptyOptions(t *testing.T) {
	s := runner.Spec{Binary: "claude", WorkDir: "/wt", ConfigDir: "/c", Token: "tok", Model: "haiku", Prompt: "Réponds seulement OK"}
	a := runner.Command(context.Background(), s, nil).Args
	for _, opt := range []string{"--json-schema", "--append-system-prompt", "--resume"} {
		if slices.Contains(a, opt) {
			t.Errorf("%s présent : %q", opt, a)
		}
	}
	// Aucun outil : --tools "" retire tous les outils intégrés.
	if i := slices.Index(a, "--tools"); i < 0 || a[i+1] != "" {
		t.Fatalf("%q", a)
	}
}

func TestCommandEnv(t *testing.T) {
	in := []string{"PATH=/bin", "HOME=/h", "ANTHROPIC_API_KEY=k", "ANTHROPIC_AUTH_TOKEN=a",
		"CLAUDECODE=1", "CLAUDE_CODE_ENTRYPOINT=cli", "CLAUDE_CONFIG_DIR=/perso", "CLAUDE_CODE_OAUTH_TOKEN=ancien"}
	env := runner.Command(context.Background(), spec, in).Env
	slices.Sort(env)
	want := []string{"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", "CLAUDE_CODE_OAUTH_TOKEN=tok", "CLAUDE_CONFIG_DIR=/data/subs/1", "HOME=/h", "PATH=/bin"}
	if !slices.Equal(env, want) {
		t.Fatalf("%q", env)
	}
}

func TestCommandPassesSettings(t *testing.T) {
	s := spec
	s.Settings = "/data/agent-settings.json"
	c := runner.Command(context.Background(), s, nil)
	i := slices.Index(c.Args, "--settings")
	if i < 0 || c.Args[i+1] != "/data/agent-settings.json" {
		t.Fatalf("%q", c.Args)
	}
	if slices.Contains(runner.Command(context.Background(), spec, nil).Args, "--settings") {
		t.Fatal("--settings sans fichier")
	}
}

func TestCommandDropsInheritedNewtonEnv(t *testing.T) {
	s := spec
	s.Env = []string{"NEWTON_AGENT=analyste", "NEWTON_TICKET=7", "NEWTON_PROJECT=1", "NEWTON_PORTS=20000-20009"}
	c := runner.Command(context.Background(), s, []string{"PATH=/bin", "NEWTON_CLAUDE_BIN=/vrai/claude", "NEWTON_DATA=/d",
		"NEWTON_DOCKER_SOCK=/s", "NEWTON_ADDR=x", "NEWTON_GH_BIN=gh"})
	for _, kv := range c.Env {
		for _, bad := range []string{"NEWTON_CLAUDE_BIN", "NEWTON_DATA", "NEWTON_DOCKER_SOCK", "NEWTON_ADDR", "NEWTON_GH_BIN"} {
			if strings.HasPrefix(kv, bad+"=") {
				t.Errorf("%s hérité", kv)
			}
		}
	}
	for _, kv := range s.Env {
		if !slices.Contains(c.Env, kv) {
			t.Errorf("%s absent", kv)
		}
	}
}

func TestCommandChainsRunMarks(t *testing.T) {
	s := spec
	s.Mark = "m"
	c := runner.Command(context.Background(), s, []string{"NEWTON_RUN=ext"})
	if !slices.Contains(c.Environ(), "NEWTON_RUN=ext,m") {
		t.Fatalf("%q", c.Environ())
	}
	s.Mark = ""
	c = runner.Command(context.Background(), s, []string{"NEWTON_RUN=ext"})
	if !slices.Contains(c.Environ(), "NEWTON_RUN=ext") {
		t.Fatalf("%q", c.Environ())
	}
}

func TestCommandAllowAccountSwitch(t *testing.T) {
	s := spec
	s.Resume = "/data/subs/1/projects/x/s.jsonl"
	if slices.Contains(runner.Command(context.Background(), s, nil).Args, "--allow-account-switch") {
		t.Fatal("option présente sans demande")
	}
	s.AllowAccountSwitch = true
	if !slices.Contains(runner.Command(context.Background(), s, nil).Args, "--allow-account-switch") {
		t.Fatal("option absente")
	}
}

// Le préfixe de lancement (plafond de ressources) précède le binaire ; sans préfixe, la commande est inchangée.
func TestCommandWrap(t *testing.T) {
	plain := runner.Command(context.Background(), spec, nil)
	s := spec
	s.Wrap = []string{"systemd-run", "--user", "--scope", "--"}
	c := runner.Command(context.Background(), s, nil)
	want := append([]string{"systemd-run", "--user", "--scope", "--"}, plain.Args...)
	if !slices.Equal(c.Args, want) {
		t.Fatalf("%q", c.Args)
	}
	if c.Dir != plain.Dir || !slices.Equal(c.Env, plain.Env) {
		t.Fatal("dossier ou environnement changés")
	}
	// Un préfixe vide ne change rien.
	s.Wrap = []string{}
	if !slices.Equal(runner.Command(context.Background(), s, nil).Args, plain.Args) {
		t.Fatal("préfixe vide")
	}
}

// The ticket sheet is an agent's only memory: every launch disables the CLI auto memory, whatever is inherited.
func TestCommandDisablesAutoMemory(t *testing.T) {
	resume := spec
	resume.Resume = "sess-1"
	for name, s := range map[string]runner.Spec{
		"new session": spec,
		"resume":      resume,
		// Subscription trial: neither Env nor Settings.
		"trial": {Binary: "claude", WorkDir: "/wt", ConfigDir: "/c", Token: "tok", Model: "haiku", Prompt: "OK"},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, kv := range runner.Command(context.Background(), s, []string{"CLAUDE_CODE_DISABLE_AUTO_MEMORY=0"}).Env {
				if strings.HasPrefix(kv, "CLAUDE_CODE_DISABLE_AUTO_MEMORY=") {
					got = append(got, kv)
				}
			}
			if !slices.Equal(got, []string{"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1"}) {
				t.Fatalf("%q", got)
			}
		})
	}
}

// Nobody can approve a permission prompt: Artifact is allowed up front, only when the agent is given the tool.
func TestCommandAllowsArtifactOnlyWhenRequested(t *testing.T) {
	for _, c := range []struct {
		tools []string
		want  string
	}{
		{[]string{"Read", "Bash"}, "Bash"},
		{[]string{"Read", "Bash", "Artifact"}, "Bash,Artifact"},
		{nil, "Bash"},
	} {
		s := spec
		s.Tools = c.tools
		a := runner.Command(context.Background(), s, nil).Args
		if i := slices.Index(a, "--allowedTools"); i < 0 || a[i+1] != c.want {
			t.Errorf("%v: %q", c.tools, a)
		}
	}
}

// The CLI only offers Artifact in -p mode when this variable is set: only for the agent given the tool, whatever is inherited.
func TestCommandEnablesArtifactOnlyWhenRequested(t *testing.T) {
	for _, c := range []struct {
		tools []string
		want  []string
	}{
		{[]string{"Read", "Bash"}, nil},
		{[]string{"Read", "Bash", "Artifact"}, []string{"CLAUDE_CODE_ARTIFACT=1"}},
	} {
		for _, inherited := range [][]string{nil, {"CLAUDE_CODE_ARTIFACT=0"}, {"CLAUDE_CODE_ARTIFACT=1"}} {
			s := spec
			s.Tools = c.tools
			var got []string
			for _, kv := range runner.Command(context.Background(), s, inherited).Env {
				if strings.HasPrefix(kv, "CLAUDE_CODE_ARTIFACT=") {
					got = append(got, kv)
				}
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("tools %v, inherited %v: %q", c.tools, inherited, got)
			}
		}
	}
}
