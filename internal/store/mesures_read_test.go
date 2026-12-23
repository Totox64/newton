package store

import (
	"reflect"
	"testing"
	"time"
)

var d0 = time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

// seedMesuresRead pose un jeu connu : deux projets, deux agents, un événement relié à une exécution, des retours,
// des mesures avec valeurs nulles et des actions d'usage aux clics nuls.
func seedMesuresRead(t *testing.T) (s *Store, p1, p2 Project, r1, r2, r3 Run) {
	t.Helper()
	s = openUsage(t)
	var err error
	p1, _ = s.CreateProject("p1", "u1", "main")
	p2, _ = s.CreateProject("p2", "u2", "main")
	s.CreateSubscription("a", "tok")
	tk1, _ := s.CreateTicket(p1.ID, "bug", "t", "d")
	tk2, _ := s.CreateTicket(p2.ID, "feature", "t", "d")
	r1, _ = s.StartRun(tk1.ID, 1, "developpeur", "opus")
	r2, _ = s.StartRun(tk1.ID, 1, "relecteur", "sonnet")
	r3, _ = s.StartRun(tk2.ID, 1, "developpeur", "opus")
	set := func(r Run, at time.Time, status string, in, out, cr, cc int64, cost float64) {
		if _, err = s.db.Exec(`UPDATE runs SET started_at = ?, status = ?, input_tokens = ?, output_tokens = ?, cache_read_tokens = ?,
			cache_creation_tokens = ?, cost_usd = ? WHERE id = ?`, at.Format(time.RFC3339), status, in, out, cr, cc, cost, r.ID); err != nil {
			t.Fatal(err)
		}
	}
	set(r1, d0.Add(time.Hour), "done", 10, 20, 300, 40, 1.5)
	set(r2, d0.Add(2*time.Hour), "failed", 1, 2, 3, 4, 0.5)
	set(r3, d0.Add(48*time.Hour), "done", 100, 200, 0, 0, 2)
	s.AskQuestion(tk1.ID, r1.ID, "q?")
	s.AddEvent(Event{At: d0.Add(2 * time.Hour), Kind: EventEchec, Message: "secret", RunID: r2.ID})
	s.AddEvent(Event{At: d0.Add(3 * time.Hour), Kind: EventRelance, Message: "m", RunID: r1.ID})
	s.AddEvent(Event{At: d0.Add(4 * time.Hour), Kind: EventErreurServeur, Message: "m", ProjectID: p2.ID})
	s.AddReturn(tk1.ID, ReturnRelecteur, r2.ID)
	s.AddReturn(tk1.ID, ReturnUtilisateur, 0)
	s.db.Exec(`UPDATE ticket_returns SET at = ?`, d0.Add(5*time.Hour).Format(time.RFC3339))
	for i, m := range []CommandMeasure{
		{RunID: r1.ID, Command: "go test", StartedAt: d0.Add(time.Hour), DurationMS: 5, PeakBytes: ptr(int64(7)), CPUMS: ptr(int64(0)), OOMKills: ptr(0), WaitMS: ptr(int64(9)), Weight: ptr(3)},
		{RunID: r2.ID, Command: "ls", StartedAt: d0.Add(2*time.Hour + 500*time.Millisecond), DurationMS: 1},
		{RunID: r3.ID, Command: "x", StartedAt: d0.Add(48 * time.Hour), DurationMS: 2},
	} {
		if err := s.AddCommandMeasure(m); err != nil {
			t.Fatal(i, err)
		}
	}
	for _, u := range []Usage{
		{At: d0.Add(time.Hour), Screen: ScreenKanban, Action: ActValider, Result: UsageAcceptee, Rank: UsageUnknown, Clicks: 2},
		{At: d0.Add(2 * time.Hour), Screen: ScreenKanban, Action: ActValider, Result: UsageRefusee, Rank: UsageUnknown, Clicks: 4},
		{At: d0.Add(3 * time.Hour), Screen: ScreenKanban, Action: ActValider, Result: UsageAcceptee, Rank: UsageUnknown, Clicks: UsageUnknown},
		{At: d0.Add(3 * time.Hour), Screen: ScreenFiche, Action: ActRepondre, Result: UsageAcceptee, ProjectID: p2.ID, Rank: UsageUnknown, Clicks: UsageUnknown},
	} {
		if err := s.AddUsage(u); err != nil {
			t.Fatal(err)
		}
	}
	return
}

