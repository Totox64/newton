package engine_test

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/forge"
	"newton/internal/store"
)

const rerunSHA = "0123456789abcdef"

// ciAt is a PR whose "test" check, of job number job, is in the given bucket on the commit sha.
func ciAt(sha, bucket string, job int) forge.Status {
	s := open()
	s.HeadSHA = sha
	s.Checks = []forge.Check{{Name: "test", Bucket: bucket, Link: fmt.Sprintf("https://github.com/a/b/actions/runs/9/job/%d", job)}}
	return s
}

// rerunKinds counts the CI rerun events of each kind: asked, green, failed, impossible.
func rerunKinds(t *testing.T, b *bench) [4]int {
	t.Helper()
	var n [4]int
	for i, k := range []string{store.EventRelanceCI, store.EventRelanceCIVerte, store.EventRelanceCIEchec, store.EventRelanceCIImpossible} {
		n[i] = len(eventsOf(t, b.s, k))
	}
	return n
}

func TestRerunGreenMergesWithoutAgent(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.rerunOK = true
	b.ff.set(ciAt(rerunSHA, "fail", 1), ciAt(rerunSHA, "fail", 1), ciAt(rerunSHA, "pending", 2), ciAt(rerunSHA, "pass", 2))
	tk := b.toCI(t, "Filtre")
	b.poll()
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "ci" || got.CIRerunSHA != rerunSHA || got.CIRerunChecks == "" || got.CIFailures != 0 || got.CISince != b.clock().Unix() {
		t.Fatalf("%+v", got)
	}
	for range 3 {
		b.poll()
	}
	got, _ = b.s.Ticket(tk.ID)
	if got.Step != "termine" || b.ff.count("Rerun") != 1 || b.ff.count("Merge 1 squash "+rerunSHA) != 1 || len(b.f.callsOf("developpeur")) != 1 {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
	if n, _ := b.s.Returns(tk.ID); len(n) != 0 {
		t.Fatalf("%+v", n)
	}
	if n := rerunKinds(t, b); n != [4]int{1, 1, 0, 0} {
		t.Fatal(n)
	}
	asked, green := eventsOf(t, b.s, store.EventRelanceCI)[0], eventsOf(t, b.s, store.EventRelanceCIVerte)[0]
	if asked.TicketID != tk.ID || asked.Message != "Contrôles en échec relancés : test (commit 0123456)." ||
		green.TicketID != tk.ID || green.Message != "La CI est passée au vert après la relance (commit 0123456)." {
		t.Fatalf("%q %q", asked.Message, green.Message)
	}
}

func TestRerunStillRedGoesBackWithNewLogs(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.rerunOK = true
	b.ff.logs = "PREMIER-JOURNAL"
	b.ff.set(ciAt(rerunSHA, "fail", 1), ciAt(rerunSHA, "fail", 2), ciAt("h2", "pending", 3))
	tk := b.toCI(t, "Filtre")
	b.poll()
	b.ff.logs = "SECOND-JOURNAL"
	b.poll()
	dev := b.f.callsOf("developpeur")
	if len(dev) != 2 || !strings.Contains(dev[1].Prompt, "SECOND-JOURNAL") || strings.Contains(dev[1].Prompt, "PREMIER-JOURNAL") {
		t.Fatalf("%d appels du développeur", len(dev))
	}
	got, _ := b.s.Ticket(tk.ID)
	if got.CIFailures != 1 || got.CIRerunChecks != "" || b.ff.count("Rerun") != 1 {
		t.Fatalf("%+v", got)
	}
	if n := rerunKinds(t, b); n != [4]int{1, 0, 1, 0} {
		t.Fatal(n)
	}
	if m := eventsOf(t, b.s, store.EventRelanceCIEchec)[0].Message; m != "Encore en échec après la relance : test (commit 0123456). Retour au Développeur." {
		t.Fatal(m)
	}
}

// The request is made once per commit, even by a restarted Newton, while waiting and after the outcome.
func TestRerunOnceAcrossRestarts(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.rerunOK = true
	b.ff.set(ciAt(rerunSHA, "fail", 1))
	tk := b.toCI(t, "Filtre")
	b.poll()
	b.e = engine.New(b.deps())
	b.poll()
	if got, _ := b.s.Ticket(tk.ID); got.State != "ci" || b.ff.count("Rerun") != 1 {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
	// Still red on the same commit after the rerun: the Developer pushes nothing new, the commit keeps its one rerun.
	b.ff.set(ciAt(rerunSHA, "fail", 2))
	b.poll()
	b.e = engine.New(b.deps())
	b.poll()
	if b.ff.count("Rerun") != 1 {
		t.Fatalf("%v", b.ff.calls)
	}
}

// Each new commit gets its own rerun; only confirmed failures count, and three of them stop the ticket.
func TestRerunPerCommitThenStops(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.rerunOK = true
	b.ff.set(open("pending"))
	tk := b.toCI(t, "Filtre")
	for i, sha := range []string{"a1", "b2", "c3"} {
		b.ff.set(ciAt(sha, "fail", 2*i+1))
		b.poll()
		if got, _ := b.s.Ticket(tk.ID); got.State != "ci" || b.ff.count("Rerun") != i+1 {
			t.Fatalf("commit %s : %+v", sha, got)
		}
		b.ff.set(ciAt(sha, "fail", 2*i+2))
		b.poll()
	}
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "failed" || !strings.Contains(got.Error, "3 fois de suite") || b.ff.count("Rerun") != 3 || len(b.f.callsOf("developpeur")) != 3 {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
	failed := eventsOf(t, b.s, store.EventRelanceCIEchec)
	if len(failed) != 3 || !strings.HasSuffix(failed[2].Message, "Ticket arrêté.") {
		t.Fatalf("%+v", failed)
	}
}

// A head that moves during a rerun forgets it: no outcome, and the new commit gets its own.
func TestRerunForgottenOnNewCommit(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.rerunOK = true
	b.ff.set(ciAt("a1", "fail", 1), ciAt("b2", "pending", 2))
	tk := b.toCI(t, "Filtre")
	b.poll()
	b.poll()
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "ci" || got.CIRerunChecks != "" || got.CIRerunSHA != "a1" {
		t.Fatalf("%+v", got)
	}
	if n := rerunKinds(t, b); n != [4]int{1, 0, 0, 0} {
		t.Fatal(n)
	}
}

func TestRerunImpossibleGoesBackAtOnce(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	for name, c := range map[string]struct {
		err     error
		message string
	}{
		"external": {forge.ExternalCheckError{Name: "coverage"},
			"Contrôle externe « coverage » : Newton ne peut pas le relancer. Retour au Développeur."},
		"refused": {errors.New("gh run rerun : HTTP 403 TEXTE-DE-GH"),
			"GitHub a refusé la relance de : test (droit manquant ou autre erreur). Retour au Développeur."},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			logs := &logBuffer{}
			d := b.deps()
			d.Log = slog.New(slog.NewTextHandler(logs, nil))
			b.e = engine.New(d)
			b.ff.rerunErr = c.err
			b.ff.logs = "PREMIER-JOURNAL"
			b.ff.set(ciAt(rerunSHA, "fail", 1), ciAt("h2", "pending", 2))
			tk := b.toCI(t, "Filtre")
			b.poll()
			dev := b.f.callsOf("developpeur")
			if len(dev) != 2 || !strings.Contains(dev[1].Prompt, "PREMIER-JOURNAL") {
				t.Fatalf("%d appels du développeur", len(dev))
			}
			if got, _ := b.s.Ticket(tk.ID); got.CIFailures != 1 || got.CIRerunChecks != "" || b.ff.count("FailedLogs") != 1 {
				t.Fatalf("%+v", got)
			}
			if n := rerunKinds(t, b); n != [4]int{0, 0, 0, 1} {
				t.Fatal(n)
			}
			if m := eventsOf(t, b.s, store.EventRelanceCIImpossible)[0].Message; m != c.message {
				t.Fatal(m)
			}
			all, _ := b.s.Events()
			for _, e := range all {
				if strings.Contains(e.Message, "TEXTE-DE-GH") {
					t.Fatalf("texte de gh au journal technique : %+v", e)
				}
			}
			if name == "refused" && !strings.Contains(logs.String(), "TEXTE-DE-GH") {
				t.Fatal("erreur de gh absente du journal du serveur : " + logs.String())
			}
		})
	}
}

// A rerun asked just before the 2 hours of a stuck CI opens a new delay.
func TestRerunReopensStuckDelay(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.rerunOK = true
	b.ff.set(ciAt(rerunSHA, "pending", 1))
	tk := b.toCI(t, "Filtre")
	b.advance(time.Hour + 59*time.Minute)
	b.ff.set(ciAt(rerunSHA, "fail", 1))
	b.drain()
	b.advance(2 * time.Minute)
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.State != "ci" || b.ff.count("Rerun") != 1 {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
}

func TestNoRerunWithoutFailure(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	for name, c := range map[string]struct {
		status forge.Status
		wait   time.Duration
	}{"green": {open("pass"), 0}, "no CI": {open(), 3 * time.Minute}} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.ff.rerunOK = true
			b.ff.set(c.status)
			tk := b.toCI(t, "Filtre")
			b.advance(c.wait)
			b.poll()
			if got, _ := b.s.Ticket(tk.ID); got.Step != "termine" || b.ff.count("Rerun") != 0 {
				t.Fatalf("%+v %v", got, b.ff.calls)
			}
			if n := rerunKinds(t, b); n != [4]int{} {
				t.Fatal(n)
			}
		})
	}
}
