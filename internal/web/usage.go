package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"newton/internal/store"
)

// Les données d'usage viennent de deux sources, toutes deux faites par un navigateur :
//   - actions (POST forms and the fetch calls of newton.js, see fromInterface), recorded here by track, on the server
//     side, which knows the result;
//   - les ouvertures d'écran, de pièce et de PR, signalées par la page elle-même (balise POST /usage, voir beacon).
//
// Un appel sans navigateur (curl, script, agent) n'envoie pas « Sec-Fetch-Mode: navigate » et n'exécute aucun
// JavaScript : il est servi comme avant et ne laisse aucune ligne. Aucun texte saisi n'est lu ici : seuls le nom de
// la route, le statut de la réponse, des identifiants et des valeurs de listes fermées sont retenus.

var usageScreens = map[string]bool{
	store.ScreenATraiter: true, store.ScreenProjets: true, store.ScreenKanban: true,
	store.ScreenFiche: true, store.ScreenJournal: true, store.ScreenReglages: true, store.ScreenMesures: true,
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

// pauseAction names the sheet's pause action: "on=0" (the pause box) resumes, anything else (the menu) pauses.
func pauseAction(r *http.Request) string {
	if r.PostForm.Get("on") == "0" {
		return store.ActReprendre
	}
	return store.ActMettreEnPause
}

var createdProjectRe = regexp.MustCompile(`^/projets/([0-9]+)(?:$|[/?#])`)

// fromInterface tells whether a browser sent the action: a form submission (navigation), or a fetch of newton.js
// (same origin and declared by X-Newton-Direct).
func fromInterface(r *http.Request) bool {
	return r.Header.Get("Sec-Fetch-Mode") == "navigate" ||
		(r.Header.Get("Sec-Fetch-Site") == "same-origin" && r.Header.Get("X-Newton-Direct") == "1")
}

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
		if !fromInterface(r) || rec.status == http.StatusNotFound {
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
		// A batch of defects counts as one creation per ticket, or as a single refused one when it created none.
		if u.Action == store.ActCreerTicket && u.Result == store.UsageAcceptee {
			if n, batch := createdByBatch(rec.Header().Get("Location")); batch {
				s.recordBatch(u, n)
				return
			}
		}
		// A creation names what it created in the address it redirects to: a new project by its path, a new ticket
		// by the board that confirms it. A ticket created from a defect goes back to the sheet or the inbox it was asked
		// on, which name none or the ticket of the defect: the line keeps that ticket.
		if to := rec.Header().Get("Location"); u.Result == store.UsageAcceptee {
			switch u.Action {
			case store.ActCreerProjet:
				if m := createdProjectRe.FindStringSubmatch(to); m != nil {
					u.ProjectID, _ = strconv.ParseInt(m[1], 10, 64)
				}
			case store.ActCreerTicket:
				if dest, err := url.Parse(to); err == nil {
					if n, err := strconv.ParseInt(dest.Query().Get("ticket"), 10, 64); err == nil {
						u.TicketID = n
					}
				}
			}
		}
		s.recordUsage(u)
	}
}

// createdByBatch reads, in the address a batch of defects redirects to, how many tickets it created.
func createdByBatch(location string) (created int, batch bool) {
	dest, err := url.Parse(location)
	if err != nil || !dest.Query().Has("lot") {
		return 0, false
	}
	for _, entry := range strings.Split(dest.Query().Get("lot"), ".") {
		if strings.HasSuffix(entry, "-"+lotCreated) {
			created++
		}
	}
	return created, true
}

// recordBatch records the n creations of a batch sent as u. Only the first line holds the journey, the rank and the
// clicks: the others have them unknown, since repeating the clicks would distort the averages.
func (s *server) recordBatch(u store.Usage, n int) {
	if n == 0 {
		u.Result = store.UsageRefusee
		s.recordUsage(u)
		return
	}
	for range n {
		s.recordUsage(u)
		u.Journey, u.Rank, u.Clicks = "", store.UsageUnknown, store.UsageUnknown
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

// openings sont les actions que la page signale elle-même : une ouverture ne change rien côté serveur.
var openings = map[string]bool{store.ActOuvrirEcran: true, store.ActOuvrirPiece: true, store.ActOuvrirPR: true}

// projectScreens sont les écrans d'un projet : les ouvrir, c'est le consulter.
var projectScreens = map[string]bool{store.ScreenKanban: true, store.ScreenFiche: true, store.ScreenJournal: true}

var idRe = regexp.MustCompile(`^[0-9]{1,15}$`)

// maxBeacon est la taille maximale du corps d'une balise : quelques champs courts.
const maxBeacon = 1024

// usageBeacon reçoit la balise qu'envoie newton.js à l'ouverture d'un écran, d'une pièce ou d'une PR.
// Seules sont lues des valeurs de listes fermées et des nombres ; une balise qui sort de ces règles est ignorée.
// Seul un navigateur envoie « Sec-Fetch-Site » : un appel de curl, d'un script ou d'un agent ne laisse rien.
// La réponse est toujours vide (204) : la page n'attend rien.
func (s *server) usageBeacon(w http.ResponseWriter, r *http.Request) {
	defer w.WriteHeader(http.StatusNoContent)
	if s.d.Usage == nil || r.Header.Get("Sec-Fetch-Site") != "same-origin" {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBeacon)
	if r.ParseForm() != nil {
		return
	}
	action := r.PostForm.Get("a")
	c := parseClient(r.PostForm.Get("u"))
	part := r.PostForm.Get("part")
	if !openings[action] || !c.known || (part != "" && !usageParts[part]) {
		return
	}
	u := store.Usage{Action: action, Screen: c.screen, Part: part, Result: store.UsageAcceptee, Journey: c.journey, Rank: c.rank, Clicks: c.clicks}
	for field, dst := range map[string]*int64{"project": &u.ProjectID, "ticket": &u.TicketID} {
		if v := r.PostForm.Get(field); v != "" {
			if !idRe.MatchString(v) {
				return
			}
			*dst, _ = strconv.ParseInt(v, 10, 64)
		}
	}
	// Le retour arrière du navigateur peut réafficher un écran sans aucun GET : la balise le signale aussi.
	if action == store.ActOuvrirEcran && projectScreens[c.screen] && u.ProjectID != 0 {
		s.noteProject(u.ProjectID)
	}
	s.recordUsage(u)
}
