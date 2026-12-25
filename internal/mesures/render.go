package mesures

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Count est un nombre d'occurrences pour un nom.
type Count struct {
	Nom string `json:"nom"`
	N   int64  `json:"n"`
}

// EventLine est un événement du journal technique. Aucun message : il peut recopier un texte saisi.
type EventLine struct {
	Date       string `json:"date"`
	Type       string `json:"type"`
	Projet     *int64 `json:"projet"`
	Ticket     *int64 `json:"ticket"`
	Execution  *int64 `json:"execution"`
	Abonnement *int64 `json:"abonnement"`
}

// RunLine est une exécution. Ni cause d'échec ni identifiant de session.
type RunLine struct {
	ID            int64   `json:"id"`
	Date          string  `json:"date"`
	Projet        int64   `json:"projet"`
	Ticket        *int64  `json:"ticket"`
	Agent         string  `json:"agent"`
	Modele        string  `json:"modele"`
	Etat          string  `json:"etat"`
	Verdict       string  `json:"verdict,omitempty"`
	DureeMS       int64   `json:"duree_ms"`
	Entree        int64   `json:"entree"`
	Sortie        int64   `json:"sortie"`
	CacheLu       int64   `json:"cache_lu"`
	CacheCree     int64   `json:"cache_cree"`
	CoutUSD       float64 `json:"cout_usd"`
	CoutMinimum   bool    `json:"cout_minimum,omitempty"` // CoutUSD misses the end of the run
	CoutInconnu   bool    `json:"-"`                      // written "cout_usd": null
	ArretsPlafond int     `json:"arrets_plafond"`
	Questions     int     `json:"questions"`
	Cause         string  `json:"cause"`
	Motif         string  `json:"motif"`
}

// MarshalJSON writes an unknown cost as null.
func (l RunLine) MarshalJSON() ([]byte, error) {
	type plain RunLine
	if !l.CoutInconnu {
		return json.Marshal(plain(l))
	}
	return json.Marshal(struct {
		plain
		CoutUSD *float64 `json:"cout_usd"`
	}{plain: plain(l)})
}

// CommandLine est la mesure d'une commande, sans son texte. null : inconnu.
type CommandLine struct {
	Execution     int64  `json:"execution"`
	Date          string `json:"date"`
	Projet        int64  `json:"projet"`
	DureeMS       int64  `json:"duree_ms"`
	PicRAMOctets  *int64 `json:"pic_ram_octets"`
	CPUMS         *int64 `json:"cpu_ms"`
	ArretsPlafond *int   `json:"arrets_plafond"`
	AttenteMS     *int64 `json:"attente_ms"`
	Poids         *int   `json:"poids"`
	// Origine du poids : appris, estimé, départ, ou aucune (commande non pesée).
	Origine *string `json:"origine"`
}

// UsageLine résume les actions d'un écran (Action vide) ou d'une action d'un écran.
type UsageLine struct {
	Ecran         string   `json:"ecran"`
	Action        string   `json:"action,omitempty"`
	N             int64    `json:"n"`
	Refusees      int64    `json:"refusees"`
	PartRefusees  float64  `json:"part_refusees"`
	ClicsMoyen    *float64 `json:"clics_moyen"`
	ClicsInconnus int64    `json:"clics_inconnus"`
	// Screen clicks: since the last screen opening.
	ClicsEcranMoyen    *float64 `json:"clics_ecran_moyen"`
	ClicsEcranInconnus int64    `json:"clics_ecran_inconnus"`
}

// TokenGroup regroupe des exécutions : tokens, part de cache, retours vers le Développeur par origine, relances.
type TokenGroup struct {
	Cle        string   `json:"cle"`
	Executions int64    `json:"executions"`
	Entree     int64    `json:"entree"`
	Sortie     int64    `json:"sortie"`
	CacheLu    int64    `json:"cache_lu"`
	CacheCree  int64    `json:"cache_cree"`
	PartCache  *float64 `json:"part_cache"`
	CoutUSD    float64  `json:"cout_usd"`
	// Runs whose cost is unknown or only a minimum: CoutUSD is then a lower bound.
	CoutsIncomplets int64            `json:"couts_incomplets,omitempty"`
	CoutInconnu     bool             `json:"-"` // no run has a known cost: written "cout_usd": null
	Retours         int64            `json:"retours"`
	ParOrigine      map[string]int64 `json:"retours_par_origine"`
	Relances        int64            `json:"relances"`
	unknownCosts    int64
}

