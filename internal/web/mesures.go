package web

import (
	"database/sql"
	"errors"
	"fmt"
	"html"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"newton/internal/journal"
	"newton/internal/store"
)

// The « Mesures » tab reads the three families of section 13 of the design, plus the accuracy of the learned weights
// (accuracy.go). Each view is a GET page: axis, period and page are in the address, nothing is a form. A missing or
// unknown parameter takes its default. No text of the address goes into the SQL, and no view reads an execution error,
// a question, an answer or a launch sheet. Only the accuracy view shows command texts, with the tokens masked.

// pageSize est le nombre de lignes d'une page des listes.
const pageSize = 50

type periodDef struct {
	Key, Label string
	Days       int // 0 : tout l'historique ; 1 : aujourd'hui
}

var periods = []periodDef{
	{"jour", "Aujourd'hui", 1}, {"7j", "7 jours", 7}, {"30j", "30 jours", 30}, {"90j", "90 jours", 90}, {"tout", "Tout", 0},
}

type axisDef struct{ Key, Label string }

var axes = []axisDef{
	{store.AxisProject, "Projet"}, {store.AxisAgent, "Agent"}, {store.AxisModel, "Modèle"}, {store.AxisSubscription, "Abonnement"},
}

// periodOf cherche la période par sa clé, parmi les n premières (l'usage n'offre pas « tout »). Défaut : 7 jours.
func periodOf(key string, n int) periodDef {
	for _, p := range periods[:n] {
		if p.Key == key {
			return p
		}
	}
	return periods[1]
}

func axisOf(key string) axisDef {
	for _, a := range axes {
		if a.Key == key {
			return a
		}
	}
	return axes[0]
}

// bounds rend les bornes d'une période : de minuit (heure locale) du premier jour jusqu'à demain minuit, exclu.
func (p periodDef) bounds(now time.Time) (time.Time, time.Time) {
	y, m, d := now.Date()
	midnight := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	to := midnight.AddDate(0, 0, 1)
	if p.Days == 0 {
		return time.Time{}, to
	}
	return midnight.AddDate(0, 0, 1-p.Days), to
}

// note décrit la période en clair.
func (p periodDef) note(now time.Time) string {
	from, _ := p.bounds(now)
	const f = "02/01/2006"
	switch {
	case p.Days == 0:
		return "Tout l'historique, jusqu'au " + now.Format(f) + "."
	case p.Days == 1:
		return "Aujourd'hui, " + now.Format(f) + "."
	}
	return "Du " + from.Format(f) + " au " + now.Format(f) + "."
}

func pageOf(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("page"))
	if err != nil || n < 1 {
		return 1
	}
	return n
}

type mlink struct {
	Label, URL string
	On         bool
}

type pager struct {
	Page, Pages, Total int
	Prev, Next         string // adresses, vides si absentes
}

func newPager(page, total int, link func(int) string) (pager, int) {
	pages := max(1, (total+pageSize-1)/pageSize)
	page = min(page, pages)
	p := pager{Page: page, Pages: pages, Total: total}
	if page > 1 {
		p.Prev = link(page - 1)
	}
	if page < pages {
		p.Next = link(page + 1)
	}
	return p, (page - 1) * pageSize
}

// Libellés des types d'événements et leur ton.
type eventLabel struct{ Label, Tone string }

var eventLabels = map[string]eventLabel{
	store.EventErreurServeur:     {"Erreur du serveur", "err"},
	store.EventEchec:             {"Échec", "err"},
	store.EventRelance:           {"Relance", "info"},
	store.EventPauseQuota:        {"Pause pour quota", "warn"},
	store.EventRepriseQuota:      {"Reprise après quota", "info"},
	store.EventBascule:           {"Bascule d'abonnement", "info"},
	store.EventRepliSessionNeuve: {"Repli en session neuve", "warn"},
	store.EventArretPlafond:      {"Arrêt forcé par le plafond", "err"},
	store.EventCommandeForcee:    {"Commande forcée", "warn"},
	store.EventMajDebut:          {"Mise à jour", "info"},
	store.EventMajReussie:        {"Mise à jour réussie", "info"},
	store.EventMajEchec:          {"Mise à jour en échec", "err"},
	store.EventRetourArriere:     {"Retour arrière", "warn"},
	store.EventAttenteInactive:   {"Attente sans activité", "warn"},
	store.EventSuspensionDebut:   {"Lancements suspendus", "warn"},
	store.EventSuspensionFin:     {"Fin de suspension", "info"},

	store.EventRelanceCI:           {"Relance CI", "info"},
	store.EventRelanceCIVerte:      {"CI verte après relance", "ok"},
	store.EventRelanceCIEchec:      {"CI en échec après relance", "err"},
	store.EventRelanceCIImpossible: {"Relance CI impossible", "warn"},

	store.EventFusionAutoRefusee: {"Fusion automatique refusée", "warn"},
	store.EventRetourDiscussion:  {"Retour pour discussion", "info"},
}

