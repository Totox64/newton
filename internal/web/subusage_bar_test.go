package web_test

import (
	"html"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
)

// A reset time that goes by writes nothing to the database: the open pages must still follow.
func TestVersionChangesWhenAWindowResets(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	sub, err := s.CreateSubscription("perso", "tok")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Unix() + 2
	if err := s.UpdateQuota(sub.ID, store.QuotaUpdate{Status: "allowed", FiveHourUtil: 0.42, FiveHourResetsAt: at}); err != nil {
		t.Fatal(err)
	}
	before := versionOf(t, h)
	time.Sleep(time.Until(time.Unix(at, 0)) + 50*time.Millisecond)
	if after := versionOf(t, h); after == before {
		t.Fatal("version inchangée après la réinitialisation :", after)
	}
}

// A reading adds one write and removes one reset window: the two must not cancel out.
func TestVersionChangesWhenAReadingFollowsAReset(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	sub, err := s.CreateSubscription("perso", "tok")
	if err != nil {
		t.Fatal(err)
	}
	read := func(at time.Time) {
		t.Helper()
		if err := s.UpdateQuota(sub.ID, store.QuotaUpdate{Status: "allowed", FiveHourUtil: 0.42, FiveHourResetsAt: at.Unix()}); err != nil {
			t.Fatal(err)
		}
	}
	read(time.Now().Add(-time.Hour))
	before := versionOf(t, h)
	read(time.Now().Add(time.Hour))
	if after := versionOf(t, h); after == before {
		t.Fatal("version inchangée après un nouveau relevé :", after)
	}
}

var (
	barAlert = regexp.MustCompile(`<a class="sub (\w+)" href="/reglages" title="[^"]*"><span class="dot" aria-hidden="true"></span><span>([^<]*)</span></a>`)
	barUsage = regexp.MustCompile(`(?s)<summary id="consommation-resume"[^>]*>(.*?)</summary>`)
	barTable = regexp.MustCompile(`(?s)<div class="usage-detail"[^>]*>(.*?)</div>`)
)

// text returns the visible and spoken text of a piece of HTML, spaces collapsed.
func text(fragment string) string {
	return strings.Join(strings.Fields(html.UnescapeString(plain(fragment))), " ")
}

// barText returns the text of the first match of re in the top bar, "" when absent.
func barText(t *testing.T, h http.Handler, re *regexp.Regexp) string {
	t.Helper()
	m := re.FindStringSubmatch(bar(t, do(h, "GET", "/projets", nil).Body.String()))
	if m == nil {
		return ""
	}
	return text(m[1])
}

// alertOf returns the class and the text of the alert of the top bar, empty when there is none.
func alertOf(t *testing.T, h http.Handler) (class, label string) {
	t.Helper()
	m := barAlert.FindStringSubmatch(bar(t, do(h, "GET", "/projets", nil).Body.String()))
	if m == nil {
		return "", ""
	}
	return m[1], html.UnescapeString(m[2])
}

func reading(t *testing.T, s *store.Store, id int64, q store.QuotaUpdate) {
	t.Helper()
	if err := s.UpdateQuota(id, q); err != nil {
		t.Fatal(err)
	}
}

func TestUsageBarOnEveryScreen(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, err := s.CreateProject("p", "u", "main")
	if err != nil {
		t.Fatal(err)
	}
	tk := waiting(t, s, p.ID, "a", "specification", "validation", "")
	sub, err := s.CreateSubscription("perso", "tok")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(time.Hour)
	reading(t, s, sub.ID, store.QuotaUpdate{Status: "allowed", FiveHourUtil: 0.42, FiveHourResetsAt: at.Unix(), SevenDayUtil: 0.61})
	for _, path := range []string{"/a-traiter", "/projets/1", "/tickets/" + itoa(tk.ID), "/tickets/" + itoa(tk.ID) + "/journal", "/projets", "/mesures", "/reglages"} {
		rec := do(h, "GET", path, nil)
		if rec.Code != 200 {
			t.Fatalf("%s : %d", path, rec.Code)
		}
		b := bar(t, rec.Body.String())
		m := barUsage.FindStringSubmatch(b)
		if m == nil || !strings.HasSuffix(text(m[1]), "perso 5 h 5 heures : 42 % 7 j 7 jours : 61 %") {
			t.Errorf("%s : consommation : %s", path, b)
		}
		d := barTable.FindStringSubmatch(b)
		want := "perso 5 heures 42 % " + at.Format("02/01 à 15:04") + " 7 jours 61 % inconnue"
		if d == nil || !strings.HasSuffix(text(d[1]), want) {
			t.Errorf("%s : détail, attendu %q : %s", path, want, b)
		}
		if barAlert.MatchString(b) {
			t.Errorf("%s : alerte sans motif : %s", path, b)
		}
		if !strings.Contains(b, `href="/reglages" title="Réglages" aria-label="Réglages">⚙</a>`) {
			t.Errorf("%s : accès aux réglages : %s", path, b)
		}
	}
}

