package mesures

import (
	"cmp"
	"errors"
	"sort"
	"strconv"
	"time"

	"newton/internal/store"
	"newton/internal/workflow"
)

func sortStrings(s []string) { sort.Strings(s) }

// Caller est l'exécution qui appelle : le projet qu'elle travaille.
type Caller struct{ ProjectID int64 }

// Codes de retour de la commande.
const (
	CodeOK     = 0
	CodeError  = 1
	CodeUsage  = 2
	CodeNoNews = 3 // Newton injoignable ou appel refusé
)

const (
	noRun   = "hors exécution"
	noStage = "hors étape"
)

// Answer analyse les arguments, lit la base (SELECT seuls) et rend la sortie, le message d'erreur et le code.
// Une erreur ne rend jamais de donnée. Rien n'est écrit : ni journal, ni usage.
func Answer(st *store.Store, args []string, c Caller, now time.Time) (out, errMsg string, code int) {
	q, err := Parse(args, now)
	if err != nil {
		msg := "newton mesures : " + err.Error()
		if isView(err) {
			msg += "\n" + Usage
		}
		return "", msg, CodeUsage
	}
	if q.Help {
		return Usage + "\n", "", CodeOK
	}
	pid := q.ProjectID
	if q.Current {
		pid = c.ProjectID
	}
	if pid != 0 {
		ok, err := st.MesuresProjectExists(pid)
		if err != nil {
			return "", "newton mesures : lecture impossible", CodeError
		}
		if !ok {
			return "", "newton mesures : le projet " + strconv.FormatInt(pid, 10) + " n'existe pas", CodeUsage
		}
	}
	f := store.MesuresFilter{From: q.From, To: q.To, ProjectID: pid, Agent: q.Agent, Limit: q.Limit}
	r := Report{Vue: q.View, Depuis: fmtTime(q.From), JusquA: fmtTime(q.To), Agent: q.Agent, Par: q.By, Projet: idp(pid)}
	if err := fill(st, &r, f, q); err != nil {
		return "", "newton mesures : lecture impossible", CodeError
	}
	r.Omises = r.Total - detailCount(r)
	if r.Omises < 0 {
		r.Omises = 0
	}
	r.Tronque = r.Omises > 0
	if q.JSON {
		return r.JSON() + "\n", "", CodeOK
	}
	return r.Text(), "", CodeOK
}

func isView(err error) bool { return errors.Is(err, ErrView) }

func detailCount(r Report) int {
	return len(r.Evenements) + len(r.Executions) + len(r.Commandes) + len(r.Usage) + len(r.Groupes)
}

func counts(in []store.MesuresCount) []Count {
	out := make([]Count, len(in))
	for i, c := range in {
		out[i] = Count{Nom: c.Name, N: c.N}
	}
	return out
}

func usageLine(u store.UsageStat) UsageLine {
	l := UsageLine{Ecran: u.Screen, Action: u.Action, N: u.N, Refusees: u.Refused, ClicsMoyen: u.ClicksAvg, ClicsInconnus: u.ClicksUnknown,
		ClicsEcranMoyen: u.ScreenClicksAvg, ClicsEcranInconnus: u.ScreenClicksUnknown}
	if u.N > 0 {
		l.PartRefusees = float64(u.Refused) / float64(u.N)
	}
	return l
}

func fill(st *store.Store, r *Report, f store.MesuresFilter, q Query) error {
	switch q.View {
	case ViewJournal:
		cs, rows, total, err := st.MesuresEvents(f)
		if err != nil {
			return err
		}
		r.Comptes, r.Total, r.Vide = counts(cs), total, total == 0
		for _, e := range rows {
			r.Evenements = append(r.Evenements, EventLine{Date: fmtTime(e.At), Type: e.Kind, Projet: idp(e.ProjectID), Ticket: idp(e.TicketID),
				Execution: idp(e.RunID), Abonnement: idp(e.SubscriptionID)})
		}
	case ViewExecutions:
		cs, rows, total, err := st.MesuresRuns(f)
		if err != nil {
			return err
		}
		r.Comptes, r.Total, r.Vide = counts(cs), total, total == 0
		for _, x := range rows {
			r.Executions = append(r.Executions, RunLine{ID: x.ID, Date: fmtTime(x.StartedAt), Projet: x.ProjectID, Ticket: idp(x.TicketID), Agent: x.Agent,
				Modele: x.Model, Etat: x.Status, Verdict: x.Verdict, DureeMS: x.DurationMS, Entree: x.InputTokens, Sortie: x.OutputTokens,
				CacheLu: x.CacheReadTokens, CacheCree: x.CacheCreationTokens, CoutUSD: x.CostUSD,
				CoutMinimum: x.CostKind == store.CostMinimum, CoutInconnu: x.CostKind == store.CostUnknown, ArretsPlafond: x.OOMKills, Questions: x.Questions, Cause: x.Cause, Motif: x.Motive})
		}
	case ViewCommandes:
		rows, total, err := st.MesuresCommands(f)
		if err != nil {
			return err
		}
		r.Total, r.Vide = total, total == 0
		for _, m := range rows {
			r.Commandes = append(r.Commandes, CommandLine{Execution: m.RunID, Date: m.StartedAt.UTC().Format(time.RFC3339Nano), Projet: m.ProjectID, DureeMS: m.DurationMS,
				PicRAMOctets: m.PeakBytes, CPUMS: m.CPUMS, ArretsPlafond: m.OOMKills, AttenteMS: m.WaitMS, Poids: m.Weight, Origine: m.Origin})
		}
	case ViewUsage:
		screens, rows, total, err := st.MesuresUsage(f)
		if err != nil {
			return err
		}
		r.Total, r.Vide = total, total == 0
		var screenUnknown int64
		r.ClicsEcranInconnus = &screenUnknown
		for _, u := range screens {
			screenUnknown += u.ScreenClicksUnknown
			r.Ecrans = append(r.Ecrans, usageLine(u))
			r.ClicsInconnus += u.ClicksUnknown
		}
		for _, u := range rows {
			r.Usage = append(r.Usage, usageLine(u))
		}
	case ViewTokens:
		return fillTokens(st, r, f, q)
	}
	return nil
}

