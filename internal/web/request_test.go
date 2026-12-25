package web_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"newton/internal/store"
)

const openEdit = `id="modifier-demande-ouvrir"`

var editDialog = regexp.MustCompile(`(?s)<dialog id="modifier-demande".*?</dialog>`)

// userPiece writes an attachment of the user for a ticket.
func userPiece(t *testing.T, data string, ticket int64, name, content string) {
	t.Helper()
	dir := filepath.Join(data, "pieces", itoa(ticket), "utilisateur")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o444); err != nil {
		t.Fatal(err)
	}
}

func TestSheetEditFormIsFilled(t *testing.T) {
	t.Parallel()
	h, s, _, data := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	parent := waiting(t, s, p.ID, "Parent", "specification", "idle", "")
	tk, err := s.CreateChildTicket(p.ID, parent.ID, "bug", "Titre <x>", "\nLigne 1\nLigne 2")
	if err != nil {
		t.Fatal(err)
	}
	userPiece(t, data, tk.ID, "trace.log", strings.Repeat("a", 2048))
	// The capture of the Auditeur is not a piece of the user.
	os.MkdirAll(filepath.Join(data, "pieces", itoa(tk.ID), "auditeur"), 0o755)
	os.WriteFile(filepath.Join(data, "pieces", itoa(tk.ID), "auditeur", "capture.png"), []byte("x"), 0o444)

	body := do(h, "GET", "/tickets/"+itoa(tk.ID), nil).Body.String()
	d := editDialog.FindString(body)
	if !strings.Contains(body, openEdit) || d == "" || strings.Index(body, openEdit) > strings.Index(body, `/journal">Journal`) {
		t.Fatal("button or dialog missing")
	}
	for _, want := range []string{`action="/tickets/` + itoa(tk.ID) + `/demande"`, `enctype="multipart/form-data"`,
		`<option value="bug" selected>`, `value="Titre &lt;x&gt;"`, "rows=\"6\" maxlength=\"20000\">\n\nLigne 1\nLigne 2</textarea>",
		`name="retirer" value="trace.log"`, "2,0 Ko", "10 fichiers au plus, 50 Mo au plus par fichier", `data-max-files="10"`, "Enregistrer", "Annuler"} {
		if !strings.Contains(d, want) {
			t.Errorf("%q missing", want)
		}
	}
	for _, not := range []string{`name="prio"`, `name="autonome"`, "capture.png", "data-open", `name="de"`} {
		if strings.Contains(d, not) {
			t.Errorf("%q present", not)
		}
	}
	wantOptions(t, d, "Aucun", "#1 · Parent (Spécification)*")
	if d := editDialog.FindString(do(h, "GET", "/tickets/"+itoa(tk.ID)+"?de=kanban", nil).Body.String()); !strings.Contains(d, `name="de" value="kanban"`) {
		t.Error("origin lost")
	}
}

func TestSheetEditParentList(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	a := waiting(t, s, p.ID, "Un", "backlog", "idle", "")
	tk, _ := s.CreateChildTicket(p.ID, a.ID, "feature", "Moi", "")
	child, _ := s.CreateChildTicket(p.ID, tk.ID, "feature", "Enfant", "")
	s.CreateChildTicket(p.ID, child.ID, "feature", "Petit-enfant", "")
	other := waiting(t, s, p.ID, "Autre", "backlog", "idle", "")
	sheetOf := func() string {
		return editDialog.FindString(do(h, "GET", "/tickets/"+itoa(tk.ID), nil).Body.String())
	}
	wantOptions(t, sheetOf(), "Aucun", "#"+itoa(other.ID)+" · Autre (Backlog)", "#1 · Un (Backlog)*")
	s.UpdateTicket(a.ID, func(x *store.Ticket) { x.Step = "termine" })
	wantOptions(t, sheetOf(), "Aucun", "#"+itoa(other.ID)+" · Autre (Backlog)", "#1 · Un (terminé)*")
	s.UpdateTicket(a.ID, func(x *store.Ticket) { x.Archived = true })
	wantOptions(t, sheetOf(), "Aucun", "#"+itoa(other.ID)+" · Autre (Backlog)", "#1 · Un (annulé)*")
}

func TestSheetEditOfferedOnlyWhileEditable(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	for _, c := range []struct {
		name, step, state string
		want              bool
	}{
		{"backlog", "backlog", "idle", true},
		{"failed start", "backlog", "failed", true},
		{"starting", "backlog", "running", false},
		{"proposal", store.StepPropositions, "idle", false},
		{"specification", "specification", "idle", false},
		{"done", "termine", "idle", false},
	} {
		tk := waiting(t, s, p.ID, c.name, c.step, c.state, "")
		body := do(h, "GET", "/tickets/"+itoa(tk.ID), nil).Body.String()
		if strings.Contains(body, openEdit) != c.want || (editDialog.FindString(body) != "") != c.want {
			t.Errorf("%s: offered = %v", c.name, !c.want)
		}
	}
}
