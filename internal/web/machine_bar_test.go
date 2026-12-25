package web_test

import (
	"html"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
)

var machineLink = regexp.MustCompile(`(?s)<a class="(machine-sum[^"]*)" id="machine-resume" href="/projets#machine">(.*?)</a>`)

var tags = regexp.MustCompile(`<[^>]*>`)

// summary returns the class and the visible text of the machine summary of the top bar.
func summary(t *testing.T, body string) (class, text string) {
	t.Helper()
	m := machineLink.FindStringSubmatch(bar(t, body))
	if m == nil {
		t.Fatalf("résumé de la machine absent : %s", bar(t, body))
	}
	return m[1], strings.Join(strings.Fields(html.UnescapeString(tags.ReplaceAllString(m[2], ""))), " ")
}

// The summary is on every screen with a top bar, even when nothing runs.
func TestMachineSummaryOnEveryScreen(t *testing.T) {
	t.Parallel()
	h, _, fe, running, _ := schedScene(t)
	fe.setSched(engine.SchedState{Capacity: 10, Free: 10, MaxAgents: 5})
	id := strconv.FormatInt(running.ID, 10)
	for _, path := range []string{"/a-traiter", "/projets/1", "/tickets/" + id, "/tickets/" + id + "/journal",
		"/projets", "/mesures", "/reglages"} {
		class, text := summary(t, do(h, "GET", path, nil).Body.String())
		if class != "machine-sum" || text != "Machine 0 sur 10 points" {
			t.Errorf("%s : %q %q", path, class, text)
		}
	}
}

// The two alerts are written out, together when both hold, and absent otherwise.
func TestMachineSummaryStates(t *testing.T) {
	t.Parallel()
	h, _, fe, running, _ := schedScene(t)
	waiting := scheduled(running)
	over := engine.SchedState{Capacity: 10, Used: 14, Over: true}
	stalled := scheduled(running)
	stalled.Stalled = 12 * time.Minute
	both := stalled
	both.Used, both.Free, both.Over = 14, 0, true
	for _, c := range []struct {
		name        string
		st          engine.SchedState
		class, text string
	}{
		{"normal", engine.SchedState{Capacity: 10, Used: 8, Free: 2}, "machine-sum", "Machine 8 sur 10 points"},
		{"attente", waiting, "machine-sum", "Machine 8 sur 10 points · 2 en attente"},
		{"dépassée", over, "machine-sum over", "Machine 14 sur 10 points · ⚠ capacité dépassée"},
		{"bloquée", stalled, "machine-sum stalled", "Machine 8 sur 10 points · 2 en attente · ⚠ file bloquée"},
		{"les deux", both, "machine-sum over stalled",
			"Machine 14 sur 10 points · 2 en attente · ⚠ capacité dépassée · ⚠ file bloquée"},
	} {
		fe.setSched(c.st)
		body := do(h, "GET", "/reglages", nil).Body.String()
		class, text := summary(t, body)
		if class != c.class || text != c.text {
			t.Errorf("%s : %q %q, attendu %q %q", c.name, class, text, c.class, c.text)
		}
		link := machineLink.FindString(body)
		if strings.Contains(link, "aria-label") {
			t.Errorf("%s : aria-label masque le texte : %s", c.name, link)
		}
		if strings.Count(link, "⚠") != strings.Count(link, `<span aria-hidden="true">· ⚠</span>`) {
			t.Errorf("%s : ⚠ lu par les lecteurs d'écran : %s", c.name, link)
		}
	}
}

// The bar and the « Machine » block of the same page give the same figures.
func TestMachineSummaryMatchesBlock(t *testing.T) {
	t.Parallel()
	h, _, fe, running, _ := schedScene(t)
	fe.setSched(scheduled(running))
	body := page(h, "/projets")
	_, text := summary(t, do(h, "GET", "/projets", nil).Body.String())
	if text != "Machine 8 sur 10 points · 2 en attente" {
		t.Error(text)
	}
	for _, want := range []string{"8 points utilisés · 2 libres sur 10", "2 commandes en attente"} {
		if !strings.Contains(body, want) {
			t.Errorf("bloc : manque %q", want)
		}
	}
}
