package web

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"newton/internal/actweight"
	"newton/internal/engine"
	"newton/internal/journal"
	"newton/internal/store"
)

// weightsData is the content of the « Apprentissage des poids » tab for a period with weighed commands.
type weightsData struct {
	Total             accuracyView
	Origins, Projects []accuracyRow
	TrendUnit         string // "jour" or "semaine"; empty without a trend
	Trend             []trendView
	Actions           []worstView
}

// worstView is a row of the most misweighed actions, the only place of the tab showing a command text.
type worstView struct {
	ID      string // stable and unreadable: an unfolded command stays unfolded after a live update
	Project projectCell
	Command string
	accuracyView
}

// claudeToken matches a Claude token, even one the database no longer knows because it has been replaced.
var claudeToken = regexp.MustCompile(`sk-ant-[A-Za-z0-9_-]*`)

func worstViewOf(a actweight.ActionAccuracy, project string, tokens []string) worstView {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s", a.ProjectID, a.Command)))
	return worstView{ID: hex.EncodeToString(sum[:8]), Project: projectCellOf(a.ProjectID, project),
		Command: claudeToken.ReplaceAllString(journal.Mask(a.Command, tokens), store.Masque), accuracyView: accuracyViewOf(a.Accuracy)}
}

// trendBucket is a day or a week of the trend.
type trendBucket struct{ Key, Label string }

// trendView is a bar of the trend; Count is 0 for a bucket without any evaluable command.
type trendView struct {
	Label         string
	Percent       string
	Height, Count int
}

// trendBuckets returns the days or weeks (from Monday) of a period up to now, their unit and the bucket of an instant.
// first is the oldest weighed command, where the whole history starts. Today alone has no trend: nil.
func trendBuckets(p periodDef, now, first time.Time) ([]trendBucket, string, func(time.Time) string) {
	if p.Days == 1 {
		return nil, "", nil
	}
	loc := now.Location()
	// Noon of the local day: adding days then never skips one when the clocks move.
	day := func(t time.Time) time.Time {
		y, m, d := t.In(loc).Date()
		return time.Date(y, m, d, 12, 0, 0, 0, loc)
	}
	unit, step, start := "jour", 1, day
	if p.Days == 0 || p.Days > 30 {
		unit, step = "semaine", 7
		start = func(t time.Time) time.Time {
			d := day(t)
			return d.AddDate(0, 0, -(int(d.Weekday())+6)%7)
		}
	}
	if p.Days != 0 {
		first = day(now).AddDate(0, 0, 1-p.Days)
	}
	const key = "2006-01-02"
	from, to := start(first), day(now)
	format := "02/01"
	if from.Year() != to.Year() {
		format = "02/01/06"
	}
	var out []trendBucket
	for d := from; !d.After(to); d = d.AddDate(0, 0, step) {
		out = append(out, trendBucket{d.Format(key), d.Format(format)})
	}
	return out, unit, func(t time.Time) string { return start(t).Format(key) }
}

// accuracyRow is a row of the tables by origin and by project.
type accuracyRow struct {
	Label, URL string
	Part       template.HTML // share of the weighed commands
	accuracyView
}

// weightOrigins are the rows of the table by origin, in this order.
var weightOrigins = []struct {
	origin actweight.Origin
	label  string
}{{actweight.OriginLearned, "Appris"}, {actweight.OriginEstimated, "Estimé"}, {actweight.OriginStart, "Départ"}, {"", "Inconnue"}}

// accuracyView is an actweight.Accuracy ready to be displayed.
type accuracyView struct {
	Weighed, Evaluable, Right, Under, UnderHeavy, Over string
	RightPct, UnderPct, OverPct                        template.HTML
	Unjudged                                           string
	HasScore                                           bool // at least one evaluable command
	RightWidth, UnderWidth, OverWidth                  int
	EvaluableWord, UnjudgedWords                       string
}

// roundedPct is n out of d rounded to the nearest percent; d must not be 0.
func roundedPct(n, d int) int { return (200*n + d) / (2 * d) }

// percentCell shows n out of d as a percentage, « inconnu » without anything to divide by.
func percentCell(n, d int) template.HTML {
	if d == 0 {
		return template.HTML(unknownCell)
	}
	return template.HTML(fmt.Sprintf("%d %%", roundedPct(n, d)))
}

