package update_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/update"
)

// journal returns the suspension events, one line each: time, kind, message.
func journal(b *pilotBench) []string {
	b.t.Helper()
	events, err := b.s.Events()
	if err != nil {
		b.t.Fatal(err)
	}
	var out []string
	for _, e := range events {
		if e.Kind == store.EventSuspensionDebut || e.Kind == store.EventSuspensionFin {
			out = append(out, line(e.At, e.Kind, e.Message))
		}
	}
	return out
}

func line(at time.Time, kind, message string) string {
	return at.UTC().Format(time.TimeOnly) + " " + kind + " " + message
}

const startMessage = "La mise à jour vers bbb attend un moment calme."

// pair is what one suspension started at from and ended at to leaves in the journal.
func pair(from, to time.Time, cause string) []string {
	return []string{line(from, store.EventSuspensionDebut, startMessage),
		line(to, store.EventSuspensionFin, "Lancements repris : "+cause+".")}
}

func TestSuspensionLeavesOneStartAndOneEnd(t *testing.T) {
	calm := func(b *pilotBench) { b.e.set(engine.Activity{}); b.step() }
	for name, c := range map[string]struct {
		end   func(*pilotBench)
		cause string
	}{
		"la mise à jour part": {calm, "la mise à jour vers bbb part"},
		"échec de construction": {func(b *pilotBench) {
			b.buildErr = update.BuildError{Output: "x"}
			calm(b)
		}, "la mise à jour vers bbb a échoué à la construction"},
		"report": {func(b *pilotBench) {
			b.buildErr = update.Postponed{Reason: "Dépôt distant injoignable.", Err: errors.New("x")}
			calm(b)
		}, "mise à jour reportée"},
		"reprise":            {func(b *pilotBench) { b.p.Resume() }, "« Reprendre les lancements »"},
		"interrupteur coupé": {func(b *pilotBench) { b.p.SetAuto(false); b.step() }, "« Mise à jour automatique » coupée"},
		"plus rien en attente": {func(b *pilotBench) {
			b.newer = ""
			b.pass()
		}, "plus aucune mise à jour en attente"},
		"arrêt de Newton": {func(b *pilotBench) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			b.p.Run(ctx)
			if !b.e.isHeld() {
				b.t.Error("relâché à l'arrêt")
			}
		}, "arrêt de Newton"},
	} {
		t.Run(name, func(t *testing.T) {
			b, clk := suspend(t)
			from := clk.t
			clk.advance(time.Minute)
			c.end(b)
			b.step()
			if got, want := journal(b), pair(from, clk.t, c.cause); !slices.Equal(got, want) {
				t.Fatalf("%q\nau lieu de\n%q", got, want)
			}
		})
	}
}

// The end is written before Newton is asked to stop: it survives the restart.
func TestSuspensionEndWrittenBeforeRestart(t *testing.T) {
	b, c := suspend(t)
	var atRestart []string
	b.p.Restart = func() { atRestart = journal(b) }
	b.e.set(engine.Activity{})
	b.step()
	if want := pair(c.t, c.t, "la mise à jour vers bbb part"); !slices.Equal(atRestart, want) {
		t.Fatalf("%q", atRestart)
	}
	if !b.e.isHeld() {
		t.Fatal("relâché avant l'arrêt")
	}
}

func TestEverySuspensionHasItsOwnPair(t *testing.T) {
	b, c := suspend(t)
	first := c.t
	b.p.Resume()
	b.step()
	second := first.Add(update.SuspendAfter)
	c.t = second
	b.step()
	c.advance(time.Minute)
	b.p.Resume()
	want := append(pair(first, first, "« Reprendre les lancements »"), pair(second, c.t, "« Reprendre les lancements »")...)
	if got := journal(b); !slices.Equal(got, want) {
		t.Fatalf("%q\nau lieu de\n%q", got, want)
	}
}

func TestCalmDuringTheDelayLeavesNoSuspensionEvent(t *testing.T) {
	b, c, _ := updated(t)
	again(b, "ccc")
	b.step()
	c.advance(time.Hour)
	b.step()
	b.e.set(engine.Activity{})
	b.step()
	if got := journal(b); len(got) != 0 {
		t.Fatalf("%q", got)
	}
}

// After a brutal stop the end is written at the next start, once.
func TestRecordClosesASuspensionLeftOpen(t *testing.T) {
	b, c := suspend(t)
	from := c.t
	c.advance(time.Hour)
	restart(b, c)
	b.p.Record()
	if got, want := journal(b), pair(from, c.t, "Newton a redémarré"); !slices.Equal(got, want) {
		t.Fatalf("%q\nau lieu de\n%q", got, want)
	}
}
