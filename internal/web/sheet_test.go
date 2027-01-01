package web_test

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"newton/internal/store"
)

var tabOn = regexp.MustCompile(`class="tab[^"]*\bon\b[^"]*"[^>]*>([^<]+)<`)

// shown rend le titre de l'onglet affiché, ou rien.
func shown(body string) string {
	if m := tabOn.FindStringSubmatch(body); m != nil {
		return strings.TrimSpace(m[1])
	}
	return ""
}

func sheet(t *testing.T, s *store.Store) store.Ticket {
	t.Helper()
	p, _ := s.CreateProject("boutique", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "feature", "Filtre par date", "Je veux **filtrer**.")
	return tk
}

func TestSheetOpensOnCurrentPart(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	for _, part := range []string{"spec", "architecture", "developpement", "revue", "recette"} {
		s.PutSection(tk.ID, part, "contenu "+part)
	}
	for _, c := range []struct{ step, state, agent, want string }{
		{"backlog", "idle", "", ""},
		{"specification", "running", "architecte", "Architecture"},
		{"specification", "validation", "", "Spec"},
		{"developpement", "question", "developpeur", "Développement"},
		{"revue", "running", "relecteur", "Revue"},
		{"revue", "failed", "relecteur", "Revue"},
		{"recette", "validation", "", "Recette"},
		{"integration", "idle", "", "Recette"},
	} {
		s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = c.step, c.state, c.agent })
		if got := shown(main(t, do(h, "GET", "/tickets/1", nil).Body.String())); got != c.want {
			t.Errorf("%s/%s/%s : onglet %q, attendu %q", c.step, c.state, c.agent, got, c.want)
		}
	}
	if got := shown(main(t, do(h, "GET", "/tickets/1?partie=architecture", nil).Body.String())); got != "Architecture" {
		t.Fatal("la partie demandée ne l'emporte pas :", got)
	}
	if got := shown(main(t, do(h, "GET", "/tickets/1?partie=nimporte", nil).Body.String())); got != "Recette" {
		t.Fatal("une partie inconnue doit être ignorée :", got)
	}
	// Au Backlog, la demande d'origine est dépliée.
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = "backlog", "idle", "" })
	if b := main(t, do(h, "GET", "/tickets/1", nil).Body.String()); !strings.Contains(b, "<strong>filtrer</strong>") || !regexp.MustCompile(`<details id="demande-1"[^>]*\sopen`).MatchString(b) {
		t.Fatal("demande d'origine absente ou repliée")
	}
}

func TestSheetTabs(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	s.PutSection(tk.ID, "spec", "## Titre de la spec\n\nTexte de la spec.")
	s.PutSection(tk.ID, "architecture", "## Titre de l'archi\n\nTexte de l'archi.")
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State = "specification", "validation" })
	b := main(t, do(h, "GET", "/tickets/1", nil).Body.String())
	if !strings.Contains(b, "<h2>Titre de la spec</h2>") || strings.Contains(b, "Texte de l&#39;archi") || strings.Contains(b, "Texte de l'archi") {
		t.Fatal("seule la partie affichée doit être rendue")
	}
	if !strings.Contains(b, `href="/tickets/1?partie=architecture"`) || !strings.Contains(b, `href="/tickets/1?partie=spec"`) {
		t.Fatal("une partie écrite doit être un lien")
	}
	for _, empty := range []string{"developpement", "revue", "recette", "design"} {
		if strings.Contains(b, `href="/tickets/1?partie=`+empty+`"`) {
			t.Errorf("la partie vide %s ne doit pas être un lien", empty)
		}
	}
	for _, title := range []string{"Spec", "Design", "Architecture", "Développement", "Revue", "Recette"} {
		if !regexp.MustCompile(`class="tab[^"]*"[^>]*>` + title + `<`).MatchString(b) {
			t.Errorf("onglet %q absent", title)
		}
	}
	// L'agent au travail : sa partie est signalée et consultable, même vide.
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = "developpement", "running", "developpeur" })
	if got := shown(main(t, do(h, "GET", "/tickets/1", nil).Body.String())); got != "Architecture" {
		t.Fatal("partie en cours vide : la dernière partie écrite est attendue, pas", got)
	}
	b = main(t, do(h, "GET", "/tickets/1?partie=developpement", nil).Body.String())
	if !strings.Contains(b, "Le Développeur travaille sur la partie Développement") || !regexp.MustCompile(`class="tab[^"]*\bnow\b`).MatchString(b) {
		t.Fatal(b)
	}
	if b = main(t, do(h, "GET", "/tickets/1?partie=recette", nil).Body.String()); !strings.Contains(b, "Pas encore écrite") {
		t.Fatal("partie vide : message attendu")
	}
}

