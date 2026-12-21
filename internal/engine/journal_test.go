package engine_test

import (
	"errors"
	"strings"
	"testing"

	"newton/internal/store"
)

// Une erreur que le moteur écrit au niveau « erreur » laisse un événement, tokens d'abonnement masqués.
func TestEngineLogErrIsJournaled(t *testing.T) {
	b := newBench(t)
	b.s.CreateSubscription("autre", "sk-ant-secret")
	b.e.LogErrForTest("lecture des tickets", errors.New("boum sk-ant-secret"))
	evs, _ := b.s.Events()
	if len(evs) != 1 || evs[0].Kind != store.EventErreurServeur || !strings.Contains(evs[0].Message, "lecture des tickets") {
		t.Fatalf("%+v", evs)
	}
	if strings.Contains(evs[0].Message, "sk-ant-secret") {
		t.Fatal(evs[0].Message)
	}
}
