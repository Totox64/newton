package actweight

import (
	"reflect"
	"testing"
	"time"

	"newton/internal/store"
)

// judged builds a command whose measured load is in the given band (0: unknown load), for a 1000 bytes RAM share.
func judged(project, ticket int64, cmd string, counted, real int, origin string) store.CommandMeasure {
	m := store.CommandMeasure{ProjectID: project, TicketID: ticket, Command: cmd, Weight: &counted, Origin: origin,
		DurationMS: 10000, StartedAt: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)}
	if real > 0 {
		peak, cpu := int64(real*100-50), int64(0)
		m.PeakBytes, m.CPUMS = &peak, &cpu
	}
	return m
}

func TestAssess(t *testing.T) {
	sh := Share{RAMBytes: 1000}
	dirs := func(m store.CommandMeasure) string { return map[int64]string{1: "/w/1", 2: "/w/2"}[m.TicketID] }
	noWeight := judged(1, 1, "go test", 0, 3, "")
	noWeight.Weight = nil
	ms := []store.CommandMeasure{
		judged(1, 1, "go test /w/1/x", 3, 3, "appris"),  // right
		judged(1, 2, "go test /w/2/x", 1, 3, "estimé"),  // under, same action from another ticket
		judged(1, 1, "go test /w/1/x", 3, 4, "départ"),  // under, heavy
		judged(1, 1, "go test /w/1/x", 3, 5, ""),        // under, heavy
		judged(1, 1, "go test /w/1/x", 3, 0, "appris"),  // unknown load
		judged(2, 1, "go test /w/1/x", 4, 2, "bizarre"), // over, other project, unknown origin
		judged(2, 1, "make", 5, 1, "appris"),
		judged(2, 1, "make", 5, 1, "appris"),
		judged(2, 1, "go vet", 2, 1, "appris"),
		judged(2, 1, "ls", 3, 1, "appris"), // weighed in the past, no action today
		judged(2, 1, "right", 1, 1, "appris"),
		noWeight,
		judged(1, 1, "go test", 0, 3, "aucune"),
	}
	r := Assess(ms, dirs, sh, func(at time.Time) string { return at.Format("01-02") })

	want := Accuracy{Weighed: 11, Evaluable: 10, Right: 2, Under: 3, UnderHeavy: 2, Over: 5}
	if r.Total != want {
		t.Errorf("total %+v", r.Total)
	}
	if got := r.ByBucket["12-21"]; got != want || len(r.ByBucket) != 1 {
		t.Errorf("buckets %+v", r.ByBucket)
	}
	if got := r.ByOrigin[OriginLearned]; got != (Accuracy{Weighed: 7, Evaluable: 6, Right: 2, Over: 4}) {
		t.Errorf("learned %+v", got)
	}
	if got := r.ByOrigin[OriginEstimated]; got != (Accuracy{Weighed: 1, Evaluable: 1, Under: 1}) {
		t.Errorf("estimated %+v", got)
	}
	if got := r.ByOrigin[OriginStart]; got != (Accuracy{Weighed: 1, Evaluable: 1, Under: 1, UnderHeavy: 1}) {
		t.Errorf("start %+v", got)
	}
	if got := r.ByOrigin[""]; got != (Accuracy{Weighed: 2, Evaluable: 2, Under: 1, UnderHeavy: 1, Over: 1}) {
		t.Errorf("unknown %+v", got)
	}
	for name, sum := range map[string]Accuracy{"origin": total(r.ByOrigin), "project": total(r.ByProject)} {
		if sum != want {
			t.Errorf("sum by %s %+v", name, sum)
		}
	}
	// Most misweighed first, then project, then command; always right actions are absent.
	actions := []ActionAccuracy{
		{1, "go test ./x", Accuracy{Weighed: 5, Evaluable: 4, Right: 1, Under: 3, UnderHeavy: 2}},
		{2, "make", Accuracy{Weighed: 2, Evaluable: 2, Over: 2}},
		{2, "go test ./x", Accuracy{Weighed: 1, Evaluable: 1, Over: 1}},
		{2, "go vet", Accuracy{Weighed: 1, Evaluable: 1, Over: 1}},
	}
	if !reflect.DeepEqual(r.Actions, actions) {
		t.Errorf("actions %+v", r.Actions)
	}

	if r := Assess(ms, dirs, sh, nil); len(r.ByBucket) != 0 {
		t.Errorf("no bucket expected: %+v", r.ByBucket)
	}
}

func TestAssessZeroWeight(t *testing.T) {
	sh := Share{RAMBytes: 1000}
	// light turns a judged command of band 1 into a light one.
	light := func(m store.CommandMeasure) store.CommandMeasure {
		m.DurationMS = 100
		return m
	}
	ms := []store.CommandMeasure{
		light(judged(1, 1, "go test", 0, 1, "appris")), // right
		judged(1, 1, "go vet", 0, 1, "appris"),         // under
		judged(1, 1, "go build", 0, 4, "appris"),       // under, heavy
		light(judged(1, 1, "go run", 3, 1, "appris")),  // over
		light(judged(1, 1, "go list", 1, 1, "estimé")), // over
		light(judged(1, 1, "ls", 0, 1, "aucune")),      // ignored
		light(judged(1, 1, "go doc", 0, 1, "")),        // ignored
		light(judged(1, 1, "go env", 0, 1, "estimé")),  // right
		judged(1, 1, "go fix", 0, 4, "estimé"),         // under, heavy
	}
	r := Assess(ms, func(store.CommandMeasure) string { return "/w" }, sh, nil)
	want := Accuracy{Weighed: 7, Evaluable: 7, Right: 2, Under: 3, UnderHeavy: 2, Over: 2}
	if r.Total != want {
		t.Errorf("total %+v", r.Total)
	}
}

func total[K comparable](m map[K]Accuracy) (sum Accuracy) {
	for _, a := range m {
		sum.Weighed += a.Weighed
		sum.Evaluable += a.Evaluable
		sum.Right += a.Right
		sum.Under += a.Under
		sum.UnderHeavy += a.UnderHeavy
		sum.Over += a.Over
	}
	return sum
}