// eventViewOf is what a table of events shows of one, wherever it is listed. Messages are masked at display: those
// recorded before the masking existed are covered too.
func eventViewOf(at time.Time, kind, message string, tokens []string) eventView {
	lab, ok := eventLabels[kind]
	if !ok {
		lab = eventLabel{kind, "info"}
	}
	return eventView{When: when(at), Kind: lab.Label, Tone: lab.Tone, Message: journal.Mask(message, tokens)}
}

var actionLabels = map[string]string{
	store.ActOuvrirEcran: "Ouvrir un écran", store.ActOuvrirPiece: "Ouvrir une pièce", store.ActOuvrirPR: "Ouvrir une PR",
	store.ActCreerProjet: "Créer un projet", store.ActCreerTicket: "Créer un ticket", store.ActRepondre: "Répondre à une question",
	store.ActValider: "Valider une étape", store.ActDemanderModification: "Demander une modification", store.ActRenvoyer: "Renvoyer au développeur",
	store.ActRelancer: "Relancer une exécution", store.ActAutoriserCI: "Autoriser les fichiers de CI", store.ActMettreEnPause: "Mettre un ticket en pause",
	store.ActReprendre: "Reprendre un ticket", store.ActReglerAutonomeTicket: "Régler l'autonomie d'un ticket", store.ActPasserPremier: "Passer un ticket en premier",
	store.ActReglerPrioTicket: "Régler la priorité d'un ticket",
	store.ActModifierDemande:  "Modifier la demande",
	store.ActAnnuler:          "Annuler un ticket", store.ActReglerAutonomeProjet: "Régler l'autonomie d'un projet", store.ActReglerFusion: "Choisir le mode de fusion",
	store.ActRefaireFicheLancement: "Refaire la fiche de lancement", store.ActReglerPoids: "Régler les poids", store.ActReglerPartMachine: "Régler la part de machine", store.ActReglerLimiteAgents: "Régler le nombre d'agents",
	store.ActAjouterAbonnement: "Ajouter un abonnement", store.ActTesterAbonnement: "Tester un abonnement", store.ActRemplacerToken: "Remplacer un token",
	store.ActValiderProposition: "Valider une proposition", store.ActRejeterProposition: "Rejeter une proposition",
	store.ActLancerAudit: "Lancer un audit", store.ActRelancerAudit: "Relancer un audit", store.ActAbandonnerAudit: "Abandonner un audit",
	store.ActLancerSelection:  "Lancer une sélection",
	store.ActEcarterDefaut:    "Écarter ou rétablir un défaut",
	store.ActTraiterDefautIci: "Traiter un défaut ici", store.ActRetirerRapprochement: "Retirer un rapprochement",
	store.ActReglerMajAuto: "Régler la mise à jour automatique", store.ActLancerMaj: "Lancer une mise à jour",
	store.ActReprendreLancements: "Reprendre les lancements",
	store.ActReordonner:          "Réordonner une colonne",
}

var screenLabels = map[string]string{
	store.ScreenATraiter: "À traiter", store.ScreenProjets: "Projets", store.ScreenKanban: "Kanban", store.ScreenFiche: "Fiche",
	store.ScreenJournal: "Journal", store.ScreenReglages: "Réglages", store.ScreenMesures: "Mesures",
}

// ticketCell est la case « Ticket » d'une ligne : un lien, un titre sans lien (ticket annulé) ou rien.
type ticketCell struct {
	Text, URL string
	Canceled  bool
}

