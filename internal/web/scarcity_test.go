package web_test

import (
	"html"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
)

// scarce : « perso » (1) à 85 % sur 5 h ; « boutique » (A, id 1, poids 5) et « blog » (B, id 2, poids 2) ont chacun un ticket en attente.
func scarce(t *testing.T) (h http.Handler, s *store.Store, a, b store.Ticket) {
	t.Helper()
	h, s, _, _ = app(t)
	s.AddSubscription("perso", "tok1", day(100))
	s.UpdateQuota(1, store.QuotaUpdate{Status: "allowed", FiveHourUtil: 0.85, FiveHourResetsAt: time.Now().Add(time.Hour).Unix()})
	pa, _ := s.CreateProject("boutique", "u", "main")
	pb, _ := s.CreateProject("blog", "u", "main")
	s.SetLaunch(pa.ID, "done", "", "")
	s.SetLaunch(pb.ID, "done", "", "")
	s.SetWeights(pa.ID, map[int64]int{1: 5})
	s.SetWeights(pb.ID, map[int64]int{1: 2})
	a = waiting(t, s, pa.ID, "panier", "backlog", "idle", "")
	b = waiting(t, s, pb.ID, "apropos", "backlog", "idle", "")
	return
}

func page(h http.Handler, path string) string {
	return html.UnescapeString(plain(do(h, "GET", path, nil).Body.String()))
}

func sheetOf(h http.Handler, tk store.Ticket) string {
	return html.UnescapeString(plain(do(h, "GET", "/tickets/"+strconv.FormatInt(tk.ID, 10), nil).Body.String()))
}

func TestScarceWaitShownOnCardSheetAndOverview(t *testing.T) { // critère 19
	t.Parallel()
	h, _, _, b := scarce(t)
	board := page(h, "/projets/2")
	if !strings.Contains(board, "attend : perso en rareté, boutique d'abord") {
		t.Errorf("carte : %s", board)
	}
	sheet := sheetOf(h, b)
	for _, want := range []string{"En attente : perso est en rareté", "perso est à 85 % (5 h)", "Ses tokens vont d'abord à boutique (poids 5 contre 2)", "Le ticket repartira seul"} {
		if !strings.Contains(sheet, want) {
			t.Errorf("fiche : manque %q dans %s", want, sheet)
		}
	}
	if strings.Contains(sheet, "quota") {
		t.Error("confondu avec le quota")
	}
	if over := page(h, "/projets"); !strings.Contains(over, "attend : perso en rareté, boutique d'abord") {
		t.Errorf("projets : %s", over)
	}
}

func TestScarceStrongerProjectNotBlocked(t *testing.T) { // critère 11
	t.Parallel()
	h, _, a, _ := scarce(t)
	if strings.Contains(sheetOf(h, a), "En attente") {
		t.Error("le projet le plus fort n'attend pas")
	}
}

func TestScarceNoFalseReasonWithFallback(t *testing.T) { // critère 20
	t.Parallel()
	h, s, _, b := scarce(t)
	s.AddSubscription("pro", "tok2", day(100))
	s.SetWeights(1, map[int64]int{1: 5, 2: 0})
	s.SetWeights(2, map[int64]int{1: 2, 2: 1})
	if strings.Contains(sheetOf(h, b), "En attente") || strings.Contains(page(h, "/projets/2"), "attend : perso") {
		t.Error("raison affichée alors que B part sur pro")
	}
}

func TestScarceGoneWhenSituationEnds(t *testing.T) { // critère 21
	t.Parallel()
	h, s, a, b := scarce(t)
	before := do(h, "GET", "/version", nil).Body.String()
	s.UpdateTicket(a.ID, func(x *store.Ticket) { x.Paused = true })
	if strings.Contains(sheetOf(h, b), "En attente") {
		t.Error("raison restée après la pause de A")
	}
	if after := do(h, "GET", "/version", nil).Body.String(); after == before {
		t.Error("/changes inchangé")
	}
}

