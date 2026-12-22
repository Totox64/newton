package runner_test

import (
	"slices"
	"testing"

	"newton/internal/runner"
)

// CleanEnv retire les tokens, la configuration d'un abonnement et les réglages de Newton, et garde le reste.
func TestCleanEnv(t *testing.T) {
	got := runner.CleanEnv([]string{"PATH=/bin", "CLAUDE_CODE_OAUTH_TOKEN=secret", "ANTHROPIC_API_KEY=cle",
		"CLAUDE_CONFIG_DIR=/sub", "NEWTON_DATA=/d", "NEWTON_RUN=abc", "HOME=/home/x"})
	if want := []string{"PATH=/bin", "HOME=/home/x"}; !slices.Equal(got, want) {
		t.Fatalf("obtenu %q, attendu %q", got, want)
	}
}