func TestSheetActions(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	tk := sheet(t, s)
	set := func(step, state, agent string) {
		s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = step, state, agent })
	}
	page := func(q string) string { return main(t, do(h, "GET", "/tickets/1"+q, nil).Body.String()) }
	for _, part := range []string{"spec", "architecture", "developpement", "revue", "recette"} {
		s.PutSection(tk.ID, part, "contenu "+part)
	}
	set("specification", "validation", "")
	for _, q := range []string{"", "?partie=architecture"} { // le bloc d'action suit l'utilisateur d'onglet en onglet
		if b := page(q); !strings.Contains(b, "Valider et lancer le développement") || !strings.Contains(b, "Demander une modification") || strings.Contains(b, "Renvoyer au développement") {
			t.Fatal("point d'arrêt 1", q)
		}
	}
	set("recette", "validation", "")
	if b := page(""); !strings.Contains(b, "Valider la recette") || !strings.Contains(b, "Renvoyer au développement") || strings.Contains(b, "Demander une modification") {
		t.Fatal("point d'arrêt 2")
	}
	set("developpement", "failed", "developpeur")
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Error = "Not logged in · Please run /login" })
	if b := page(""); !strings.Contains(b, "Relancer") || !strings.Contains(b, "Not logged in") {
		t.Fatal("relance")
	}
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Error = "" })
	set("revue", "running", "relecteur")
	b := page("")
	for _, want := range []string{"Relecteur", "Mettre en pause", "Annuler le ticket", "Confirmer l'annulation", "Autonome", `href="/tickets/1/journal"`, "Passer en premier", `href="/projets/1"`, "boutique"} {
		if !strings.Contains(b, want) {
			t.Errorf("%q absent", want)
		}
	}
	if strings.Contains(b, "Valider") || strings.Contains(b, "Relancer") {
		t.Fatal("bouton hors de propos")
	}
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Paused = true })
	if b := page(""); !strings.Contains(b, "Reprendre") || strings.Contains(b, "Mettre en pause") {
		t.Fatal("ticket en pause : bouton de reprise attendu")
	}
	// Question d'un agent.
	sub, _ := s.CreateSubscription("a", "tok")
	r, _ := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	s.AskQuestion(tk.ID, r.ID, "Durée de **15 minutes** ?")
	set("specification", "question", "analyste")
	if b := page(""); !strings.Contains(b, "<strong>15 minutes</strong>") || !strings.Contains(b, "Répondre et relancer") || !strings.Contains(b, "Question de l&#39;Analyste") {
		t.Fatal(b)
	}
	fe.reset()
	do(h, "POST", "/tickets/1/repondre", url.Values{"answer": {"oui"}})
	if !slices.Equal(fe.got(), []string{"Answer 1 oui"}) {
		t.Fatal(fe.got())
	}
}

func TestSheetAutonomousSwitch(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	page := func() string { return main(t, do(h, "GET", "/tickets/1", nil).Body.String()) }
	b := page()
	if !strings.Contains(b, `name="mode" value="oui"`) || !strings.Contains(b, `aria-checked="false"`) || strings.Contains(b, `value="projet"`) {
		t.Fatal("ticket non autonome : l'interrupteur doit proposer « oui »")
	}
	s.SetProjectAutonomous(1, true)
	b = page()
	if !strings.Contains(b, `name="mode" value="non"`) || !strings.Contains(b, `aria-checked="true"`) {
		t.Fatal("ticket autonome par son projet : l'interrupteur doit proposer « non »")
	}
	no := false
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Autonomous = &no })
	b = page()
	if !strings.Contains(b, `name="mode" value="oui"`) || !strings.Contains(b, `name="mode" value="projet"`) {
		t.Fatal("réglage propre au ticket : le retour au réglage du projet doit être proposé")
	}
}