// MarshalJSON writes an unknown cost as null.
func (g TokenGroup) MarshalJSON() ([]byte, error) {
	type plain TokenGroup
	if !g.CoutInconnu {
		return json.Marshal(plain(g))
	}
	return json.Marshal(struct {
		plain
		CoutUSD *float64 `json:"cout_usd"`
	}{plain: plain(g)})
}

// Report est le résultat d'une vue : ce que la commande rend, en texte ou en JSON.
type Report struct {
	Vue           string      `json:"vue"`
	Depuis        string      `json:"depuis"`
	JusquA        string      `json:"jusqu_a"`
	Projet        *int64      `json:"projet,omitempty"`
	Agent         string      `json:"agent,omitempty"`
	Par           string      `json:"par,omitempty"`
	Vide          bool        `json:"vide"`
	Comptes       []Count     `json:"comptes,omitempty"`
	Ecrans        []UsageLine `json:"ecrans,omitempty"`
	Total         int         `json:"total"`  // lignes de détail sur la période
	Omises        int         `json:"omises"` // lignes de détail non rendues (limite)
	Tronque       bool        `json:"tronque"`
	ClicsInconnus int64       `json:"clics_inconnus,omitempty"` // usage : lignes écartées de la moyenne
	// Usage view only (nil elsewhere): rows left out of the screen clicks average; a pointer so that zero shows.
	ClicsEcranInconnus *int64 `json:"clics_ecran_inconnus,omitempty"`

	Evenements []EventLine   `json:"evenements,omitempty"`
	Executions []RunLine     `json:"executions,omitempty"`
	Commandes  []CommandLine `json:"commandes,omitempty"`
	Usage      []UsageLine   `json:"usage,omitempty"`
	Groupes    []TokenGroup  `json:"groupes,omitempty"`
	Totaux     *TokenGroup   `json:"totaux,omitempty"`
}

func fmtTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func idp(id int64) *int64 {
	if id == 0 {
		return nil
	}
	return &id
}

// JSON rend le rapport en une seule ligne.
func (r Report) JSON() string {
	b, err := json.Marshal(r)
	if err != nil {
		return `{"erreur":"mise en forme impossible"}`
	}
	return string(b)
}

func unk[T any](p *T) string {
	if p == nil {
		return "inconnu"
	}
	return fmt.Sprint(*p)
}

func num(p *int64) string {
	if p == nil {
		return "-"
	}
	return fmt.Sprint(*p)
}

func pct(p *float64) string {
	if p == nil {
		return "-"
	}
	return fmt.Sprintf("%.1f %%", *p*100)
}

