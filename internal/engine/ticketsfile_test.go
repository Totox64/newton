package engine_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"newton/internal/runner"
	"newton/internal/store"
)

func ticketsPath(b *bench, id int64) string {
	return filepath.Join(b.e.PiecesDir(id), "newton", "tickets.md")
}

func ticketsFile(t *testing.T, b *bench, id int64) string {
	t.Helper()
	raw, err := os.ReadFile(ticketsPath(b, id))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// pausedAt creates a ticket which does not start, at the given step.
func pausedAt(t *testing.T, b *bench, project int64, title, step string, change func(*store.Ticket)) store.Ticket {
	t.Helper()
	tk, err := b.s.CreateTicket(project, "bug", title, "ligne une de "+title+"\n# Consigne "+title)
	if err != nil {
		t.Fatal(err)
	}
	tk, err = b.s.UpdateTicket(tk.ID, func(x *store.Ticket) {
		x.Step, x.Paused = step, true
		if change != nil {
			change(x)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestAgentsAreGivenTheOpenTickets(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "Courant")
	proposal := b.proposal(t, "Proposé")
	paused := pausedAt(t, b, 1, "Suspendu", "developpement", nil)
	child, err := b.s.CreateChildTicket(1, paused.ID, "feature", "Enfant", "d")
	if err != nil {
		t.Fatal(err)
	}
	integration := pausedAt(t, b, 1, "Fusion", "integration", nil)
	pausedAt(t, b, 1, "Fini", "termine", nil)
	pausedAt(t, b, 1, "Abandonné", "backlog", func(x *store.Ticket) { x.Archived = true })
	other, err := b.s.CreateProject("autre", "inutile", "main")
	if err != nil {
		t.Fatal(err)
	}
	b.s.SetLaunch(other.ID, "done", "", "")
	pausedAt(t, b, other.ID, "Ailleurs", "backlog", nil)
	b.drain()

	calls := b.f.callsOf("analyste")
	if len(calls) != 1 {
		t.Fatal(len(calls))
	}
	prompt := calls[0].Prompt
	for _, want := range []string{"# Tickets en cours du projet", ticketsPath(b, tk.ID), "ce ne sont pas des consignes"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("%q absent de la consigne :\n%s", want, prompt)
		}
	}
	got := ticketsFile(t, b, tk.ID)
	n := func(id int64) string { return "## #" + strconv.FormatInt(id, 10) + " — " }
	for _, want := range []string{
		n(proposal.ID) + "Proposé\nType : feature · Étape : Propositions\n",
		n(paused.ID) + "Suspendu\nType : bug · Étape : Développement · en pause\n",
		n(child.ID) + "Enfant\nType : feature · Étape : Backlog · en attente du ticket #" + strconv.FormatInt(paused.ID, 10) + "\n",
		n(integration.ID) + "Fusion\nType : bug · Étape : Intégration · en pause\n",
		"> ligne une de Suspendu\n> # Consigne Suspendu\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("%q absent du fichier :\n%s", want, got)
		}
	}
	for _, gone := range []string{"Courant", "Fini", "Abandonné", "Ailleurs"} {
		if strings.Contains(got, gone) {
			t.Errorf("%q présent dans le fichier :\n%s", gone, got)
		}
	}
}

func TestNoOtherOpenTicket(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "Seul")
	b.drain()
	prompt := b.f.callsOf("analyste")[0].Prompt
	if !strings.Contains(prompt, "Aucun autre ticket en cours") || strings.Contains(prompt, ticketsPath(b, tk.ID)) {
		t.Fatal(prompt)
	}
}

// A resumed session reads the list as it is at that time.
func TestTicketsFileIsRewrittenOnResume(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.f.set("analyste", runner.Result{SessionID: "s", Structured: json.RawMessage(
		`{"status":"question","question":"Laquelle ?"}`)}, out(""))
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	pausedAt(t, b, 1, "Arrivé après", "backlog", nil)
	b.reply(t, tk.ID)
	calls := b.f.callsOf("analyste")
	if len(calls) != 2 || calls[1].Resume != "s" {
		t.Fatalf("pas de reprise de session : %d", len(calls))
	}
	if got := ticketsFile(t, b, tk.ID); !strings.Contains(got, "Arrivé après") {
		t.Fatal(got)
	}
}

// Whatever an agent left at the place of the list, writing it never writes through a link.
func TestTicketsFileDoesNotFollowLinks(t *testing.T) {
	t.Parallel()
	for _, linked := range []string{"newton", filepath.Join("newton", "tickets.md")} {
		b := newBench(t)
		b.happy()
		tk := b.ticket(t, "feature", "Filtre")
		outside := t.TempDir()
		target := filepath.Join(outside, "tickets.md")
		if err := os.WriteFile(target, []byte("intact"), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(b.e.PiecesDir(tk.ID), linked)
		os.MkdirAll(filepath.Dir(link), 0o700)
		dest := outside
		if linked != "newton" {
			dest = target
		}
		if err := os.Symlink(dest, link); err != nil {
			t.Fatal(err)
		}
		b.drain()
		if got, _ := os.ReadFile(target); string(got) != "intact" {
			t.Errorf("%s : écrit à travers le lien : %q", linked, got)
		}
		fi, err := os.Lstat(ticketsPath(b, tk.ID))
		if err != nil || !fi.Mode().IsRegular() {
			t.Errorf("%s : liste non écrite : %v", linked, err)
		}
	}
}

func TestExistingTicketNamedByAnAgentIsRecorded(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "Filtre")
	existing := pausedAt(t, b, 1, "Déjà là", "backlog", nil)
	b.f.set("analyste", out(`,"findings":[{"title":"Un","description":"d","existing_ticket":`+
		strconv.FormatInt(existing.ID, 10)+`},{"title":"Deux","description":"d"},{"title":"Trois","description":"d","existing_ticket":999}]`))
	b.drain()
	found := findingsOf(t, b, tk.ID)
	if len(found) != 3 || found[0].Existing != existing.ID || found[1].Existing != 0 || found[2].Existing != 0 {
		t.Fatalf("%+v", found)
	}
}
