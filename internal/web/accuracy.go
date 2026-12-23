package web

import (
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"time"

	"newton/internal/actweight"
	"newton/internal/engine"
	"newton/internal/store"
)

// weightsData is the content of the « Apprentissage des poids » tab for a period with weighed commands.
type weightsData struct {
	Total             accuracyView
	Origins, Projects []accuracyRow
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
		Unjudged: n(a.Weighed - a.Evaluable), HasScore: a.Evaluable > 0, EvaluableWord: "évaluable", UnjudgedWords: "commande pesée"}
	if a.Evaluable > 1 {
		v.EvaluableWord = "évaluables"
	}
	if a.Weighed-a.Evaluable > 1 {
		v.UnjudgedWords = "commandes pesées"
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
	report := actweight.Assess(ms, workdir, sh, nil)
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
	d.Weights = data
	s.render(w, http.StatusOK, "mesures", d)
}