// Text rend le rapport en texte pour un agent : une ligne par fait, sans mise en page.
func (r Report) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "vue %s, période du %s au %s (fin exclue)", r.Vue, r.Depuis, r.JusquA)
	if r.Projet != nil {
		fmt.Fprintf(&b, ", projet %d", *r.Projet)
	}
	if r.Agent != "" {
		fmt.Fprintf(&b, ", agent %s", r.Agent)
	}
	if r.Par != "" {
		fmt.Fprintf(&b, ", par %s", r.Par)
	}
	b.WriteString("\n")
	if r.Vide {
		b.WriteString("aucune donnée sur la période\n")
		return b.String()
	}
	if len(r.Comptes) > 0 {
		title := map[string]string{ViewJournal: "événements par type", ViewExecutions: "exécutions par état"}[r.Vue]
		b.WriteString(title + " :")
		for _, c := range r.Comptes {
			fmt.Fprintf(&b, " %s=%d", c.Nom, c.N)
		}
		b.WriteString("\n")
	}
	if len(r.Ecrans) > 0 {
		b.WriteString("par écran :\n")
		for _, u := range r.Ecrans {
			b.WriteString("  " + usageText(u) + "\n")
		}
	}
	if r.ClicsInconnus > 0 {
		fmt.Fprintf(&b, "clics inconnus (écartés de la moyenne) : %d\n", r.ClicsInconnus)
	}
	if r.ClicsEcranInconnus != nil {
		fmt.Fprintf(&b, "clics_ecran_inconnus (écartés de la moyenne sur l'écran) : %d\n", *r.ClicsEcranInconnus)
	}
	if r.Totaux != nil {
		b.WriteString("total : " + groupText(*r.Totaux) + "\n")
	}
	for _, e := range r.Evenements {
		fmt.Fprintf(&b, "%s %s projet=%s ticket=%s execution=%s abonnement=%s\n", e.Date, e.Type, num(e.Projet), num(e.Ticket), num(e.Execution), num(e.Abonnement))
	}
	for _, x := range r.Executions {
		fmt.Fprintf(&b, "execution %d %s projet=%d ticket=%s %s %s %s", x.ID, x.Date, x.Projet, num(x.Ticket), x.Agent, x.Modele, x.Etat)
		if x.Verdict != "" {
			fmt.Fprintf(&b, " verdict=%s", x.Verdict)
		}
		cost := fmt.Sprintf("%g", x.CoutUSD)
		switch {
		case x.CoutInconnu:
			cost = "inconnu"
		case x.CoutMinimum:
			cost += " cout_minimum=oui"
		}
		fmt.Fprintf(&b, " duree_ms=%d entree=%d sortie=%d cache_lu=%d cache_cree=%d cout_usd=%s arrets_plafond=%d questions=%d cause=%s motif=%s\n",
			x.DureeMS, x.Entree, x.Sortie, x.CacheLu, x.CacheCree, cost, x.ArretsPlafond, x.Questions, x.Cause, x.Motif)
	}
	for _, c := range r.Commandes {
		fmt.Fprintf(&b, "commande execution=%d %s projet=%d duree_ms=%d pic_ram_octets=%s cpu_ms=%s arrets_plafond=%s attente_ms=%s poids=%s origine=%s\n",
			c.Execution, c.Date, c.Projet, c.DureeMS, unk(c.PicRAMOctets), unk(c.CPUMS), unk(c.ArretsPlafond), unk(c.AttenteMS), unk(c.Poids), unk(c.Origine))
	}
	for _, u := range r.Usage {
		b.WriteString(usageText(u) + "\n")
	}
	for _, g := range r.Groupes {
		b.WriteString(g.Cle + " : " + groupText(g) + "\n")
	}
	if r.Tronque {
		fmt.Fprintf(&b, "… %d lignes de détail sur %d, %d omises (--limite pour en voir plus)\n", r.Total-r.Omises, r.Total, r.Omises)
	}
	return b.String()
}

func usageText(u UsageLine) string {
	name := u.Ecran
	if u.Action != "" {
		name += "/" + u.Action
	}
	return fmt.Sprintf("%s n=%d refusees=%d (%.1f %%) clics_moyen=%s clics_inconnus=%d clics_ecran_moyen=%s clics_ecran_inconnus=%d",
		name, u.N, u.Refusees, u.PartRefusees*100, average(u.ClicsMoyen), u.ClicsInconnus, average(u.ClicsEcranMoyen), u.ClicsEcranInconnus)
}

func average(p *float64) string {
	if p == nil {
		return "-"
	}
	return fmt.Sprintf("%.2f", *p)
}

func groupText(g TokenGroup) string {
	cost := fmt.Sprintf("%.4f", g.CoutUSD)
	if g.CoutInconnu {
		cost = "inconnu"
	}
	if g.CoutsIncomplets > 0 {
		cost += fmt.Sprintf(" couts_incomplets=%d", g.CoutsIncomplets)
	}
	s := fmt.Sprintf("executions=%d entree=%d sortie=%d cache_lu=%d cache_cree=%d part_cache=%s cout_usd=%s retours=%d", g.Executions, g.Entree, g.Sortie, g.CacheLu, g.CacheCree, pct(g.PartCache), cost, g.Retours)
	if len(g.ParOrigine) > 0 {
		keys := make([]string, 0, len(g.ParOrigine))
		for k := range g.ParOrigine {
			keys = append(keys, k)
		}
		sortStrings(keys)
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = fmt.Sprintf("%s=%d", k, g.ParOrigine[k])
		}
		s += " (" + strings.Join(parts, " ") + ")"
	}
	return s + fmt.Sprintf(" relances=%d", g.Relances)
}
