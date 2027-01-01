package web

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/subpick"
	"newton/internal/workflow"
)

// chrome porte ce que toutes les pages affichent : le titre, une erreur éventuelle et la barre du haut.
type chrome struct {
	Title, Error string
	Active       string // onglet actif : "a-traiter", "projets", "mesures", "reglages", "projet" (le lien du projet) ou rien
	Pending      int    // nombre de tickets qui attendent l'utilisateur
	Version      int64  // compteur de changements de la base au moment du rendu
	Path         string // adresse à relire pour mettre la page à jour
	Keep         bool   // la page porte un message ou une saisie à garder : la mise à jour n'y touche pas
	Sub          subView
	Usage        []usageRow // consumption of each subscription, shown in the top bar
	Alerts       []subAlert // abonnements dont le token expire bientôt ou a expiré
	Test         bool       // instance de test
	TempData     bool       // ses données sont temporaires
	Copy         bool       // copie isolée de l'audit
	Newer        string     // commit plus récent sur main, "" si à jour
	Commit       string     // commit en service : le script recharge la page quand il change
	Updating     bool       // une mise à jour est en cours : une coupure est alors un redémarrage
	Control      bool       // nouvelle version en contrôle : actions suspendues
	Suspended    bool       // launches are held for an update: the bar says so
	Waiting      string     // what the suspended update still waits for, "" if nothing

	Points pointsView // machine summary of the bar, same figures as the « Machine » block

	Done *confirmation // decision the board has just been sent back from, nil on other pages

	// Projet du lien de la barre, nil sans lien. Pas « Project » : les données des pages ont déjà un champ de ce nom.
	BarProject *store.Project

	// Ce que la page dit d'elle-même aux données d'usage (attributs de <body>, voir usage.go).
	UScreen, UPart    string // écran, et partie de la fiche affichée
	UProject, UTicket int64  // projet et ticket de la page, 0 si aucun
}

// usage fixe ce que la page signale quand elle s'ouvre.
func (c *chrome) usage(screen, part string, project, ticket int64) {
	c.UScreen, c.UPart, c.UProject, c.UTicket = screen, part, project, ticket
}

// subView est l'état de l'abonnement montré dans la barre.
// Class "ok" means that there is nothing to report: the bar then shows no alert.
type subView struct{ Label, Class, Title string }

// pendingItem est un ticket, ou un audit arrêté, qui attend quelque chose de l'utilisateur.
type pendingItem struct {
	Ticket  store.Ticket // vide pour un audit
	Project store.Project
	Kind    string // "question", "maquette", "architecture", "spec", "recette", "cifiles", "arrete", "nocommit", "proposition" ou "audit-arrete"
	Audit   *store.Audit
}

// Title est le titre de la ligne.
func (i pendingItem) Title() string {
	if i.Audit != nil && i.Audit.SelectionOnly {
		return "Sélection dans la réserve"
	}
	if i.Audit != nil {
		return fmt.Sprintf("Audit %d : %s en échec", i.Audit.ID, stepLabel(i.Audit.Pass))
	}
	return i.Ticket.Title
}

// Label says what the item waits for.
func (i pendingItem) Label() string {
	if i.Audit != nil && i.Audit.SelectionOnly {
		return "Sélection arrêtée"
	}
	if i.Kind == "question" && i.Ticket.OpenQuestions > 1 {
		return severalQuestions(i.Ticket.OpenQuestions)
	}
	return label(pendingLabels, i.Kind)
}

// severalQuestions names what a ticket waiting for more than one answer waits for.
func severalQuestions(n int) string { return strconv.Itoa(n) + " questions" }

// URL est l'adresse qui affiche l'élément dans « À traiter ».
func (i pendingItem) URL() string {
	if i.Audit != nil {
		return "/a-traiter?audit=" + strconv.FormatInt(i.Audit.ID, 10)
	}
	return "/a-traiter?ticket=" + strconv.FormatInt(i.Ticket.ID, 10)
}

