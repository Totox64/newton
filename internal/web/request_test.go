package web_test

import (
	"bytes"
	"fmt"
	"html"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"newton/internal/engine"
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

const (
	goneTitle     = "Le ticket est parti : sa demande ne peut plus être modifiée"
	notAttached   = "Les nouveaux fichiers n'ont pas été joints."
	chooseAgain   = "Choisis de nouveau les fichiers à joindre."
	editBadParent = "La demande n&#39;a pas été modifiée : le ticket parent choisi"
)

// editable prepares a Backlog ticket with a parent and two pieces.
func editable(t *testing.T, s *store.Store, data string) (parent, tk store.Ticket) {
	t.Helper()
	p, _ := s.CreateProject("boutique", "u", "main")
	parent = waiting(t, s, p.ID, "Parent", "specification", "idle", "")
	tk, err := s.CreateChildTicket(p.ID, parent.ID, "feature", "Ancien", "Ancienne description")
	if err != nil {
		t.Fatal(err)
	}
	userPiece(t, data, tk.ID, "a.txt", "a")
	userPiece(t, data, tk.ID, "b.txt", "b")
	return parent, tk
}

// pieceContents reads the attachments of the user, as « name=content ».
func pieceContents(t *testing.T, data string, ticket int64) string {
	t.Helper()
	dir := filepath.Join(data, "pieces", itoa(ticket), "utilisateur")
	var out []string
	for _, name := range engine.ListUserPieces(dir) {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, name+"="+string(b))
	}
	return strings.Join(out, " ")
}

