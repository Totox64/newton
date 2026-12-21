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

// ScarceThreshold est le taux d'utilisation (entre 0 et 1) d'une fenêtre à partir duquel un abonnement est en rareté :
// ses tokens restants vont d'abord aux projets qui ont le plus gros poids dessus. C'est la seule valeur du seuil.
const ScarceThreshold = 0.80

// Scarcity dit quelles fenêtres d'un abonnement sont en rareté, avec leur taux.
type Scarcity struct {
	FiveHour, SevenDay  bool
	FiveRate, SevenRate float64
}

// Any dit si au moins une fenêtre est en rareté.
func (c Scarcity) Any() bool { return c.FiveHour || c.SevenDay }

// Scarce dit si l'abonnement est en rareté, d'après le dernier quota enregistré. Une fenêtre réinitialisée compte pour 0.
// Un abonnement expiré ou épuisé n'est jamais en rareté : il reste traité comme tel.
func Scarce(sub store.Subscription, now time.Time) Scarcity {
	if Expired(sub.ExpiresOn, now) || Exhausted(sub, now) {
		return Scarcity{}
	}
	five := rate(sub.FiveHourUtil, sub.FiveHourResetsAt, now)
	seven := rate(sub.SevenDayUtil, sub.SevenDayResetsAt, now)
	return Scarcity{FiveHour: five >= ScarceThreshold, SevenDay: seven >= ScarceThreshold, FiveRate: five, SevenRate: seven}
}

// Elapsed dit quelles fenêtres sont enregistrées au seuil ou au-dessus alors que leur réinitialisation est passée :
// leur taux enregistré est périmé.
func Elapsed(sub store.Subscription, now time.Time) (five, seven bool) {
	return sub.FiveHourUtil >= ScarceThreshold && rate(sub.FiveHourUtil, sub.FiveHourResetsAt, now) == 0,
		sub.SevenDayUtil >= ScarceThreshold && rate(sub.SevenDayUtil, sub.SevenDayResetsAt, now) == 0
}

// Choose choisit l'abonnement utilisable de plus gros poids ; à égalité, celui dont le taux de la fenêtre de
// 5 heures est le plus bas, puis celui de 7 jours, puis le plus ancien.
func Choose(subs []store.Subscription, weights map[int64]int, now time.Time) (store.Subscription, bool) {
	return choose(subs, weights, now, nil)
}

// ChooseOpen est Choose en sautant les abonnements bloqués par l'arbitrage de rareté : le projet se replie sur un autre
// abonnement autorisé, ou n'en trouve pas et attend. Sous le seuil, aucun abonnement n'est bloqué et le résultat est celui de Choose.
func ChooseOpen(subs []store.Subscription, weights map[int64]int, claims Claims, now time.Time) (store.Subscription, bool) {
	return choose(subs, weights, now, func(s store.Subscription) bool { return Blocked(s, weights[s.ID], claims, now) })
}

func choose(subs []store.Subscription, weights map[int64]int, now time.Time, skip func(store.Subscription) bool) (store.Subscription, bool) {
	var best store.Subscription
	found := false
	for _, s := range subs {
		if !Usable(s, weights[s.ID], now) || (skip != nil && skip(s)) {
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

// Claim est la demande la plus forte sur un abonnement : un projet et son poids dessus.
type Claim struct {
	Project int64
	Weight  int
}

// Claims donne, par abonnement, le plus gros poids parmi les projets dont le prochain lancement irait dessus.
type Claims map[int64]Claim

// Add note la demande d'un projet sur un abonnement. À poids égal, le projet de plus petit numéro est gardé, pour un résultat stable.
func (c Claims) Add(subID, project int64, weight int) {
	if cur, ok := c[subID]; !ok || weight > cur.Weight || (weight == cur.Weight && project < cur.Project) {
		c[subID] = Claim{Project: project, Weight: weight}
	}
}

// Demand calcule la demande de chaque abonnement. Un projet ne demande que l'abonnement qu'il prendrait pour son prochain
// lancement (règle de Choose, sans arbitrage) : pour une session coupée par le quota, celui où elle doit reprendre.
// pending est le travail en attente des tickets, lastRuns leurs dernières exécutions, scoutProjects les projets dont l'Éclaireur est à lancer.
func Demand(pending []store.Ticket, lastRuns map[int64]store.Run, scoutProjects []int64, subs []store.Subscription, weights map[int64]map[int64]int, now time.Time) Claims {
	claims := Claims{}
	for _, t := range pending {
		w := weights[t.ProjectID]
		if last, found := lastRuns[t.ID]; found {
			if s, _, ok := ResumeOn(last, t.Agent, subs, w, now); ok {
				claims.Add(s.ID, t.ProjectID, w[s.ID])
				continue
			}
		}
		if s, ok := Choose(subs, w, now); ok {
			claims.Add(s.ID, t.ProjectID, w[s.ID])
		}
	}
	for _, id := range scoutProjects {
		if s, ok := Choose(subs, weights[id], now); ok {
			claims.Add(s.ID, id, weights[id][s.ID])
		}
	}
	return claims
}

// Blocked dit si l'abonnement, en rareté, est réservé par un projet de poids strictement supérieur à weight.
func Blocked(sub store.Subscription, weight int, claims Claims, now time.Time) bool {
	return Scarce(sub, now).Any() && claims[sub.ID].Weight > weight
}
