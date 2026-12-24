package web

import (
	"strings"
	"testing"
	"time"
)

func TestTrendBuckets(t *testing.T) {
	t.Parallel()
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Skip("time zone database missing:", err)
	}
	at := func(y, m, d, h int) time.Time { return time.Date(y, time.Month(m), d, h, 30, 0, 0, paris) }
	labels := func(b []trendBucket) string {
		var out []string
		for _, v := range b {
			out = append(out, v.Label)
		}
		return strings.Join(out, " ")
	}
	period := func(key string) periodDef { return periodOf(key, len(periods)) }

	if b, _, keyOf := trendBuckets(period("jour"), at(2026, 12, 23, 10), time.Time{}); b != nil || keyOf != nil {
		t.Error("today has no trend", b)
	}

	b, unit, keyOf := trendBuckets(period("7j"), at(2027, 1, 2, 10), time.Time{})
	if unit != "jour" || labels(b) != "27/12/26 28/12/26 29/12/26 30/12/26 31/12/26 01/01/27 02/01/27" {
		t.Error("7 days over new year:", unit, labels(b))
	}
	// A command stored in UTC belongs to its local day.
	if got := keyOf(at(2027, 1, 1, 0).UTC()); got != b[5].Key {
		t.Error("key", got, b[5].Key)
	}

	b, _, _ = trendBuckets(period("30j"), at(2026, 3, 31, 23), time.Time{}) // the clocks move on 29 March
	if len(b) != 30 || b[0].Label != "02/03" || b[29].Label != "31/03" {
		t.Error("30 days over a clock change:", len(b), labels(b))
	}

	// 90 days: weeks named after their Monday, from the week of the first day (25/09/2026 is a Friday).
	b, unit, keyOf = trendBuckets(period("90j"), at(2026, 12, 23, 10), time.Time{})
	if unit != "semaine" || len(b) != 14 || b[0].Label != "21/09" || b[13].Label != "21/12" {
		t.Error("90 days:", unit, len(b), labels(b))
	}
	if keyOf(at(2026, 12, 27, 23)) != b[13].Key || keyOf(at(2026, 12, 21, 0)) != b[13].Key || keyOf(at(2026, 12, 20, 23)) != b[12].Key {
		t.Error("a week goes from Monday to Sunday")
	}

	// All history: from the week of the oldest weighed command.
	b, unit, _ = trendBuckets(period("tout"), at(2027, 1, 6, 10), at(2026, 12, 20, 12))
	if unit != "semaine" || labels(b) != "14/12/26 21/12/26 28/12/26 04/01/27" {
		t.Error("all history:", unit, labels(b))
	}
}
