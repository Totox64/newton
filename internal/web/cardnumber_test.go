package web_test

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"newton/internal/store"
)

// Every card of the board shows the number of its ticket, first on its title line.
func TestTicketNumberOnEveryCard(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("p", "u", "main")
	s.SetNewton(p.ID, true)

	titles := map[int64]string{}
	add := func(title, step string) store.Ticket {
		tk := waiting(t, s, p.ID, title, step, "idle", "")
		titles[tk.ID] = title
		return tk
	}
	add("proposed", store.StepPropositions)
	parent := add("parent", "backlog")
	add("specified", "specification")
	add("developed", "developpement")
	add("reviewed", "revue")
	add("accepted", "recette")
	merging := add("merging", "integration")
	s.UpdateTicket(merging.ID, func(x *store.Ticket) {
		x.State, x.PRNumber, x.PRURL = "ci", 3, "https://github.invalid/a/b/pull/3"
	})
	add("finished", "termine")
	urgent, err := s.CreatePrioTicket(p.ID, 0, "bug", "urgent", "d", nil)
	if err != nil {
		t.Fatal(err)
	}
	titles[urgent.ID] = "urgent"
	child, err := s.CreatePrioTicket(p.ID, parent.ID, "feature", "child", "d", nil)
	if err != nil {
		t.Fatal(err)
	}
	titles[child.ID] = "child"

	full := do(h, "GET", "/projets/1", nil).Body.String()
	board := full[strings.Index(full, `<div class="board">`):]
	if n := strings.Count(board, `class="num"`); n != len(titles) {
		t.Errorf("%d numbers on the board, want %d", n, len(titles))
	}
	// The content of the title element of each card, by ticket number.
	found := map[int64]string{}
	titleLine := regexp.MustCompile(`<(?:a|span) class="t"[^>]*><span class="num">#(\d+)</span> (.*?)</(?:a|span)>\n`)
	for _, m := range titleLine.FindAllStringSubmatch(board, -1) {
		id, _ := strconv.ParseInt(m[1], 10, 64)
		found[id] = m[2]
	}
	for id, title := range titles {
		// The number comes before the PRIO mark and the type, and the title stays last.
		if line := found[id]; !strings.Contains(line, `<span class="kind `) || !strings.HasSuffix(line, " "+title) {
			t.Errorf("ticket %d (%s): title line %q", id, title, line)
		}
	}

	pr := regexp.MustCompile(`<a class="pr"[^>]*>[^<]*</a>`).FindString(board)
	if !strings.Contains(pr, `aria-label="PR #3 sur GitHub"`) || strings.Contains(pr, "#"+strconv.FormatInt(merging.ID, 10)) {
		t.Errorf("link of the pull request: %q", pr)
	}
	number := "#" + strconv.FormatInt(parent.ID, 10)
	if !strings.Contains(board, "attend le parent "+number) || !strings.Contains(board, `<span class="num">`+number+`</span>`) {
		t.Errorf("the parent card and the waiting child do not both say %s", number)
	}
}
