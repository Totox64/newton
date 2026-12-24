package web_test

import (
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
)

// plain rend le texte d'une page sans ses balises.
func plain(body string) string {
	var out strings.Builder
	in := false
	for _, r := range body {
		switch {
		case r == '<':
			in = true
			out.WriteRune(' ')
		case r == '>':
			in = false
		case !in:
			out.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(out.String()), " ")
}

func hhmm(unix int64) string { return time.Unix(unix, 0).Format("15:04") }

// twoSubs : un projet « boutique » avec un ticket en attente d'agent, et deux abonnements « perso » (1) et « pro » (2).
func twoSubs(t *testing.T) (http.Handler, *store.Store, store.Project, store.Ticket) {
	t.Helper()
	h, s, _, _ := app(t)
	s.AddSubscription("perso", "tok1", day(100))
	s.AddSubscription("pro", "tok2", day(100))
	p, _ := s.CreateProject("boutique", "u", "main")
	tk := waiting(t, s, p.ID, "panier", "backlog", "idle", "")
	return h, s, p, tk
}

func pages(h http.Handler, tk store.Ticket) (overview, board, sheet string) {
	overview = plain(do(h, "GET", "/projets", nil).Body.String())
	board = plain(do(h, "GET", "/projets/1", nil).Body.String())
	sheet = plain(do(h, "GET", "/tickets/"+strconv.FormatInt(tk.ID, 10), nil).Body.String())
	return
}

func TestAllWeightsZeroShownEverywhere(t *testing.T) { // critère 31
	t.Parallel()
	h, s, p, tk := twoSubs(t)
	s.SetWeights(p.ID, map[int64]int{1: 0, 2: 0})
	o, b, f := pages(h, tk)
	for name, page := range map[string]string{"projets": o, "kanban": b, "fiche": f} {
		if !strings.Contains(page, "poids") || !strings.Contains(page, "Aucun abonnement autorisé") {
			t.Errorf("%s : raison absente : %s", name, page)
		}
	}
	if !strings.Contains(f, "Régler les poids du projet") {
		t.Error("lien vers les poids absent de la fiche")
	}
}

func TestAllowedExpiredShownEverywhere(t *testing.T) { // critère 32
	t.Parallel()
	h, s, p, tk := twoSubs(t)
	s.ReplaceToken(1, "tok1", day(-3))
	s.SetWeights(p.ID, map[int64]int{1: 3, 2: 0})
	o, b, f := pages(h, tk)
	for name, page := range map[string]string{"projets": o, "kanban": b, "fiche": f} {
		if !strings.Contains(strings.ToLower(page), "remplace le token") {
			t.Errorf("%s : %s", name, page)
		}
	}
}

func TestAllAllowedExhaustedShowsNearestResume(t *testing.T) { // critère 33
	t.Parallel()
	h, s, p, tk := twoSubs(t)
	soon, later := time.Now().Add(time.Hour).Unix(), time.Now().Add(3*time.Hour).Unix()
	s.SetExhaustedUntil(1, later)
	s.SetExhaustedUntil(2, soon)
	o, b, f := pages(h, tk)
	for name, page := range map[string]string{"projets": o, "kanban": b, "fiche": f} {
		if !strings.Contains(page, "reprise "+hhmm(soon)) && !strings.Contains(page, "reprise à "+hhmm(soon)) {
			t.Errorf("%s : heure de reprise absente : %s", name, page)
		}
	}
	// Un abonnement à poids 0 n'entre pas dans le calcul de la reprise.
	s.SetWeights(p.ID, map[int64]int{1: 3, 2: 0})
	o, _, _ = pages(h, tk)
	if !strings.Contains(o, "reprise "+hhmm(later)) {
		t.Error("la reprise d'un abonnement interdit a été comptée :", o)
	}
}

// Critère 13 : une session coupée alors qu'un autre abonnement est utilisable n'affiche pas de pause pour quota.
func TestCutSessionWithUsableSubscriptionShowsNoPause(t *testing.T) {
	t.Parallel()
	h, s, p, _ := twoSubs(t)
	tk := waiting(t, s, p.ID, "coupé", "specification", "idle", "analyste")
	run, _ := s.StartRun(tk.ID, 1, "analyste", "opus")
	s.FinishRun(run.ID, "quota", store.RunOutcome{SessionID: "s1"})
	s.SetExhaustedUntil(1, time.Now().Add(time.Hour).Unix())
	o, b, f := pages(h, tk)
	for name, page := range map[string]string{"projets": o, "kanban": b, "fiche": f} {
		if strings.Contains(page, "quota, reprise") || strings.Contains(page, "Pause pour quota") || strings.Contains(page, "reprendra") {
			t.Errorf("%s : %s", name, page)
		}
	}
}

// Critère 12 : sans abonnement libre, la fiche donne l'heure la plus proche et le nom de l'abonnement ; la carte son libellé.
func TestCutSessionWaitsForNearestResume(t *testing.T) {
	t.Parallel()
	h, s, p, _ := twoSubs(t)
	tk := waiting(t, s, p.ID, "coupé", "specification", "idle", "analyste")
	run, _ := s.StartRun(tk.ID, 1, "analyste", "opus")
	s.FinishRun(run.ID, "quota", store.RunOutcome{SessionID: "s1"})
	soon, later := time.Now().Add(time.Hour).Unix(), time.Now().Add(3*time.Hour).Unix()
	s.SetExhaustedUntil(1, later)
	s.SetExhaustedUntil(2, soon)
	_, b, f := pages(h, tk)
	if !strings.Contains(b, "⏳ quota, reprise "+hhmm(soon)) {
		t.Error(b)
	}
	for _, want := range []string{"Pause pour quota", "repart seul à " + hhmm(soon), "abonnement « pro », le premier à se réinitialiser", "dans la même session"} {
		if !strings.Contains(f, want) {
			t.Errorf("%q absent : %s", want, f)
		}
	}
	if strings.Contains(f, "même si le projet en a un autre de libre") {
		t.Error("texte devenu faux :", f)
	}
}

func TestUsableSubscriptionShowsNoPause(t *testing.T) { // critère 35
	t.Parallel()
	h, s, _, tk := twoSubs(t)
	s.SetExhaustedUntil(1, time.Now().Add(time.Hour).Unix())
	o, b, f := pages(h, tk)
	row := o[strings.Index(o, "boutique"):]
	if strings.Contains(row, "quota, reprise") || strings.Contains(b, "quota, reprise") || strings.Contains(f, "Pause pour quota") || strings.Contains(f, "quota atteint") {
		t.Fatal(row, b, f)
	}
}

func TestBarNamesExhaustedSubscription(t *testing.T) { // critère 36
	t.Parallel()
	h, s, _, tk := twoSubs(t)
	until := time.Now().Add(time.Hour).Unix()
	s.SetExhaustedUntil(2, until)
	_, b, _ := pages(h, tk)
	if !strings.Contains(b, "pro épuisé, reprise "+hhmm(until)) || strings.Contains(b, "les agents") {
		t.Fatal(b)
	}
}

func TestNoSubscriptionKeepsCurrentMessages(t *testing.T) { // critère 39
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	tk := waiting(t, s, p.ID, "panier", "backlog", "idle", "")
	o, b, f := pages(h, tk)
	if !strings.Contains(o, "Aucun abonnement configuré") || !strings.Contains(o, "aucun abonnement") {
		t.Fatal(o)
	}
	for _, page := range []string{b, f} {
		if strings.Contains(page, "poids sont à 0") || strings.Contains(page, "Abonnements expirés") {
			t.Fatal(page)
		}
	}
}

func TestWeightsPanel(t *testing.T) { // critères 5, 9
	t.Parallel()
	h, s, p, _ := twoSubs(t)
	s.SetWeights(p.ID, map[int64]int{2: 5})
	body := do(h, "GET", "/projets/1", nil).Body.String()
	for _, want := range []string{`name="w-1"`, `value="3"`, `name="w-2"`, `value="5"`, `min="0" max="5"`, "0 interdit l'abonnement à ce projet", `action="/projets/1/poids"`} {
		if !strings.Contains(body, want) {
			t.Errorf("%q absent", want)
		}
	}
}

func TestSetWeightsOK(t *testing.T) { // critères 5, 40
	t.Parallel()
	h, s, p, _ := twoSubs(t)
	before := plain(do(h, "GET", "/version", nil).Body.String())
	rec := do(h, "POST", "/projets/1/poids", url.Values{"w-1": {"0"}, "w-2": {"5"}})
	if rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if w, _ := s.Weights(p.ID); w[1] != 0 || w[2] != 5 {
		t.Fatal(w)
	}
	if after := plain(do(h, "GET", "/version", nil).Body.String()); after == before {
		t.Fatal("le compteur de version n'a pas bougé :", after)
	}
	if body := do(h, "GET", strings.SplitN(rec.Header().Get("Location"), "#", 2)[0], nil).Body.String(); !strings.Contains(body, "Poids enregistrés") {
		t.Fatal("message de succès absent", rec.Header().Get("Location"))
	}
}

func TestSetWeightsRefused(t *testing.T) { // critère 6
	t.Parallel()
	for _, bad := range []string{"7", "2.5", "abc", "", "-1"} {
		h, s, p, _ := twoSubs(t)
		s.SetWeights(p.ID, map[int64]int{1: 4, 2: 4})
		rec := do(h, "POST", "/projets/1/poids", url.Values{"w-1": {"1"}, "w-2": {bad}})
		body := html.UnescapeString(rec.Body.String())
		if rec.Code != 422 || !strings.Contains(body, "Aucun poids n'a été modifié") {
			t.Errorf("%q : %d", bad, rec.Code)
		}
		if w, _ := s.Weights(p.ID); w[1] != 4 || w[2] != 4 {
			t.Errorf("%q : poids modifiés %v", bad, w)
		}
	}
	h, _, _, _ := twoSubs(t)
	if rec := do(h, "POST", "/projets/99/poids", url.Values{"w-1": {"1"}}); rec.Code != 404 {
		t.Fatal(rec.Code)
	}
}

func TestSettingsAvailability(t *testing.T) { // critères 22, 37, 38
	t.Parallel()
	h, s, _, _ := twoSubs(t)
	until := time.Now().Add(time.Hour).Unix()
	s.SetExhaustedUntil(1, until)
	s.ReplaceToken(2, "tok2", day(-2))
	body := do(h, "GET", "/reglages", nil).Body.String()
	page := plain(body)
	if !strings.Contains(page, "Disponibilité") || !strings.Contains(page, "épuisé reprise à "+hhmm(until)) || !strings.Contains(page, "écarté token expiré") {
		t.Fatal(page)
	}
	if strings.Count(body, ">Tester<") != 2 {
		t.Fatal("« Tester » doit rester sur chaque abonnement")
	}
	if !strings.Contains(page, "projet par projet") {
		t.Fatal("note sur les poids absente")
	}
	inbox := plain(do(h, "GET", "/a-traiter", nil).Body.String())
	if !strings.Contains(inbox, "expiré") || strings.Contains(inbox, "continue de l'utiliser") || !strings.Contains(inbox, "ne l'utilise plus") {
		t.Fatal(inbox)
	}
}