// noStaging checks that no temporary folder is left.
func noStaging(t *testing.T, data string) {
	t.Helper()
	if left, _ := filepath.Glob(filepath.Join(data, "pieces", ".*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func editPath(tk store.Ticket) string { return "/tickets/" + itoa(tk.ID) + "/demande" }

func TestEditRequestSaves(t *testing.T) {
	t.Parallel()
	h, s, fe, data := app(t)
	parent, tk := editable(t, s, data)
	on := true
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Paused, x.Prio, x.Autonomous = true, true, &on })
	before, _ := s.Ticket(tk.ID)
	// b.txt is removed and a file of the same name replaces it; c.txt is added; a.txt stays.
	rec := postMultipart(h, editPath(tk), url.Values{"kind": {"bug"}, "title": {" Nouveau "}, "description": {"Nouvelle"},
		"parent": {itoa(parent.ID)}, "retirer": {"b.txt"}, "de": {"kanban"}}, []part{{"b.txt", []byte("B2")}, {"c.txt", []byte("c")}})
	if rec.Code != 303 || rec.Header().Get("Location") != "/tickets/"+itoa(tk.ID)+"?de=kanban" || !slices.Contains(fe.got(), "Wake") {
		t.Fatal(rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	got, _ := s.Ticket(tk.ID)
	if got.Kind != "bug" || got.Title != "Nouveau" || got.Description != "Nouvelle" || got.Parent != parent.ID ||
		got.Position != before.Position || !got.Paused || !got.Prio || got.Autonomous == nil || !*got.Autonomous {
		t.Fatalf("%+v", got)
	}
	if c := pieceContents(t, data, tk.ID); c != "a.txt=a b.txt=B2 c.txt=c" {
		t.Fatal(c)
	}
	noStaging(t, data)

	// Removing the parent and every piece.
	rec = postMultipart(h, editPath(tk), url.Values{"kind": {"bug"}, "title": {"Nouveau"}, "parent": {""},
		"retirer": {"a.txt", "b.txt", "c.txt"}}, []part{{"", nil}})
	if rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	got, _ = s.Ticket(tk.ID)
	if got.Parent != 0 || got.WaitsParent || got.Description != "" || pieceContents(t, data, tk.ID) != "" {
		t.Fatalf("%+v %q", got, pieceContents(t, data, tk.ID))
	}
	noStaging(t, data)

	// A parent that is not done holds the ticket, and the board says so.
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Paused = false })
	rec = do(h, "POST", editPath(tk), url.Values{"kind": {"bug"}, "title": {"Après"}, "parent": {itoa(parent.ID)}})
	if rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if page := do(h, "GET", "/tickets/"+itoa(tk.ID), nil).Body.String(); !strings.Contains(page, "En attente du ticket parent") {
		t.Error("sheet")
	}
	if board := do(h, "GET", "/projets/1", nil).Body.String(); !strings.Contains(board, "Après") ||
		!strings.Contains(board, "attend le parent #"+itoa(parent.ID)) || !strings.Contains(board, `class="kind bug"`) {
		t.Error("board")
	}
}

func TestEditRequestKeepsACancelledParent(t *testing.T) {
	t.Parallel()
	h, s, _, data := app(t)
	parent, tk := editable(t, s, data)
	s.UpdateTicket(parent.ID, func(x *store.Ticket) { x.Archived = true })
	rec := do(h, "POST", editPath(tk), url.Values{"kind": {"feature"}, "title": {"N"}, "parent": {itoa(parent.ID)}})
	if got, _ := s.Ticket(tk.ID); rec.Code != 303 || got.Parent != parent.ID || got.Title != "N" {
		t.Fatal(rec.Code, got)
	}
	if c := pieceContents(t, data, tk.ID); c != "a.txt=a b.txt=b" {
		t.Fatal(c)
	}
}

func TestEditRequestRefusals(t *testing.T) {
	t.Parallel()
	small := func(n string) part { return part{n, []byte("x")} }
	var nine []part
	for i := range 10 {
		nine = append(nine, small(fmt.Sprintf("f%d.png", i)))
	}
	base := func(k, v string) url.Values {
		f := url.Values{"kind": {"bug"}, "title": {"Saisi"}, "description": {"Texte saisi"}, "parent": {""}, "retirer": {"b.txt"}}
		if k != "" {
			f.Set(k, v)
		}
		return f
	}
	for _, c := range []struct {
		name  string
		form  url.Values
		files []part
		want  string
	}{
		{"kind", base("kind", "epic"), nil, "Type de ticket invalide."},
		{"empty title", base("title", " "), nil, "Le titre du ticket est obligatoire."},
		{"long title", base("title", strings.Repeat("é", 201)), nil, "Le titre dépasse 200 caractères."},
		{"long description", base("description", strings.Repeat("é", 20001)), nil, "La description dépasse 20 000 caractères."},
		{"eleven with the kept one", base("", ""), nine, "11 fichiers joints"},
		{"too big", base("", ""), []part{{"gros.log", bytes.Repeat([]byte("a"), 50<<20+1)}}, "50 Mo"},
		{"type", base("", ""), []part{small("x.zip")}, "Types acceptés"},
		{"name of a kept piece", base("", ""), []part{small("A.TXT")}, "Deux fichiers portent le nom"},
		{"twice the same name", base("", ""), []part{small("n.txt"), small("n.txt")}, "Deux fichiers portent le nom"},
		{"parent: itself", base("parent", "2"), []part{small("n.txt")}, editBadParent},
		{"parent: unknown", base("parent", "99"), []part{small("n.txt")}, editBadParent},
		{"parent: not a number", base("parent", "x"), nil, editBadParent},
	} {
		h, s, fe, data := app(t)
		parent, tk := editable(t, s, data)
		rec := postMultipart(h, editPath(tk), c.form, c.files)
		body := rec.Body.String()
		d := editDialog.FindString(body)
		if rec.Code != 422 || !strings.Contains(d, c.want) || !strings.Contains(d, `role="alert"`) || !strings.Contains(d, "data-open") {
			t.Errorf("%s: %d, message missing from the open window", c.name, rec.Code)
			continue
		}
		if strings.Contains(d, chooseAgain) != (len(c.files) > 0) {
			t.Errorf("%s: « choose again » wrong", c.name)
		}
		for _, kept := range []string{`name="retirer" value="b.txt" aria-label="Retirer b.txt" checked`, c.form.Get("description")} {
			if !strings.Contains(d, kept) {
				t.Errorf("%s: input %.40q lost", c.name, kept)
			}
		}
		if c.name != "empty title" && !strings.Contains(d, `value="`+c.form.Get("title")+`"`) {
			t.Errorf("%s: title lost", c.name)
		}
		if !strings.Contains(body, "data-keep") {
			t.Errorf("%s: the live update would replace the window", c.name)
		}
		// The typed parent comes back, unless it was refused: the current one then does.
		wantSel := "Aucun*"
		if c.want == editBadParent {
			wantSel = "#" + itoa(parent.ID) + " · Parent (Spécification)*"
		}
		if got := parentOptions(t, d); !slices.Contains(got, wantSel) && !(wantSel == "Aucun*" && !strings.Contains(strings.Join(got, ""), "*")) {
			t.Errorf("%s: parent %q", c.name, got)
		}
		got, _ := s.Ticket(tk.ID)
		if got.Title != "Ancien" || got.Description != "Ancienne description" || got.Kind != "feature" || got.Parent != parent.ID ||
			pieceContents(t, data, tk.ID) != "a.txt=a b.txt=b" || slices.Contains(fe.got(), "Wake") {
			t.Errorf("%s: something changed: %+v %q", c.name, got, pieceContents(t, data, tk.ID))
		}
		noStaging(t, data)
	}
}

func TestEditRequestAfterTheTicketLeft(t *testing.T) {
	t.Parallel()
	h, s, _, data := app(t)
	parent, tk := editable(t, s, data)
	s.UpdateTicket(parent.ID, func(x *store.Ticket) { x.Step = "termine" }) // the ticket can now start
	if ok, err := s.Claim(tk.ID, "idle"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	// An invalid input does not hide that the ticket left.
	for _, c := range []struct {
		title string
		files []part
	}{{"Saisi <x>", []part{{"n.txt", []byte("n")}}}, {"Saisi <x>", nil}, {strings.Repeat("y", 201), nil}} {
		rec := postMultipart(h, editPath(tk), url.Values{"kind": {"bug"}, "title": {c.title}, "description": {"Ligne 1\nLigne 2"},
			"retirer": {"a.txt"}}, c.files)
		body := rec.Body.String()
		for _, want := range []string{goneTitle, "Rien n'a été enregistré.", `<p class="unsent">` + html.EscapeString(c.title) + `</p>`,
			`<p class="unsent">Ligne 1`, "data-keep"} {
			if !strings.Contains(body, want) {
				t.Errorf("%.30q missing", want)
			}
		}
		if rec.Code != 422 || strings.Contains(body, openEdit) || editDialog.FindString(body) != "" || strings.Contains(body, notAttached) != (c.files != nil) {
			t.Error(rec.Code, len(c.files))
		}
	}
	if got, _ := s.Ticket(tk.ID); got.Title != "Ancien" || pieceContents(t, data, tk.ID) != "a.txt=a b.txt=b" {
		t.Fatalf("%+v", got)
	}
	noStaging(t, data)
}

func TestEditRequestCancelledTicket(t *testing.T) {
	t.Parallel()
	h, s, _, data := app(t)
	_, tk := editable(t, s, data)
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Archived = true })
	if rec := do(h, "POST", editPath(tk), url.Values{"kind": {"bug"}, "title": {"N"}}); rec.Code != 404 {
		t.Fatal(rec.Code)
	}
}