func ptr[T any](v T) *T { return &v }

func TestMesuresReads(t *testing.T) {
	s, p1, p2, r1, r2, r3 := seedMesuresRead(t)
	all := MesuresFilter{From: d0, To: d0.Add(72 * time.Hour), Limit: 50}

	counts, rows, total, err := s.MesuresRuns(all)
	if err != nil || total != 3 || len(rows) != 3 || rows[0].ID != r3.ID || rows[2].ID != r1.ID {
		t.Fatalf("%v %v %d %+v", err, counts, total, rows)
	}
	if !reflect.DeepEqual(counts, []MesuresCount{{"done", 2}, {"failed", 1}}) {
		t.Fatalf("%+v", counts)
	}
	if rows[2].Questions != 1 || rows[2].CacheReadTokens != 300 || rows[2].CostUSD != 1.5 || rows[1].Status != "failed" {
		t.Fatalf("%+v", rows)
	}
	// La limite ne change ni les comptes ni le total.
	lim := all
	lim.Limit = 1
	counts, rows, total, _ = s.MesuresRuns(lim)
	if len(rows) != 1 || total != 3 || counts[0].N != 2 {
		t.Fatalf("%+v %d %+v", rows, total, counts)
	}
	// Filtres projet et agent.
	f := all
	f.ProjectID = p1.ID
	if _, rows, total, _ = s.MesuresRuns(f); total != 2 || len(rows) != 2 {
		t.Fatal(total)
	}
	f.Agent = "relecteur"
	if _, rows, total, _ = s.MesuresRuns(f); total != 1 || rows[0].ID != r2.ID {
		t.Fatal(total, rows)
	}
	// Bornes : début compris, fin exclue.
	b := MesuresFilter{From: d0.Add(time.Hour), To: d0.Add(2 * time.Hour), Limit: 50}
	if _, rows, _, _ = s.MesuresRuns(b); len(rows) != 1 || rows[0].ID != r1.ID {
		t.Fatalf("%+v", rows)
	}

	ec, ev, etotal, err := s.MesuresEvents(all)
	if err != nil || etotal != 3 || len(ev) != 3 || ev[0].Kind != EventErreurServeur || ev[0].ProjectID != p2.ID || ev[1].RunID != r1.ID || ev[1].SubscriptionID != 1 {
		t.Fatalf("%v %+v %+v", err, ec, ev)
	}
	f = all
	f.Agent = "relecteur"
	if _, ev, etotal, _ = s.MesuresEvents(f); etotal != 1 || ev[0].Kind != EventEchec {
		t.Fatalf("%+v", ev)
	}
	f = all
	f.ProjectID = p2.ID
	if _, ev, etotal, _ = s.MesuresEvents(f); etotal != 1 {
		t.Fatalf("%+v", ev)
	}

	cm, ctotal, err := s.MesuresCommands(all)
	if err != nil || ctotal != 3 || len(cm) != 3 || cm[0].RunID != r3.ID {
		t.Fatalf("%v %+v", err, cm)
	}
	last := cm[2]
	if last.PeakBytes == nil || *last.PeakBytes != 7 || *last.CPUMS != 0 || *last.WaitMS != 9 || *last.Weight != 3 {
		t.Fatalf("%+v", last)
	}
	if cm[1].PeakBytes != nil || cm[1].WaitMS != nil || cm[1].Weight != nil || cm[1].OOMKills != nil {
		t.Fatalf("inconnu doit rester nul : %+v", cm[1])
	}
	// Frontière à la fraction de seconde (RFC 3339 Nano) : la mesure à 2h00m00,5s est exclue d'une fin à 2h00m00.
	edge := MesuresFilter{From: d0, To: d0.Add(2*time.Hour + 300*time.Millisecond), Limit: 50}
	if _, ctotal, _ = s.MesuresCommands(edge); ctotal != 1 {
		t.Fatal(ctotal)
	}
	edge.To = d0.Add(2*time.Hour + 700*time.Millisecond)
	if _, ctotal, _ = s.MesuresCommands(edge); ctotal != 2 {
		t.Fatal(ctotal)
	}

	sc, ur, utotal, err := s.MesuresUsage(all)
	if err != nil || utotal != 2 || len(ur) != 2 || len(sc) != 2 {
		t.Fatalf("%v %+v %+v", err, sc, ur)
	}
	v := ur[0]
	if v.Action != ActValider || v.N != 3 || v.Refused != 1 || v.ClicksAvg == nil || *v.ClicksAvg != 3 || v.ClicksUnknown != 1 {
		t.Fatalf("%+v", v)
	}
	if ur[1].ClicksAvg != nil || ur[1].ClicksUnknown != 1 {
		t.Fatalf("%+v", ur[1])
	}
	if sc[0].Screen != ScreenKanban || sc[0].N != 3 {
		t.Fatalf("%+v", sc)
	}
	f = all
	f.ProjectID = p2.ID
	if _, ur, _, _ = s.MesuresUsage(f); len(ur) != 1 || ur[0].Action != ActRepondre {
		t.Fatalf("%+v", ur)
	}

	tr, err := s.MesuresTokenRows(all)
	if err != nil || len(tr) != 3 {
		t.Fatalf("%v %+v", err, tr)
	}
	rr, err := s.MesuresReturns(all)
	want := []ReturnRow{{"relance", "developpeur", "opus", p1.ID, 1}, {"relecteur", "relecteur", "sonnet", p1.ID, 1}, {"utilisateur", "", "", p1.ID, 1}}
	if err != nil || !reflect.DeepEqual(rr, want) {
		t.Fatalf("%v %+v", err, rr)
	}
}

