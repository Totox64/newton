package engine_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/gitops"
	"newton/internal/runner"
	"newton/internal/store"
)

// twoSubs ajoute un second abonnement « pro » (id 2, token « tokB »).
func (b *bench) twoSubs(t *testing.T) {
	t.Helper()
	if _, err := b.s.CreateSubscription("pro", "tokB"); err != nil {
		t.Fatal(err)
	}
}

// project ajoute un projet cloné, avec sa fiche de lancement.
func (b *bench) project(t *testing.T, name string) store.Project {
	t.Helper()
	if _, err := gitops.Clone(context.Background(), remote(t), filepath.Join(b.data, "repos", name)); err != nil {
		t.Fatal(err)
	}
	p, err := b.s.CreateProject(name, "inutile", "main")
	if err != nil {
		t.Fatal(err)
	}
	b.s.SetLaunch(p.ID, "done", "", "")
	return p
}

func (b *bench) weights(t *testing.T, project int64, w map[int64]int) {
	t.Helper()
	if err := b.s.SetWeights(project, w); err != nil {
		t.Fatal(err)
	}
}

func quotaCut(session string, reset int64) runner.Result {
	return runner.Result{IsError: true, SessionID: session, Text: "You've hit your session limit", Quota: &runner.Quota{Status: "rejected", ResetsAt: reset}}
}

func TestHeaviestWeightChosen(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.twoSubs(t)
	b.weights(t, 1, map[int64]int{1: 3, 2: 5})
	tk := b.ticket(t, "feature", "A")
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 1 || c[0].Token != "tokB" {
		t.Fatalf("%+v", c)
	}
	if runs, _ := b.s.RunsByTicket(tk.ID); len(runs) == 0 || runs[0].SubscriptionID != 2 {
		t.Fatalf("%+v", runs)
	}
}

func TestScoutUsesChosenSubscription(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.twoSubs(t)
	b.sheetless()
	b.weights(t, 1, map[int64]int{1: 1, 2: 4})
	b.f.set("eclaireur", runner.Result{SessionID: "s", Structured: json.RawMessage(`{"status":"done","section":"x"}`)})
	b.drain()
	c := b.f.callsOf("eclaireur")
	if len(c) != 1 || c[0].Token != "tokB" {
		t.Fatalf("%+v", c)
	}
	if r, _ := b.s.Run(1); r.SubscriptionID != 2 {
		t.Fatalf("%+v", r)
	}
}

func TestScoutSkippedWithoutUsableSubscription(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.sheetless()
	b.weights(t, 1, map[int64]int{1: 0})
	b.drain()
	if c := b.f.callsOf("eclaireur"); len(c) != 0 {
		t.Fatalf("%+v", c)
	}
	if p, _ := b.s.Project(1); p.LaunchState != "" {
		t.Fatalf("fiche prise malgré l'absence d'abonnement : %+v", p)
	}
}

func TestExhaustedSubscriptionSkipped(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.twoSubs(t)
	b.weights(t, 1, map[int64]int{1: 5, 2: 1})
	b.s.SetExhaustedUntil(1, b.clock().Add(time.Hour).Unix())
	b.ticket(t, "feature", "A")
	b.drain()
	if c := b.f.callsOf("analyste"); len(c) != 1 || c[0].Token != "tokB" {
		t.Fatalf("%+v", c)
	}
}

func TestOnlyTheExhaustedSubscriptionIsMarked(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.twoSubs(t)
	b.weights(t, 1, map[int64]int{1: 1, 2: 5})
	reset := b.clock().Add(time.Hour).Unix()
	// B est coupé ; le ticket passe alors sur A (critère 1), où il réussit : seul B est noté épuisé.
	b.f.set("analyste", quotaCut("sq", reset), out(""))
	b.ticket(t, "feature", "A")
	b.drain()
	if a, _ := b.s.Subscription(1); a.ExhaustedUntil != 0 {
		t.Fatalf("A noté épuisé : %+v", a)
	}
	if bb, _ := b.s.Subscription(2); bb.ExhaustedUntil != reset {
		t.Fatalf("B non noté : %+v", bb)
	}
}

