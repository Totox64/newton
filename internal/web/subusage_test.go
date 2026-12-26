package web

import (
	"reflect"
	"testing"
	"time"

	"newton/internal/store"
)

func TestUsageRows(t *testing.T) {
	t.Parallel()
	later := time.Date(2026, 12, 26, 17, 40, 0, 0, time.Local)
	window := func(percent, reset string, past bool) [2]usageWindow {
		return [2]usageWindow{
			{Short: "5 h", Long: "5 heures", Percent: percent, Reset: reset, Past: past},
			{Short: "7 j", Long: "7 jours"},
		}
	}
	for _, c := range []struct {
		name  string
		util  float64
		reset int64
		want  [2]usageWindow
	}{
		{"never read", 0, 0, window("", "", false)},
		{"rate without reset time", 0.42, 0, window("42 %", "", false)},
		{"reset to come", 0.42, later.Unix(), window("42 %", "26/12 à 17:40", false)},
		{"measured zero", 0, later.Unix(), window("0 %", "26/12 à 17:40", false)},
		{"reset passed", 0.72, today.Add(-time.Hour).Unix(), window("0 %", "", true)},
		{"reset now", 0.72, today.Unix(), window("0 %", "", true)},
		{"cleared window", 0, today.Add(-time.Hour).Unix(), window("0 %", "", true)},
	} {
		rows := usageRows([]store.Subscription{{Name: "perso", FiveHourUtil: c.util, FiveHourResetsAt: c.reset}}, today)
		if len(rows) != 1 || rows[0].Name != "perso" || !reflect.DeepEqual(rows[0].Windows, c.want) {
			t.Errorf("%s : %+v, attendu %+v", c.name, rows, c.want)
		}
	}
	// Only the seven day window is known.
	rows := usageRows([]store.Subscription{{Name: "a", SevenDayUtil: 0.61, SevenDayResetsAt: later.Unix()}}, today)
	if w := rows[0].Windows; w[0].Percent != "" || w[0].Reset != "" || w[1].Percent != "61 %" || w[1].Reset != "26/12 à 17:40" {
		t.Errorf("une seule fenêtre : %+v", w)
	}
	// The order received is kept.
	rows = usageRows([]store.Subscription{{ID: 3, Name: "c"}, {ID: 1, Name: "a"}, {ID: 2, Name: "b"}}, today)
	if len(rows) != 3 || rows[0].Name != "c" || rows[1].Name != "a" || rows[2].Name != "b" {
		t.Errorf("ordre : %+v", rows)
	}
}
