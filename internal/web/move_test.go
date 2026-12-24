package web_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"newton/internal/engine"
	"newton/internal/store"
)

func TestMoveRoute(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	_, tk, _ := seed(t, s)
	path := fmt.Sprintf("/tickets/%d/deplacer", tk.ID)
	form := url.Values{"avant": {"7"}, "etape": {"backlog"}}

	rec := do(h, "POST", path, form)
	if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 || rec.Header().Get("Location") != "" {
		t.Fatal(rec.Code, rec.Header(), rec.Body)
	}
	if want := []string{fmt.Sprintf("MoveBefore %d 7 backlog", tk.ID)}; !slices.Equal(fe.got(), want) {
		t.Fatal(fe.got())
	}

	if rec := do(h, "POST", "/tickets/999/deplacer", form); rec.Code != http.StatusNotFound {
		t.Fatal("unknown ticket:", rec.Code)
	}
	fe.reset()
	for _, bad := range []url.Values{
		{"avant": {"x"}, "etape": {"backlog"}}, {"avant": {"-1"}, "etape": {"backlog"}},
		{"etape": {"backlog"}}, {"avant": {"0"}},
	} {
		if rec := do(h, "POST", path, bad); rec.Code != http.StatusUnprocessableEntity || strings.Contains(rec.Body.String(), "<html") {
			t.Fatal(bad, rec.Code, rec.Body)
		}
	}
	if len(fe.got()) != 0 {
		t.Fatal("invalid fields reached the engine:", fe.got())
	}
	for err, status := range map[error]int{
		engine.ErrMoveRefused:     http.StatusUnprocessableEntity,
		store.ErrNotFound:         http.StatusNotFound,
		errors.New("base cassée"): http.StatusInternalServerError,
	} {
		fe.next = err
		if rec := do(h, "POST", path, form); rec.Code != status || strings.Contains(rec.Body.String(), "<html") {
			t.Fatal(err, rec.Code, rec.Body)
		}
	}
}

func TestMoveUsage(t *testing.T) {
	t.Parallel()
	sink := &memSink{}
	h, s, fe := usageApp(t, sink)
	p, tk, _ := seed(t, s)
	path := fmt.Sprintf("/tickets/%d/deplacer", tk.ID)
	form := url.Values{"avant": {"0"}, "etape": {"backlog"}}
	script := map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Mode": "cors", "X-Newton-Direct": "1"}

	// Without a browser (curl, script, agent), or with only one of the two headers, nothing is recorded.
	for _, hdr := range []map[string]string{nil, {"X-Newton-Direct": "1"}, {"Sec-Fetch-Site": "same-origin"}} {
		doAs(h, "POST", path, form, hdr)
	}
	if len(sink.all()) != 0 {
		t.Fatal(sink.all())
	}
	doAs(h, "POST", path+"?_u=0123456789abcdef.4.2.kanban", form, script)
	fe.next = engine.ErrMoveRefused
	doAs(h, "POST", path, form, script)
	rows := sink.all()
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	want := store.Usage{Action: store.ActReordonner, Screen: store.ScreenKanban, Result: store.UsageAcceptee, TicketID: tk.ID,
		Journey: "0123456789abcdef", Rank: 4, Clicks: 2}
	if rows[0] != want {
		t.Fatalf("%+v (project %d)", rows[0], p.ID)
	}
	if rows[1].Result != store.UsageRefusee || rows[1].Screen != store.ScreenKanban {
		t.Fatalf("%+v", rows[1])
	}
}

// Every card of the Kanban can be dragged, except those of the done column; the link of a proposal is never dragged
// on its own.
func TestKanbanCardsDraggable(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("newton", "u", "main")
	s.SetNewton(p.ID, true)
	ids := map[string]int64{}
	for _, step := range []string{"backlog", "integration", "termine"} {
		tk, _ := s.CreateTicket(p.ID, "feature", step, "")
		s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step = step })
		ids[step] = tk.ID
	}
	prop, _ := s.CreateProposal(p.ID, "bug", "idée", "d", store.Origin{Audit: "1", Pass: "Code"})

	body := getPage(h, fmt.Sprintf("/projets/%d", p.ID)).Body.String()
	for _, want := range []string{
		fmt.Sprintf(`<a class="card" href="/tickets/%d?de=kanban" draggable="true" data-carte="%d">`, ids["backlog"], ids["backlog"]),
		fmt.Sprintf(`<a class="card" href="/tickets/%d?de=kanban" draggable="true" data-carte="%d">`, ids["integration"], ids["integration"]),
		fmt.Sprintf(`<a class="card" href="/tickets/%d?de=kanban" draggable="false">`, ids["termine"]),
		fmt.Sprintf(`<div class="card proposition" draggable="true" data-carte="%d">`, prop.ID),
		fmt.Sprintf(`<a class="t" href="/tickets/%d?de=kanban" draggable="false">`, prop.ID),
		"<div id=\"ordre-erreur\"></div>\n<div class=\"board\">",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
}
