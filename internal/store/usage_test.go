package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func openUsage(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func okUsage(action string) Usage {
	return Usage{Screen: ScreenProjets, Action: action, Result: UsageAcceptee, Journey: "ab12", Rank: 1, Clicks: 1}
}

// Une base en version 11 qui contient des données migre vers 12 sans rien perdre.
func TestMigration012KeepsData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:11] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(`PRAGMA user_version = 11`)
	for _, q := range []string{
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'bug','t','d','x')`,
		`INSERT INTO events (at, kind, message) VALUES ('2026-12-20T10:00:00Z','echec','m')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var v int
	s.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v != len(migrations) {
		t.Fatal("version", v)
	}
	var nt, ne int
	s.db.QueryRow(`SELECT COUNT(*) FROM tickets`).Scan(&nt)
	s.db.QueryRow(`SELECT COUNT(*) FROM events`).Scan(&ne)
	if nt != 1 || ne != 1 {
		t.Fatal(nt, ne)
	}
	if err := s.AddUsage(okUsage(ActOuvrirEcran)); err != nil {
		t.Fatal(err)
	}
}

func TestAddUsageRefusesOutsideLists(t *testing.T) {
	s := openUsage(t)
	for name, mod := range map[string]func(*Usage){
		"action":   func(u *Usage) { u.Action = "inconnue" },
		"ecran":    func(u *Usage) { u.Screen = "autre" },
		"partie":   func(u *Usage) { u.Part = "texte libre" },
		"resultat": func(u *Usage) { u.Result = "peut-etre" },
	} {
		u := okUsage(ActValider)
		mod(&u)
		if err := s.AddUsage(u); err == nil {
			t.Errorf("%s hors liste accepté", name)
		}
	}
	if rows, _ := s.UsageRows(); len(rows) != 0 {
		t.Fatalf("%+v", rows)
	}
	if err := s.AddUsage(okUsage(ActValider)); err != nil {
		t.Fatal(err)
	}
}

