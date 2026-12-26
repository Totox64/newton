package web

import (
	"strings"
	"time"

	"newton/internal/store"
	"newton/internal/subpick"
)

// usageWindow is one quota window of a subscription, as the top bar shows it.
type usageWindow struct {
	Short, Long string // window name: "5 h", "5 heures"
	Percent     string // "" when unknown
	Reset       string // next reset, "" when unknown or passed
	Past        bool   // the recorded reset time has passed and nothing was read since
}

// usageRow is the consumption of one subscription in the top bar.
type usageRow struct {
	Name    string
	Windows [2]usageWindow // five hours, then seven days
}

// usageTitle writes both rates of a subscription: « 5 heures : 42 % · 7 jours : inconnu ».
func usageTitle(row usageRow) string {
	var parts []string
	for _, w := range row.Windows {
		if w.Percent == "" {
			w.Percent = "inconnu"
		}
		parts = append(parts, w.Long+" : "+w.Percent)
	}
	return strings.Join(parts, " · ")
}

// usageRows prepares the consumption of the subscriptions, in the order received.
func usageRows(subs []store.Subscription, now time.Time) []usageRow {
	var rows []usageRow
	for _, sub := range subs {
		rows = append(rows, usageRow{Name: sub.Name, Windows: [2]usageWindow{
			usageWindowOf("5 h", "5 heures", sub.FiveHourUtil, sub.FiveHourResetsAt, now),
			usageWindowOf("7 j", "7 jours", sub.SevenDayUtil, sub.SevenDayResetsAt, now),
		}})
	}
	return rows
}

// usageWindowOf reads a window. No rate and no reset time means that nothing was ever read for it.
func usageWindowOf(short, long string, util float64, resetsAt int64, now time.Time) usageWindow {
	w := usageWindow{Short: short, Long: long}
	if util == 0 && resetsAt == 0 {
		return w
	}
	w.Percent = percent(subpick.Rate(util, resetsAt, now))
	switch {
	case resetsAt == 0:
	case windowPassed(resetsAt, now):
		w.Past = true
	default:
		w.Reset = time.Unix(resetsAt, 0).Format("02/01 à 15:04")
	}
	return w
}

// windowPassed says whether a window has a known reset time that is behind us.
func windowPassed(resetsAt int64, now time.Time) bool { return resetsAt > 0 && resetsAt <= now.Unix() }