func TestScarceInSettings(t *testing.T) { // critères 16 à 18
	t.Parallel()
	h, s, _, _ := scarce(t)
	raw := do(h, "GET", "/reglages", nil).Body.String()
	text := plain(raw)
	for _, want := range []string{"en rareté", "5 h : 85 %"} {
		if !strings.Contains(text, want) {
			t.Errorf("manque %q : %s", want, text)
		}
	}
	if !strings.Contains(raw, `class="scarce"`) {
		t.Error("ligne sans classe scarce")
	}
	if strings.Contains(raw, "threshold") || strings.Contains(raw, "seuil") {
		t.Error("champ de seuil")
	}
	// les deux fenêtres
	s.UpdateQuota(1, store.QuotaUpdate{FiveHourUtil: 0.85, SevenDayUtil: 0.9})
	if text := page(h, "/reglages"); !strings.Contains(text, "5 h : 85 % · 7 j : 90 %") {
		t.Errorf("fenêtres : %s", text)
	}
	// épuisé : garde son affichage
	s.SetExhaustedUntil(1, time.Now().Add(time.Hour).Unix())
	text = page(h, "/reglages")
	if !strings.Contains(text, "épuisé") || strings.Contains(text, "en rareté") {
		t.Errorf("épuisé : %s", text)
	}
}

func TestScarceInWeightsPanel(t *testing.T) { // critère 17
	t.Parallel()
	h, s, _, _ := scarce(t)
	if text := page(h, "/projets/2"); !strings.Contains(text, "en rareté 5 h : 85 % · boutique (5) d'abord") {
		t.Errorf("projet plus faible : %s", text)
	}
	text := page(h, "/projets/1")
	if !strings.Contains(text, "en rareté 5 h : 85 %") || strings.Contains(text, "(5) d'abord") {
		t.Errorf("projet le plus fort : %s", text)
	}
	// plus personne ne bloque : pas de projet nommé
	s.UpdateTicket(1, func(x *store.Ticket) { x.Paused = true })
	if text := page(h, "/projets/2"); strings.Contains(text, "d'abord") {
		t.Errorf("projet nommé sans bloquer : %s", text)
	}
}

func TestScarceBarSignal(t *testing.T) {
	t.Parallel()
	h, _, _, _ := scarce(t)
	body := do(h, "GET", "/projets", nil).Body.String()
	if !strings.Contains(body, `class="sub scarce"`) || !strings.Contains(plain(body), "perso : rareté") {
		t.Error("voyant de la barre")
	}
}

func TestBelowThresholdShowsNothingNew(t *testing.T) { // critère 1
	t.Parallel()
	h, s, _, b := scarce(t)
	s.UpdateQuota(1, store.QuotaUpdate{Status: "allowed", FiveHourUtil: 0.79})
	for _, pg := range []string{sheetOf(h, b), page(h, "/projets/2"), page(h, "/reglages")} {
		if strings.Contains(pg, "en rareté") || strings.Contains(pg, "rareté :") {
			t.Errorf("rareté sous le seuil : %s", pg)
		}
	}
}

func TestScarceReasonShownWhateverInProgress(t *testing.T) { // aucune limite de tickets en cours ne masque la rareté
	t.Parallel()
	h, s, _, b := scarce(t)
	for i := 0; i < 3; i++ {
		waiting(t, s, b.ProjectID, "en cours "+strconv.Itoa(i), "developpement", "running", "claude")
	}
	if sheet := sheetOf(h, b); !strings.Contains(sheet, "En attente : perso est en rareté") {
		t.Errorf("raison de rareté absente : %s", sheet)
	}
}

func TestScarceBarSignalWithAllowedWarning(t *testing.T) {
	t.Parallel()
	h, s, _, _ := scarce(t)
	s.UpdateQuota(1, store.QuotaUpdate{Status: "allowed_warning", FiveHourUtil: 0.85, FiveHourResetsAt: time.Now().Add(time.Hour).Unix()})
	text := plain(do(h, "GET", "/projets", nil).Body.String())
	if !strings.Contains(text, "perso : rareté") || !strings.Contains(text, "bientôt à la limite") {
		t.Errorf("voyant : %s", text)
	}
}

func TestWeightsPanelExhaustedBeforeForbidden(t *testing.T) {
	t.Parallel()
	h, s, _, _ := scarce(t)
	s.SetWeights(2, map[int64]int{1: 0})
	s.SetExhaustedUntil(1, time.Now().Add(time.Hour).Unix())
	text := page(h, "/projets/2")
	if !strings.Contains(text, "épuisé reprise à") { // texte propre au panneau, le voyant de la barre dit « perso épuisé »
		t.Errorf("épuisé attendu dans le panneau des poids : %s", text)
	}
	if strings.Contains(text, "interdit poids 0") {
		t.Errorf("« interdit » ne doit pas s'afficher pour un abonnement épuisé : %s", text)
	}
}
