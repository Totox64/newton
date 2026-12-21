package web

import (
	"cmp"
	"slices"
	"time"

	"newton/internal/store"
	"newton/internal/workflow"
)

// chrome porte ce que toutes les pages affichent : le titre, une erreur éventuelle et la barre du haut.
type chrome struct {
	Title, Error string
	Active       string // onglet actif : "a-traiter", "projets", "reglages" ou rien
	Pending      int    // nombre de tickets qui attendent l'utilisateur
	Version      int64  // compteur de changements de la base au moment du rendu
	Path         string // adresse à relire pour mettre la page à jour
	Keep         bool   // la page porte un message ou une saisie à garder : la mise à jour n'y touche pas
	Sub          subView
	Alerts       []subAlert // abonnements dont le token expire bientôt ou a expiré
	Test         bool       // instance de test
	TempData     bool       // ses données sont temporaires
	Newer        string     // commit plus récent sur main, "" si à jour
}

// subView est l'état de l'abonnement montré dans la barre.
type subView struct{ Label, Class, Title string }

// pendingItem est un ticket qui attend quelque chose de l'utilisateur.
type pendingItem struct {
	Ticket  store.Ticket
	Project store.Project
	Kind    string // "question", "spec", "recette", "cifiles" ou "arrete"
}

// stepRank classe les étapes : la plus proche de la fin d'abord.
var stepRank = map[string]int{"backlog": 0, "specification": 1, "developpement": 2, "revue": 3, "recette": 4, "integration": 5, "termine": 6}

// pendingKind dit ce qu'un ticket attend de l'utilisateur, ou rien.
func pendingKind(t store.Ticket) string {
	switch {
	case t.Archived:
		return ""
	case t.State == "question":
		return "question"
	case t.State == "validation" && t.Step == "specification":
		return "spec"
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
	"question": "Question", "spec": "Spec à valider", "recette": "Recette à valider", "arrete": "Arrêté", "nocommit": "Arrêté",
	"cifiles": "Fichiers de CI modifiés",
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
	slices.SortStableFunc(items, func(a, b pendingItem) int {
		if d := stepRank[b.Ticket.Step] - stepRank[a.Ticket.Step]; d != 0 {
			return d
		}
		return cmp.Compare(a.Ticket.ID, b.Ticket.ID)
	})
	return items, nil
}

// frame prépare la barre du haut d'une page et rend aussi la liste de ce qui attend l'utilisateur.
func (s *server) frame(title, active, errMsg string) (chrome, []pendingItem, error) {
	c := chrome{Title: title, Error: errMsg, Active: active, Keep: errMsg != "", Test: s.d.Test, TempData: s.d.TempData}
	if s.d.Update != nil {
		c.Newer = s.d.Update()
	}
	// Lue avant le reste : au pire la page se rafraîchit une fois de trop, jamais une fois de moins.
	version, err := s.changes()
	if err != nil {
		return c, nil, err
	}
	c.Version = version
	items, err := s.pending()
	if err != nil {
		return c, nil, err
	}
	subs, err := s.d.Store.Subscriptions()
	if err != nil {
		return c, nil, err
	}
	c.Pending = len(items)
	c.Sub = subscriptionView(subs, time.Now())
	c.Alerts = expiryAlerts(subs, time.Now())
	return c, items, nil
}

// quotaUntil renvoie l'instant de reprise si le quota est atteint, sinon zéro.
func quotaUntil(subs []store.Subscription, now time.Time) int64 {
	if len(subs) > 0 && subs[0].ExhaustedUntil > now.Unix() {
		return subs[0].ExhaustedUntil
	}
	return 0
}

func subscriptionView(subs []store.Subscription, now time.Time) subView {
	if len(subs) == 0 {
		return subView{Label: "aucun abonnement", Class: "none", Title: "Les agents ne peuvent pas démarrer : ajoute un abonnement dans les réglages."}
	}
	sub := subs[0]
	usage := "5 heures : " + percent(sub.FiveHourUtil) + " · 7 jours : " + percent(sub.SevenDayUtil)
	switch {
	case quotaUntil(subs, now) != 0:
		return subView{Label: "⏳ quota, reprise " + hour(sub.ExhaustedUntil), Class: "quota", Title: "Quota atteint : les agents reprennent seuls à cette heure."}
	case firstExpiry(subs, now, "expired") != nil:
		e := firstExpiry(subs, now, "expired")
		return subView{Label: "⛔ " + e.Name + " expiré", Class: "expired", Title: "Le token de « " + e.Name + " » a expiré le " + day(e.ExpiresOn) + " : remplace-le dans les réglages."}
	case firstExpiry(subs, now, "soon") != nil:
		e := firstExpiry(subs, now, "soon")
		return subView{Label: "⚠ " + e.Name + " expire bientôt", Class: "expiry", Title: "Le token de « " + e.Name + " » expire le " + day(e.ExpiresOn) + "."}
	case sub.QuotaStatus == "allowed_warning":
		return subView{Label: "bientôt à la limite", Class: "warn", Title: usage}
	}
	return subView{Label: sub.Name, Class: "ok", Title: usage}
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
