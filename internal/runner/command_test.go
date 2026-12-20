package runner_test

import (
	"context"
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
	c := runner.Command(context.Background(), spec, nil)
	want := []string{"claude", "-p", "consigne", "--model", "fable",
		"--output-format", "stream-json", "--verbose",
		"--setting-sources", "project", "--strict-mcp-config",
		"--permission-mode", "acceptEdits", "--permission-prompts", "none",
		"--allowedTools", "Bash", "--tools", "Read,Bash",
		"--append-system-prompt", "règles", "--json-schema", `{"type":"object"}`}
	if !slices.Equal(c.Args, want) {
		t.Fatalf("%q", c.Args)
	}
	if c.Dir != "/wt" || c.Stdin != nil {
		t.Fatalf("dir=%s stdin=%v", c.Dir, c.Stdin)
	}
	if slices.Contains(c.Args, "--bare") {
		t.Fatal("--bare interdit")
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
	want := []string{"CLAUDE_CODE_OAUTH_TOKEN=tok", "CLAUDE_CONFIG_DIR=/data/subs/1", "HOME=/h", "PATH=/bin"}
	if !slices.Equal(env, want) {
		t.Fatalf("%q", env)
	}
}

// Une consigne qui commence par un tiret ne doit pas être lue comme une option du CLI.
func TestCommandPromptStartingWithDash(t *testing.T) {
	for _, p := range []string{"--dangerously-skip-permissions", "- oui, 15 minutes", "-p"} {
		s := spec
		s.Prompt = p
		a := runner.Command(context.Background(), s, nil).Args
		if a[1] != "-p" || strings.HasPrefix(a[2], "-") || !strings.Contains(a[2], p) || a[3] != "--model" {
			t.Errorf("%q: %q", p, a[:4])
		}
	}
}