// ticketCellOf construit la case. Un ticket annulé répond 404 : il n'a pas de lien. Une exécution sans ticket
// (Éclaireur) renvoie à la page de son projet.
func ticketCellOf(id int64, title string, canceled bool, project int64, scout bool) ticketCell {
	switch {
	case id == 0 && scout && project != 0:
		return ticketCell{Text: "Projet (sans ticket)", URL: fmt.Sprintf("/projets/%d", project)}
	case id == 0:
		return ticketCell{}
	case canceled:
		return ticketCell{Text: fmt.Sprintf("#%d %s", id, title), Canceled: true}
	}
	return ticketCell{Text: fmt.Sprintf("#%d %s", id, title), URL: fmt.Sprintf("/tickets/%d", id)}
}

type projectCell struct {
	Name, URL string
}

func projectCellOf(id int64, name string) projectCell {
	if id == 0 {
		return projectCell{}
	}
	return projectCell{Name: name, URL: fmt.Sprintf("/projets/%d", id)}
}

type axisRowView struct {
	Label, URL                  string
	Runs, Duration, Cost        string
	Status                      []statusView
	In, Out, Questions, Returns string
	CPU, Peak, Weight, Wait     template.HTML
}

type statusView struct{ Class, Text string }

type runLineView struct {
	When                       string
	Project                    projectCell
	Ticket                     ticketCell
	Agent, Subscription, Model string
	State, StateClass          string
	Duration, In, Out, Cost    string
}

type eventView struct {
	When, Kind, Tone, Message, Subscription string
	Project                                 projectCell
	Ticket                                  ticketCell
}

type rankView struct {
	Name, Count, Detail string
	// Actions only: the two click averages, formatted; empty when unknown.
	Journey, OnScreen string
	Width             int
}

type mesuresData struct {
	chrome
	Family      string // "runs", "tech", "usage" or "weights"
	FamLinks    []mlink
	Empty       string // "", "new" (rien en base) ou "period" (rien sur la période)
	AxisLinks   []mlink
	PeriodLinks []mlink
	AxisLabel   string
	PeriodLabel string
	PeriodNote  string
	ReturnsNote bool
	Rows        []axisRowView
	Total       axisRowView
	Detail      bool
	DetailTitle string
	BackURL     string
	Lines       []runLineView
	Events      []eventView
	Pager       pager
	Actions     []rankView
	Screens     []rankView
	Weights     *weightsData
}

// formatters de cellule

// thousands écrit un nombre entier avec des espaces entre les milliers : 12345 → "12 345".
func thousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + " " + s[i:]
	}
	if neg {
		s = "-" + s
	}
	return s
}

// longDuration affiche une durée de somme : 45000 → "45 s", 600000 → "10 min", 7500000 → "2 h 05".
func longDuration(ms int64) string {
	sec := (ms + 500) / 1000
	switch {
	case sec < 60:
		return fmt.Sprintf("%d s", sec)
	case sec < 3600:
		return fmt.Sprintf("%d min", sec/60)
	}
	return fmt.Sprintf("%d h %02d", sec/3600, sec%3600/60)
}

const unknownCell = `<span class="unk">inconnu</span>`

// aggCell affiche une mesure agrégée : « inconnu » si aucune valeur n'est connue, le repère ◐ si une partie seulement l'est.
func aggCell(a store.Agg, format func(known int64, value int64) string) template.HTML {
	if a.Known == 0 {
		return template.HTML(unknownCell)
	}
	out := html.EscapeString(format(a.Known, a.Value))
	if a.Known < a.N {
		out += fmt.Sprintf(` <span class="part-mark" title="Calculé sur %d commandes connues sur %d">◐</span>`, a.Known, a.N)
	}
	return template.HTML(out)
}

var statusOrder = []string{"done", "failed", "quota", "running", "interrupted", "question", "refused"}

var statusWords = map[string][2]string{
	"done": {"terminée", "terminées"}, "failed": {"échec", "échecs"}, "quota": {"quota", "quota"}, "running": {"en cours", "en cours"},
	"interrupted": {"interrompue", "interrompues"}, "question": {"avec question", "avec question"}, "refused": {"refusée", "refusées"},
}

