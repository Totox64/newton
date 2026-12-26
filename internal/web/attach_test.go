package web_test

import (
	"bytes"
	"fmt"
	"html"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"newton/internal/store"
	"newton/internal/web"
)

func TestCheckAttachments(t *testing.T) {
	t.Parallel()
	many := func(n int) []web.AttachSpec {
		var l []web.AttachSpec
		for i := 0; i < n; i++ {
			l = append(l, web.AttachSpec{Name: fmt.Sprintf("f%d.png", i), Size: 1})
		}
		return l
	}
	one := func(name string, size int64) []web.AttachSpec { return []web.AttachSpec{{name, size}} }
	cases := []struct {
		name  string
		in    []web.AttachSpec
		names []string
		msg   []string // morceaux attendus du refus ; vide : accepté
	}{
		{"dix", many(10), nil, nil},
		{"onze", many(11), nil, []string{"10"}},
		{"50 Mo pile", one("a.png", 50<<20), []string{"a.png"}, nil},
		{"50 Mo + 1", one("gros.png", 50<<20+1), nil, []string{"gros.png", "50 Mo"}},
		{"zip", one("x.zip", 1), nil, []string{"x.zip", "png", "pdf"}},
		{"exe", one("x.exe", 1), nil, []string{"x.exe", "Types acceptés"}},
		{"chemin", one("../x.png", 1), []string{"x.png"}, nil},
		{"antislash", one(`a\..\b.png`, 1), []string{"b.png"}, nil},
		{"point", one(".png", 1), nil, []string{".png"}},
		{"vide", one("", 1), nil, []string{"nom"}},
		{"deux points", one("..", 1), nil, []string{".."}},
		{"majuscules", one("A.PNG", 1), []string{"A.PNG"}, nil},
		{"doublon", []web.AttachSpec{{"a.png", 1}, {"a.png", 2}}, nil, []string{"a.png"}},
		{"doublon par chemin", []web.AttachSpec{{"a.png", 1}, {"d/a.png", 2}}, nil, []string{"a.png"}},
	}
	for _, c := range cases {
		names, msg := web.CheckAttachmentsForTest(c.in)
		if len(c.msg) == 0 {
			if msg != "" || (c.names != nil && !slices.Equal(names, c.names)) {
				t.Errorf("%s : %q %v", c.name, msg, names)
			}
			continue
		}
		for _, w := range c.msg {
			if !strings.Contains(msg, w) {
				t.Errorf("%s : %q absent de %q", c.name, w, msg)
			}
		}
	}
}

type part struct {
	name string
	data []byte
}

