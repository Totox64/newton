package store

import (
	"fmt"
	"time"
)

// Subscription est un abonnement Claude avec son dernier état de quota connu.
type Subscription struct {
	ID                                 int64
	Name, Token, QuotaStatus           string
	FiveHourUtil, SevenDayUtil         float64
	FiveHourResetsAt, SevenDayResetsAt int64  // secondes Unix, 0 si inconnu
	ExhaustedUntil                     int64  // secondes Unix ; quota atteint jusqu'à cet instant, 0 = disponible
	ExpiresOn                          string // jour d'expiration du token, AAAA-MM-JJ (fuseau local), vide si inconnu
}

// QuotaUpdate est l'état de quota rapporté par une exécution.
type QuotaUpdate struct {
	Status                             string
	FiveHourUtil, SevenDayUtil         float64
	FiveHourResetsAt, SevenDayResetsAt int64
}

const subCols = `id, name, token, quota_status, five_hour_util, seven_day_util, five_hour_resets_at, seven_day_resets_at, exhausted_until, expires_on`

func scanSub(row interface{ Scan(...any) error }) (Subscription, error) {
	var s Subscription
	err := row.Scan(&s.ID, &s.Name, &s.Token, &s.QuotaStatus, &s.FiveHourUtil, &s.SevenDayUtil, &s.FiveHourResetsAt, &s.SevenDayResetsAt, &s.ExhaustedUntil, &s.ExpiresOn)
	return s, mapErr(err)
}

// CreateSubscription enregistre un abonnement dont le token expire dans un an.
func (s *Store) CreateSubscription(name, token string) (Subscription, error) {
	return s.AddSubscription(name, token, time.Now().AddDate(1, 0, 0).Format("2006-01-02"))
}

// AddSubscription enregistre un abonnement avec le jour d'expiration de son token (AAAA-MM-JJ).
func (s *Store) AddSubscription(name, token, expiresOn string) (Subscription, error) {
	res, err := s.db.Exec(`INSERT INTO subscriptions (name, token, expires_on, created_at) VALUES (?, ?, ?, ?)`, name, token, expiresOn, now())
	if err != nil {
		return Subscription{}, mapErr(err)
	}
	id, _ := res.LastInsertId()
	return s.Subscription(id)
}

// ReplaceToken remplace le token et la date d'expiration d'un abonnement ; le reste (id, quota, exécutions) est conservé.
func (s *Store) ReplaceToken(id int64, token, expiresOn string) error {
	res, err := s.db.Exec(`UPDATE subscriptions SET token = ?, expires_on = ? WHERE id = ?`, token, expiresOn, id)
	if err != nil {
		return mapErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Subscriptions liste les abonnements, du plus ancien au plus récent.
func (s *Store) Subscriptions() ([]Subscription, error) {
	rows, err := s.db.Query(`SELECT ` + subCols + ` FROM subscriptions ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Subscription
	for rows.Next() {
		sub, err := scanSub(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

// Subscription renvoie un abonnement.
func (s *Store) Subscription(id int64) (Subscription, error) {
	return scanSub(s.db.QueryRow(`SELECT `+subCols+` FROM subscriptions WHERE id = ?`, id))
}

// UpdateQuota enregistre le dernier état de quota connu d'un abonnement.
func (s *Store) UpdateQuota(id int64, q QuotaUpdate) error {
	_, err := s.db.Exec(`UPDATE subscriptions SET quota_status = ?, five_hour_util = ?, seven_day_util = ?,
		five_hour_resets_at = ?, seven_day_resets_at = ? WHERE id = ?`,
		q.Status, q.FiveHourUtil, q.SevenDayUtil, q.FiveHourResetsAt, q.SevenDayResetsAt, id)
	return err
}

// SetExhaustedUntil note que le quota de l'abonnement est atteint jusqu'à l'instant donné (0 = disponible).
func (s *Store) SetExhaustedUntil(subscriptionID, unix int64) error {
	_, err := s.db.Exec(`UPDATE subscriptions SET exhausted_until = ? WHERE id = ?`, unix, subscriptionID)
	return err
}

// ClearWindow remet à 0 le taux d'une fenêtre ("five_hour" ou "seven_day") dont la réinitialisation est passée.
func (s *Store) ClearWindow(id int64, window string) error {
	var col string
	switch window {
	case "five_hour":
		col = "five_hour_util"
	case "seven_day":
		col = "seven_day_util"
	default:
		return fmt.Errorf("fenêtre inconnue : %q", window)
	}
	_, err := s.db.Exec(`UPDATE subscriptions SET `+col+` = 0 WHERE id = ?`, id)
	return err
}