func statusViews(m map[string]int64) []statusView {
	var out []statusView
	add := func(k string, n int64) {
		w, ok := statusWords[k]
		if !ok {
			w = [2]string{k, k}
		}
		word := w[0]
		if n > 1 {
			word = w[1]
		}
		out = append(out, statusView{Class: k, Text: thousands(n) + " " + word})
	}
	for _, k := range statusOrder {
		if n := m[k]; n > 0 {
			add(k, n)
		}
	}
	for k, n := range m { // statut inattendu : montré tel quel plutôt que perdu
		if _, known := statusWords[k]; !known && n > 0 {
			add(k, n)
		}
	}
	return out
}

func axisRowViewOf(r store.AxisRow, label, link string) axisRowView {
	v := axisRowView{Label: label, URL: link, Runs: thousands(r.Runs), Duration: longDuration(r.DurationMS), Cost: totalCost(r.CostUSD, r.Runs, r.CostsUnknown, r.CostsMinimum),
		Status: statusViews(r.Status), In: thousands(r.InputTokens), Out: thousands(r.OutputTokens), Questions: thousands(r.Questions), Returns: thousands(r.Returns)}
	v.CPU = aggCell(r.CPU, func(_, v int64) string { return longDuration(v) })
	v.Peak = aggCell(r.Peak, func(_, v int64) string { return megabytes(v) })
	v.Weight = aggCell(r.Weight, func(k, v int64) string { return decimal(float64(v) / float64(k)) })
	v.Wait = aggCell(r.Wait, func(_, v int64) string { return longDuration(v) })
	return v
}

// axisValueLabel donne le nom lisible d'une valeur d'axe.
func axisValueLabel(axis, label string) string {
	if axis == store.AxisAgent {
		return agentName(label)
	}
	return label
}

// axisValueName returns the readable name of one line of an axis, whether or not it has runs on the period.
// A value that matches nothing known is returned as is.
func (s *server) axisValueName(axis, key string) (string, error) {
	if axis != store.AxisProject && axis != store.AxisSubscription {
		return axisValueLabel(axis, key), nil
	}
	id, err := strconv.ParseInt(key, 10, 64)
	if err != nil || strconv.FormatInt(id, 10) != key {
		return key, nil
	}
	var name string
	if axis == store.AxisProject {
		var p store.Project
		p, err = s.d.Store.Project(id)
		name = p.Name
	} else {
		var sub store.Subscription
		sub, err = s.d.Store.Subscription(id)
		name = sub.Name
	}
	if errors.Is(err, store.ErrNotFound) {
		return key, nil
	}
	return name, err
}

func (s *server) mesuresFrame(title string) (mesuresData, bool, error) {
	frame, _, err := s.frame(title, "mesures", "")
	if err != nil {
		return mesuresData{}, false, err
	}
	d := mesuresData{chrome: frame}
	d.usage(store.ScreenMesures, "", 0, 0)
	return d, true, nil
}

func famLinks(active string) []mlink {
	return []mlink{
		{"Exécutions et actions", "/mesures", active == "runs"},
		{"Technique", "/mesures/technique", active == "tech"},
		{"Usage de l'interface", "/mesures/usage", active == "usage"},
		{"Apprentissage des poids", "/mesures/poids", active == "weights"},
	}
}

func runsURL(axis, period, value string, page int) string {
	q := url.Values{"axe": {axis}, "periode": {period}}
	if value != "" {
		q.Set("valeur", value)
	}
	if page > 1 {
		q.Set("page", strconv.Itoa(page))
	}
	return "/mesures?" + q.Encode()
}

func (s *server) fail(w http.ResponseWriter, err error) {
	s.log.Error("lecture des mesures", "erreur", err)
	http.Error(w, "lecture des mesures impossible", http.StatusInternalServerError)
}

