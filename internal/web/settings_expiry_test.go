package web_test

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestSettingsShowsExpiry(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	// The clock is read once: stored and expected dates stay equal even if midnight passes during the test.
	now := time.Now()
	on := func(n int) time.Time { return now.AddDate(0, 0, n) }
	s.AddSubscription("stable", "t1", on(300).Format("2006-01-02"))
	s.AddSubscription("perso", "t2", on(5).Format("2006-01-02"))
	s.AddSubscription("ancien", "t3", on(-2).Format("2006-01-02"))
	// The default date depends on the day the page is rendered: ask again if midnight passed meanwhile.
	var body, defaultDate string
	for {
		before := time.Now()
		body = main(t, do(h, "GET", "/reglages", nil).Body.String())
		if before.Format("2006-01-02") == time.Now().Format("2006-01-02") {
			defaultDate = before.AddDate(1, 0, 0).Format("2006-01-02")
			break
		}
	}
	for _, want := range []string{on(300).Format("02/01/2006"), on(5).Format("02/01/2006"), on(-2).Format("02/01/2006"), "expire bientôt", "expiré", `value="` + defaultDate + `"`, `type="date"`} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %q", want)
		}
	}
	if n := strings.Count(body, ">Tester<"); n != 3 {
		t.Errorf("%d boutons Tester", n)
	}
	if n := strings.Count(body, "Remplacer le token"); n < 3 {
		t.Errorf("%d formulaires de remplacement", n)
	}
	if strings.Contains(body, "t1") && strings.Contains(body, `value="t`) {
		t.Error("token affiché")
	}
}

func TestAddSubscriptionDate(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	def := time.Now().AddDate(1, 0, 0).Format("2006-01-02")
	if rec := do(h, "POST", "/reglages/abonnements", url.Values{"name": {"a"}, "token": {"tok"}, "expires": {def}}); rec.Code != 303 {
		t.Fatal(rec.Code)
	}
	if rec := do(h, "POST", "/reglages/abonnements", url.Values{"name": {"b"}, "token": {"tok"}, "expires": {day(40)}}); rec.Code != 303 {
		t.Fatal(rec.Code)
	}
	subs, _ := s.Subscriptions()
	if len(subs) != 2 || subs[0].ExpiresOn != def || subs[1].ExpiresOn != day(40) {
		t.Fatalf("%+v", subs)
	}
}

func TestAddSubscriptionBadDate(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"", "x", day(-1)} {
		h, s, _, _ := app(t)
		rec := do(h, "POST", "/reglages/abonnements", url.Values{"name": {"a"}, "token": {"sk-envoye-777"}, "expires": {bad}})
		body := rec.Body.String()
		if rec.Code != 422 || !strings.Contains(body, "Date d'expiration") && !strings.Contains(body, "date d'expiration") {
			t.Errorf("%q : %d %s", bad, rec.Code, body)
		}
		if subs, _ := s.Subscriptions(); len(subs) != 0 {
			t.Errorf("%q : abonnement créé", bad)
		}
		if strings.Contains(body, "sk-envoye-777") {
			t.Errorf("%q : token réaffiché", bad)
		}
	}
}

func TestReplaceToken(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	sub, _ := s.AddSubscription("perso", "sk-ancien-111", day(5))
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	r, _ := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	rec := do(h, "POST", "/reglages/abonnements/1/token", url.Values{"token": {" sk-nouveau-222\n"}, "expires": {day(365)}})
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "Token de « perso » remplacé") || !strings.Contains(body, "Nouvelle expiration : "+frDay(365)) {
		t.Fatal(rec.Code, body)
	}
	got, _ := s.Subscription(1)
	if got.Token != "sk-nouveau-222" || got.ExpiresOn != day(365) || got.Name != "perso" {
		t.Fatalf("%+v", got)
	}
	if run, _ := s.Run(r.ID); run.SubscriptionID != 1 {
		t.Fatal("exécution détachée")
	}
	if strings.Contains(body, "sk-nouveau-222") || strings.Contains(body, "sk-ancien-111") {
		t.Fatal("token affiché")
	}
	if b := do(h, "GET", "/reglages", nil).Body.String(); strings.Contains(b, "expire bientôt") {
		t.Error("avertissement encore là sur /reglages")
	}
	if b := do(h, "GET", "/a-traiter", nil).Body.String(); strings.Contains(b, `class="alerts"`) || strings.Contains(b, "expire bientôt") {
		t.Error("alerte encore là")
	}
}

func TestReplaceTokenRefused(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ token, expires string }{
		{"", day(365)}, {"sk-nouveau-222", ""}, {"sk-nouveau-222", "x"}, {"sk-nouveau-222", day(-3)},
	} {
		h, s, _, _ := app(t)
		s.AddSubscription("perso", "sk-ancien-111", day(5))
		rec := do(h, "POST", "/reglages/abonnements/1/token", url.Values{"token": {c.token}, "expires": {c.expires}})
		body := rec.Body.String()
		if rec.Code != 422 || !strings.Contains(body, "inchangés") || !strings.Contains(body, `class="msg error"`) {
			t.Errorf("%+v : %d %s", c, rec.Code, body)
		}
		got, _ := s.Subscription(1)
		if got.Token != "sk-ancien-111" || got.ExpiresOn != day(5) {
			t.Errorf("%+v : %+v", c, got)
		}
		if strings.Contains(body, "sk-nouveau-222") || strings.Contains(body, "sk-ancien-111") {
			t.Errorf("%+v : token affiché", c)
		}
		if !strings.Contains(body, `<details id="remplacer-token-1" open`) {
			t.Errorf("%+v : formulaire refermé", c)
		}
		if c.expires != "" && !strings.Contains(body, `value="`+c.expires+`"`) {
			t.Errorf("%+v : date saisie perdue", c)
		}
	}
	h, _, _, _ := app(t)
	if rec := do(h, "POST", "/reglages/abonnements/99/token", url.Values{"token": {"t"}, "expires": {day(30)}}); rec.Code != 404 {
		t.Fatal(rec.Code)
	}
}