func TestUsageUnknownClicksIsNotZero(t *testing.T) {
	s := openUsage(t)
	u := okUsage(ActValider)
	u.Journey, u.Rank, u.Clicks = "", UsageUnknown, UsageUnknown
	zero := okUsage(ActValider)
	zero.Rank, zero.Clicks = 1, 0
	for _, x := range []Usage{u, zero} {
		if err := s.AddUsage(x); err != nil {
			t.Fatal(err)
		}
	}
	rows, _ := s.UsageRows()
	if len(rows) != 2 || rows[0].Clicks != UsageUnknown || rows[0].Rank != UsageUnknown || rows[0].Journey != "" || rows[1].Clicks != 0 {
		t.Fatalf("%+v", rows)
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM usage_actions WHERE clicks IS NULL`).Scan(&n)
	if n != 1 {
		t.Fatal(n)
	}
}

func TestAddUsageDeducesProject(t *testing.T) {
	s := openUsage(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	u := okUsage(ActValider)
	u.TicketID = tk.ID
	if err := s.AddUsage(u); err != nil {
		t.Fatal(err)
	}
	rows, _ := s.UsageRows()
	if rows[0].ProjectID != p.ID || rows[0].TicketID != tk.ID || rows[0].At.IsZero() {
		t.Fatalf("%+v", rows)
	}
}

func TestUsageFrequencyQueries(t *testing.T) {
	s := openUsage(t)
	day := func(d int) time.Time { return time.Date(2026, 12, d, 10, 0, 0, 0, time.UTC) }
	add := func(d int, screen, action string) {
		u := okUsage(action)
		u.At, u.Screen = day(d), screen
		if err := s.AddUsage(u); err != nil {
			t.Fatal(err)
		}
	}
	add(1, ScreenProjets, ActOuvrirEcran)
	add(2, ScreenProjets, ActOuvrirEcran)
	add(3, ScreenKanban, ActOuvrirEcran)
	add(3, ScreenFiche, ActValider)
	add(10, ScreenFiche, ActValider) // hors période
	byAction, err := s.UsageByAction(day(1), day(5))
	if err != nil {
		t.Fatal(err)
	}
	if len(byAction) != 2 || byAction[0] != (UsageCount{ActOuvrirEcran, 3}) || byAction[1] != (UsageCount{ActValider, 1}) {
		t.Fatalf("%+v", byAction)
	}
	byScreen, _ := s.UsageByScreen(day(1), day(5))
	if len(byScreen) != 3 || byScreen[0] != (UsageCount{ScreenProjets, 2}) {
		t.Fatalf("%+v", byScreen)
	}
	// La borne de fin est exclue, celle de début comprise.
	if c, _ := s.UsageByAction(day(3), day(10)); len(c) != 2 || c[0].N+c[1].N != 2 {
		t.Fatalf("%+v", c)
	}
}

func TestPurgeUsageOnlyTouchesUsage(t *testing.T) {
	s := openUsage(t)
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	s.AddEvent(Event{Kind: EventEchec, Message: "m", At: now.Add(-200 * 24 * time.Hour)})
	p, _ := s.CreateProject("p", "u", "main")
	for _, age := range []time.Duration{91 * 24 * time.Hour, 10 * 24 * time.Hour} {
		u := okUsage(ActOuvrirEcran)
		u.At = now.Add(-age)
		if err := s.AddUsage(u); err != nil {
			t.Fatal(err)
		}
	}
	n, err := s.PurgeUsage(now.Add(-UsageRetention))
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	rows, _ := s.UsageRows()
	if len(rows) != 1 || !rows[0].At.Equal(now.Add(-10*24*time.Hour)) {
		t.Fatalf("%+v", rows)
	}
	if evs, _ := s.Events(); len(evs) != 1 {
		t.Fatal("événements touchés")
	}
	if ps, _ := s.Projects(); len(ps) != 1 || ps[0].ID != p.ID {
		t.Fatal("projets touchés")
	}
}

func TestUsageWritesDoNotMoveChanges(t *testing.T) {
	s := openUsage(t)
	before, _ := s.Changes()
	u := okUsage(ActOuvrirEcran)
	u.At = time.Now().Add(-100 * 24 * time.Hour)
	for i := 0; i < 3; i++ {
		if err := s.AddUsage(u); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.PurgeUsage(time.Now().Add(-UsageRetention)); err != nil {
		t.Fatal(err)
	}
	if after, _ := s.Changes(); after != before {
		t.Fatalf("Changes a bougé : %d -> %d", before, after)
	}
	s.CreateProject("p", "u", "main")
	if after, _ := s.Changes(); after <= before {
		t.Fatal("Changes ne suit plus les autres écritures")
	}
}

func TestUsageRetentionIs90Days(t *testing.T) {
	if UsageRetention != 90*24*time.Hour {
		t.Fatal(UsageRetention)
	}
}

// Une écriture hors usage, faite en même temps que des enregistrements d'usage, doit toujours faire monter Changes.
func TestConcurrentWritesStillMoveChanges(t *testing.T) {
	s := openUsage(t)
	before, _ := s.Changes()
	stop := make(chan struct{})
	done := make(chan struct{})
	for g := 0; g < 4; g++ {
		go func() {
			defer func() { done <- struct{}{} }()
			for {
				select {
				case <-stop:
					return
				default:
					s.AddUsage(okUsage(ActOuvrirEcran))
				}
			}
		}()
	}
	const n = 30
	created := 0
	for i := 0; i < n; i++ {
		if _, err := s.CreateProject(fmt.Sprintf("p%d", i), fmt.Sprintf("u%d", i), "main"); err == nil {
			created++
		}
	}
	close(stop)
	for g := 0; g < 4; g++ {
		<-done
	}
	after, _ := s.Changes()
	if after-before < int64(created) {
		t.Fatalf("Changes a monté de %d pour %d projets créés", after-before, created)
	}
}

// Une base en version 12 garde toutes ses lignes d'usage après la migration 013, et accepte ensuite l'écran « mesures ».
func TestMigration013KeepsUsage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:12] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(`PRAGMA user_version = 12`)
	for _, q := range []string{
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'bug','t','d','x')`,
		`INSERT INTO usage_actions (at, screen, part, action, result, project_id, ticket_id, journey, rank, clicks)
			VALUES ('2026-12-20T10:00:00Z','fiche','spec','valider','acceptee',1,1,'ab12',2,3)`,
		`INSERT INTO usage_actions (at, screen, action, result) VALUES ('2026-12-20T11:00:00Z','projets','ouvrir_ecran','acceptee')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, err := s.UsageRows()
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	if r := rows[0]; r.Screen != ScreenFiche || r.Part != "spec" || r.Action != ActValider || r.TicketID != 1 || r.Journey != "ab12" || r.Rank != 2 || r.Clicks != 3 {
		t.Fatalf("%+v", r)
	}
	if rows[1].Rank != UsageUnknown || rows[1].Clicks != UsageUnknown {
		t.Fatalf("%+v", rows[1])
	}
	if err := s.AddUsage(Usage{Screen: ScreenMesures, Action: ActOuvrirEcran, Result: UsageAcceptee, Rank: 1, Clicks: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddUsage(Usage{Screen: "autre", Action: ActOuvrirEcran, Result: UsageAcceptee}); err == nil {
		t.Fatal("un écran hors liste doit être refusé")
	}
	var idx int
	s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name IN ('usage_actions_at','runs_started','ticket_returns_at','questions_run')`).Scan(&idx)
	if idx != 4 {
		t.Fatal("index manquants", idx)
	}
}