// measuresRuns sert « Exécutions et actions » : la synthèse par axe, ou la liste d'une ligne si « valeur » est donnée.
func (s *server) measuresRuns(w http.ResponseWriter, r *http.Request) {
	st := s.d.Store
	q := r.URL.Query()
	axis, period := axisOf(q.Get("axe")), periodOf(q.Get("periode"), len(periods))
	now := s.d.Now()
	from, to := period.bounds(now)
	d, _, err := s.mesuresFrame("Mesures")
	if err != nil {
		s.fail(w, err)
		return
	}
	// La mise à jour en direct relit l'adresse déclarée : elle doit porter tout ce que la vue a retenu.
	key := q.Get("valeur")
	d.Family, d.Path = "runs", runsURL(axis.Key, period.Key, key, 1)
	d.FamLinks = famLinks("runs")
	d.AxisLabel, d.PeriodLabel, d.PeriodNote = axis.Label, period.Label, period.note(now)
	for _, a := range axes {
		d.AxisLinks = append(d.AxisLinks, mlink{a.Label, runsURL(a.Key, period.Key, "", 1), a.Key == axis.Key})
	}
	for _, p := range periods {
		d.PeriodLinks = append(d.PeriodLinks, mlink{p.Label, runsURL(axis.Key, p.Key, key, 1), p.Key == period.Key})
	}
	if !st.HasRuns() {
		d.Empty = "new"
		s.render(w, http.StatusOK, "mesures", d)
		return
	}
	if key != "" {
		s.measuresDetail(w, r, d, axis, period, key, from, to)
		return
	}
	rows, err := st.RunSummary(axis.Key, from, to)
	if err != nil {
		s.fail(w, err)
		return
	}
	if len(rows) == 0 {
		d.Empty = "period"
		s.render(w, http.StatusOK, "mesures", d)
		return
	}
	for _, row := range rows {
		d.Rows = append(d.Rows, axisRowViewOf(row, axisValueLabel(axis.Key, row.Label), runsURL(axis.Key, period.Key, row.Key, 1)))
	}
	d.Total = axisRowViewOf(store.SumRows(rows), "Total", "")
	d.ReturnsNote = axis.Key != store.AxisProject
	s.render(w, http.StatusOK, "mesures", d)
}

func (s *server) measuresDetail(w http.ResponseWriter, r *http.Request, d mesuresData, axis axisDef, period periodDef, key string, from, to time.Time) {
	page := pageOf(r)
	// Un premier appel donne le total, pour ramener une page trop loin à la dernière.
	lines, total, err := s.d.Store.AxisRuns(axis.Key, key, from, to, pageSize, (page-1)*pageSize)
	if err != nil {
		s.fail(w, err)
		return
	}
	pg, offset := newPager(page, int(total), func(p int) string { return runsURL(axis.Key, period.Key, key, p) })
	if offset != (page-1)*pageSize {
		if lines, _, err = s.d.Store.AxisRuns(axis.Key, key, from, to, pageSize, offset); err != nil {
			s.fail(w, err)
			return
		}
	}
	d.Detail, d.Pager = true, pg
	d.Path = runsURL(axis.Key, period.Key, key, pg.Page)
	d.BackURL = runsURL(axis.Key, period.Key, "", 1)
	if d.DetailTitle, err = s.axisValueName(axis.Key, key); err != nil {
		s.fail(w, err)
		return
	}
	if len(lines) == 0 {
		d.Empty = "period"
		s.render(w, http.StatusOK, "mesures", d)
		return
	}
	for _, l := range lines {
		v := runLineView{When: when(l.StartedAt), Project: projectCellOf(l.ProjectID, l.ProjectName),
			Ticket: ticketCellOf(l.TicketID, l.TicketTitle, l.TicketCanceled, l.ProjectID, l.TicketID == 0),
			Agent:  agentName(l.Agent), Subscription: l.Subscription, Model: l.Model, State: label(runLabels, l.Status), StateClass: l.Status,
			In: thousands(l.InputTokens), Out: thousands(l.OutputTokens), Cost: runCost(l.CostUSD, l.CostKind), Duration: "—"}
		if l.Status != "running" {
			v.Duration = longDuration(l.DurationMS)
		}
		d.Lines = append(d.Lines, v)
	}
	s.render(w, http.StatusOK, "mesures", d)
}

