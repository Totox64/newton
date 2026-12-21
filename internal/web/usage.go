package web

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"newton/internal/store"
)

// Les données d'usage viennent de deux sources, toutes deux faites par un navigateur :
//   - les actions (formulaires POST), relevées ici par track, côté serveur, qui connaît le résultat ;
//   - les ouvertures d'écran, de pièce et de PR, signalées par la page elle-même (balise POST /usage, voir beacon).
//
// Un appel sans navigateur (curl, script, agent) n'envoie pas « Sec-Fetch-Mode: navigate » et n'exécute aucun
// JavaScript : il est servi comme avant et ne laisse aucune ligne. Aucun texte saisi n'est lu ici : seuls le nom de
// la route, le statut de la réponse, des identifiants et des valeurs de listes fermées sont retenus.

var usageScreens = map[string]bool{
	store.ScreenATraiter: true, store.ScreenProjets: true, store.ScreenKanban: true,
	store.ScreenFiche: true, store.ScreenJournal: true, store.ScreenReglages: true,
}

var usageParts = map[string]bool{
	"spec": true, "design": true, "architecture": true, "developpement": true, "revue": true, "recette": true,
}

// journeyRe est le paramètre _u d'une action : parcours.rang.clics.écran. Rien d'autre n'est accepté.
var journeyRe = regexp.MustCompile(`^([0-9a-f]{8,32})\.([0-9]{1,6})\.([0-9]{1,6})\.([a-z_]+)$`)

// clientUsage est ce que la page dit d'elle-même : son parcours, le rang de l'action, ses clics, son écran.
type clientUsage struct {
	journey      string
	rank, clicks int
	screen       string
	known        bool
}

// parseClient lit le paramètre _u. Toute valeur hors règle donne « inconnu ».
func parseClient(v string) clientUsage {
	c := clientUsage{rank: store.UsageUnknown, clicks: store.UsageUnknown}
	m := journeyRe.FindStringSubmatch(v)
	if m == nil || !usageScreens[m[4]] {
		return c
	}
	c.journey, c.screen, c.known = m[1], m[4], true
	c.rank, _ = strconv.Atoi(m[2])
	c.clicks, _ = strconv.Atoi(m[3])
	return c
}

func fixedAction(name string) func(*http.Request) string {
	return func(*http.Request) string { return name }
}

// pauseAction nomme l'action du menu de la fiche : « on=0 » reprend, le reste met en pause.
func pauseAction(r *http.Request) string {
	if r.PostForm.Get("on") == "0" {
		return store.ActReprendre
	}
	return store.ActMettreEnPause
}

var createdRe = regexp.MustCompile(`^/(tickets|projets)/([0-9]+)(?:$|[/?#])`)

// track enrobe une route POST : après le handler, une ligne est envoyée à l'enregistreur si la requête vient d'un
// navigateur. Résultat : 2xx ou 3xx → acceptée, 404 → rien, autre code → refusée. Le handler s'exécute comme
// sans collecte, même si l'enregistrement échoue.
func (s *server) track(name func(*http.Request) string, screen string, h http.HandlerFunc) http.HandlerFunc {
	if s.d.Usage == nil {
		return h
	}
	return func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w}
		h(rec, r)
		if r.Header.Get("Sec-Fetch-Mode") != "navigate" || rec.status == http.StatusNotFound {
			return
		}
		u := store.Usage{Action: name(r), Screen: screen, Result: store.UsageAcceptee}
		if rec.status >= 400 {
			u.Result = store.UsageRefusee
		}
		c := parseClient(r.URL.Query().Get("_u"))
		u.Journey, u.Rank, u.Clicks = c.journey, c.rank, c.clicks
		if c.known {
			u.Screen = c.screen
		}
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		switch {
		case strings.HasPrefix(r.URL.Path, "/tickets/"):
			u.TicketID = id
		case strings.HasPrefix(r.URL.Path, "/projets/"):
			u.ProjectID = id
		}
		// Une création rend l'identifiant de ce qu'elle a créé dans l'adresse de redirection.
		if m := createdRe.FindStringSubmatch(rec.Header().Get("Location")); m != nil && u.Result == store.UsageAcceptee {
			n, _ := strconv.ParseInt(m[2], 10, 64)
			switch {
			case u.Action == store.ActCreerProjet && m[1] == "projets":
				u.ProjectID = n
			case u.Action == store.ActCreerTicket && m[1] == "tickets":
				u.TicketID = n
			}
		}
		s.recordUsage(u)
	}
}

// recordUsage envoie la ligne à l'enregistreur sans jamais laisser une panique gagner la requête.
func (s *server) recordUsage(u store.Usage) {
	defer func() {
		if v := recover(); v != nil {
			s.log.Warn("enregistrement des données d'usage impossible", "erreur", v)
		}
	}()
	s.d.Usage.Record(u)
}
