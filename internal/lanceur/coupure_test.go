package lanceur_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/store/storetest"
)

// Un token à cheval sur la coupure de la sortie gardée ne laisse aucun morceau lisible dans le ticket (critère 24).
func TestCutOutputLeaksNoToken(t *testing.T) {
	const token = "sk-ant-oat01-abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-0123456789abcdefghij"
	r := newRig(t)
	// Le token est suivi d'assez de texte pour que les 3000 derniers octets commencent en son milieu.
	script := filepath.Join(t.TempDir(), "newton")
	content := fmt.Sprintf("#!/bin/sh\nprintf '%%s%%02980d\\n' '%s' 0 >&2\nexit 2\n", token)
	if err := os.WriteFile(script, []byte(content), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := r.d.Add("neuf", script); err != nil {
		t.Fatal(err)
	}
	r.start(20 * time.Second)
	res := r.update("neuf")
	r.stop()
	st, err := storetest.Open(filepath.Join(r.data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.CreateSubscription("a", token); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordUpdate(res); err != nil {
		t.Fatal(err)
	}
	last, _, err := st.LastUpdate()
	if err != nil || strings.Contains(last.Error, token[len(token)-12:]) {
		t.Fatal(err, last.Error)
	}
}
