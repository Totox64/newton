package engine_test

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"newton/internal/engine"
	"newton/internal/store/storetest"
)

func TestEngineLogsStoreErrors(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	s, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	e := engine.New(engine.Deps{Store: s, DataDir: data, ClaudeBin: "claude", Run: (&fake{}).run,
		Log: slog.New(slog.NewTextHandler(&buf, nil))})
	s.Close()
	e.Tick(context.Background())
	if out := buf.String(); !strings.Contains(out, "tickets") || !strings.Contains(out, "closed") {
		t.Fatalf("erreur de base non journalisée : %q", out)
	}
}

// toRecetteGate amène un ticket au second point d'arrêt.
func (b *bench) toRecetteGate(t *testing.T, id int64) {
	t.Helper()
	b.drain()
	if err := b.e.Validate(id); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if got, _ := b.s.Ticket(id); got.Step != "recette" || got.State != "validation" {
		t.Fatalf("%+v", got)
	}
}

func TestSendBackCommentReachesReviewerAndTester(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "Bouton")
	b.toRecetteGate(t, tk.ID)
	if err := b.e.SendBack(tk.ID, "bouton trop petit"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	for _, agent := range []string{"developpeur", "relecteur", "testeur"} {
		c := b.f.callsOf(agent)
		if len(c) != 2 {
			t.Fatalf("%s : %d appels", agent, len(c))
		}
		if p := c[1].Prompt; !strings.Contains(p, "renvoi depuis la recette") || !strings.Contains(p, "bouton trop petit") {
			t.Errorf("%s ne voit pas le commentaire du renvoi", agent)
		}
	}
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "validation" || got.Feedback != "" || got.FeedbackFrom != "" {
		t.Fatalf("commentaire gardé au point d'arrêt suivant : %+v", got)
	}
}

func TestRequestChangeCommentReachesFollowingAgents(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	if err := b.e.RequestChange(tk.ID, "spec", "plus court"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	for _, agent := range []string{"analyste", "architecte"} {
		c := b.f.callsOf(agent)
		if len(c) != 2 || !strings.Contains(c[1].Prompt, "plus court") || !strings.Contains(c[1].Prompt, "demande de modification") {
			t.Errorf("%s ne voit pas la demande de modification", agent)
		}
	}
}

func TestVerdictStored(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.f.set("testeur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	b.e.Validate(tk.ID)
	b.drain()
	var verdicts []string
	runs, _ := b.s.RunsByTicket(tk.ID)
	for _, r := range runs {
		if r.Agent == "testeur" {
			verdicts = append(verdicts, r.Verdict)
		}
	}
	if strings.Join(verdicts, ",") != "retour,ok" {
		t.Fatal(verdicts)
	}
}