// rank place l'élément dans la liste : les tickets les plus avancés d'abord, puis le Backlog, les audits arrêtés
// et les propositions.
func (i pendingItem) rank() int {
	switch {
	case i.Audit != nil:
		return -1
	case i.Ticket.Step == store.StepPropositions:
		return -2
	}
	return stepRank[i.Ticket.Step]
}

// stepRank classe les étapes : la plus proche de la fin d'abord.
var stepRank = map[string]int{store.StepPropositions: -1, "backlog": 0, "specification": 1, "developpement": 2, "revue": 3, "recette": 4, "integration": 5, "termine": 6}

// pendingKind dit ce qu'un ticket attend de l'utilisateur, ou rien.
func pendingKind(t store.Ticket) string {
	switch {
	case t.Archived:
		return ""
	case t.Step == store.StepPropositions:
		return "proposition"
	case t.State == "question":
		return "question"
	case t.State == "validation" && t.Step == "specification":
		return stopKind(t)
	case t.State == "validation" && t.Step == "recette":
		return "recette"
	case t.State == "cifiles":
		return "cifiles"
	case workflow.IsNoCommit(t):
		return "nocommit"
	case t.State == "failed":
		return "arrete"
	}
	return ""
}

var pendingLabels = map[string]string{
	"maquette": "Maquette à valider", "architecture": "Architecture à valider",
	"question": "Question", "spec": "Spec à valider", "recette": "Recette à valider", "arrete": "Arrêté", "nocommit": "Arrêté",
	"cifiles": "Fichiers de CI modifiés", "proposition": "Proposition", "audit-arrete": "Audit arrêté",
}

// gotoLink is the link at the top of a page that jumps to the action block of a ticket.
type gotoLink struct {
	Label, Class string
	TicketID     int64
}

// gotoLinks gives the link of each kind of decision. A stalled audit has none: its block is already on top.
var gotoLinks = map[string]gotoLink{
	"maquette":     {Label: "À toi : valider la maquette"},
	"architecture": {Label: "À toi : valider l'architecture"},
	"spec":         {Label: "À toi : valider la spec"},
	"question":     {Label: "À toi : répondre à la question"},
	"recette":      {Label: "À toi : valider la recette"},
	"proposition":  {Label: "À toi : valider ou rejeter la proposition", Class: "proposition"},
	"cifiles":      {Label: "À toi : autoriser les changements de CI"},
	"arrete":       {Label: "Ticket arrêté : le relancer", Class: "stop"},
	"nocommit":     {Label: "Ticket arrêté : relancer ou renvoyer", Class: "stop"},
}

// pending liste ce qui bloque sur l'utilisateur, tous projets confondus, le plus avancé d'abord.
func (s *server) pending() ([]pendingItem, error) {
	tickets, err := s.d.Store.ActiveTickets()
	if err != nil {
		return nil, err
	}
	projects, err := s.d.Store.Projects()
	if err != nil {
		return nil, err
	}
	byID := map[int64]store.Project{}
	for _, p := range projects {
		byID[p.ID] = p
	}
	var items []pendingItem
	for _, t := range tickets {
		if kind := pendingKind(t); kind != "" {
			items = append(items, pendingItem{Ticket: t, Project: byID[t.ProjectID], Kind: kind})
		}
	}
	if a, ok, err := s.d.Store.OpenAudit(); err != nil {
		return nil, err
	} else if ok && a.State == store.AuditFailed {
		items = append(items, pendingItem{Project: byID[a.ProjectID], Kind: "audit-arrete", Audit: &a})
	}
	slices.SortStableFunc(items, func(a, b pendingItem) int {
		if d := b.rank() - a.rank(); d != 0 {
			return d
		}
		return cmp.Compare(a.Ticket.ID, b.Ticket.ID)
	})
	return items, nil
}