// The start of the ticket and the save race: the request is either saved entirely or not at all.
func TestEditRequestRacingWithTheStart(t *testing.T) {
	t.Parallel()
	h, s, _, data := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	for range 30 {
		tk := waiting(t, s, p.ID, "Ancien", "backlog", "idle", "")
		userPiece(t, data, tk.ID, "a.txt", "a")
		claimed := make(chan string)
		go func() {
			s.Claim(tk.ID, "idle")
			// What the agent would read, right after its claim.
			got, _ := s.Ticket(tk.ID)
			claimed <- got.Title + " " + strings.Join(engine.ListUserPieces(filepath.Join(data, "pieces", itoa(tk.ID), "utilisateur")), " ")
		}()
		rec := postMultipart(h, editPath(tk), url.Values{"kind": {"bug"}, "title": {"Neuf"}, "retirer": {"a.txt"}}, []part{{"n.txt", []byte("n")}})
		seen := <-claimed
		got, _ := s.Ticket(tk.ID)
		want := map[int]string{303: "Neuf n.txt", 422: "Ancien a.txt"}[rec.Code]
		if seen != want || got.Title+" "+strings.Join(engine.ListUserPieces(filepath.Join(data, "pieces", itoa(tk.ID), "utilisateur")), " ") != want {
			t.Fatalf("status %d, agent saw %q, ticket %q", rec.Code, seen, got.Title)
		}
	}
	noStaging(t, data)
}

func TestEditRequestIsMeasured(t *testing.T) {
	t.Parallel()
	sink := &memSink{}
	h, s, _ := usageApp(t, sink)
	p, _ := s.CreateProject("boutique", "u", "main")
	tk := waiting(t, s, p.ID, "Ancien", "backlog", "idle", "")
	postMultipart(h, editPath(tk), url.Values{"kind": {"bug"}, "title": {"Neuf"}}, nil, nav)
	postMultipart(h, editPath(tk), url.Values{"kind": {"bug"}, "title": {""}}, nil, nav)
	rows := sink.all()
	if len(rows) != 2 || rows[0].Action != store.ActModifierDemande || rows[0].Screen != "fiche" || rows[0].TicketID != tk.ID ||
		rows[0].Result != store.UsageAcceptee || rows[1].Result != store.UsageRefusee {
		t.Fatalf("%+v", rows)
	}
}
