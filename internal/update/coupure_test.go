package update_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"newton/internal/store"
	"newton/internal/update"
)

// La sortie d'une construction en échec est gardée assez longue pour qu'un token à cheval sur la coupure finale
// soit masqué entier avant d'être coupé (critère 24).
func TestBuildOutputCutLeaksNoToken(t *testing.T) {
	const token = "sk-ant-oat01-abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-0123456789abcdefghij"
	r := newRepo(t)
	bad := r.push(t, map[string]string{"Makefile": fmt.Sprintf("build:\n\t@printf '%%s%%03920d\\n' '%s' 0 >&2; exit 1\n", token)})
	err := update.Builder{Dir: update.DirOf(t.TempDir()), SourceDir: r.user}.Build(context.Background(), bad)
	failed, _ := buildError(t, err)
	masked := store.MaskTokens(failed.Output, []string{token})
	if len(masked) > store.UpdateErrorMax {
		masked = masked[len(masked)-store.UpdateErrorMax:]
	}
	if strings.Contains(masked, token[len(token)-12:]) {
		t.Fatal(masked[:80])
	}
}
