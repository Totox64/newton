package actweight

import (
	"cmp"
	"slices"
	"time"

	"newton/internal/store"
)

// heavyWeight is the lowest real weight counted as heavy among the under-estimated commands.
const heavyWeight = 4

// Accuracy counts how the weights of a set of weighed commands compare with their real weights.
type Accuracy struct {
	Weighed   int // commands with a counted weight
	Evaluable int // weighed commands whose load is known
	// Right, Under and Over split the evaluable commands: counted weight equal to, below or above the real one.
	Right, Under, Over int
	UnderHeavy         int // under-estimated commands whose real weight is 4 or 5
}

// add counts one command of counted weight counted; known is false if its real weight is unknown.
func (a *Accuracy) add(counted, real int, known bool) {
	a.Weighed++
	if !known {
		return
	}
	a.Evaluable++
	switch {
	case counted == real:
		a.Right++
	case counted < real:
		a.Under++
		if real >= heavyWeight {
			a.UnderHeavy++
		}
	default:
		a.Over++
	}
}

// ActionAccuracy is the accuracy of one action: a normalized command in a project.
type ActionAccuracy struct {
	ProjectID int64
	Command   string
	Accuracy
}

// Report is the accuracy of the weights of a set of commands.
type Report struct {
	Total     Accuracy
	ByOrigin  map[Origin]Accuracy // OriginLearned, OriginEstimated, OriginStart, or "" for unknown
	ByProject map[int64]Accuracy
	ByBucket  map[string]Accuracy // empty without a bucket function
	// Actions lists the actions with at least one under- or over-estimated command, most often misweighed first.
	Actions []ActionAccuracy
}

// Assess compares the counted weight of each command with its real weight for the share sh (see RealWeight).
// Commands without a weight from 1 to MaxWeight or a learned or estimated weight of 0 are ignored. workdir gives the
// working directory of a measure and bucket, if not nil, the time bucket of its start.
func Assess(ms []store.CommandMeasure, workdir func(store.CommandMeasure) string, sh Share, bucket func(time.Time) string) Report {
	r := Report{ByOrigin: map[Origin]Accuracy{}, ByProject: map[int64]Accuracy{}, ByBucket: map[string]Accuracy{}}
	type key struct {
		project int64
		command string
	}
	actions := map[key]Accuracy{}
	for _, m := range ms {
		if m.Weight == nil || *m.Weight < 0 || *m.Weight > MaxWeight ||
			*m.Weight == 0 && Origin(m.Origin) != OriginLearned && Origin(m.Origin) != OriginEstimated {
			continue
		}
		counted := *m.Weight
		real, known := RealWeight(m, sh)
		r.Total.add(counted, real, known)
		origin := Origin(m.Origin)
		if origin != OriginLearned && origin != OriginEstimated && origin != OriginStart {
			origin = ""
		}
		count(r.ByOrigin, origin, counted, real, known)
		count(r.ByProject, m.ProjectID, counted, real, known)
		if bucket != nil {
			count(r.ByBucket, bucket(m.StartedAt), counted, real, known)
		}
		if command, ok := Normalize(m.Command, workdir(m)); ok {
			count(actions, key{m.ProjectID, command}, counted, real, known)
		}
	}
	for k, a := range actions {
		if a.Under+a.Over > 0 {
			r.Actions = append(r.Actions, ActionAccuracy{k.project, k.command, a})
		}
	}
	slices.SortFunc(r.Actions, func(a, b ActionAccuracy) int {
		return cmp.Or(cmp.Compare(b.Under+b.Over, a.Under+a.Over), cmp.Compare(a.ProjectID, b.ProjectID), cmp.Compare(a.Command, b.Command))
	})
	return r
}

func count[K comparable](m map[K]Accuracy, k K, counted, real int, known bool) {
	a := m[k]
	a.add(counted, real, known)
	m[k] = a
}
