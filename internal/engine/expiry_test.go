package engine_test

import "testing"

// L'expiration n'est qu'un signalement : un abonnement dont la date est passée sert encore,
// et un token remplacé est utilisé dès l'exécution suivante.
func TestExpiredSubscriptionIsStillUsed(t *testing.T) {
	b := newBench(t)
	b.happy()
	if err := b.s.ReplaceToken(1, "ancien", "2020-01-01"); err != nil { // date passée
		t.Fatal(err)
	}
	b.ticket(t, "feature", "Premier")
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 1 || c[0].Token != "ancien" {
		t.Fatalf("agent non lancé sur l'abonnement expiré : %+v", c)
	}
	if err := b.s.ReplaceToken(1, "nouveau", "2099-01-01"); err != nil {
		t.Fatal(err)
	}
	b.ticket(t, "feature", "Second")
	b.drain()
	c = b.f.callsOf("analyste")
	if len(c) != 2 || c[1].Token != "nouveau" {
		t.Fatalf("nouveau token non utilisé : %+v", c)
	}
	if runs, _ := b.s.RunsByTicket(1); len(runs) == 0 || runs[0].SubscriptionID != 1 {
		t.Fatalf("historique détaché : %+v", runs)
	}
}
