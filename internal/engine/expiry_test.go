package engine_test

import "testing"

// Un abonnement expiré n'est jamais choisi : le ticket attend. Un token remplacé sert dès l'exécution suivante,
// et l'historique reste rattaché au même abonnement.
func TestExpiredSubscriptionIsNotUsed(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	if err := b.s.ReplaceToken(1, "ancien", "2020-01-01"); err != nil { // date passée
		t.Fatal(err)
	}
	b.ticket(t, "feature", "Premier")
	b.drain()
	if c := b.f.callsOf("analyste"); len(c) != 0 {
		t.Fatalf("agent lancé sur l'abonnement expiré : %+v", c)
	}
	if err := b.s.ReplaceToken(1, "nouveau", "2099-01-01"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 1 || c[0].Token != "nouveau" {
		t.Fatalf("nouveau token non utilisé : %+v", c)
	}
	if runs, _ := b.s.RunsByTicket(1); len(runs) == 0 || runs[0].SubscriptionID != 1 {
		t.Fatalf("historique détaché : %+v", runs)
	}
}
