package actweight_test

import (
	"testing"

	"newton/internal/actweight"
)

// Critère 11 : une commande qui ne fait qu'arrêter des processus n'a pas de poids.
func TestStopCommandsAreUnweighed(t *testing.T) {
	for _, cmd := range []string{
		"kill 12",
		"kill -9 12 13",
		"pkill -f x 2>/dev/null || true",
		"killall node",
		"kill $(cat f); echo ok",
		"pkill x >/dev/null 2>&1",
		"pkill x &>/dev/null; ls",
		"kill 12 &",
		"# arrêt du serveur\npkill x\necho fini",
		"pkill x # l'ancien\nls",
		"pkill -f 'python3 lourd.py'",
		"kill 12 &\nwc -l f",
	} {
		if norm, ok := actweight.Normalize(cmd, "/w"); ok {
			t.Errorf("%q : pesée (%q)", cmd, norm)
		}
		if w := actweight.Weigh(nil, cmd, "/w"); w != 0 {
			t.Errorf("%q : poids %d", cmd, w)
		}
	}
}

// Critère 13 : une commande mixte garde un poids.
func TestMixedStopCommandsKeepWeight(t *testing.T) {
	for _, cmd := range []string{
		"pkill x; timeout 50 python3 y",
		"pkill x && python3 y",
		"pkill x & python3 y",
		"pkill x\npython3 y",
		"echo a\nkill 1\npython3 y",
		"true & pkill x; python3 y",
		"pkill x # l'ancien\npython3 y",
		"pkill x |& python3 y",
		"killer-app",
	} {
		if w := actweight.Weigh(nil, cmd, "/w"); w != actweight.StartWeight {
			t.Errorf("%q : poids %d", cmd, w)
		}
	}
}

// Sans commande d'arrêt, la forme normalisée ne change pas : les poids appris restent.
func TestNormalizeWithoutStopUnchanged(t *testing.T) {
	for cmd, want := range map[string]string{
		"make\ntest":            "make test",
		"make & echo x":         "make & echo x",
		"make 2>&1 # commenté":  "make 2>&1 # commenté",
		"grep kill f; make all": "make all",
	} {
		if norm, _ := actweight.Normalize(cmd, "/w"); norm != want {
			t.Errorf("%q : %q, attendu %q", cmd, norm, want)
		}
	}
}
