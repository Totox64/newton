package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"newton/internal/engine"
	"newton/internal/quota"
	"newton/internal/runner"
	"newton/internal/store"
)

// killed écrit les compteurs d'un processus de l'exécution tué : own dit si c'est le plafond de l'instance qui a été
// atteint, ou un plafond posé sous l'exécution (instance imbriquée). Le compteur de l'instance est écrit d'abord.
func (q *quotaBench) killed(slice string, own bool) {
	instance, below := 0, 3
	if own {
		instance, below = 1, 0
	}
	write := func(slice, name, content string) {
		dir := filepath.Join(q.sfs, userRoot, quota.SlicePath(slice))
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)
	}
	write(q.quota.Slice(), "memory.events.local", fmt.Sprintf("low 0\noom %d\noom_kill 0\n", instance))
	write(slice, "memory.events", fmt.Sprintf("low 0\noom %d\noom_kill 1\n", below))
}

// withKill remplace le lancement des agents : un processus de chaque exécution est tué ; err est l'erreur du CLI.
func (q *quotaBench) withKill(own bool, err error) {
	d := q.deps()
	d.Run = func(ctx context.Context, sp runner.Spec) (runner.Result, error) {
		res, _ := q.f.run(ctx, sp)
		q.killed(sliceOf(sp), own)
		return res, err
	}
	q.e = engine.New(d)
}

var errCLIKilled = fmt.Errorf("%w : %w", runner.ErrKilled, runner.ErrNoResult)

// Critère 3 : l'arrêt dû au plafond d'une instance imbriquée ne laisse ni compteur (le badge n'en dépend que de lui)
// ni événement.
func TestNestedCapKillLeavesNoTrace(t *testing.T) {
	t.Parallel()
	q := newQuotaBench(t)
	q.happy()
	q.withKill(false, nil)
	q.ticket(t, "feature", "Filtre")
	q.drain()
	runs, _ := q.s.RunsByTicket(1)
	if len(runs) == 0 {
		t.Fatal("aucune exécution")
	}
	for _, r := range runs {
		if r.OOMKills != 0 || r.Status != "done" {
			t.Fatalf("%+v", r)
		}
	}
	if evs := eventsOf(t, q.s, store.EventArretPlafond); len(evs) != 0 {
		t.Fatalf("%+v", evs)
	}
}

// Critère 10, ticket : CLI tué pour une autre raison, seuls des arrêts imbriqués : pas de diagnostic « plafond ».
func TestNestedCapKillKeepsCLIError(t *testing.T) {
	t.Parallel()
	q := newQuotaBench(t)
	q.happy()
	q.withKill(false, errCLIKilled)
	q.ticket(t, "feature", "Filtre")
	q.drain()
	runs, _ := q.s.RunsByTicket(1)
	if len(runs) == 0 {
		t.Fatal("aucune exécution")
	}
	for _, r := range runs {
		if r.Status != "failed" || r.OOMKills != 0 || strings.Contains(r.Error, "plafond") {
			t.Fatalf("%+v", r)
		}
	}
}

// Critère 10, exécution de projet.
func TestNestedCapKillKeepsProjectCLIError(t *testing.T) {
	t.Parallel()
	q := newQuotaBench(t)
	q.sheetless()
	q.f.set("eclaireur", runner.Result{SessionID: "s", Structured: json.RawMessage(`{"status":"done","section":"x"}`)})
	q.withKill(false, errCLIKilled)
	q.drain()
	r, err := q.s.Run(1)
	if err != nil || r.Agent != "eclaireur" || r.Status != "failed" || r.OOMKills != 0 || strings.Contains(r.Error, "plafond") {
		t.Fatalf("%+v %v", r, err)
	}
}

// Le plafond de l'instance, lui, est compté, journalisé et nommé dans l'erreur du CLI tué.
func TestOwnCapKillIsReported(t *testing.T) {
	t.Parallel()
	q := newQuotaBench(t)
	q.sheetless()
	q.withKill(true, errCLIKilled)
	q.drain()
	r, err := q.s.Run(1)
	if err != nil || r.OOMKills != 1 || !strings.Contains(r.Error, "CLI tué : plafond mémoire atteint (RAM 50 % = 8 Go)") {
		t.Fatalf("%+v %v", r, err)
	}
	evs := eventsOf(t, q.s, store.EventArretPlafond)
	if len(evs) == 0 || evs[0].RunID != r.ID {
		t.Fatalf("%+v", evs)
	}
}