// frame prépare la barre du haut d'une page et rend aussi la liste de ce qui attend l'utilisateur.
func (s *server) frame(title, active, errMsg string) (chrome, []pendingItem, error) {
	c := chrome{Title: title, Error: errMsg, Active: active, Keep: errMsg != "", Test: s.d.Test, TempData: s.d.TempData, Copy: s.d.Copy}
	if s.d.Update != nil {
		c.Newer = s.d.Update()
	}
	c.Commit, c.Control = s.d.Version, s.controlling()
	// Lue avant le reste : au pire la page se rafraîchit une fois de trop, jamais une fois de moins.
	version, err := s.changes()
	if err != nil {
		return c, nil, err
	}
	c.Version = version
	// Read after the change counter: a change in between then refreshes the page once more.
	st, err := s.updateStatus()
	if err != nil {
		return c, nil, err
	}
	c.Updating, c.Suspended, c.Waiting = updating(st), st.Suspended, st.Waiting
	items, err := s.pending()
	if err != nil {
		return c, nil, err
	}
	subs, err := s.d.Store.Subscriptions()
	if err != nil {
		return c, nil, err
	}
	last, ok, err := s.d.Store.LastProject()
	if err != nil {
		return c, nil, err
	}
	if ok {
		c.BarProject = &last
	}
	// No project names: only the command details of the « Machine » block use them.
	c.Points = pointsOf(s.d.Engine.Sched(), nil, time.Now())
	c.Pending = len(items)
	c.Sub = subscriptionView(subs, time.Now())
	c.Usage = usageRows(subs, time.Now())
	c.Alerts = expiryAlerts(subs, time.Now())
	return c, items, nil
}

// projectFrame prépare la barre d'une page d'un projet (kanban, fiche, journal) : le lien désigne ce projet,
// quel que soit le dernier consulté, et il est l'onglet actif.
func (s *server) projectFrame(title string, p store.Project, errMsg string) (chrome, error) {
	c, _, err := s.frame(title, "projet", errMsg)
	c.BarProject = &p
	return c, err
}

// consult note le projet de la page comme dernier consulté. Seule une navigation compte : la mise à jour en
// direct relit la page toute seule, et curl ou un agent ne consultent rien. À appeler avant frame : l'écriture
// entre alors dans la version de la page. Un échec va au journal et ne bloque pas la page.
func (s *server) consult(r *http.Request, projectID int64) {
	if r.Header.Get("Sec-Fetch-Mode") == "navigate" {
		s.noteProject(projectID)
	}
}

func (s *server) noteProject(projectID int64) {
	if err := s.d.Store.SetLastProject(projectID); err != nil {
		s.log.Warn("dernier projet consulté non enregistré", "projet", projectID, "erreur", err)
	}
}

// waitView est la raison pour laquelle un projet ou un ticket n'a pas d'agent.
type waitView struct {
	Reason string // "", "parent", "weights", "expired", "quota"…
	Label  string // texte court, pour une carte ou une ligne de tableau
	Class  string // couleur du texte court
	Title  string // titre de l'encadré de la fiche
	Detail string // explication de l'encadré de la fiche
	Link   string // action à faire : "poids", "machine", "agents" ou "reglages"
	Until  int64  // heure de reprise pour un quota
	Icon   string // "queue" : icône ⏳ dans le coin de la carte (attente d'une commande ou d'un agent libre)
	Hint   string // infobulle de l'icône
}

func (w waitView) blocked() bool { return w.Reason != "" }

// projectWait dit pourquoi un projet ne peut lancer aucun nouvel agent, ou rend une valeur vide.
// Sans abonnement enregistré, rien n'est dit ici : les messages « aucun abonnement » existent déjà.
func projectWait(p store.Project, subs []store.Subscription, weights map[int64]int, now time.Time) waitView {
	reason, until := subpick.Block(subs, weights, now)
	switch reason {
	case "weights":
		return waitView{Reason: "weights", Class: "blocked", Link: "poids",
			Label:  "⛔ Aucun abonnement autorisé : tous les poids sont à 0.",
			Title:  "Aucun abonnement autorisé",
			Detail: "Tous les abonnements ont le poids 0 pour le projet « " + p.Name + " » : aucun agent ne peut démarrer ce ticket."}
	case "expired":
		return waitView{Reason: "expired", Class: "blocked", Link: "reglages",
			Label:  "⛔ Abonnements autorisés expirés : remplace le token dans les réglages.",
			Title:  "Abonnements expirés",
			Detail: "Les abonnements autorisés pour « " + p.Name + " » ont expiré. Remplace le token : le ticket repartira seul aussitôt."}
	case "quota":
		return waitView{Reason: "quota", Class: "muted", Until: until,
			Label:  "⏳ quota, reprise " + hour(until),
			Title:  "Pause pour quota",
			Detail: "Tous les abonnements autorisés pour « " + p.Name + " » sont épuisés. Le ticket repart seul à " + hour(until) + "."}
	}
	return waitView{}
}

