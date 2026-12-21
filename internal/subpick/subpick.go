// Package subpick contient la règle de choix de l'abonnement d'une exécution.
// Elle est pure (sans base ni horloge) : le moteur s'en sert pour lancer, les écrans pour dire pourquoi un projet attend.
package subpick

import (
	"time"

	"newton/internal/store"
)

const dateLayout = "2006-01-02"

// Expired dit si le token est expiré : à partir du lendemain de sa date, en jour civil local.
// Une date vide ou illisible n'est pas expirée.
func Expired(expiresOn string, now time.Time) bool {
	on, err := time.Parse(dateLayout, expiresOn)
	if err != nil {
		return false
	}
	y, m, d := now.Date()
	return on.Before(time.Date(y, m, d, 0, 0, 0, 0, time.UTC))
}

// Exhausted dit si le quota de l'abonnement est atteint et sa reprise pas encore passée.
func Exhausted(sub store.Subscription, now time.Time) bool {
	return sub.ExhaustedUntil > now.Unix()
}

func authorized(sub store.Subscription, weight int, now time.Time) bool {
	return weight > 0 && !Expired(sub.ExpiresOn, now)
}

// Usable dit si l'abonnement peut servir : autorisé (poids de 1 à 5), non expiré et non épuisé.
func Usable(sub store.Subscription, weight int, now time.Time) bool {
	return authorized(sub, weight, now) && !Exhausted(sub, now)
}

// rate rend le taux d'une fenêtre, nul quand son heure de réinitialisation connue est passée.
func rate(util float64, resetsAt int64, now time.Time) float64 {
	if resetsAt > 0 && resetsAt <= now.Unix() {
		return 0
	}
	return util
}

// Choose choisit l'abonnement utilisable de plus gros poids ; à égalité, celui dont le taux de la fenêtre de
// 5 heures est le plus bas, puis celui de 7 jours, puis le plus ancien.
func Choose(subs []store.Subscription, weights map[int64]int, now time.Time) (store.Subscription, bool) {
	var best store.Subscription
	found := false
	for _, s := range subs {
		if !Usable(s, weights[s.ID], now) {
			continue
		}
		if !found || better(s, best, weights, now) {
			best, found = s, true
		}
	}
	return best, found
}

func better(a, b store.Subscription, weights map[int64]int, now time.Time) bool {
	if wa, wb := weights[a.ID], weights[b.ID]; wa != wb {
		return wa > wb
	}
	if fa, fb := rate(a.FiveHourUtil, a.FiveHourResetsAt, now), rate(b.FiveHourUtil, b.FiveHourResetsAt, now); fa != fb {
		return fa < fb
	}
	if sa, sb := rate(a.SevenDayUtil, a.SevenDayResetsAt, now), rate(b.SevenDayUtil, b.SevenDayResetsAt, now); sa != sb {
		return sa < sb
	}
	return a.ID < b.ID
}

// Block dit pourquoi un projet n'a aucun abonnement utilisable : "" (il en a un), "none" (aucun abonnement enregistré),
// "weights" (tous à 0), "expired" (les autorisés sont tous expirés) ou "quota" (les autorisés non expirés sont tous épuisés).
// until est alors la reprise la plus proche parmi ces derniers.
func Block(subs []store.Subscription, weights map[int64]int, now time.Time) (reason string, until int64) {
	if len(subs) == 0 {
		return "none", 0
	}
	allowed, live := 0, 0
	for _, s := range subs {
		if weights[s.ID] <= 0 {
			continue
		}
		allowed++
		if Expired(s.ExpiresOn, now) {
			continue
		}
		live++
		if !Exhausted(s, now) {
			return "", 0
		}
		if until == 0 || s.ExhaustedUntil < until {
			until = s.ExhaustedUntil
		}
	}
	switch {
	case allowed == 0:
		return "weights", 0
	case live == 0:
		return "expired", 0
	}
	return "quota", until
}

// ResumeOn dit si une exécution coupée par le quota doit reprendre sa session sur son propre abonnement.
// ok : l'exécution précédente est une coupure de quota de cet agent, avec une session, et son abonnement reste
// autorisé et non expiré pour le projet. waits : cet abonnement est encore épuisé, le ticket attend sa reprise.
func ResumeOn(last store.Run, agent string, subs []store.Subscription, weights map[int64]int, now time.Time) (sub store.Subscription, waits, ok bool) {
	if last.Status != "quota" || last.Agent != agent || last.SessionID == "" {
		return store.Subscription{}, false, false
	}
	for _, s := range subs {
		if s.ID == last.SubscriptionID {
			if !authorized(s, weights[s.ID], now) {
				return store.Subscription{}, false, false
			}
			return s, Exhausted(s, now), true
		}
	}
	return store.Subscription{}, false, false
}