// postMultipart envoie le formulaire de création avec des pièces.
func postMultipart(h http.Handler, path string, fields url.Values, files []part, hdr ...map[string]string) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, vs := range fields {
		for _, v := range vs {
			mw.WriteField(k, v)
		}
	}
	for _, f := range files {
		w, _ := mw.CreateFormFile("pieces", f.name)
		w.Write(f.data)
	}
	mw.Close()
	req := httptest.NewRequest("POST", path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	for _, m := range hdr {
		for k, v := range m {
			req.Header.Set(k, v)
		}
	}
	req.Host = "127.0.0.1:7777"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

var okForm = url.Values{"kind": {"bug"}, "title": {"Bouton cassé"}, "description": {"Voir la capture."}}

func TestCreateTicketWithAttachments(t *testing.T) {
	t.Parallel()
	h, s, fe, data := app(t)
	s.CreateProject("boutique", "u", "main")
	png := append([]byte("\x89PNG\r\n\x1a\n"), 0, 1, 2, 255, 254)
	pdf := []byte("%PDF-1.4\n\x00\xff binaire")
	files := []part{{"capture.png", png}, {"erreur.txt", []byte("boom\n")}, {"cahier.pdf", pdf}}
	rec := postMultipart(h, "/projets/1/tickets", okForm, files)
	if rec.Code != 303 || rec.Header().Get("Location") != "/projets/1?fait=creer&ticket=1" || !slices.Contains(fe.got(), "Wake") {
		t.Fatal(rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	dir := filepath.Join(data, "pieces", "1", "utilisateur")
	for _, f := range files {
		got, err := os.ReadFile(filepath.Join(dir, f.name))
		if err != nil || !bytes.Equal(got, f.data) {
			t.Errorf("%s : %v", f.name, err)
		}
		if fi, _ := os.Stat(filepath.Join(dir, f.name)); fi.Mode().Perm() != 0o444 {
			t.Errorf("%s : droits %v", f.name, fi.Mode())
		}
	}
	// La fiche liste les pièces et chacune s'ouvre, dans un bac à sable.
	page := do(h, "GET", "/tickets/1", nil).Body.String()
	for _, f := range files {
		if !strings.Contains(page, `href="/tickets/1/jointes/`+f.name+`"`) {
			t.Errorf("lien de %s absent", f.name)
		}
	}
	if !strings.Contains(page, "Pièces jointes par l'utilisateur") {
		t.Fatal("bloc absent")
	}
}

func TestCreateTicketExactly50MB(t *testing.T) {
	t.Parallel()
	h, s, _, data := app(t)
	s.CreateProject("boutique", "u", "main")
	big := bytes.Repeat([]byte("a"), 50<<20)
	if rec := postMultipart(h, "/projets/1/tickets", okForm, []part{{"gros.log", big}}); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if fi, err := os.Stat(filepath.Join(data, "pieces", "1", "utilisateur", "gros.log")); err != nil || fi.Size() != 50<<20 {
		t.Fatal(err)
	}
}

func TestCreateTicketRefusals(t *testing.T) {
	t.Parallel()
	small := func(n string) part { return part{n, []byte("x")} }
	var eleven []part
	for i := 0; i < 11; i++ {
		eleven = append(eleven, small(fmt.Sprintf("f%d.png", i)))
	}
	cases := []struct {
		name   string
		fields url.Values
		files  []part
		want   string
	}{
		{"onze", okForm, eleven, "10 fichiers"},
		{"trop gros", okForm, []part{{"gros.log", bytes.Repeat([]byte("a"), 50<<20+1)}}, "50 Mo"},
		{"zip", okForm, []part{small("x.zip")}, "Types acceptés"},
		{"doublon", okForm, []part{small("a.png"), small("a.png")}, "Deux fichiers"},
		{"titre vide", url.Values{"kind": {"bug"}, "title": {" "}, "description": {"d"}}, []part{small("a.png")}, "obligatoire"},
	}
	for _, c := range cases {
		h, s, fe, data := app(t)
		s.CreateProject("boutique", "u", "main")
		rec := postMultipart(h, "/projets/1/tickets", c.fields, c.files)
		body := rec.Body.String()
		if rec.Code != 422 {
			t.Errorf("%s : %d", c.name, rec.Code)
			continue
		}
		i := strings.Index(body, "<dialog")
		j := strings.Index(body, "</dialog>")
		if i < 0 || j < i || !strings.Contains(body[i:j], c.want) || !strings.Contains(body[i:j], `role="alert"`) ||
			!strings.Contains(body[i:j], "Choisis de nouveau les fichiers") || !strings.Contains(body[i:strings.Index(body[i:], ">")+i], "data-open") {
			t.Errorf("%s : message absent de la modale ouverte", c.name)
		}
		// The title, which takes the focus, points to the message.
		if !strings.Contains(body[i:j], `id="nouveau-ticket-erreur" role="alert"`) || !strings.Contains(body[i:j], `autofocus aria-describedby="nouveau-ticket-erreur">`) {
			t.Errorf("%s : titre non relié au message", c.name)
		}
		if f := c.fields.Get("description"); !strings.Contains(body[i:j], f) || !strings.Contains(body[i:j], strings.TrimSpace(c.fields.Get("title"))) {
			t.Errorf("%s : saisie perdue", c.name)
		}
		if ts, _ := s.TicketsByProject(1); len(ts) != 0 {
			t.Errorf("%s : ticket créé", c.name)
		}
		if left, _ := filepath.Glob(filepath.Join(data, "pieces", "*")); len(left) != 0 {
			t.Errorf("%s : fichiers conservés : %v", c.name, left)
		}
		if slices.Contains(fe.got(), "Wake") {
			t.Errorf("%s : Wake", c.name)
		}
	}
}

func TestCreateTicketWithoutAttachments(t *testing.T) {
	t.Parallel()
	h, s, _, data := app(t)
	s.CreateProject("boutique", "u", "main")
	// Multipart sans fichier choisi : le navigateur envoie une partie vide.
	rec := postMultipart(h, "/projets/1/tickets", okForm, []part{{"", nil}})
	if rec.Code != 303 || rec.Header().Get("Location") != "/projets/1?fait=creer&ticket=1" {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(data, "pieces", "1", "utilisateur")); err == nil {
		t.Fatal("dossier créé sans pièce")
	}
	if page := do(h, "GET", "/tickets/1", nil).Body.String(); strings.Contains(page, "Pièces jointes par l'utilisateur") {
		t.Fatal("bloc affiché sans pièce")
	}
}

func TestDangerousNameStaysInside(t *testing.T) {
	t.Parallel()
	h, s, _, data := app(t)
	s.CreateProject("boutique", "u", "main")
	if rec := postMultipart(h, "/projets/1/tickets", okForm, []part{{"../../x.png", []byte("x")}}); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(data, "pieces", "1", "utilisateur", "x.png")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(data, "x.png")); err == nil {
		t.Fatal("écrit hors du dossier")
	}
	if _, err := os.Stat(filepath.Join(data, "pieces", "x.png")); err == nil {
		t.Fatal("écrit hors du dossier")
	}
}

func TestKanbanModalMarkup(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	s.CreateProject("boutique", "u", "main")
	body := do(h, "GET", "/projets/1", nil).Body.String()
	for _, want := range []string{`id="nouveau-ticket-ouvrir"`, `<dialog id="nouveau-ticket"`, `enctype="multipart/form-data"`, `type="file" name="pieces" multiple`,
		"10 fichiers", "50 Mo", "png", "pdf", `data-max-files="10"`, `data-max-size="52428800"`, "Créer le ticket", "Annuler", "Fermer", `<input name="title" required maxlength="200" value="" autofocus>`} {
		if !strings.Contains(body, want) {
			t.Errorf("%q absent", want)
		}
	}
	// The title alone takes the focus when the dialog opens.
	if n := strings.Count(body, "autofocus"); n != 1 {
		t.Errorf("autofocus présent %d fois", n)
	}
	if strings.Contains(body, `aria-describedby="nouveau-ticket-erreur"`) {
		t.Error("titre relié à un message absent")
	}
	if strings.Contains(body, `<details id="nouveau-ticket"`) {
		t.Fatal("ancien bloc dépliable")
	}
	if strings.Contains(body[strings.Index(body, "<dialog"):], "data-open") && !strings.Contains(body, `<dialog id="nouveau-ticket" aria-labelledby="nouveau-ticket-titre">`) {
		t.Fatal("modale ouverte sans erreur")
	}
}

func TestUserPiecesServedAndSeparated(t *testing.T) {
	t.Parallel()
	h, s, _, data := app(t)
	tk := sheet(t, s)
	root := filepath.Join(data, "pieces", "1")
	os.MkdirAll(filepath.Join(root, "utilisateur"), 0o755)
	os.WriteFile(filepath.Join(root, "utilisateur", "p.html"), []byte("<script>alert(1)</script>"), 0o444)
	os.WriteFile(filepath.Join(root, "utilisateur", "x.png"), []byte("png"), 0o444)
	os.WriteFile(filepath.Join(root, "utilisateur", "maquette.html"), []byte("utilisateur"), 0o444)
	os.WriteFile(filepath.Join(root, "maquette.html"), []byte("agent"), 0o644)
	os.Symlink("/etc/passwd", filepath.Join(root, "utilisateur", "lien.txt"))
	s.PutSection(tk.ID, "design", "d")
	s.PutSection(tk.ID, "recette", "r")

	rec := do(h, "GET", "/tickets/1/jointes/p.html", nil)
	if rec.Code != 200 || rec.Header().Get("Content-Security-Policy") != "sandbox" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(rec.Code, rec.Header())
	}
	for _, p := range []string{"/tickets/1/jointes/lien.txt", "/tickets/1/jointes/..%2Fmaquette.html", "/tickets/1/jointes/absent.txt", "/tickets/1/jointes/utilisateur"} {
		if rec := do(h, "GET", p, nil); rec.Code != 404 {
			t.Errorf("%s : %d", p, rec.Code)
		}
	}
	// Le fichier de l'agent reste servi par l'ancienne route, sans être celui de l'utilisateur.
	if rec := do(h, "GET", "/tickets/1/pieces/maquette.html", nil); rec.Body.String() != "agent" {
		t.Fatal(rec.Body.String())
	}
	if rec := do(h, "GET", "/tickets/1/pieces/p.html", nil); rec.Code != 404 {
		t.Fatal("pièce de l'utilisateur servie comme pièce d'agent")
	}
	design := do(h, "GET", "/tickets/1?partie=design", nil).Body.String()
	if !strings.Contains(design, "/pieces/maquette.html") || strings.Contains(design, "/pieces/p.html") || strings.Contains(design, "/pieces/x.png") {
		t.Error("onglet Design")
	}
	recette := do(h, "GET", "/tickets/1?partie=recette", nil).Body.String()
	if strings.Contains(recette, "/pieces/x.png") || strings.Contains(recette, `jointes/x.png"`) && strings.Contains(recette, "Captures") {
		t.Error("onglet Recette")
	}
	if !strings.Contains(recette, "/jointes/x.png") {
		t.Error("liste des pièces de l'utilisateur absente de la fiche")
	}
}

func TestAttachmentsCountOnceAndNameNothing(t *testing.T) {
	t.Parallel()
	sink := &memSink{}
	h, s, _ := usageApp(t, sink)
	s.CreateProject("boutique", "u", "main")
	rec := postMultipart(h, "/projets/1/tickets", okForm, []part{{"secret-client.png", []byte("x")}, {"notes.txt", []byte("y")}}, nav)
	if rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	rows := sink.all()
	if len(rows) != 1 || rows[0].Action != store.ActCreerTicket || rows[0].TicketID != 1 {
		t.Fatalf("%+v", rows)
	}
	if strings.Contains(fmt.Sprintf("%+v", rows), "secret-client") {
		t.Fatal("nom de pièce dans l'usage")
	}
	// Un refus est aussi compté une seule fois, sans nom de fichier.
	postMultipart(h, "/projets/1/tickets", okForm, []part{{"secret.zip", []byte("x")}}, nav)
	if rows := sink.all(); len(rows) != 2 || rows[1].Result != store.UsageRefusee || strings.Contains(fmt.Sprintf("%+v", rows), "secret") {
		t.Fatalf("%+v", rows)
	}
}

// Le lien rendu sur la fiche est suivi comme le ferait un navigateur : « # » ouvre un fragment, « ? » une requête.
func TestUserPieceLinksOpen(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	s.CreateProject("boutique", "u", "main")
	names := []string{"bug #12.png", "quoi?.txt", "50%25.txt", "100%.txt", "été a.png", "a&b=c+d;e:f.txt"}
	var files []part
	for _, n := range names {
		files = append(files, part{n, []byte("contenu de " + n)})
	}
	if rec := postMultipart(h, "/projets/1/tickets", okForm, files); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	links := regexp.MustCompile(`href="(/tickets/1/jointes/[^"]*)"`).FindAllStringSubmatch(do(h, "GET", "/tickets/1", nil).Body.String(), -1)
	if len(links) != len(names) {
		t.Fatal(links)
	}
	var got []string
	for _, l := range links {
		u, err := url.Parse(html.UnescapeString(l[1]))
		if err != nil {
			t.Errorf("%s : %v", l[1], err)
			continue
		}
		rec := do(h, "GET", u.EscapedPath(), nil)
		if rec.Code != 200 {
			t.Errorf("%s : %d", l[1], rec.Code)
			continue
		}
		got = append(got, strings.TrimPrefix(rec.Body.String(), "contenu de "))
	}
	slices.Sort(names)
	slices.Sort(got)
	if !slices.Equal(got, names) {
		t.Errorf("ouverts : %q", got)
	}
}

var (
	autoBox    = regexp.MustCompile(`<input type="checkbox" name="autonome" value="1"( checked)?>`)
	autoHidden = regexp.MustCompile(`<input type="hidden" name="autonome_defaut" value="([01])">`)
)

// autoField reads the « Autonome » setting of the creation dialog: box state and the hidden project value.
func autoField(t *testing.T, body string) (checked bool, def string) {
	t.Helper()
	i, j := strings.Index(body, "<dialog"), strings.Index(body, "</dialog>")
	if i < 0 || j < i {
		t.Fatal("modale absente")
	}
	boxes, hidden := autoBox.FindAllStringSubmatch(body[i:j], -1), autoHidden.FindAllStringSubmatch(body[i:j], -1)
	if len(boxes) != 1 || len(hidden) != 1 {
		t.Fatalf("case : %d, champ caché : %d", len(boxes), len(hidden))
	}
	return boxes[0][1] != "", hidden[0][1]
}

// withAuto is okForm plus the two autonomous fields; an empty value leaves the field out.
func withAuto(def, box string) url.Values {
	v := url.Values{}
	for k, vs := range okForm {
		v[k] = vs
	}
	if def != "" {
		v.Set("autonome_defaut", def)
	}
	if box != "" {
		v.Set("autonome", box)
	}
	return v
}

func TestNewTicketDialogShowsProjectMode(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	s.CreateProject("boutique", "u", "main")
	for _, on := range []bool{false, true} {
		s.SetProjectAutonomous(1, on)
		body := do(h, "GET", "/projets/1", nil).Body.String()
		checked, def := autoField(t, body)
		if want := map[bool]string{false: "0", true: "1"}[on]; checked != on || def != want {
			t.Errorf("projet autonome %v : case %v, défaut %q", on, checked, def)
		}
		if !strings.Contains(body, `value="1"`+map[bool]string{false: "", true: " checked"}[on]+`> Autonome</label>`) {
			t.Error("libellé « Autonome » absent")
		}
	}
}

func TestCreateTicketAutonomousMode(t *testing.T) {
	t.Parallel()
	yes, no := true, false
	cases := []struct {
		def, box string
		want     *bool
	}{
		{"", "", nil}, {"", "1", nil}, {"0", "", nil}, {"0", "1", &yes}, {"1", "1", nil}, {"1", "", &no},
	}
	for _, c := range cases {
		for _, project := range []bool{false, true} {
			h, s, _, _ := app(t)
			s.CreateProject("boutique", "u", "main")
			s.SetProjectAutonomous(1, project)
			name := fmt.Sprintf("défaut %q, case %q, projet %v", c.def, c.box, project)
			if rec := postMultipart(h, "/projets/1/tickets", withAuto(c.def, c.box), nil); rec.Code != 303 || rec.Header().Get("Location") != "/projets/1?fait=creer&ticket=1" {
				t.Fatal(name, rec.Code, rec.Body.String())
			}
			tk, _ := s.Ticket(1)
			if (tk.Autonomous == nil) != (c.want == nil) || (c.want != nil && *tk.Autonomous != *c.want) {
				t.Errorf("%s : mode %v", name, tk.Autonomous)
				continue
			}
			effective := project
			if c.want != nil {
				effective = *c.want
			}
			page := do(h, "GET", "/tickets/1", nil).Body.String()
			if !strings.Contains(page, fmt.Sprintf(`role="switch" aria-checked="%v"`, effective)) {
				t.Errorf("%s : interrupteur de la fiche faux", name)
			}
			if strings.Contains(page, "Autonome : suivre le projet") != (c.want != nil) {
				t.Errorf("%s : entrée « suivre le projet » du menu", name)
			}
			// A ticket that follows the project moves with it; one with its own mode does not.
			s.SetProjectAutonomous(1, !project)
			if c.want == nil {
				effective = !project
			}
			page = do(h, "GET", "/tickets/1", nil).Body.String()
			if !strings.Contains(page, fmt.Sprintf(`role="switch" aria-checked="%v"`, effective)) {
				t.Errorf("%s : après bascule du projet", name)
			}
		}
	}
}

func TestCreateTicketInvalidAutonomousMode(t *testing.T) {
	t.Parallel()
	cases := []struct {
		def, box string
		project  bool
	}{
		{"2", "1", false}, {"oui", "", true}, {"0", "0", false}, {"1", "on", true}, {"", "oui", false},
	}
	for _, c := range cases {
		h, s, fe, _ := app(t)
		s.CreateProject("boutique", "u", "main")
		s.SetProjectAutonomous(1, c.project)
		rec := postMultipart(h, "/projets/1/tickets", withAuto(c.def, c.box), nil)
		body := rec.Body.String()
		if rec.Code != 422 || !strings.Contains(body, "Mode autonome invalide.") {
			t.Errorf("%+v : %d", c, rec.Code)
			continue
		}
		// An invalid value is not shown back: the box takes the valid hidden value, else the project's.
		checked, def := autoField(t, body)
		want := c.project
		if c.def == "0" || c.def == "1" {
			want = c.def == "1"
		}
		if wantDef := map[bool]string{false: "0", true: "1"}[want]; def != wantDef {
			t.Errorf("%+v : défaut rendu %q", c, def)
		}
		if (c.box != "" && c.box != "1") && checked != want {
			t.Errorf("%+v : case rendue %v", c, checked)
		}
		if ts, _ := s.TicketsByProject(1); len(ts) != 0 {
			t.Errorf("%+v : ticket créé", c)
		}
		if slices.Contains(fe.got(), "Wake") {
			t.Errorf("%+v : Wake", c)
		}
	}
}

func TestRefusedCreationKeepsAutonomousChoice(t *testing.T) {
	t.Parallel()
	refusals := []struct {
		name  string
		edit  func(url.Values)
		files []part
	}{
		{"titre vide", func(v url.Values) { v.Set("title", " ") }, nil},
		{"titre trop long", func(v url.Values) { v.Set("title", strings.Repeat("é", 201)) }, nil},
		{"description trop longue", func(v url.Values) { v.Set("description", strings.Repeat("é", 20001)) }, nil},
		{"type invalide", func(v url.Values) { v.Set("kind", "tache") }, nil},
		{"fichier refusé", func(url.Values) {}, []part{{"x.zip", []byte("x")}}},
		{"fichier de plus de 50 Mo", func(url.Values) {}, []part{{"gros.log", bytes.Repeat([]byte("a"), 50<<20+1)}}},
	}
	for _, c := range refusals {
		for _, send := range []struct{ def, box string }{{"0", "1"}, {"1", ""}} {
			h, s, _, _ := app(t)
			s.CreateProject("boutique", "u", "main")
			// The project has been switched since the page was loaded: the value sent is the one kept.
			s.SetProjectAutonomous(1, send.def == "0")
			fields := withAuto(send.def, send.box)
			c.edit(fields)
			rec := postMultipart(h, "/projets/1/tickets", fields, c.files)
			if rec.Code != 422 {
				t.Errorf("%s : %d", c.name, rec.Code)
				continue
			}
			if checked, def := autoField(t, rec.Body.String()); checked != (send.box == "1") || def != send.def {
				t.Errorf("%s, envoi %+v : case %v, défaut %q", c.name, send, checked, def)
			}
		}
	}
}

func TestCreateTicketWithParentAndMode(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	s.CreateProject("boutique", "u", "main")
	parent, _ := s.CreateTicket(1, "feature", "parent", "d")
	form := withAuto("0", "1")
	form.Set("parent", fmt.Sprint(parent.ID))
	if rec := postMultipart(h, "/projets/1/tickets", form, nil); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	child, _ := s.Ticket(parent.ID + 1)
	if child.Autonomous == nil || !*child.Autonomous {
		t.Errorf("mode : %v", child.Autonomous)
	}
	if child.Parent != parent.ID {
		t.Errorf("parent : %d", child.Parent)
	}
}

// User attachments that are images are shown as thumbnails; the other files stay plain links.
func TestUserImagesShownAsThumbnails(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	s.CreateProject("boutique", "u", "main")
	create := func(names ...string) string {
		var files []part
		for _, n := range names {
			files = append(files, part{n, []byte("x")})
		}
		rec := postMultipart(h, "/projets/1/tickets", okForm, files)
		if rec.Code != 303 {
			t.Fatal(rec.Code, rec.Body.String())
		}
		tickets, _ := s.TicketsByProject(1)
		body := do(h, "GET", "/tickets/"+itoa(tickets[len(tickets)-1].ID), nil).Body.String()
		start := strings.Index(body, `class="pj"`)
		if start < 0 {
			t.Fatal("bloc des pièces jointes absent")
		}
		return body[start : start+strings.Index(body[start:], "</details>")]
	}
	thumb := func(id, path, name string) string {
		src := "/tickets/" + id + "/jointes/" + path
		return `<figure><a href="` + src + `" target="_blank" rel="noopener" data-usage="ouvrir_piece"><img src="` + src +
			`" alt="Pièce jointe ` + name + `" loading="lazy"></a><figcaption>` + name + `</figcaption></figure>`
	}
	link := func(id, name string) string {
		return `<a href="/tickets/` + id + `/jointes/` + name + `" target="_blank" rel="noopener" data-usage="ouvrir_piece">` + name + `</a>`
	}

	mixed := create("a.png", "B.JPG", "bug #12.png", "notes.txt", "cahier.pdf")
	wantAll(t, mixed, `<div class="shots">`, thumb("1", "a.png", "a.png"), thumb("1", "B.JPG", "B.JPG"),
		thumb("1", "bug%20%2312.png", "bug #12.png"), link("1", "notes.txt"), link("1", "cahier.pdf"))
	if n := strings.Count(mixed, "<img"); n != 3 {
		t.Error("vignettes :", n)
	}

	images := create("seule.webp", "anim.gif", "photo.jpeg")
	wantAll(t, images, thumb("2", "seule.webp", "seule.webp"), thumb("2", "anim.gif", "anim.gif"), thumb("2", "photo.jpeg", "photo.jpeg"))
	if n := strings.Count(images, "<a "); n != 3 {
		t.Error("liens :", n)
	}

	others := create("notes.txt")
	wantAll(t, others, link("3", "notes.txt"))
	if strings.Contains(others, "<img") || strings.Contains(others, `class="shots"`) {
		t.Error("grille sans image :", others)
	}
}