// ticketWait dit pourquoi un ticket qui attend un agent ne part pas. last est sa dernière exécution, si elle existe.
// Une session coupée par le quota suit la règle d'un lancement : elle attend seulement si aucun abonnement autorisé n'est libre.
func ticketWait(t store.Ticket, p store.Project, last *store.Run, subs []store.Subscription, weights map[int64]int, now time.Time) waitView {
	if !needsAgent(t) {
		return waitView{}
	}
	w := projectWait(p, subs, weights, now)
	if w.Reason != "quota" {
		return w
	}
	who := ""
	for _, s := range subs {
		if weights[s.ID] > 0 && !subpick.Expired(s.ExpiresOn, now) && s.ExhaustedUntil == w.Until {
			who = s.Name
			break
		}
	}
	w.Detail = "Aucun abonnement autorisé pour « " + p.Name + " » n'est libre. Le ticket repart seul à " + hour(w.Until)
	if who != "" {
		w.Detail += " (abonnement « " + who + " », le premier à se réinitialiser)"
	}
	if last != nil && last.Status == "quota" && last.Agent == t.Agent {
		w.Detail += ", dans la même session"
	}
	w.Detail += "."
	return w
}

// parentWait says that a ticket waits for its parent ticket.
func parentWait(t store.Ticket) waitView {
	parent := "#" + strconv.FormatInt(t.Parent, 10)
	w := waitView{Reason: "parent", Class: "parent",
		Label:  "attend le parent " + parent,
		Title:  "En attente du ticket parent",
		Detail: "Ce ticket reste au Backlog tant que " + parent + " n'est pas terminé ou annulé. Ensuite il partira tout seul, depuis la branche principale."}
	if t.Paused {
		w.Label = "en pause · " + w.Label
		w.Detail += " Il est aussi en pause : il faudra le reprendre."
	}
	return w
}

// waitCtx réunit ce qu'il faut pour dire pourquoi un ticket attend : les abonnements et leurs poids.
type waitCtx struct {
	st      *store.Store
	subs    []store.Subscription
	weights map[int64]map[int64]int // projet, puis abonnement
	now     time.Time
	claims  subpick.Claims      // demande des projets sur chaque abonnement, pour l'arbitrage de rareté
	names   map[int64]string    // nom de chaque projet
	pending map[int64]bool      // tickets dont une exécution partirait dès qu'une place se libère (workflow.Pending)
	lastRun map[int64]store.Run // dernière exécution des tickets en attente, déjà lue pour la demande
	sched   engine.SchedState   // points, commandes en cours et file d'attente
}

func (s *server) loadWaits() (waitCtx, error) {
	subs, err := s.d.Store.Subscriptions()
	if err != nil {
		return waitCtx{}, err
	}
	weights, err := s.d.Store.AllWeights()
	if err != nil {
		return waitCtx{}, err
	}
	return s.newWaitCtx(subs, weights, time.Now())
}

