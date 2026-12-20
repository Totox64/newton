package gitops

import (
	"slices"
	"testing"
)

// git ne doit jamais attendre une saisie (mot de passe, phrase secrète, clé d'hôte).
func TestEnvDisablesPrompts(t *testing.T) {
	t.Setenv("GIT_SSH_COMMAND", "")
	env := gitEnv([]string{"PATH=/bin"})
	for _, want := range []string{"PATH=/bin", "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -oBatchMode=yes"} {
		if !slices.Contains(env, want) {
			t.Errorf("%q absent de %q", want, env)
		}
	}
	env = gitEnv([]string{"GIT_SSH_COMMAND=ssh -i cle"})
	if slices.Contains(env, "GIT_SSH_COMMAND=ssh -oBatchMode=yes") || !slices.Contains(env, "GIT_SSH_COMMAND=ssh -i cle") {
		t.Errorf("réglage de l'utilisateur écrasé : %q", env)
	}
}