// Un projet sans abonnement autorisé n'arrête ni ne retarde les autres, et ne prend pas de place dans la limite.
func TestProjectWithoutSubscriptionDoesNotBlockOthers(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.twoSubs(t)
	y := b.project(t, "autre")
	b.weights(t, 1, map[int64]int{1: 0, 2: 0})
	for _, title := range []string{"X1", "X2", "X3"} {
		b.ticket(t, "feature", title)
	}
	for _, title := range []string{"Y1", "Y2"} {
		if _, err := b.s.CreateTicket(y.ID, "feature", title, "d"); err != nil {
			t.Fatal(err)
		}
	}
	release := b.f.hold()
	if n := b.e.Tick(context.Background()); n != 2 {
		t.Fatalf("%d lancements au lieu de 2", n)
	}
	release()
	b.e.Wait()
	for _, c := range b.f.all() {
		if !strings.Contains(c.WorkDir, "autre") {
			t.Fatalf("appel pour le projet sans abonnement : %s", c.WorkDir)
		}
	}
}

func TestSameSubscriptionForSimultaneousRuns(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.twoSubs(t)
	b.weights(t, 1, map[int64]int{1: 1, 2: 5})
	b.ticket(t, "feature", "A")
	b.ticket(t, "feature", "B")
	release := b.f.hold()
	if n := b.e.Tick(context.Background()); n != 2 {
		t.Fatal(n)
	}
	release()
	b.e.Wait()
	c := b.f.callsOf("analyste")
	if len(c) != 2 || c[0].Token != "tokB" || c[1].Token != "tokB" {
		t.Fatalf("%+v", c)
	}
}

// Un poids changé vaut au prochain lancement ; l'exécution en cours n'est pas interrompue.
func TestWeightChangeAppliesToNextRun(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.twoSubs(t)
	b.weights(t, 1, map[int64]int{1: 5, 2: 1})
	first := b.ticket(t, "feature", "A")
	release := b.f.hold()
	b.e.Tick(context.Background())
	b.weights(t, 1, map[int64]int{1: 1, 2: 5})
	second := b.ticket(t, "feature", "B")
	if n := b.e.Tick(context.Background()); n != 1 {
		t.Fatal(n)
	}
	release()
	b.e.Wait()
	// Both runs start in their own goroutine: calls are matched by ticket, not by order.
	c := b.f.callsOf("analyste")
	tokens := map[string]string{} // by ticket ID, the last element of the worktree path
	for _, sp := range c {
		tokens[filepath.Base(sp.WorkDir)] = sp.Token
	}
	if len(c) != 2 || tokens[itoa(first.ID)] != "tok" || tokens[itoa(second.ID)] != "tokB" {
		t.Fatalf("%+v", c)
	}
	if runs, _ := b.s.RunsByTicket(first.ID); len(runs) == 0 || runs[0].Status == "interrupted" {
		t.Fatalf("exécution en cours interrompue : %+v", runs)
	}
}

// Fin d'un épuisement : le ticket du seul abonnement autorisé repart seul, et l'épuisement est levé en base.
func TestExhaustionEndsByItself(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	until := b.clock().Add(time.Hour).Unix()
	b.s.SetExhaustedUntil(1, until)
	b.ticket(t, "feature", "A")
	b.drain()
	if len(b.f.all()) != 0 {
		t.Fatal("exécution lancée pendant l'épuisement")
	}
	b.advance(2 * time.Hour)
	b.drain()
	if len(b.f.callsOf("analyste")) != 1 {
		t.Fatal("le ticket n'est pas reparti seul")
	}
	if sub, _ := b.s.Subscription(1); sub.ExhaustedUntil != 0 {
		t.Fatalf("%+v", sub)
	}
}