// newWaitCtx calcule la demande des projets exactement comme le moteur : même travail en attente, mêmes dernières exécutions.
func (s *server) newWaitCtx(subs []store.Subscription, weights map[int64]map[int64]int, now time.Time) (waitCtx, error) {
	st := s.d.Store
	tickets, err := st.ActiveTickets()
	if err != nil {
		return waitCtx{}, err
	}
	projects, err := st.Projects()
	if err != nil {
		return waitCtx{}, err
	}
	names, newton := map[int64]string{}, map[int64]bool{}
	var projectRuns []int64
	for _, p := range projects {
		names[p.ID], newton[p.ID] = p.Name, p.IsNewton
		if p.LaunchState == "" {
			projectRuns = append(projectRuns, p.ID)
		}
	}
	pending := workflow.Pending(tickets)
	lastRuns := map[int64]store.Run{}
	for _, t := range pending {
		if r, ok, err := st.LastRun(t.ID); err != nil {
			return waitCtx{}, err
		} else if ok {
			lastRuns[t.ID] = r
		}
	}
	pendingIDs := map[int64]bool{}
	for _, t := range pending {
		pendingIDs[t.ID] = true
	}
	// La passe d'audit en attente demande, elle aussi, un abonnement : même calcul que le moteur.
	if a, ok, err := st.OpenAudit(); err != nil {
		return waitCtx{}, err
	} else if ok && a.State == store.AuditIdle && newton[a.ProjectID] {
		projectRuns = append(projectRuns, a.ProjectID)
	}
	claims := subpick.Demand(pending, projectRuns, subs, weights, now)
	return waitCtx{st: st, subs: subs, weights: weights, now: now, claims: claims, names: names, pending: pendingIDs, lastRun: lastRuns,
		sched: s.d.Engine.Sched()}, nil
}

func (c waitCtx) project(p store.Project) waitView {
	return projectWait(p, c.subs, c.weights[p.ID], c.now)
}

func (c waitCtx) ticket(t store.Ticket, p store.Project) (waitView, error) {
	if t.WaitsParent {
		return parentWait(t), nil // whatever the agents and subscriptions say, the parent comes first
	}
	if w := commandWait(c.sched, t.ID, c.now); w.blocked() {
		return w, nil
	}
	if !needsAgent(t) {
		return waitView{}, nil
	}
	var last *store.Run
	if r, ok := c.lastRun[t.ID]; ok {
		last = &r
	} else if !c.pending[t.ID] {
		if r, ok, err := c.st.LastRun(t.ID); err != nil {
			return waitView{}, err
		} else if ok {
			last = &r
		}
	}
	if w := ticketWait(t, p, last, c.subs, c.weights[p.ID], c.now); w.blocked() {
		return w, nil
	}
	if !c.pending[t.ID] {
		return waitView{}, nil // pas candidat à un lancement (archivé, par exemple) : aucun motif d'attente
	}
	if w := c.scarceWait(p); w.blocked() {
		return w, nil
	}
	if t.Prio {
		return waitView{}, nil // a PRIO ticket does not wait for a free agent
	}
	return agentsWait(c.sched), nil
}

// scarceWait dit si un ticket attend parce que l'abonnement qu'il prendrait est en rareté et réservé à un projet de plus gros poids.
// Un ticket qui peut partir sur un autre abonnement n'attend pas pour cette raison.
func (c waitCtx) scarceWait(p store.Project) waitView {
	w := c.weights[p.ID]
	if _, ok := subpick.ChooseOpen(c.subs, w, c.claims, c.now); ok {
		return waitView{}
	}
	sub, ok := subpick.Choose(c.subs, w, c.now)
	if !ok || !subpick.Blocked(sub, w[sub.ID], c.claims, c.now) {
		return waitView{}
	}
	return c.scarceView(sub, w[sub.ID])
}

func (c waitCtx) scarceView(sub store.Subscription, weight int) waitView {
	claim := c.claims[sub.ID]
	who := c.names[claim.Project]
	sc := subpick.Scarce(sub, c.now)
	return waitView{Reason: "scarce", Class: "scarce",
		Label:  "attend : " + sub.Name + " en rareté, " + who + " d'abord",
		Title:  "En attente : " + sub.Name + " est en rareté",
		Detail: sub.Name + " est à " + scarceRates(sc) + ". Ses tokens vont d'abord à " + who + " (poids " + strconv.Itoa(claim.Weight) + " contre " + strconv.Itoa(weight) + "). Le ticket repartira seul."}
}

