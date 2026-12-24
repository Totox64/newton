package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/web"
)

// dragSink keeps the usage rows sent by the pages.
type dragSink struct {
	mu   sync.Mutex
	rows []store.Usage
}

func (s *dragSink) Record(u store.Usage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows = append(s.rows, u)
}

// slowNewton stands between Chrome and Newton: it can hold the reads of the live update after they are rendered, and
// make the next move fail.
type slowNewton struct {
	next http.Handler

	mu      sync.Mutex
	release chan struct{} // non nil: live reads of the board are held until it is closed
	held    int
	fail    bool
	moves   int
}

func (s *slowNewton) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	release, fail := s.release, false
	move := r.Method == http.MethodPost && r.PathValue("id") == "" && len(r.URL.Path) > 9 && r.URL.Path[len(r.URL.Path)-9:] == "/deplacer"
	if move {
		s.moves++
		fail, s.fail = s.fail, false
	}
	s.mu.Unlock()
	if fail {
		http.Error(w, "panne", http.StatusInternalServerError)
		return
	}
	if release == nil || r.URL.Path != "/projets/1" || r.Header.Get("X-Newton-Direct") == "" {
		s.next.ServeHTTP(w, r)
		return
	}
	rec := httptest.NewRecorder()
	s.next.ServeHTTP(rec, r)
	s.mu.Lock()
	s.held++
	s.mu.Unlock()
	<-release
	for k, v := range rec.Header() {
		w.Header()[k] = v
	}
	w.WriteHeader(rec.Code)
	w.Write(rec.Body.Bytes())
}

// Cards are dragged with the mouse in a real Chrome. Skipped where Node or Chrome are missing.
// NEWTON_CAPTURES=<directory> also keeps screenshots.
func TestDragInBrowser(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("essai de navigateur sauté en mode court")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
	}
	chrome := ""
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
		if path, err := exec.LookPath(name); err == nil {
			chrome = path
			break
		}
	}
	if chrome == "" {
		t.Skip("Chrome absent")
	}
	data := t.TempDir()
	st, err := storetest.Open(data + "/newton.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	p, err := st.CreateProject("newton", "u", "main")
	if err != nil {
		t.Fatal(err)
	}
	st.SetLaunch(p.ID, "done", "", "")
	st.SetNewton(p.ID, true)
	add := func(step, kind, title string) store.Ticket {
		tk, err := st.CreateTicket(p.ID, kind, title, "d")
		if err != nil {
			t.Fatal(err)
		}
		st.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step = step })
		return tk
	}
	add("backlog", "bug", "Alpha")
	add("backlog", "feature", "Bravo")
	add("backlog", "feature", "Charlie")
	add("backlog", "feature", "Delta")
	add("specification", "feature", "Echo")
	add("termine", "feature", "Fini1")
	add("termine", "feature", "Fini2")
	for _, title := range []string{"Idee1", "Idee2", "Idee3"} {
		if _, err := st.CreateProposal(p.ID, "feature", title, "d", store.Origin{Audit: "1", Pass: "usage"}); err != nil {
			t.Fatal(err)
		}
	}

	sink := &dragSink{}
	newton := &slowNewton{next: web.New(web.Deps{Store: st, Engine: engine.New(engine.Deps{Store: st, DataDir: data}), DataDir: data, Version: "aaa", Usage: sink})}
	srv := httptest.NewServer(newton)
	defer srv.Close()
	drive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("do") {
		case "add": // a change made elsewhere, that the live update must show
			add("backlog", "feature", r.URL.Query().Get("title"))
		case "hold":
			newton.mu.Lock()
			newton.release, newton.held = make(chan struct{}), 0
			newton.mu.Unlock()
		case "release":
			newton.mu.Lock()
			close(newton.release)
			newton.release = nil
			newton.mu.Unlock()
		case "fail":
			newton.mu.Lock()
			newton.fail = true
			newton.mu.Unlock()
		}
		tickets, _ := st.TicketsByProject(p.ID)
		columns := map[string][]string{}
		for _, tk := range tickets {
			columns[tk.Step] = append(columns[tk.Step], tk.Title)
		}
		newton.mu.Lock()
		defer newton.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"columns": columns, "held": newton.held, "moves": newton.moves})
	}))
	defer drive.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, node, "testdata/glisser.mjs", srv.URL, drive.URL, chrome, os.Getenv("NEWTON_CAPTURES")).CombinedOutput()
	t.Logf("\n%s", out)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("le glisser-déposer ne se comporte pas comme attendu :", err)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	var moves []string
	for _, u := range sink.rows {
		if u.Action == store.ActReordonner {
			moves = append(moves, u.Result+" "+u.Screen+" "+strconv.FormatBool(u.Journey != "" && u.Rank > 0 && u.Clicks > 0))
		}
	}
	// Every move that reached Newton is counted once, with its journey (the forced failure never reached it).
	if want := slices.Repeat([]string{"acceptee kanban true"}, newton.moves-1); !slices.Equal(moves, want) {
		t.Errorf("usage : %v, %d envois", moves, newton.moves)
	}
}