func TestSuccessfulTestLiftsExhaustion(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.s.SetExhaustedUntil(1, b.clock().Add(time.Hour).Unix())
	b.f.set("", runner.Result{Text: "OK"})
	b.ticket(t, "feature", "A")
	b.drain()
	if len(b.f.all()) != 0 {
		t.Fatal("lancé pendant l'épuisement")
	}
	if _, err := b.e.TestSubscription(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if len(b.f.callsOf("analyste")) != 1 {
		t.Fatal("le ticket n'est pas reparti après l'essai")
	}
}

// « Tester » essaie l'abonnement demandé, même épuisé, expiré ou à poids 0.
func TestTestSubscriptionIgnoresWeightsAndExpiry(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.f.set("", runner.Result{Text: "OK"})
	b.s.SetExhaustedUntil(1, b.clock().Add(time.Hour).Unix())
	b.s.ReplaceToken(1, "vieux", "2020-01-01")
	b.weights(t, 1, map[int64]int{1: 0})
	if _, err := b.e.TestSubscription(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if c := b.f.all(); len(c) != 1 || c[0].Token != "vieux" {
		t.Fatalf("%+v", c)
	}
}

// cutOnA coupe un ticket par le quota sur l'abonnement A (id 1), puis rend B (id 2) utilisable pour le projet :
// le passage suivant du moteur bascule sur B (critère 1 du ticket 6).
func cutOnA(t *testing.T) (*bench, store.Ticket, int64) {
	b := newBench(t)
	b.happy()
	b.twoSubs(t)
	b.weights(t, 1, map[int64]int{1: 5, 2: 0})
	reset := b.clock().Add(time.Hour).Unix()
	b.f.set("analyste", quotaCut("s-quota", reset), out(""))
	tk := b.ticket(t, "feature", "A")
	b.drain()
	if runs, _ := b.s.RunsByTicket(tk.ID); len(runs) != 1 || runs[0].SubscriptionID != 1 || runs[0].Status != "quota" {
		t.Fatalf("%+v", runs)
	}
	b.weights(t, 1, map[int64]int{1: 5, 2: 3})
	return b, tk, reset
}

// Sans autre abonnement utilisable (B à 0), la session attend A et reprend à sa réinitialisation (critère 3).
func TestQuotaCutResumesOnSameSubscription(t *testing.T) {
	t.Parallel()
	b, _, _ := cutOnA(t)
	b.weights(t, 1, map[int64]int{1: 5, 2: 0})
	b.drain()
	if len(b.f.callsOf("analyste")) != 1 {
		t.Fatal("reprise avant la réinitialisation, ou sur un autre abonnement")
	}
	b.advance(2 * time.Hour)
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 2 || c[1].Resume != "s-quota" || c[1].Token != "tok" || !strings.Contains(c[1].Prompt, "Reprends") {
		t.Fatalf("%+v", c)
	}
}

func TestQuotaCutRestartsElsewhereWhenWeightIsZero(t *testing.T) {
	t.Parallel()
	b, _, _ := cutOnA(t)
	b.weights(t, 1, map[int64]int{1: 0, 2: 3})
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 2 || c[1].Token != "tokB" || c[1].Resume != "" || strings.Contains(c[1].Prompt, "Reprends") {
		t.Fatalf("%+v", c)
	}
	if !strings.Contains(c[1].Prompt, "description de A") {
		t.Fatal("consigne complète attendue :", c[1].Prompt)
	}
}

func TestQuotaCutRestartsElsewhereWhenExpired(t *testing.T) {
	t.Parallel()
	b, _, _ := cutOnA(t)
	b.s.ReplaceToken(1, "tok", "2020-01-01")
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 2 || c[1].Token != "tokB" || c[1].Resume != "" {
		t.Fatalf("%+v", c)
	}
}

func TestQuotaCutWaitsWithoutOtherUsableSubscription(t *testing.T) {
	t.Parallel()
	b, _, _ := cutOnA(t)
	b.weights(t, 1, map[int64]int{1: 0, 2: 0})
	b.drain()
	if len(b.f.callsOf("analyste")) != 1 {
		t.Fatal("le ticket aurait dû attendre")
	}
	b.weights(t, 1, map[int64]int{1: 0, 2: 3})
	b.drain()
	if c := b.f.callsOf("analyste"); len(c) != 2 || c[1].Token != "tokB" {
		t.Fatalf("%+v", c)
	}
}

// Une réponse à une question posée sur A, alors que B est choisi : consigne complète avec la réponse, sans reprise.
func TestAnswerOnOtherSubscriptionSendsFullPrompt(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.twoSubs(t)
	b.weights(t, 1, map[int64]int{1: 5, 2: 3})
	b.f.set("analyste", question("s1", "15 minutes ?"), out(""))
	tk := b.ticket(t, "feature", "A")
	b.drain()
	if err := b.e.Answer(tk.ID, "oui, 15 minutes"); err != nil {
		t.Fatal(err)
	}
	b.weights(t, 1, map[int64]int{1: 1, 2: 5})
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 2 || c[1].Token != "tokB" || c[1].Resume != "" || !strings.Contains(c[1].Prompt, "oui, 15 minutes") {
		t.Fatalf("%+v", c)
	}
}