// Aucune lecture ne modifie la base ni le compteur de changements.
func TestMesuresReadsDoNotWrite(t *testing.T) {
	s, _, _, _, _, _ := seedMesuresRead(t)
	before, _ := s.Snapshot()
	ch, _ := s.Changes()
	f := MesuresFilter{From: d0, To: d0.Add(72 * time.Hour), Limit: 5}
	s.MesuresRuns(f)
	s.MesuresEvents(f)
	s.MesuresCommands(f)
	s.MesuresUsage(f)
	s.MesuresTokenRows(f)
	s.MesuresReturns(f)
	after, _ := s.Snapshot()
	ch2, _ := s.Changes()
	if !reflect.DeepEqual(before, after) || ch != ch2 {
		t.Fatal("une lecture a modifié la base")
	}
	if len(before["runs"]) != 3 || len(before["usage_actions"]) != 4 {
		t.Fatalf("Snapshot incomplet : %v", before)
	}
}

// The screen clicks of a row look for the screen opening in the whole journey: outside the period, and outside the
// requested project (Réglages has no project).
func TestMesuresUsageScreenClicks(t *testing.T) {
	s := openUsage(t)
	p, err := s.CreateProject("p", "u", "main")
	if err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	for _, u := range []Usage{
		{At: from.Add(-time.Hour), Screen: ScreenReglages, Action: ActOuvrirEcran, Journey: "a", Rank: 1, Clicks: 45},
		{At: from.Add(time.Hour), Screen: ScreenReglages, Action: ActReglerMajAuto, ProjectID: p.ID, Journey: "a", Rank: 2, Clicks: 46},
		{At: from.Add(2 * time.Hour), Screen: ScreenReglages, Action: ActReglerMajAuto, ProjectID: p.ID, Journey: "b", Rank: 7, Clicks: 8},
	} {
		u.Result = UsageAcceptee
		if err := s.AddUsage(u); err != nil {
			t.Fatal(err)
		}
	}
	for name, f := range map[string]MesuresFilter{
		"période": {From: from, To: from.Add(24 * time.Hour), Limit: 10},
		"projet":  {From: from.Add(-24 * time.Hour), To: from.Add(24 * time.Hour), ProjectID: p.ID, Limit: 10},
	} {
		screens, rows, _, err := s.MesuresUsage(f)
		if err != nil || len(screens) != 1 || len(rows) != 1 {
			t.Fatal(name, screens, rows, err)
		}
		for _, u := range []UsageStat{screens[0], rows[0]} {
			if u.N != 2 || u.ClicksAvg == nil || *u.ClicksAvg != 27 || u.ClicksUnknown != 0 ||
				u.ScreenClicksAvg == nil || *u.ScreenClicksAvg != 1 || u.ScreenClicksUnknown != 1 {
				t.Fatalf("%s : %+v", name, u)
			}
		}
	}
}