func accuracyViewOf(a actweight.Accuracy) accuracyView {
	n := func(v int) string { return thousands(int64(v)) }
	v := accuracyView{Weighed: n(a.Weighed), Evaluable: n(a.Evaluable), Right: n(a.Right), Under: n(a.Under), UnderHeavy: n(a.UnderHeavy), Over: n(a.Over),
		RightPct: percentCell(a.Right, a.Evaluable), UnderPct: percentCell(a.Under, a.Evaluable), OverPct: percentCell(a.Over, a.Evaluable),
		Unjudged: n(a.Weighed - a.Evaluable), HasScore: a.Evaluable > 0, EvaluableWord: "évaluable", UnjudgedWords: "commande pesée à charge inconnue, non comptée"}
	if a.Evaluable > 1 {
		v.EvaluableWord = "évaluables"
	}
	if a.Weighed-a.Evaluable > 1 {
		v.UnjudgedWords = "commandes pesées à charge inconnue, non comptées"
	}
	if v.HasScore {
		v.RightWidth, v.UnderWidth, v.OverWidth = roundedPct(a.Right, a.Evaluable), roundedPct(a.Under, a.Evaluable), roundedPct(a.Over, a.Evaluable)
	}
	return v
}

func weightsURL(period string, page int) string {
	q := url.Values{"periode": {period}}
	if page > 1 {
		q.Set("page", fmt.Sprint(page))
	}
	return "/mesures/poids?" + q.Encode()
}

// measuresWeights serves « Apprentissage des poids »: how the counted weights compare with the measured loads.
// It only reads.
func (s *server) measuresWeights(w http.ResponseWriter, r *http.Request) {
	st := s.d.Store
	period := periodOf(r.URL.Query().Get("periode"), len(periods))
	now := time.Now()
	from, to := period.bounds(now)
	d, _, err := s.mesuresFrame("Mesures · Apprentissage des poids")
	if err != nil {
		s.fail(w, err)
		return
	}
	d.Family, d.Path = "weights", weightsURL(period.Key, 1)
	d.FamLinks = famLinks("weights")
	d.PeriodLabel, d.PeriodNote = period.Label, period.note(now)
	for _, p := range periods {
		d.PeriodLinks = append(d.PeriodLinks, mlink{p.Label, weightsURL(p.Key, 1), p.Key == period.Key})
	}
	if !st.HasMeasures() {
		d.Empty = "new"
		s.render(w, http.StatusOK, "mesures", d)
		return
	}
	ms, err := st.WeighedMeasures(from, to)
	if err != nil {
		s.fail(w, err)
		return
	}
	if len(ms) == 0 {
		d.Empty = "period"
		s.render(w, http.StatusOK, "mesures", d)
		return
	}
	projects, err := st.Projects()
	if err != nil {
		s.fail(w, err)
		return
	}
	names := map[int64]string{}
	for _, p := range projects {
		names[p.ID] = p.Name
	}
	sh, err := engine.Share(st, s.d.Engine.QuotaStatus())
	if err != nil {
		s.fail(w, err)
		return
	}
	workdir := func(m store.CommandMeasure) string {
		return engine.WorktreeDir(s.d.DataDir, names[m.ProjectID], m.TicketID)
	}
	buckets, unit, bucketOf := trendBuckets(period, now, ms[0].StartedAt) // ms is in chronological order
	report := actweight.Assess(ms, workdir, sh, bucketOf)
	data := &weightsData{Total: accuracyViewOf(report.Total)}
	for _, o := range weightOrigins {
		a := report.ByOrigin[o.origin]
		data.Origins = append(data.Origins, accuracyRow{Label: o.label, Part: percentCell(a.Weighed, report.Total.Weighed), accuracyView: accuracyViewOf(a)})
	}
	for _, p := range projects { // already sorted by name
		if a, ok := report.ByProject[p.ID]; ok {
			data.Projects = append(data.Projects, accuracyRow{Label: p.Name, URL: projectCellOf(p.ID, p.Name).URL, accuracyView: accuracyViewOf(a)})
		}
	}
	data.TrendUnit = unit
	for _, b := range buckets {
		a, v := report.ByBucket[b.Key], trendView{Label: b.Label, Percent: "—"}
		if a.Evaluable > 0 {
			v.Height, v.Count = roundedPct(a.Right, a.Evaluable), a.Evaluable
			v.Percent = fmt.Sprintf("%d %%", v.Height)
		}
		data.Trend = append(data.Trend, v)
	}
	// Without the tokens, nothing could be masked: the page fails rather than show the commands.
	tokens, err := st.SubscriptionTokens()
	if err != nil {
		s.fail(w, err)
		return
	}
	link := func(p int) string { return weightsURL(period.Key, p) }
	pg, offset := newPager(pageOf(r), len(report.Actions), link)
	for _, a := range report.Actions[offset:min(offset+pageSize, len(report.Actions))] {
		data.Actions = append(data.Actions, worstViewOf(a, names[a.ProjectID], tokens))
	}
	d.Pager, d.Path = pg, link(pg.Page)
	d.Weights = data
	s.render(w, http.StatusOK, "mesures", d)
}