func TestSheetPieces(t *testing.T) {
	t.Parallel()
	h, s, fe, data := app(t)
	tk := sheet(t, s)
	s.PutSection(tk.ID, "design", "## Design")
	s.PutSection(tk.ID, "recette", "## Recette")
	dir := fe.PiecesDir(1)
	os.MkdirAll(filepath.Join(dir, "sous-dossier"), 0o755)
	os.WriteFile(filepath.Join(dir, "maquette.html"), []byte("<p>x</p>"), 0o644)
	os.WriteFile(filepath.Join(dir, "critere-1.png"), []byte("png"), 0o644)
	os.WriteFile(filepath.Join(dir, "Critere-2.JPG"), []byte("jpg"), 0o644)
	os.WriteFile(filepath.Join(dir, ".cache"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(data, "secret.txt"), []byte("non"), 0o644)
	os.Symlink(filepath.Join(data, "secret.txt"), filepath.Join(dir, "lien.png"))
	design := main(t, do(h, "GET", "/tickets/1?partie=design", nil).Body.String())
	if !strings.Contains(design, `href="/tickets/1/pieces/maquette.html"`) || strings.Contains(design, "critere-1.png") {
		t.Fatal(design)
	}
	recette := main(t, do(h, "GET", "/tickets/1?partie=recette", nil).Body.String())
	for _, want := range []string{`<img src="/tickets/1/pieces/critere-1.png"`, `<img src="/tickets/1/pieces/Critere-2.JPG"`, ">critere-1.png<"} {
		if !strings.Contains(recette, want) {
			t.Errorf("%q absent de la recette", want)
		}
	}
	for _, bad := range []string{"maquette.html", ".cache", "sous-dossier", "lien.png"} {
		if strings.Contains(recette, bad) {
			t.Errorf("%q ne doit pas être listé dans la recette", bad)
		}
	}
	// Un lien posé par un agent ne doit pas faire sortir un fichier du dossier des pièces.
	if rec := do(h, "GET", "/tickets/1/pieces/lien.png", nil); rec.Code != 404 || strings.Contains(rec.Body.String(), "non") {
		t.Fatal("lien symbolique servi :", rec.Code)
	}
}

func TestSheetShowsStoredVerdict(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	s.CreateSubscription("perso", "tok")
	s.PutSection(tk.ID, "recette", "## Recette")
	page := func() string { return main(t, do(h, "GET", "/tickets/1?partie=recette", nil).Body.String()) }
	if b := page(); strings.Contains(b, "Verdict du Testeur") {
		t.Fatal("verdict affiché sans Testeur")
	}
	r, _ := s.StartRun(tk.ID, 1, "testeur", "sonnet")
	s.FinishRun(r.ID, "done", store.RunOutcome{Verdict: "retour"})
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = "developpement", "running", "developpeur" })
	if b := page(); !strings.Contains(b, "Verdict du Testeur : non conforme") {
		t.Fatal(b)
	}
	r, _ = s.StartRun(tk.ID, 1, "testeur", "sonnet")
	s.FinishRun(r.ID, "done", store.RunOutcome{Verdict: "ok"})
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = "integration", "idle", "" })
	if b := page(); !strings.Contains(b, "Verdict du Testeur : conforme") {
		t.Fatal(b)
	}
}

func TestJournal(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	sub, _ := s.CreateSubscription("a", "sk-secret-123")
	r1, _ := s.StartRun(tk.ID, sub.ID, "analyste", "fable")
	s.AskQuestion(tk.ID, r1.ID, "Durée de **15 minutes** ?")
	s.FinishRun(r1.ID, "question", store.RunOutcome{DurationMS: 65000, InputTokens: 6, CacheReadTokens: 900, CacheCreationTokens: 94, OutputTokens: 234, CostUSD: 0.1234})
	q, _ := s.OpenQuestions(tk.ID)
	s.AnswerQuestion(q[0].ID, "Oui, 15 minutes.")
	r2, _ := s.StartRun(tk.ID, sub.ID, "architecte", "opus")
	s.FinishRun(r2.ID, "failed", store.RunOutcome{DurationMS: 5000, InputTokens: 10, OutputTokens: 20, CostUSD: 0.5, Error: "erreur passagère"})
	s.StartRun(tk.ID, sub.ID, "architecte", "opus") // en cours
	rec := do(h, "GET", "/tickets/1/journal", nil)
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	b := main(t, rec.Body.String())
	// Les tokens d'entrée comptent le cache : 6 + 900 + 94. Totaux : 70 s, 1010 / 254, 0,62 $.
	for _, want := range []string{"Filtre par date", `href="/tickets/1"`, "Analyste", "fable", "question", "1 min 05 s", "1000 / 234", "0,12 $",
		"Architecte", "opus", "échec", "erreur passagère", "en cours", "1 min 10 s", "1010 / 254", "0,62 $",
		"<strong>15 minutes</strong>", "Oui, 15 minutes."} {
		if !strings.Contains(b, want) {
			t.Errorf("%q absent du journal", want)
		}
	}
	if strings.Contains(rec.Body.String(), "sk-secret-123") {
		t.Fatal("token affiché")
	}
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Archived = true })
	for _, path := range []string{"/tickets/1/journal", "/tickets/999/journal", "/tickets/abc/journal"} {
		if rec := do(h, "GET", path, nil); rec.Code != 404 {
			t.Errorf("%s : %d", path, rec.Code)
		}
	}
}

// Un nom de pièce qui contient « # » reste entier dans le lien, et le lien sert la pièce.
func TestSheetPieceLinkKeepsSpecialCharacters(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	tk := sheet(t, s)
	s.PutSection(tk.ID, "design", "## Design")
	dir := fe.PiecesDir(tk.ID)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "a#b.html"), []byte("<p>x</p>"), 0o644)
	b := main(t, do(h, "GET", "/tickets/1?partie=design", nil).Body.String())
	link := "/tickets/1/pieces/a%23b.html"
	if !strings.Contains(b, `href="`+link+`"`) {
		t.Fatal(b)
	}
	if rec := do(h, "GET", link, nil); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
}
