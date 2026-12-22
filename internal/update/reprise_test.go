package update_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"newton/internal/store"
	"newton/internal/update"
)

// Après un retour arrière, la version en échec est connue dès le redémarrage, sans attendre la vérification de main
// ni dépendre d'elle : le bandeau reste, les réglages disent l'échec et le bouton la propose (critères 28 et 37).
func TestPilotKnowsTheFailedVersionBeforeTheFirstCheck(t *testing.T) {
	b := newPilot(t)
	b.auto()
	res := &store.Update{Attempt: "a1", Commit: "bbb", From: "aaa", Stage: store.StageControle, Error: "boum", RolledBack: true, At: time.Now()}
	if err := b.d.SaveState(update.State{Result: res}); err != nil {
		t.Fatal(err)
	}
	b.p.Check = func(context.Context) (string, error) { return "", errors.New("dépôt injoignable") }
	b.p.Record()
	st := b.pass()
	if st.Newer != "bbb" || !st.NewerFailed || len(b.builds) != 0 {
		t.Fatalf("%+v %v", st, b.builds)
	}
	if err := b.p.Request(); err != nil {
		t.Fatal(err)
	}
}
