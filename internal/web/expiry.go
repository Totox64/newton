package web

import (
	"errors"
	"strings"
	"time"

	"newton/internal/store"
	"newton/internal/subpick"
)

// expiryWarnDays est le nombre de jours avant la date d'expiration où Newton prévient.
const expiryWarnDays = 14

const dateLayout = "2006-01-02"

// civil ramène un instant à sa date civile locale, à minuit UTC : l'écart entre deux telles dates
// est un nombre entier de jours, que le changement d'heure ne fausse pas.
func civil(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// expiryOf donne l'état d'un jour d'expiration : "" (rien à signaler), "soon" (dans 14 jours ou moins,
// jour même compris) ou "expired" (à partir du lendemain). days est le nombre de jours restants (négatif si expiré).
func expiryOf(expiresOn string, now time.Time) (state string, days int) {
	on, err := time.Parse(dateLayout, expiresOn)
	if err != nil {
		return "", 0
	}
	days = int(on.Sub(civil(now)) / (24 * time.Hour))
	switch {
	case subpick.Expired(expiresOn, now):
		return "expired", days
	case days <= expiryWarnDays:
		return "soon", days
	}
	return "", days
}

// defaultExpiry est la date proposée : un an après aujourd'hui, durée d'un token de `claude setup-token`.
func defaultExpiry(now time.Time) string { return now.AddDate(1, 0, 0).Format(dateLayout) }

// parseExpiry valide la date saisie : elle doit exister et ne pas être passée.
func parseExpiry(value string, now time.Time) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", errors.New("La date d'expiration est obligatoire.")
	}
	on, err := time.Parse(dateLayout, value)
	if err != nil {
		return "", errors.New("Date d'expiration invalide : indique un jour au format JJ/MM/AAAA.")
	}
	if on.Before(civil(now)) {
		return "", errors.New("Date d'expiration déjà passée (" + day(value) + ") : indique une date à venir.")
	}
	return value, nil
}

// day met un jour AAAA-MM-JJ au format JJ/MM/AAAA.
func day(v string) string {
	on, err := time.Parse(dateLayout, v)
	if err != nil {
		return v
	}
	return on.Format("02/01/2006")
}

// subAlert est un abonnement dont le token expire bientôt ou a expiré.
type subAlert struct {
	Name, On string // On : jour d'expiration, AAAA-MM-JJ
	State    string // "soon" ou "expired"
	Days     int    // jours restants (négatif si expiré)
}

// expiryAlerts liste les abonnements à signaler, quel que soit leur rang.
func expiryAlerts(subs []store.Subscription, now time.Time) []subAlert {
	var out []subAlert
	for _, sub := range subs {
		if state, days := expiryOf(sub.ExpiresOn, now); state != "" {
			out = append(out, subAlert{Name: sub.Name, On: sub.ExpiresOn, State: state, Days: days})
		}
	}
	return out
}

// dayNumber numérote le jour local : il s'ajoute au compteur de version pour que les pages
// ouvertes se mettent à jour quand l'état d'expiration change avec la date.
func (s *server) dayNumber(now time.Time) int64 { return civil(now).Unix() / 86400 }

// changes est le compteur que les pages interrogent : écritures de la base + jour local + événements de la file
// des commandes (entrée, passage, fin), qui ne passent pas par la base. L'heure de démarrage s'y ajoute : le compteur
// de la base repart de zéro à chaque ouverture, et un onglet ne doit pas retrouver après un redémarrage la valeur
// qu'il connaît.
// A quota window whose reset time goes by writes nothing either: the number of such windows is added, shifted so
// that a new reading (one more write, one window less) cannot give the same value back.
func (s *server) changes() (int64, error) {
	n, err := s.d.Store.Changes()
	if err != nil {
		return 0, err
	}
	subs, err := s.d.Store.Subscriptions()
	now := time.Now()
	n += s.dayNumber(now) + s.d.Engine.Sched().Version + s.started.UnixMilli() + resetWindows(subs, now)<<20
	if s.d.Updates != nil {
		n += s.d.Updates.Revision()
	}
	if s.d.ClaudeCLI != nil {
		n += s.d.ClaudeCLI.Revision()
	}
	if s.controlling() {
		n++ // la fin du contrôle change les pages sans rien écrire
	}
	return n, err
}

// resetWindows counts the quota windows whose reset time has passed.
func resetWindows(subs []store.Subscription, now time.Time) (n int64) {
	for _, sub := range subs {
		for _, at := range []int64{sub.FiveHourResetsAt, sub.SevenDayResetsAt} {
			if windowPassed(at, now) {
				n++
			}
		}
	}
	return n
}
