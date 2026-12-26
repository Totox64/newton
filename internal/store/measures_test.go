package store_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
)

func ptr[T any](v T) *T { return &v }

func TestCommandMeasures(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateSubscription("a", "tok")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	r, _ := s.StartRun(tk.ID, 1, "analyste", "opus")
	sr, _ := s.StartProjectRun(p.ID, 1, "eclaireur", "haiku")
	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

	// Ajoutées dans le désordre : relues dans l'ordre chronologique.
	full := store.CommandMeasure{RunID: r.ID, Command: "go test\n./...", StartedAt: t0.Add(2 * time.Second), DurationMS: 1500,
		PeakBytes: ptr(int64(1 << 20)), CPUMS: ptr(int64(0)), OOMKills: ptr(0)}
	short := store.CommandMeasure{RunID: r.ID, Command: "ls", StartedAt: t0, DurationMS: 12}
	for _, m := range []store.CommandMeasure{full, short, {RunID: sr.ID, Command: "pwd", StartedAt: t0, DurationMS: 3}} {
		if err := s.AddCommandMeasure(m); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.MeasuresByTicket(tk.ID)
	if err != nil || len(got) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	if got[0].Command != "ls" || got[1].Command != "go test\n./..." {
		t.Fatalf("ordre : %+v", got)
	}
	// Inconnu (NULL) reste distinct de zéro.
	if got[0].PeakBytes != nil || got[0].CPUMS != nil || got[0].OOMKills != nil {
		t.Fatalf("durée seule : %+v", got[0])
	}
	if got[1].PeakBytes == nil || *got[1].PeakBytes != 1<<20 || got[1].CPUMS == nil || *got[1].CPUMS != 0 || got[1].OOMKills == nil || *got[1].OOMKills != 0 {
		t.Fatalf("complète : %+v", got[1])
	}
	if got[0].TicketID != tk.ID || got[0].ProjectID != p.ID || got[0].RunID != r.ID || !got[0].StartedAt.Equal(t0) {
		t.Fatalf("%+v", got[0])
	}
	// Éclaireur : sans ticket.
	sc, err := s.MeasuresByRun(sr.ID)
	if err != nil || len(sc) != 1 || sc[0].TicketID != 0 || sc[0].ProjectID != p.ID || sc[0].Command != "pwd" {
		t.Fatalf("%+v %v", sc, err)
	}
	// Une exécution inconnue ne crée rien.
	s.AddCommandMeasure(store.CommandMeasure{RunID: 999, Command: "x", StartedAt: t0})
	if all, _ := s.MeasuresByRun(999); len(all) != 0 {
		t.Fatal(all)
	}
}

func TestCommandMeasuresSurviveReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	s, err := store.OpenSeededForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateSubscription("a", "tok")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	r, _ := s.StartRun(tk.ID, 1, "analyste", "opus")
	if err := s.AddCommandMeasure(store.CommandMeasure{RunID: r.ID, Command: "ls", StartedAt: time.Now(), DurationMS: 5, OOMKills: ptr(2)}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = store.OpenSeededForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, _ := s.MeasuresByTicket(tk.ID)
	if len(got) != 1 || got[0].OOMKills == nil || *got[0].OOMKills != 2 || got[0].PeakBytes != nil {
		t.Fatalf("%+v", got)
	}
}

func TestMeasuresByProject(t *testing.T) {
	s := open(t)
	pa, _ := s.CreateProject("a", "u", "main")
	pb, _ := s.CreateProject("b", "u", "main")
	s.CreateSubscription("s", "tok")
	ta, _ := s.CreateTicket(pa.ID, "bug", "t", "d")
	tb, _ := s.CreateTicket(pb.ID, "bug", "t", "d")
	ra, _ := s.StartRun(ta.ID, 1, "analyste", "opus")
	rb, _ := s.StartRun(tb.ID, 1, "analyste", "opus")
	sa, _ := s.StartProjectRun(pa.ID, 1, "eclaireur", "haiku")
	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	for _, m := range []store.CommandMeasure{
		{RunID: ra.ID, Command: "late", StartedAt: t0.Add(time.Second)},
		{RunID: rb.ID, Command: "other", StartedAt: t0},
		{RunID: sa.ID, Command: "early", StartedAt: t0},
	} {
		if err := s.AddCommandMeasure(m); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.MeasuresByProject(pa.ID)
	if err != nil || len(got) != 2 || got[0].Command != "early" || got[1].Command != "late" {
		t.Fatalf("%+v %v", got, err)
	}
	if got, _ := s.MeasuresByProject(pb.ID); len(got) != 1 || got[0].Command != "other" {
		t.Fatalf("%+v", got)
	}
}

func TestCommandMeasureWaitAndWeight(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateSubscription("a", "tok")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	r, _ := s.StartRun(tk.ID, 1, "analyste", "opus")
	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	s.AddCommandMeasure(store.CommandMeasure{RunID: r.ID, Command: "a", StartedAt: t0, WaitMS: ptr(int64(0)), Weight: ptr(0)})
	s.AddCommandMeasure(store.CommandMeasure{RunID: r.ID, Command: "b", StartedAt: t0.Add(time.Second), WaitMS: ptr(int64(250)), Weight: ptr(3)})
	s.AddCommandMeasure(store.CommandMeasure{RunID: r.ID, Command: "c", StartedAt: t0.Add(2 * time.Second)})
	got, _ := s.MeasuresByRun(r.ID)
	if *got[0].WaitMS != 0 || *got[0].Weight != 0 || *got[1].WaitMS != 250 || *got[1].Weight != 3 || got[2].WaitMS != nil || got[2].Weight != nil {
		t.Fatalf("%+v", got)
	}
}

func TestReturnsAndRunQuestions(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateSubscription("a", "tok")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	r, _ := s.StartRun(tk.ID, 1, "relecteur", "opus")
	if n, _ := s.RunQuestions(r.ID); n != 0 {
		t.Fatal(n)
	}
	s.AskQuestion(tk.ID, r.ID, "Q ?")
	if n, _ := s.RunQuestions(r.ID); n != 1 {
		t.Fatal(n)
	}
	if err := s.AddReturn(tk.ID, "relecteur", r.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.AddReturn(tk.ID, "ci", 0); err != nil {
		t.Fatal(err)
	}
	if err := s.AddReturn(tk.ID, "nimporte", 0); err == nil {
		t.Fatal("origine inconnue acceptée")
	}
	got, _ := s.Returns(tk.ID)
	if len(got) != 2 || got[0].RunID != r.ID || got[0].Origin != "relecteur" || got[1].RunID != 0 || got[1].At.IsZero() {
		t.Fatalf("%+v", got)
	}
}

func TestWeighedMeasures(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateSubscription("a", "tok")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	r, _ := s.StartRun(tk.ID, 1, "analyste", "opus")
	if s.HasMeasures() {
		t.Fatal("no measure yet")
	}
	from := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 0, 1)
	add := func(cmd string, at time.Time, weight *int, origin string) {
		t.Helper()
		if err := s.AddCommandMeasure(store.CommandMeasure{RunID: r.ID, Command: cmd, StartedAt: at, Weight: weight, Origin: origin}); err != nil {
			t.Fatal(err)
		}
	}
	noon := from.Add(12 * time.Hour)
	add("no weight", noon, nil, "")
	if !s.HasMeasures() {
		t.Fatal("a measure exists")
	}
	add("weight 0", noon, ptr(0), "aucune")
	add("learned 0", noon, ptr(0), "appris")
	add("estimated 0", noon, ptr(0), "estimé")
	add("learned 0 before", from.Add(-time.Hour), ptr(0), "appris")
	add("before", from.Add(-500*time.Millisecond), ptr(1), "appris")
	add("first second", from.Add(500*time.Millisecond), ptr(5), "estimé")
	add("at start", from, ptr(1), "")
	add("last", to.Add(-500*time.Millisecond), ptr(3), "départ")
	add("at end", to, ptr(2), "appris")
	add("after", to.Add(500*time.Millisecond), ptr(2), "appris")

	got, err := s.WeighedMeasures(from, to)
	if err != nil {
		t.Fatal(err)
	}
	var names, origins []string
	for _, m := range got {
		names, origins = append(names, m.Command), append(origins, m.Origin)
	}
	if want := "at start|first second|learned 0|estimated 0|last"; strings.Join(names, "|") != want {
		t.Fatalf("got %q, want %q", names, want)
	}
	if want := "|estimé|appris|estimé|départ"; strings.Join(origins, "|") != want {
		t.Fatalf("origins %q", origins)
	}
}
