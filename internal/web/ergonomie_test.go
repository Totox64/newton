package web_test

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/web"
)

var nowForTest = time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)

// auditAppData est auditApp avec son dossier de données.
func auditAppData(t *testing.T) (http.Handler, *store.Store, *memSink, string) {
	t.Helper()
	data := t.TempDir()
	s, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	h := web.New(web.Deps{Store: s, Engine: engine.New(engine.Deps{Store: s, DataDir: data}), DataDir: data})
	p, err := s.CreateProject("newton", "git@github.com:moi/newton.git", "main")
	if err != nil {
		t.Fatal(err)
	}
	s.SetNewton(p.ID, true)
	s.SetLaunch(p.ID, "done", "", "")
	s.CreateSubscription("perso", "tok")
	return h, s, nil, data
}

// captured creates, through an ergonomics pass and the selection, a proposal with its capture and one without, on
// the Newton project (1).
func captured(t *testing.T, s *store.Store, data string) (with, without store.Ticket) {
	t.Helper()
	a, ok, err := s.CreateAudit(1, false, nowForTest)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	for _, pass := range store.AuditPasses {
		var cands []store.Candidate
		if pass == store.PassErgonomie {
			cands = []store.Candidate{{Kind: "feature", Title: "Avec capture", Description: "DESCRIPTION-VUE", Capture: []byte("\x89PNG\r\n\x1a\nimage")},
				{Kind: "bug", Title: "Sans capture", Description: "d"}}
		}
		playPass(t, s, a.ID, cands)
	}
	cands, err := s.Candidates(1)
	if err != nil || len(cands) != 2 {
		t.Fatal(cands, err)
	}
	s.ClaimAudit(a.ID)
	place := func(id int64, png []byte) error {
		dir := filepath.Join(data, "pieces", itoa(id), store.CaptureSub)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, store.CaptureName), png, 0o644)
	}
	if err := s.FinishSelection(a.ID, []int64{cands[0].ID, cands[1].ID}, nil, place, nowForTest); err != nil {
		t.Fatal(err)
	}
	tickets, _ := s.TicketsByProject(1)
	return tickets[len(tickets)-2], tickets[len(tickets)-1]
}

func TestCaptureShownAndServed(t *testing.T) {
	t.Parallel()
	h, s, _, data := auditAppData(t)
	with, without := captured(t, s, data)
	src := "/tickets/" + itoa(with.ID) + "/auditeur/capture.png"
	figure := []string{`<figure class="proof"><a href="` + src + `" target="_blank" rel="noopener"`, `<img src="` + src + `" alt="Capture d'écran jointe à la proposition"`, "cliquer pour l'afficher en grand"}

	inbox := proposalPage(t, h, "/a-traiter?ticket="+itoa(with.ID))
	wantAll(t, inbox, figure...)
	// Après la description, avant la décision.
	if i, j, k := strings.Index(inbox, "DESCRIPTION-VUE"), strings.Index(inbox, `class="proof"`), strings.Index(inbox, "/valider-proposition"); !(i < j && j < k) {
		t.Fatal(i, j, k)
	}
	sheet := proposalPage(t, h, "/tickets/"+itoa(with.ID))
	wantAll(t, sheet, figure...)
	start := strings.Index(sheet, `class="request"`)
	if i, j := strings.Index(sheet, `class="proof"`), start+strings.Index(sheet[start:], "</details>"); start < 0 || i < start || i > j {
		t.Fatal("capture hors de la demande d'origine", start, i, j)
	}
	rec := do(h, "GET", src, nil)
	if rec.Code != 200 || rec.Header().Get("Content-Security-Policy") != "sandbox" || !strings.HasPrefix(rec.Body.String(), "\x89PNG") {
		t.Fatal(rec.Code, rec.Header())
	}

	for _, path := range []string{"/a-traiter?ticket=" + itoa(without.ID), "/tickets/" + itoa(without.ID)} {
		if strings.Contains(proposalPage(t, h, path), `class="proof"`) {
			t.Error("capture affichée sans capture", path)
		}
	}
	// La colonne fait foi : un fichier laissé par un arrêt brutal n'est pas servi.
	left := filepath.Join(data, "pieces", itoa(without.ID), store.CaptureSub)
	os.MkdirAll(left, 0o755)
	os.WriteFile(filepath.Join(left, store.CaptureName), []byte("x"), 0o644)
	for _, path := range []string{"/tickets/" + itoa(without.ID) + "/auditeur/capture.png", "/tickets/" + itoa(with.ID) + "/auditeur/autre.png", "/tickets/99/auditeur/capture.png"} {
		if rec := do(h, "GET", path, nil); rec.Code != 404 {
			t.Error(path, rec.Code)
		}
	}

	if rec := do(h, "POST", "/tickets/"+itoa(with.ID)+"/valider-proposition", nil); rec.Code >= 400 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	wantAll(t, proposalPage(t, h, "/tickets/"+itoa(with.ID)), figure...)
}

func TestCaptureStaysWithRejectedProposal(t *testing.T) {
	t.Parallel()
	h, s, _, data := auditAppData(t)
	with, _ := captured(t, s, data)
	do(h, "POST", "/tickets/"+itoa(with.ID)+"/rejeter-proposition", url.Values{"reason": {"non"}})
	tk, err := s.Ticket(with.ID)
	if err != nil || !tk.Archived || tk.Capture != store.CaptureName {
		t.Fatalf("%+v %v", tk, err)
	}
	if _, err := os.Stat(filepath.Join(data, "pieces", itoa(with.ID), store.CaptureSub, store.CaptureName)); err != nil {
		t.Fatal(err)
	}
}

func TestFourthPassChip(t *testing.T) {
	t.Parallel()
	h, s, _, _ := auditAppData(t)
	do(h, "POST", "/projets/1/audit", nil)
	a, _, _ := s.OpenAudit()
	chips := func(states ...string) {
		t.Helper()
		body := proposalPage(t, h, "/projets/1")
		for i, name := range []string{"Fiabilité", "Usage", "Tokens", "Ergonomie", "Sélection"} {
			wantAll(t, body, `aria-label="`+name+` : `+states[i]+`"`)
		}
	}
	chips("en attente", "à venir", "à venir", "à venir", "à venir")
	for range 3 {
		playPass(t, s, a.ID, nil)
	}
	s.ClaimAudit(a.ID)
	chips("faite", "faite", "faite", "en cours", "à venir")
	s.FailPass(a.ID, "x", false, nowForTest)
	chips("faite", "faite", "faite", "en échec", "non lancée")
	s.AbandonAudit(a.ID, nowForTest)
	do(h, "POST", "/projets/1/audit", nil)
	b, _, _ := s.OpenAudit()
	// Five candidates on the first pass no longer stop the audit.
	playPass(t, s, b.ID, many(5))
	chips("faite", "en attente", "à venir", "à venir", "à venir")
}