// scarceRates écrit les fenêtres en rareté : « 85 % (5 h) », « 85 % (5 h) et 90 % (7 j) ».
func scarceRates(c subpick.Scarcity) string {
	var parts []string
	if c.FiveHour {
		parts = append(parts, percent(c.FiveRate)+" (5 h)")
	}
	if c.SevenDay {
		parts = append(parts, percent(c.SevenRate)+" (7 j)")
	}
	return strings.Join(parts, " et ")
}

// scarceWindows écrit les fenêtres en rareté pour un tableau : « 5 h : 85 % », « 5 h : 85 % · 7 j : 90 % ».
func scarceWindows(c subpick.Scarcity) string {
	var parts []string
	if c.FiveHour {
		parts = append(parts, "5 h : "+percent(c.FiveRate))
	}
	if c.SevenDay {
		parts = append(parts, "7 j : "+percent(c.SevenRate))
	}
	return strings.Join(parts, " · ")
}

func subscriptionView(subs []store.Subscription, now time.Time) subView {
	if len(subs) == 0 {
		return subView{Label: "aucun abonnement", Class: "none", Title: "Les agents ne peuvent pas démarrer : ajoute un abonnement dans les réglages."}
	}
	var ex *store.Subscription // l'abonnement épuisé dont la reprise est la plus proche
	for i := range subs {
		if subpick.Exhausted(subs[i], now) && (ex == nil || subs[i].ExhaustedUntil < ex.ExhaustedUntil) {
			ex = &subs[i]
		}
	}
	switch {
	case ex != nil:
		return subView{Label: "⏳ " + ex.Name + " épuisé, reprise " + hour(ex.ExhaustedUntil), Class: "quota",
			Title: "« " + ex.Name + " » a atteint son quota : il reprend à cette heure. Les autres abonnements servent selon leurs poids."}
	case firstExpiry(subs, now, "expired") != nil:
		e := firstExpiry(subs, now, "expired")
		return subView{Label: "⛔ " + e.Name + " expiré", Class: "expired", Title: "Le token de « " + e.Name + " » a expiré le " + day(e.ExpiresOn) + " : remplace-le dans les réglages."}
	case firstExpiry(subs, now, "soon") != nil:
		e := firstExpiry(subs, now, "soon")
		return subView{Label: "⚠ " + e.Name + " expire bientôt", Class: "expiry", Title: "Le token de « " + e.Name + " » expire le " + day(e.ExpiresOn) + "."}
	}
	sc, w := firstScarce(subs, now), firstWarning(subs)
	switch {
	case sc != nil:
		// The scarce subscription sets the colour and the tooltip. The label names the warned one only when it is another.
		label := sc.Name + " : rareté"
		switch {
		case sc.QuotaStatus == "allowed_warning":
			label += " · bientôt à la limite"
		case w != nil:
			label += " · " + w.Name + " : bientôt à la limite"
		}
		title := scarceWindows(subpick.Scarce(*sc, now)) + " : les tokens restants vont d'abord aux projets de plus gros poids."
		if w != nil {
			title = sc.Name + " en rareté, " + title
		}
		return subView{Label: label, Class: "scarce", Title: title}
	case w != nil:
		return subView{Label: w.Name + " : bientôt à la limite", Class: "warn", Title: usageTitle(usageRows([]store.Subscription{*w}, now)[0])}
	}
	return subView{Class: "ok"}
}

// firstWarning returns the first subscription whose last reading is "allowed_warning", that is the oldest one.
func firstWarning(subs []store.Subscription) *store.Subscription {
	for i := range subs {
		if subs[i].QuotaStatus == "allowed_warning" {
			return &subs[i]
		}
	}
	return nil
}

// firstScarce renvoie le premier abonnement en rareté.
func firstScarce(subs []store.Subscription, now time.Time) *store.Subscription {
	for i := range subs {
		if subpick.Scarce(subs[i], now).Any() {
			return &subs[i]
		}
	}
	return nil
}

// firstExpiry renvoie le premier abonnement dans l'état d'expiration demandé, quel que soit son rang.
func firstExpiry(subs []store.Subscription, now time.Time, state string) *store.Subscription {
	for i := range subs {
		if got, _ := expiryOf(subs[i].ExpiresOn, now); got == state {
			return &subs[i]
		}
	}
	return nil
}