// groupKey rend la clé de regroupement d'une ligne de la vue tokens.
func groupKey(by, agent, model string, project int64) string {
	switch by {
	case ByProjet:
		return strconv.FormatInt(project, 10)
	case ByModele:
		if model == "" {
			return noRun
		}
		return model
	case ByEtape:
		switch agent {
		case "":
			return noRun
		case "eclaireur", "auditeur":
			return noStage
		}
		if p := workflow.PartOf(agent); p != "" {
			return p
		}
		return noStage
	}
	if agent == "" {
		return noRun
	}
	return agent
}

// tokenEntry is a set of runs or a count of returns, with the group it goes to.
type tokenEntry struct {
	key  string
	runs store.TokenRow
}

type returnEntry struct {
	key, origin string
	n           int64
}

// tokenEntries reads the runs and the returns of the period, each with its key for the grouping by.
func tokenEntries(st *store.Store, f store.MesuresFilter, by string) (runs []tokenEntry, rets []returnEntry, err error) {
	if by == ByCause || by == ByMotif {
		return launchEntries(st, f, by)
	}
	rows, err := st.MesuresTokenRows(f)
	if err != nil {
		return nil, nil, err
	}
	returns, err := st.MesuresReturns(f)
	if err != nil {
		return nil, nil, err
	}
	for _, x := range rows {
		runs = append(runs, tokenEntry{groupKey(by, x.Agent, x.Model, x.ProjectID), x})
	}
	for _, x := range returns {
		rets = append(rets, returnEntry{groupKey(by, x.Agent, x.Model, x.ProjectID), x.Origin, x.N})
	}
	return runs, rets, nil
}

// launchEntries is tokenEntries by cause or by motive. By cause, a return goes to the group of its origin, which names
// the cycle it opens, even without a run; everything else follows the run it is attached to.
func launchEntries(st *store.Store, f store.MesuresFilter, by string) (runs []tokenEntry, rets []returnEntry, err error) {
	rows, err := st.MesuresLaunchRows(f)
	if err != nil {
		return nil, nil, err
	}
	returns, err := st.MesuresLaunchReturns(f)
	if err != nil {
		return nil, nil, err
	}
	pick := func(cause, motive string) string {
		if by == ByMotif {
			return motive
		}
		return cause
	}
	for _, x := range rows {
		runs = append(runs, tokenEntry{pick(x.Cause, x.Motive), x.TokenRow})
	}
	for _, x := range returns {
		key := cmp.Or(pick(x.Cause, x.Motive), noRun)
		if by == ByCause && x.Origin != "relance" {
			key = x.Origin
		}
		rets = append(rets, returnEntry{key, x.Origin, x.N})
	}
	return runs, rets, nil
}

func fillTokens(st *store.Store, r *Report, f store.MesuresFilter, q Query) error {
	runs, rets, err := tokenEntries(st, f, q.By)
	if err != nil {
		return err
	}
	groups := map[string]*TokenGroup{}
	get := func(k string) *TokenGroup {
		g := groups[k]
		if g == nil {
			g = &TokenGroup{Cle: k, ParOrigine: map[string]int64{}}
			groups[k] = g
		}
		return g
	}
	total := &TokenGroup{Cle: "total", ParOrigine: map[string]int64{}}
	for _, e := range runs {
		x := e.runs
		for _, g := range []*TokenGroup{get(e.key), total} {
			g.Executions += x.Runs
			g.Entree += x.InputTokens
			g.Sortie += x.OutputTokens
			g.CacheLu += x.CacheReadTokens
			g.CacheCree += x.CacheCreate
			g.CoutUSD += x.CostUSD
			g.CoutsIncomplets += x.CostsUnknown + x.CostsMinimum
			g.unknownCosts += x.CostsUnknown
		}
	}
	for _, x := range rets {
		for _, g := range []*TokenGroup{get(x.key), total} {
			if x.origin == "relance" {
				g.Relances += x.n
				continue
			}
			g.Retours += x.n
			g.ParOrigine[x.origin] += x.n
		}
	}
	for _, g := range groups {
		finish(g)
		r.Groupes = append(r.Groupes, *g)
	}
	finish(total)
	sort.Slice(r.Groupes, func(i, j int) bool {
		a, b := r.Groupes[i], r.Groupes[j]
		if q.By == ByProjet {
			ai, _ := strconv.Atoi(a.Cle)
			bi, _ := strconv.Atoi(b.Cle)
			return ai < bi
		}
		return a.Cle < b.Cle
	})
	r.Total = len(r.Groupes)
	r.Vide = len(r.Groupes) == 0
	if r.Total > f.Limit {
		r.Groupes = r.Groupes[:f.Limit]
	}
	if !r.Vide {
		r.Totaux = total
	}
	return nil
}

// finish calcule la part de cache : cache lu sur l'ensemble des tokens d'entrée (entrée + cache lu + cache créé).
// It also tells whether the group's cost is altogether unknown.
func finish(g *TokenGroup) {
	g.CoutInconnu = g.Executions > 0 && g.unknownCosts == g.Executions
	if all := g.Entree + g.CacheLu + g.CacheCree; all > 0 {
		v := float64(g.CacheLu) / float64(all)
		g.PartCache = &v
	}
}
