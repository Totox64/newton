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
	s, err := OpenSeededForTest(filepath.Join(t.TempDir(), "newton.db"))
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

// TestUsageScreenClicks checks the clicks made on the screen of an action, one journey per case. The action under
// test is always `valider`, unless target says otherwise.
func TestUsageScreenClicks(t *testing.T) {
	const x = UsageUnknown
	type row struct {
		journey, action, result string
		rank, clicks            int
	}
	r := func(action string, rank, clicks int) row { return row{"j", action, UsageAcceptee, rank, clicks} }
	open := func(rank, clicks int) row { return r(ActOuvrirEcran, rank, clicks) }
	piece := func(rank, clicks int) row { return r(ActOuvrirPiece, rank, clicks) }
	act := func(rank, clicks int) row { return r(ActValider, rank, clicks) }
	for _, c := range []struct {
		name   string
		rows   []row
		target string
		want   float64 // 0: unknown
	}{
		{"écran Réglages", []row{open(1, 45), r(ActReglerMajAuto, 2, 46)}, ActReglerMajAuto, 1},
		{"pièce intercalée", []row{open(1, 10), piece(2, 12), act(3, 14)}, "", 4},
		{"PR intercalée", []row{open(1, 10), r(ActOuvrirPR, 2, 12), act(3, 14)}, "", 4},
		{"ouverture de pièce", []row{open(1, 3), piece(2, 5)}, ActOuvrirPiece, 2},
		{"après une action acceptée", []row{open(1, 2), r(ActRepondre, 2, 5), act(3, 7)}, "", 7},
		{"après une action refusée", []row{open(1, 2), {"j", ActRepondre, UsageRefusee, 2, 5}, act(3, 7)}, "", 7},
		{"rang 1", []row{act(1, 6)}, "", 6},
		{"deux écrans de suite", []row{open(1, 3), open(2, 8), act(3, 9)}, "", 1},
		{"parcours commençant par une pièce", []row{piece(1, 2), act(2, 5)}, "", 5},
		{"même rang en double", []row{open(1, 4), act(2, 6), act(2, 6)}, "", 2},
		{"parcours NULL", []row{{"", ActValider, UsageAcceptee, 1, 3}}, "", 0},
		{"rang NULL", []row{act(x, 3)}, "", 0},
		{"clics NULL", []row{open(1, 3), act(2, x)}, "", 0},
		{"trou avant l'action", []row{open(1, 3), act(3, 9)}, "", 0},
		{"trou avant une pièce intercalée", []row{open(1, 3), piece(3, 5), act(4, 9)}, "", 0},
		{"début purgé", []row{piece(4, 3), act(5, 9)}, "", 0},
		{"écran de référence aux clics NULL", []row{open(1, x), act(2, 9)}, "", 0},
		{"action de référence aux clics NULL", []row{r(ActRepondre, 1, x), act(2, 9)}, "", 0},
		{"résultat nul", []row{open(1, 9), act(2, 9)}, "", 0},
		{"résultat négatif", []row{open(1, 9), act(2, 4)}, "", 0},
		{"référence d'un autre parcours", []row{{"k", ActOuvrirEcran, UsageAcceptee, 1, 2}, act(2, 9)}, "", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := openUsage(t)
			for _, x := range c.rows {
				if err := s.AddUsage(Usage{Screen: ScreenReglages, Action: x.action, Result: x.result, Journey: x.journey, Rank: x.rank, Clicks: x.clicks}); err != nil {
					t.Fatal(err)
				}
			}
			target := c.target
			if target == "" {
				target = ActValider
			}
			stats, err := s.UsageActionStats(time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range stats {
				if a.Name != target {
					continue
				}
				if a.ScreenAvg.Valid != (c.want != 0) || a.ScreenAvg.Float64 != c.want {
					t.Fatalf("clics sur l'écran : %+v, attendu %v", a.ScreenAvg, c.want)
				}
				return
			}
			t.Fatal("action absente", stats)
		})
	}
}

// An unknown value is left out of the screen average, it never counts as zero; the journey average is unchanged.
func TestUsageScreenClicksSkipsUnknown(t *testing.T) {
	s := openUsage(t)
	for _, u := range []Usage{
		{Action: ActOuvrirEcran, Journey: "a", Rank: 1, Clicks: 3},
		{Action: ActValider, Journey: "a", Rank: 2, Clicks: 7},
		{Action: ActValider, Journey: "b", Rank: 5, Clicks: 9}, // start of the journey is missing
	} {
		u.Screen, u.Result = ScreenFiche, UsageAcceptee
		if err := s.AddUsage(u); err != nil {
			t.Fatal(err)
		}
	}
	stats, err := s.UsageActionStats(time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	if err != nil || len(stats) != 2 || stats[0].Name != ActValider {
		t.Fatal(stats, err)
	}
	if a := stats[0]; a.N != 2 || a.Avg.Float64 != 8 || a.ScreenAvg.Float64 != 4 {
		t.Fatalf("%+v", a)
	}
}