func TestUsageBarSubscriptions(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	b := bar(t, do(h, "GET", "/projets", nil).Body.String())
	if class, label := alertOf(t, h); class != "none" || label != "aucun abonnement" || strings.Contains(b, "consommation") || strings.Contains(b, "%") {
		t.Fatalf("sans abonnement : %s", b)
	}
	var ids []int64
	for _, name := range []string{"perso", "pro", "<b>équipe</b>"} {
		sub, err := s.CreateSubscription(name, "tok-"+name)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, sub.ID)
	}
	later := time.Now().Add(time.Hour).Unix()
	reading(t, s, ids[0], store.QuotaUpdate{Status: "allowed", FiveHourUtil: 0.72, FiveHourResetsAt: time.Now().Add(-time.Hour).Unix(), SevenDayUtil: 0.61, SevenDayResetsAt: later})
	reading(t, s, ids[1], store.QuotaUpdate{Status: "allowed", FiveHourResetsAt: later})
	got := barText(t, h, barUsage)
	want := "perso 5 h 5 heures : 0 % 7 j 7 jours : 61 % " +
		"pro 5 h 5 heures : 0 % 7 j 7 jours : inconnu " +
		"<b>équipe</b> 5 h 5 heures : inconnu 7 j 7 jours : inconnu"
	if !strings.HasSuffix(got, want) {
		t.Errorf("barre : %q", got)
	}
	when := time.Unix(later, 0).Format("02/01 à 15:04")
	got = barText(t, h, barTable)
	want = "perso 5 heures 0 % déjà passée, aucun relevé depuis 7 jours 61 % " + when +
		" pro 5 heures 0 % " + when + " 7 jours inconnu inconnue" +
		" <b>équipe</b> 5 heures inconnu inconnue 7 jours inconnu inconnue"
	if !strings.HasSuffix(got, want) {
		t.Errorf("détail : %q", got)
	}
	if b = bar(t, do(h, "GET", "/projets", nil).Body.String()); strings.Contains(b, "<b>équipe") || strings.Contains(b, "tok-") {
		t.Error("nom non échappé ou token affiché :", b)
	}
}

// The alerts keep their text and their order of priority, and never hide the percentages.
func TestUsageBarAlerts(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	perso, err := s.CreateSubscription("perso", "tok-a")
	if err != nil {
		t.Fatal(err)
	}
	pro, err := s.CreateSubscription("pro", "tok-b")
	if err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	expect := func(class, label, percents string) {
		t.Helper()
		if c, l := alertOf(t, h); c != class || l != label {
			t.Errorf("alerte %q %q, attendu %q %q", c, l, class, label)
		}
		if got := barText(t, h, barUsage); !strings.Contains(got, "perso 5 h 5 heures : "+percents) || !strings.Contains(got, "pro 5 h 5 heures : inconnu") {
			t.Errorf("%s : pourcentages : %q", label, got)
		}
	}
	expect("", "", "inconnu")

	reading(t, s, perso.ID, store.QuotaUpdate{Status: "allowed_warning"})
	expect("warn", "perso : bientôt à la limite", "inconnu")
	if b := bar(t, do(h, "GET", "/projets", nil).Body.String()); !strings.Contains(b, `title="5 heures : inconnu · 7 jours : inconnu"`) {
		t.Error("infobulle :", b)
	}

	reading(t, s, perso.ID, store.QuotaUpdate{Status: "allowed", FiveHourUtil: 0.85, FiveHourResetsAt: later.Unix()})
	expect("scarce", "perso : rareté", "85 %")
	reading(t, s, perso.ID, store.QuotaUpdate{Status: "allowed_warning", FiveHourUtil: 0.85, FiveHourResetsAt: later.Unix()})
	expect("scarce", "perso : rareté · bientôt à la limite", "85 %")

	if err := s.ReplaceToken(pro.ID, "tok-b", time.Now().AddDate(0, 0, 3).Format("2006-01-02")); err != nil {
		t.Fatal(err)
	}
	expect("expiry", "⚠ pro expire bientôt", "85 %")
	if err := s.ReplaceToken(pro.ID, "tok-b", time.Now().AddDate(0, 0, -3).Format("2006-01-02")); err != nil {
		t.Fatal(err)
	}
	expect("expired", "⛔ pro expiré", "85 %")
	if err := s.SetExhaustedUntil(perso.ID, later.Unix()); err != nil {
		t.Fatal(err)
	}
	expect("quota", "⏳ perso épuisé, reprise "+later.Format("15:04"), "85 %")
}
