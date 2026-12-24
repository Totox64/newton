package engine_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/runner"
	"newton/internal/store"
)

// transcriptOf crée le transcript d'une session sous le dossier de l'abonnement sub, comme le fait le CLI.
func (b *bench) transcriptOf(t *testing.T, sub int64, session string) string {
	t.Helper()
	dir := filepath.Join(b.data, "subs", string(rune('0'+sub)), "projects", "x")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, session+".jsonl")
	if err := os.WriteFile(path, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// Critères 1 et 2 : coupure sur A, B libre : départ immédiat sur B, par le chemin du transcript sous A.
func TestQuotaCutSwitchesToOtherSubscription(t *testing.T) {
	t.Parallel()
	b, tk, _ := cutOnA(t)
	path := b.transcriptOf(t, 1, "s-quota")
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 2 {
		t.Fatalf("%+v", c)
	}
	if c[1].Resume != path || !c[1].AllowAccountSwitch || c[1].Prompt != "Reprends là où tu t'es arrêté." ||
		c[1].Token != "tokB" || !strings.HasSuffix(c[1].ConfigDir, filepath.Join("subs", "2")) {
		t.Fatalf("%+v", c[1])
	}
	// Critères 10 et 11 : chaque morceau est rattaché à son abonnement.
	runs, _ := b.s.RunsByTicket(tk.ID)
	if len(runs) < 2 || runs[0].SubscriptionID != 1 || runs[1].SubscriptionID != 2 {
		t.Fatalf("%+v", runs)
	}
}

// Critère 8 : reprise sur le même abonnement que la coupure, transcript sous lui : identifiant, sans option.
func TestResumeOnSameSubscriptionByID(t *testing.T) {
	t.Parallel()
	b, _, _ := cutOnA(t)
	b.transcriptOf(t, 1, "s-quota")
	b.weights(t, 1, map[int64]int{1: 5, 2: 0})
	b.advance(2 * time.Hour)
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 2 || c[1].Resume != "s-quota" || c[1].AllowAccountSwitch || c[1].Token != "tok" {
		t.Fatalf("%+v", c)
	}
}

// Critère 3 : sans autre abonnement, attente puis reprise seule sur A, sans échec.
func TestQuotaCutWaitsThenResumesWhenNoOtherSubscription(t *testing.T) {
	t.Parallel()
	b, tk, _ := cutOnA(t)
	b.transcriptOf(t, 1, "s-quota")
	b.weights(t, 1, map[int64]int{1: 5, 2: 0})
	b.drain()
	if len(b.f.callsOf("analyste")) != 1 {
		t.Fatal("le ticket aurait dû attendre")
	}
	b.advance(2 * time.Hour)
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 2 || c[1].Resume != "s-quota" || c[1].AllowAccountSwitch {
		t.Fatalf("%+v", c)
	}
	if got, _ := b.s.Ticket(tk.ID); got.Retries != 0 || got.State == "failed" {
		t.Fatalf("%+v", got)
	}
}

// Critère 4 : pendant l'attente, B redevient utilisable : départ sur B par chemin.
func TestWaitingTicketLeavesOnSubscriptionBack(t *testing.T) {
	t.Parallel()
	b, _, _ := cutOnA(t)
	path := b.transcriptOf(t, 1, "s-quota")
	b.weights(t, 1, map[int64]int{1: 5, 2: 0})
	b.drain()
	if len(b.f.callsOf("analyste")) != 1 {
		t.Fatal("le ticket aurait dû attendre")
	}
	b.weights(t, 1, map[int64]int{1: 5, 2: 3})
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 2 || c[1].Resume != path || c[1].Token != "tokB" {
		t.Fatalf("%+v", c)
	}
}

// Critère 5 : coupée sur B à son tour, la session repart sur A (si libre) par le chemin sous A.
func TestSecondCutSwitchesBack(t *testing.T) {
	t.Parallel()
	b, _, reset := cutOnA(t)
	path := b.transcriptOf(t, 1, "s-quota")
	b.f.set("analyste", quotaCut("s-quota", reset+7200), out(""))
	b.drain() // coupé sur B ; A est encore épuisé
	if n := len(b.f.callsOf("analyste")); n != 2 {
		t.Fatalf("%d appels", n)
	}
	b.advance(90 * time.Minute) // A est libre, B pas
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 3 || c[2].Token != "tok" || c[2].Resume != "s-quota" && c[2].Resume != path {
		t.Fatalf("%+v", c)
	}
	// Transcript sous A : A reprend par identifiant.
	if c[2].Resume != "s-quota" || c[2].AllowAccountSwitch {
		t.Fatalf("%+v", c[2])
	}
}

// Critère 6 : reprise refusée sous l'autre abonnement : run « refused », puis session neuve, sans échec.
func TestRefusedSwitchFallsBackToFreshSession(t *testing.T) {
	t.Parallel()
	b, tk, _ := cutOnA(t)
	b.transcriptOf(t, 1, "s-quota")
	b.f.set("analyste", runner.Result{IsError: true, Text: "No conversation found with session ID: s-quota"}, out(""))
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 3 {
		t.Fatalf("%d appels", len(c))
	}
	if c[2].Resume != "" || c[2].Token != "tokB" || !strings.Contains(c[2].Prompt, "description de A") {
		t.Fatalf("%+v", c[2])
	}
	runs, _ := b.s.RunsByTicket(tk.ID)
	if len(runs) < 3 || runs[1].Status != "refused" || !strings.Contains(runs[1].Error, "No conversation found") ||
		runs[2].SubscriptionID != 2 {
		t.Fatalf("%+v", runs)
	}
	if got, _ := b.s.Ticket(tk.ID); got.Retries != 0 || got.State == "failed" {
		t.Fatalf("%+v", got)
	}
}

// Critère 7 : un seul repli par coupure.
func TestFallbackHappensOnce(t *testing.T) {
	t.Parallel()
	b, tk, _ := cutOnA(t)
	b.transcriptOf(t, 1, "s-quota")
	bad := runner.Result{IsError: true, Text: "No conversation found with session ID: s-quota"}
	b.f.set("analyste", bad, runner.Result{IsError: true, Text: "boum"})
	b.drain()
	// Coupure, reprise refusée, session neuve en échec : puis la nouvelle tentative ordinaire du ticket, sans nouveau repli.
	c := b.f.callsOf("analyste")
	if len(c) != 4 || c[2].Resume != "" || c[3].Resume != "" || c[3].AllowAccountSwitch {
		t.Fatalf("%d appels : %+v", len(c), c)
	}
	refused := 0
	runs, _ := b.s.RunsByTicket(tk.ID)
	for _, r := range runs {
		if r.Status == "refused" {
			refused++
		}
	}
	if refused != 1 || runs[2].Status != "failed" {
		t.Fatalf("%+v", runs)
	}
}

// Une bascule recoupée par le quota ne déclenche pas de repli.
func TestSwitchCutAgainIsNotRefused(t *testing.T) {
	t.Parallel()
	b, tk, reset := cutOnA(t)
	b.transcriptOf(t, 1, "s-quota")
	b.f.set("analyste", quotaCut("s-quota", reset+7200), out(""))
	b.drain()
	runs, _ := b.s.RunsByTicket(tk.ID)
	if len(runs) != 2 || runs[1].Status != "quota" {
		t.Fatalf("%+v", runs)
	}
}

// Transcript introuvable, autre abonnement : session neuve tout de suite, sans exécution refusée.
func TestMissingTranscriptOnOtherSubscriptionStartsFresh(t *testing.T) {
	t.Parallel()
	b, tk, _ := cutOnA(t)
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 2 || c[1].Resume != "" || c[1].Token != "tokB" || !strings.Contains(c[1].Prompt, "description de A") {
		t.Fatalf("%+v", c)
	}
	runs, _ := b.s.RunsByTicket(tk.ID)
	for _, r := range runs {
		if r.Status == "refused" {
			t.Fatalf("%+v", runs)
		}
	}
}

// Un identifiant de session qui n'est pas un nom simple n'est jamais cherché sur le disque.
func TestOddSessionIDIsNotFound(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.twoSubs(t)
	b.weights(t, 1, map[int64]int{1: 5, 2: 3})
	b.transcriptOf(t, 1, "s-1")
	b.f.set("analyste", quotaCut("*", b.clock().Add(time.Hour).Unix()), out(""))
	b.ticket(t, "feature", "A")
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 2 || c[1].Resume != "" {
		t.Fatalf("%+v", c)
	}
}

// Critère 11 : le quota rapporté par le morceau repris est enregistré sur B.
func TestResumedChunkQuotaRecordedOnItsSubscription(t *testing.T) {
	t.Parallel()
	b, _, reset := cutOnA(t)
	b.transcriptOf(t, 1, "s-quota")
	b.f.set("analyste", quotaCut("s-quota", reset+7200), out(""))
	b.drain()
	a, _ := b.s.Subscription(1)
	bb, _ := b.s.Subscription(2)
	if a.ExhaustedUntil != reset || bb.ExhaustedUntil != reset+7200 {
		t.Fatalf("A=%d B=%d", a.ExhaustedUntil, bb.ExhaustedUntil)
	}
	_ = store.Run{}
}