// measuresTech sert « Technique » : le journal technique, du plus récent au plus ancien, par pages.
func (s *server) measuresTech(w http.ResponseWriter, r *http.Request) {
	st := s.d.Store
	d, _, err := s.mesuresFrame("Mesures · Technique")
	if err != nil {
		s.fail(w, err)
		return
	}
	d.Family, d.Path = "tech", "/mesures/technique"
	d.FamLinks = famLinks("tech")
	if !st.HasEvents() {
		d.Empty = "new"
		s.render(w, http.StatusOK, "mesures", d)
		return
	}
	link := func(p int) string {
		if p <= 1 {
			return "/mesures/technique"
		}
		return "/mesures/technique?page=" + strconv.Itoa(p)
	}
	page := pageOf(r)
	evs, total, err := st.EventsPage(pageSize, (page-1)*pageSize)
	if err != nil {
		s.fail(w, err)
		return
	}
	pg, offset := newPager(page, int(total), link)
	if offset != (page-1)*pageSize {
		if evs, _, err = st.EventsPage(pageSize, offset); err != nil {
			s.fail(w, err)
			return
		}
	}
	d.Pager, d.Path = pg, link(pg.Page)
	tokens, _ := st.SubscriptionTokens()
	for _, e := range evs {
		v := eventViewOf(e.At, e.Kind, e.Message, tokens)
		v.Subscription, v.Project = e.SubscriptionName, projectCellOf(e.ProjectID, e.ProjectName)
		v.Ticket = ticketCellOf(e.TicketID, e.TicketTitle, e.TicketCanceled, 0, false)
		d.Events = append(d.Events, v)
	}
	s.render(w, http.StatusOK, "mesures", d)
}

func usagePeriodURL(period string) string { return "/mesures/usage?periode=" + period }

func rankViews(counts []store.UsageCount, labels map[string]string, detail func(store.UsageCount) string) []rankView {
	var top int64
	for _, c := range counts {
		top = max(top, c.N)
	}
	var out []rankView
	for _, c := range counts {
		out = append(out, rankView{Name: label(labels, c.Name), Count: thousands(c.N), Detail: detail(c), Width: int(c.N * 100 / max(top, 1))})
	}
	return out
}

// clicksText formats an average number of clicks; an unknown one gives an empty string.
func clicksText(avg sql.NullFloat64) string {
	switch {
	case !avg.Valid:
		return ""
	case avg.Float64 >= 2:
		return decimal(avg.Float64) + " clics"
	}
	return decimal(avg.Float64) + " clic"
}

// measuresUsage sert « Usage de l'interface » : actions et écrans classés, avec le nombre moyen de clics.
func (s *server) measuresUsage(w http.ResponseWriter, r *http.Request) {
	st := s.d.Store
	period := periodOf(r.URL.Query().Get("periode"), 4)
	now := s.d.Now()
	from, to := period.bounds(now)
	d, _, err := s.mesuresFrame("Mesures · Usage de l'interface")
	if err != nil {
		s.fail(w, err)
		return
	}
	d.Family, d.Path = "usage", usagePeriodURL(period.Key)
	d.FamLinks = famLinks("usage")
	d.PeriodLabel, d.PeriodNote = period.Label, period.note(now)
	for _, p := range periods[:4] {
		d.PeriodLinks = append(d.PeriodLinks, mlink{p.Label, usagePeriodURL(p.Key), p.Key == period.Key})
	}
	if !st.HasUsage() {
		d.Empty = "new"
		s.render(w, http.StatusOK, "mesures", d)
		return
	}
	acts, err := st.UsageActionStats(from, to)
	if err != nil {
		s.fail(w, err)
		return
	}
	scr, err := st.UsageScreenOpens(from, to)
	if err != nil {
		s.fail(w, err)
		return
	}
	if len(acts) == 0 && len(scr) == 0 {
		d.Empty = "period"
		s.render(w, http.StatusOK, "mesures", d)
		return
	}
	avg := map[string]store.ActionStat{}
	counts := make([]store.UsageCount, 0, len(acts))
	for _, a := range acts {
		avg[a.Name] = a
		counts = append(counts, store.UsageCount{Name: a.Name, N: a.N})
	}
	d.Actions = rankViews(counts, actionLabels, func(c store.UsageCount) string { return "" })
	for i, c := range counts {
		a := avg[c.Name]
		d.Actions[i].Journey, d.Actions[i].OnScreen = clicksText(a.Avg), clicksText(a.ScreenAvg)
	}
	d.Screens = rankViews(scr, screenLabels, func(store.UsageCount) string { return "ouvertures" })
	s.render(w, http.StatusOK, "mesures", d)
}
