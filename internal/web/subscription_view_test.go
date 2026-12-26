package web

import (
	"testing"
	"time"

	"newton/internal/store"
)

func TestSubscriptionViewWarning(t *testing.T) {
	t.Parallel()
	quiet := func(name string) store.Subscription {
		return store.Subscription{Name: name, ExpiresOn: "2027-12-21", QuotaStatus: "allowed", FiveHourUtil: 0.1, SevenDayUtil: 0.1}
	}
	warned := func(name string, five float64) store.Subscription {
		s := quiet(name)
		s.QuotaStatus, s.FiveHourUtil = "allowed_warning", five
		return s
	}
	scarce := func(name string) store.Subscription {
		s := quiet(name)
		s.FiveHourUtil = 0.85
		return s
	}
	exhausted := quiet("autre")
	exhausted.ExhaustedUntil = today.Add(time.Hour).Unix()
	expired := quiet("autre")
	expired.ExpiresOn = "2026-12-10"
	soon := quiet("autre")
	soon.ExpiresOn = "2026-12-24"

	const tail = " : les tokens restants vont d'abord aux projets de plus gros poids."
	for _, c := range []struct {
		name string
		subs []store.Subscription
		want subView
	}{
		{"second seul en alerte", []store.Subscription{quiet("essai"), warned("essai 2", 0.7)},
			subView{Label: "essai 2 : bientôt à la limite", Class: "warn", Title: "5 heures : 70 % · 7 jours : 10 %"}},
		{"premier seul en alerte", []store.Subscription{warned("essai", 0.7), quiet("essai 2")},
			subView{Label: "essai : bientôt à la limite", Class: "warn", Title: "5 heures : 70 % · 7 jours : 10 %"}},
		{"abonnement unique en alerte", []store.Subscription{warned("essai", 0.7)},
			subView{Label: "essai : bientôt à la limite", Class: "warn", Title: "5 heures : 70 % · 7 jours : 10 %"}},
		{"deux en alerte", []store.Subscription{quiet("a"), warned("b", 0.6), warned("c", 0.7)},
			subView{Label: "b : bientôt à la limite", Class: "warn", Title: "5 heures : 60 % · 7 jours : 10 %"}},
		{"rareté du second, alerte du premier", []store.Subscription{warned("essai", 0.7), scarce("essai 2")},
			subView{Label: "essai 2 : rareté · essai : bientôt à la limite", Class: "scarce", Title: "essai 2 en rareté, 5 h : 85 %" + tail}},
		{"rareté du premier, alerte du second", []store.Subscription{scarce("essai"), warned("essai 2", 0.7)},
			subView{Label: "essai : rareté · essai 2 : bientôt à la limite", Class: "scarce", Title: "essai en rareté, 5 h : 85 %" + tail}},
		{"premier en rareté et en alerte", []store.Subscription{warned("essai", 0.85), quiet("essai 2")},
			subView{Label: "essai : rareté · bientôt à la limite", Class: "scarce", Title: "essai en rareté, 5 h : 85 %" + tail}},
		{"second en rareté et en alerte", []store.Subscription{quiet("essai"), warned("essai 2", 0.85)},
			subView{Label: "essai 2 : rareté · bientôt à la limite", Class: "scarce", Title: "essai 2 en rareté, 5 h : 85 %" + tail}},
		{"premier en rareté et en alerte, second en alerte", []store.Subscription{warned("essai", 0.85), warned("essai 2", 0.7)},
			subView{Label: "essai : rareté · bientôt à la limite", Class: "scarce", Title: "essai en rareté, 5 h : 85 %" + tail}},
		{"second en rareté et en alerte, premier en alerte", []store.Subscription{warned("essai", 0.7), warned("essai 2", 0.85)},
			subView{Label: "essai 2 : rareté · bientôt à la limite", Class: "scarce", Title: "essai 2 en rareté, 5 h : 85 %" + tail}},
		{"rareté sans alerte", []store.Subscription{quiet("essai"), scarce("essai 2")},
			subView{Label: "essai 2 : rareté", Class: "scarce", Title: "5 h : 85 %" + tail}},
		{"épuisé avant l'alerte", []store.Subscription{warned("essai", 0.7), exhausted},
			subView{Label: "⏳ autre épuisé, reprise " + hour(exhausted.ExhaustedUntil), Class: "quota",
				Title: "« autre » a atteint son quota : il reprend à cette heure. Les autres abonnements servent selon leurs poids."}},
		{"expiré avant l'alerte", []store.Subscription{warned("essai", 0.7), expired},
			subView{Label: "⛔ autre expiré", Class: "expired", Title: "Le token de « autre » a expiré le 10/12/2026 : remplace-le dans les réglages."}},
		{"expire bientôt avant l'alerte", []store.Subscription{warned("essai", 0.7), soon},
			subView{Label: "⚠ autre expire bientôt", Class: "expiry", Title: "Le token de « autre » expire le 24/12/2026."}},
		{"rien de particulier", []store.Subscription{quiet("essai"), quiet("essai 2")},
			subView{Label: "essai", Class: "ok", Title: "5 heures : 10 % · 7 jours : 10 %"}},
	} {
		if got := subscriptionView(c.subs, today); got != c.want {
			t.Errorf("%s : %+v, attendu %+v", c.name, got, c.want)
		}
	}
}
