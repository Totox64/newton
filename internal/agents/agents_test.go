package agents_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"newton/internal/agents"
)

func TestDefaultModel(t *testing.T) {
	cases := []struct{ agent, kind, want string }{
		{"analyste", "feature", "fable"}, {"analyste", "bug", "opus"},
		{"architecte", "feature", "opus"}, {"relecteur", "bug", "opus"}, {"auditeur", "feature", "opus"},
		{"designer", "feature", "opus"}, {"designer", "bug", "opus"}, {"developpeur", "bug", "sonnet"}, {"testeur", "feature", "sonnet"},
		{"eclaireur", "feature", "haiku"},
	}
	for _, c := range cases {
		if got := agents.DefaultModel(c.agent, c.kind); got != c.want {
			t.Errorf("%s/%s: %s", c.agent, c.kind, got)
		}
	}
}

func TestDefaultModelNeverBreaksFableRule(t *testing.T) {
	for _, a := range []string{"analyste", "designer", "architecte", "developpeur", "relecteur", "testeur", "eclaireur", "auditeur"} {
		for _, k := range []string{"feature", "bug"} {
			if err := agents.CheckModel(a, agents.DefaultModel(a, k)); err != nil {
				t.Errorf("%s/%s: %v", a, k, err)
			}
		}
	}
}

func TestFableOnlyForAnalyste(t *testing.T) {
	if err := agents.CheckModel("analyste", "fable"); err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"designer", "architecte", "developpeur", "relecteur", "testeur", "eclaireur", "auditeur"} {
		if err := agents.CheckModel(a, "fable"); !errors.Is(err, agents.ErrFableReserved) {
			t.Errorf("%s: %v", a, err)
		}
		if err := agents.CheckModel(a, "opus"); err != nil {
			t.Errorf("%s: %v", a, err)
		}
	}
}

func TestGetAnalyste(t *testing.T) {
	d, err := agents.Get("analyste")
	if err != nil {
		t.Fatal(err)
	}
	if d.Name != "analyste" || d.Part != "spec" || !slices.Equal(d.Tools, []string{"Read", "Glob", "Grep", "Bash"}) {
		t.Fatalf("%+v", d)
	}
	for _, s := range []string{"Critères d'acceptation", "Hors périmètre", "pose une question", "Interdit de modifier ou supprimer un test"} {
		if !strings.Contains(d.Prompt, s) {
			t.Errorf("consigne absente : %s", s)
		}
	}
	if strings.Contains(d.Prompt, "tools:") {
		t.Error("l'en-tête ne doit pas faire partie des consignes")
	}
	for _, name := range []string{"inconnu", "_commun", "../analyste", ""} {
		if _, err := agents.Get(name); !errors.Is(err, agents.ErrUnknownAgent) {
			t.Errorf("%q: %v", name, err)
		}
	}
}

func TestSixAgents(t *testing.T) {
	want := map[string]struct {
		part  string
		tools []string
		must  []string
	}{
		"analyste": {"spec", []string{"Read", "Glob", "Grep", "Bash"}, []string{"Critères d'acceptation", "Hors périmètre", "Ne tranche pas"}},
		"designer": {"design", []string{"Read", "Glob", "Grep", "Bash", "Write", "Edit", "Artifact"}, []string{"maquette", "composants", "dossier des pièces",
			"puis publie ce fichier avec l'outil Artifact", "Le fichier local reste en place", "Ne mets jamais l'URL claude.ai dans ta partie",
			"cite son nom de fichier", "Si la publication échoue"}},
		"architecte":  {"architecture", []string{"Read", "Glob", "Grep", "Bash"}, []string{"la plus simple", "Étapes", "Fichiers", "`steps`", "de 1 à N sans trou", "entière et renumérotée"}},
		"developpeur": {"developpement", []string{"Read", "Glob", "Grep", "Bash", "Write", "Edit"}, []string{"TDD", "Un commit par étape", "test qui le reproduit", "lint"}},
		"relecteur":   {"revue", []string{"Read", "Glob", "Grep", "Bash"}, []string{"bloquante", "verdict", "testent vraiment"}},
		"testeur":     {"recette", []string{"Read", "Glob", "Grep", "Bash", "Write"}, []string{"google-chrome --headless=new --screenshot=", "capture", "Ne corrige jamais", "verdict"}},
	}
	if !slices.Equal(agents.Names(), []string{"analyste", "designer", "architecte", "developpeur", "relecteur", "testeur"}) {
		t.Fatal(agents.Names())
	}
	for name, w := range want {
		d, err := agents.Get(name)
		if err != nil {
			t.Fatal(name, err)
		}
		if d.Name != name || d.Part != w.part || !slices.Equal(d.Tools, w.tools) {
			t.Errorf("%s: %+v", name, d)
		}
		for _, s := range append(w.must, "Interdit de modifier ou supprimer un test", "status", "travail déjà commencé") {
			if !strings.Contains(d.Prompt, s) {
				t.Errorf("%s: consigne absente : %s", name, s)
			}
		}
	}
	var schema struct {
		Properties map[string]any
		Required   []string
	}
	if err := json.Unmarshal([]byte(agents.Schema), &schema); err != nil {
		t.Fatal("schéma illisible :", err)
	}
	for _, k := range []string{"status", "section", "question", "touches_ui", "verdict", "pr_title", "steps", "replies"} {
		if _, ok := schema.Properties[k]; !ok {
			t.Errorf("propriété %s absente du schéma", k)
		}
	}
	if !slices.Equal(schema.Required, []string{"status"}) {
		t.Fatal(schema.Required)
	}
}

func TestEclaireurDefinition(t *testing.T) {
	d, err := agents.Get("eclaireur")
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(d.Tools, "Write") || slices.Contains(d.Tools, "Edit") || !slices.Contains(d.Tools, "Bash") {
		t.Fatalf("%v", d.Tools)
	}
	for _, want := range []string{"## Démarrer", "## Tester", "## À demander", "NEWTON_PORTS"} {
		if !strings.Contains(d.Prompt, want) {
			t.Errorf("%q absent des consignes", want)
		}
	}
	if err := agents.CheckModel("eclaireur", agents.DefaultModel("eclaireur", "")); err != nil {
		t.Fatal(err)
	}
}

func TestSchemaHasLaunchSheet(t *testing.T) {
	var s struct {
		Properties map[string]any `json:"properties"`
		Required   []string       `json:"required"`
	}
	json.Unmarshal([]byte(agents.Schema), &s)
	if _, ok := s.Properties["launch_sheet"]; !ok || slices.Contains(s.Required, "launch_sheet") {
		t.Fatal(s)
	}
}

// Le texte de consigne de « newton mesures » : court, cite le mode d'emploi, et n'est rattaché à aucun agent actuel.
func TestMesuresHint(t *testing.T) {
	hint := agents.MesuresHint()
	if hint == "" || len(strings.Split(hint, "\n")) > 3 || !strings.Contains(hint, "`newton mesures --aide`") {
		t.Fatalf("%q", hint)
	}
	for _, name := range append(agents.Names(), "eclaireur") {
		def, err := agents.Get(name)
		if err != nil {
			t.Fatal(name, err)
		}
		if strings.Contains(def.Prompt, hint) || strings.Contains(def.Prompt, "newton mesures") {
			t.Errorf("%s : la consigne annonce la commande", name)
		}
	}
	if _, err := agents.Get("_mesures"); err == nil {
		t.Fatal("_mesures ne doit pas être un agent")
	}
}

func TestAuditeurDefinition(t *testing.T) {
	d, err := agents.Get("auditeur")
	if err != nil {
		t.Fatal(err)
	}
	if d.Name != "auditeur" || !slices.Equal(d.Tools, []string{"Read", "Glob", "Grep", "Bash"}) {
		t.Fatalf("%+v", d)
	}
	for _, want := range []string{agents.MesuresHint(), "jamais la base", "l'emportent sur les règles communes", "aucune question",
		"proposals", "fiabilité", "usage", "tokens", "Constaté", "Attendu", "Hors périmètre", "liste vide", "Ne modifie rien"} {
		if !strings.Contains(d.Prompt, want) {
			t.Errorf("%q absent des consignes", want)
		}
	}
	if slices.Contains(agents.Names(), "auditeur") {
		t.Error("l'Auditeur n'est pas un agent du workflow")
	}
}

func TestAuditSchema(t *testing.T) {
	var s struct {
		Properties map[string]any `json:"properties"`
		Required   []string       `json:"required"`
	}
	if err := json.Unmarshal([]byte(agents.AuditSchema), &s); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"status", "section", "proposals"} {
		if _, ok := s.Properties[k]; !ok {
			t.Errorf("propriété %s absente", k)
		}
	}
	if !slices.Equal(s.Required, []string{"status", "proposals"}) {
		t.Fatal(s.Required)
	}
}

func TestTesteurNeedsNoPlaywright(t *testing.T) {
	d, err := agents.Get("testeur")
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"npx", "Playwright", "playwright"} {
		if strings.Contains(d.Prompt, gone) {
			t.Errorf("%q encore cité", gone)
		}
	}
	for _, want := range []string{"--window-size=", "critere-3.png", "dossier des pièces"} {
		if !strings.Contains(d.Prompt, want) {
			t.Errorf("%q absent", want)
		}
	}
}

func TestAuditeurErgonomie(t *testing.T) {
	d, err := agents.Get("auditeur")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ergonomie", "newton navigateur --aide", "`capture`", "exactement une capture", "action principale", "trop de clics",
		"libellé obscur", "écran surchargé", "accessibilité", "aucune autre adresse", "bandeau", "Texte retiré de la copie", "sans token"} {
		if !strings.Contains(d.Prompt, want) {
			t.Errorf("%q absent des consignes", want)
		}
	}
}

func TestAuditErgonomieSchema(t *testing.T) {
	var s struct {
		Properties struct {
			Proposals struct {
				Items struct {
					Required []string `json:"required"`
				} `json:"items"`
			} `json:"proposals"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(agents.AuditErgonomieSchema), &s); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(s.Properties.Proposals.Items.Required, "capture") || strings.Contains(agents.AuditSchema, "capture") {
		t.Fatal(s.Properties.Proposals.Items.Required)
	}
}

// The selection returns candidate numbers, both lists required.
func TestAuditSelectionSchema(t *testing.T) {
	var s struct {
		Properties map[string]struct {
			Type  string `json:"type"`
			Items struct {
				Type string `json:"type"`
			} `json:"items"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if err := json.Unmarshal([]byte(agents.AuditSelectionSchema), &s); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"selected", "discarded"} {
		if p := s.Properties[k]; p.Type != "array" || p.Items.Type != "integer" {
			t.Errorf("%s : %+v", k, p)
		}
	}
	if !slices.Equal(s.Required, []string{"status", "selected", "discarded"}) {
		t.Fatal(s.Required)
	}
}

func TestAuditeurSelection(t *testing.T) {
	d, err := agents.Get("auditeur")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Sélection", "`selected`", "`discarded`", "toujours d'actualité", "5 au plus", "doublons",
		"de la plus intéressante à la moins intéressante", "reste en réserve", "Candidats en réserve"} {
		if !strings.Contains(d.Prompt, want) {
			t.Errorf("%q absent des consignes", want)
		}
	}
	if strings.Contains(d.Prompt, "propositions encore permises") {
		t.Error("les consignes parlent encore d'un nombre permis")
	}
}

// Every agent is told how to wait, and none is told of a maximum run time; only the Testeur is told what to do with a
// criterion that takes very long to observe.
func TestWaitingRules(t *testing.T) {
	for _, name := range append(agents.Names(), "eclaireur", "auditeur") {
		d, err := agents.Get(name)
		if err != nil {
			t.Fatal(name, err)
		}
		for _, want := range []string{"5 minutes au plus", "a progressé",
			"Ne répète pas une attente qui n'a rien donné", "en parallèle", "par ton résultat ou par une question",
			"ne vise ni une commande qui travaille (tests, construction) ni l'attente dans la file",
			"Interdit d'interrompre, de relancer ou de transformer une commande pour éviter la file"} {
			if !strings.Contains(d.Prompt, want) {
				t.Errorf("%s : consigne absente : %s", name, want)
			}
		}
		for _, stale := range []string{"60 minutes", "file de Newton déduite"} {
			if strings.Contains(d.Prompt, stale) {
				t.Errorf("%s : durée maximale encore annoncée : %s", name, stale)
			}
		}
		long := strings.Contains(d.Prompt, "demande une très longue attente")
		if long != (name == "testeur") {
			t.Errorf("%s : règle du critère trop long présente = %v", name, long)
		}
	}
	d, _ := agents.Get("testeur")
	for _, want := range []string{"toutes les 2 heures", "ne l'attends pas", "preuve plus rapide", "test existant", "délai raccourci", "dis laquelle",
		"pose une question", "N'écris jamais « vérifié » sans preuve"} {
		if !strings.Contains(d.Prompt, want) {
			t.Errorf("testeur : consigne absente : %s", want)
		}
	}
}

func TestSheetAgentsReturnOnlyWhatChanged(t *testing.T) {
	specific := map[string][]string{
		"developpeur": {"dernière passe de la revue ou de la recette", "certaines étapes", "`git log`", "Ne refais pas une étape déjà faite",
			"seulement les étapes demandées"},
		"relecteur": {"Le verdict porte sur tout le travail", "à chaque passe, même déjà justifiés"},
		"testeur": {
			"Sans section « Recette après correction » dans la consigne, revérifie tous les critères, même à partir de la passe 2",
			"revérifie d'abord chaque critère en échec à la passe précédente",
			"puis chaque critère que la correction peut toucher d'après le diff", "En cas de doute, revérifie le critère",
			"ta partie cite tous les critères", "pas une passe qui le citait déjà",
			"N'écris jamais « revérifié » ni « vérifié » à cette passe pour un critère qui ne l'a pas été",
			"Le verdict porte sur tous les critères"},
	}
	for _, name := range []string{"analyste", "designer", "architecte", "developpeur", "relecteur", "testeur"} {
		d, err := agents.Get(name)
		if err != nil {
			t.Fatal(err)
		}
		must := append([]string{"Si la consigne annonce une passe 2 ou plus", "seulement ce qui a changé", "la plus récente l'emporte"}, specific[name]...)
		for _, s := range must {
			if !strings.Contains(d.Prompt, s) {
				t.Errorf("%s : consigne absente : %s", name, s)
			}
		}
	}
}

// Every agent gets an explicit prompt cache duration, except the Éclaireur which keeps the CLI default.
func TestCacheTTL(t *testing.T) {
	want := map[string]string{
		"analyste": "5m", "designer": "5m", "architecte": "5m", "relecteur": "5m",
		"developpeur": "1h", "testeur": "1h",
		"auditeur": "5m", "eclaireur": "",
	}
	for agent, ttl := range want {
		if got := agents.CacheTTL(agent); got != ttl {
			t.Errorf("%s: %q, want %q", agent, got, ttl)
		}
	}
	for _, agent := range agents.Names() {
		if want[agent] == "" {
			t.Errorf("%s: no expected duration", agent)
		}
	}
}

// The Reviewer's instructions describe the review after a fix.
func TestReviewerAfterFix(t *testing.T) {
	d, err := agents.Get("relecteur")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"revue après correction", "échec de la recette", "reste du code"} {
		if !strings.Contains(d.Prompt, s) {
			t.Errorf("consigne absente : %s", s)
		}
	}
}

func TestAgentsThatWriteASheetPartReportFindings(t *testing.T) {
	const rule = "`findings`"
	for _, name := range []string{"analyste", "designer", "architecte", "developpeur", "relecteur", "testeur"} {
		d, err := agents.Get(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{rule, "sans le corriger", "titre court", "comment le reproduire"} {
			if !strings.Contains(d.Prompt, s) {
				t.Errorf("%s : consigne absente : %s", name, s)
			}
		}
	}
	for _, name := range []string{"auditeur", "eclaireur"} {
		d, err := agents.Get(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(d.Prompt, rule) {
			t.Errorf("%s reçoit la consigne de signalement", name)
		}
	}
}

func TestSchemaAcceptsOptionalFindings(t *testing.T) {
	var schema struct {
		Properties map[string]struct {
			Type  string `json:"type"`
			Items struct {
				Required []string `json:"required"`
			} `json:"items"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if err := json.Unmarshal([]byte(agents.Schema), &schema); err != nil {
		t.Fatal(err)
	}
	f := schema.Properties["findings"]
	if f.Type != "array" || !slices.Equal(f.Items.Required, []string{"title", "description"}) {
		t.Fatalf("%+v", f)
	}
	if !slices.Equal(schema.Required, []string{"status"}) {
		t.Fatal(schema.Required)
	}
}

// Every agent is told the rules of its Bash commands: no run_in_background, « & » for needed servers only, and the stop
// after 60 minutes.
func TestCommandRules(t *testing.T) {
	for _, name := range append(agents.Names(), "eclaireur", "auditeur") {
		d, err := agents.Get(name)
		if err != nil {
			t.Fatal(name, err)
		}
		for _, want := range []string{"N'utilise jamais `run_in_background`",
			"`&` est réservé aux serveurs nécessaires à ton travail", "jamais pour des tests ou une construction",
			"est arrêtée au bout de 60 min"} {
			if !strings.Contains(d.Prompt, want) {
				t.Errorf("%s : consigne absente : %s", name, want)
			}
		}
	}
}

// Only the Designer publishes pages: no other agent is given the Artifact tool.
func TestOnlyDesignerHasArtifact(t *testing.T) {
	for _, name := range append(agents.Names(), "eclaireur", "auditeur") {
		d, err := agents.Get(name)
		if err != nil {
			t.Fatal(name, err)
		}
		if got := slices.Contains(d.Tools, "Artifact"); got != (name == "designer") {
			t.Errorf("%s: Artifact = %v", name, got)
		}
	}
}

// Every spec shares one format: these headings, in this order, and no other.
func TestAnalysteSpecFormat(t *testing.T) {
	d, err := agents.Get("analyste")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for line := range strings.SplitSeq(d.Prompt, "\n") {
		if rest, ok := strings.CutPrefix(line, "- `## "); ok {
			title, _, _ := strings.Cut(rest, "`")
			got = append(got, title)
		}
	}
	want := []string{"Besoin", "Reproduction", "Cause", "Décisions", "Critères d'acceptation", "Hors périmètre"}
	if !slices.Equal(got, want) {
		t.Errorf("titres de la spec : %q, attendu %q", got, want)
	}
}

// The Designer looks for the project's brand guidelines and applies them on top of the existing components.
func TestDesignerFollowsBrandGuidelines(t *testing.T) {
	d, err := agents.Get("designer")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		"Avant de dessiner, cherche si le projet a une charte graphique",
		"lis-la et applique-la à la maquette",
		"livre quand même ta maquette",
		"ne pose pas de question pour cette seule raison",
		"Réutilise les composants et le style existants du projet. Lis-les avant de dessiner.",
		"elle ne les remplace pas",
		"`maquette.html`",
		"rien dans le worktree",
	} {
		if !strings.Contains(d.Prompt, s) {
			t.Errorf("consigne absente : %s", s)
		}
	}
}

// Before reporting a defect, every agent which writes a part looks for a ticket already about it.
func TestFindingsRuleLooksForAnExistingTicket(t *testing.T) {
	for _, name := range append(agents.Names(), "eclaireur", "auditeur") {
		d, err := agents.Get(name)
		if err != nil {
			t.Fatal(name, err)
		}
		for _, want := range []string{"tickets en cours", "`existing_ticket`", "En cas de doute, ne le remplis pas"} {
			if got := strings.Contains(d.Prompt, want); got != slices.Contains(agents.Names(), name) {
				t.Errorf("%s : %q présent = %v", name, want, got)
			}
		}
	}
	var s struct {
		Properties struct {
			Findings struct {
				Items struct {
					Properties map[string]struct {
						Type string `json:"type"`
					} `json:"properties"`
					Required []string `json:"required"`
				} `json:"items"`
			} `json:"findings"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(agents.Schema), &s); err != nil {
		t.Fatal(err)
	}
	items := s.Properties.Findings.Items
	if items.Properties["existing_ticket"].Type != "integer" || slices.Contains(items.Required, "existing_ticket") {
		t.Errorf("%+v", items)
	}
}

// A defect the ticket already reported is not reported again; in doubt it is.
func TestFindingsRuleLooksAtTheCurrentTicket(t *testing.T) {
	for _, name := range append(agents.Names(), "eclaireur", "auditeur") {
		d, err := agents.Get(name)
		if err != nil {
			t.Fatal(name, err)
		}
		for _, want := range []string{"déjà signalés par ce ticket", "ne le signale pas de nouveau", "quel que soit son état",
			"un doublon vaut mieux qu'un défaut perdu"} {
			if got := strings.Contains(d.Prompt, want); got != slices.Contains(agents.Names(), name) {
				t.Errorf("%s : %q présent = %v", name, want, got)
			}
		}
	}
}

// The Designer reads its mockup again, as Newton shows it, before publishing and handing it over.
func TestDesignerReviewsMockup(t *testing.T) {
	d, err := agents.Get("designer")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		// How Newton shows the mockup.
		"exécute ses scripts dans un cadre isolé", "`localStorage`", "ni accès à Newton", "La maquette doit fonctionner dans ces conditions",
		// When and how it is reviewed.
		"Après chaque écriture ou réécriture de `maquette.html`", "écrire, relire, corriger, publier, rendre",
		"sandbox='allow-scripts'", "1000 390", "--virtual-time-budget=", "--disable-features=IsolateSandboxedIframes", "--screenshot=",
		"ouvre chaque capture avec Read", "chaque écran ou état qui n'apparaît qu'après un clic", "la fin de la page",
		"cadre de 700 px", "un script qui boucle",
		// What is looked for.
		"page ou écran vide", "contenu coupé ou inaccessible", "éléments qui se chevauchent", "texte illisible",
		"image ou icône manquante", "écran ou état de la spec absent",
		// What follows.
		"relis-la de nouveau", "Ne publie et ne rends que la version relue", "uniquement dans `/tmp`",
		"dans un cadre isolé comme dans Newton", "ce qui a été corrigé", "ce qui reste imparfait",
		"livre quand même la maquette", "n'a pas été relue, et pourquoi",
	} {
		if !strings.Contains(d.Prompt, s) {
			t.Errorf("consigne absente : %s", s)
		}
	}
}

// The Designer is told when the project's style prevails over the frontend-design skill, and that its own rules always do.
func TestDesignerSkillPriority(t *testing.T) {
	d, err := agents.Get("designer")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		"Skill frontend-design",
		"les couleurs, typographies et composants du projet l'emportent",
		"mise en page, à la hiérarchie, aux textes de l'interface, aux états vides et d'erreur, et à l'autocritique",
		"la spec du ticket demande explicitement une refonte visuelle", "s'écarte du style existant", "malgré la règle de réutilisation",
		"ni style existant ni charte graphique", "choisir la direction visuelle",
		"l'emportent toujours sur le skill", "un seul fichier", "cadre isolé", "aux deux largeurs", "ni fichier ni question",
		"Si le projet a un style, et pas de charte",
	} {
		if !strings.Contains(d.Prompt, s) {
			t.Errorf("consigne absente : %s", s)
		}
	}
	for _, name := range append(agents.Names(), "eclaireur", "auditeur") {
		def, err := agents.Get(name)
		if err != nil {
			t.Fatal(name, err)
		}
		if got := strings.Contains(def.Prompt, "frontend-design"); got != (name == "designer") {
			t.Errorf("%s : skill cité = %v", name, got)
		}
		if slices.Contains(def.Tools, "Skill") {
			t.Errorf("%s : outil Skill donné", name)
		}
	}
}

func TestSchemaHasAnOptionalLastStep(t *testing.T) {
	var s struct {
		Properties map[string]struct {
			Type string `json:"type"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if err := json.Unmarshal([]byte(agents.Schema), &s); err != nil {
		t.Fatal(err)
	}
	if s.Properties["last_step"].Type != "integer" || slices.Contains(s.Required, "last_step") {
		t.Fatalf("%+v %v", s.Properties["last_step"], s.Required)
	}
}

// Only the Developer is told to give its last step and to stop when Newton says its context is too large.
func TestDeveloperStopsWhenItsContextIsTooLarge(t *testing.T) {
	rules := []string{"`last_step`", "dans la numérotation de l'architecture", "contexte est devenu trop gros",
		"finis l'étape en cours", "au moins une étape", "ne commence pas l'étape suivante", "défauts à traiter dans ce ticket",
		"rien ne change"}
	for _, name := range append(agents.Names(), "eclaireur", "auditeur") {
		d, err := agents.Get(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range rules[:3] {
			if strings.Contains(d.Prompt, s) != (name == "developpeur") {
				t.Errorf("%s : présence de %q", name, s)
			}
		}
		if name != "developpeur" {
			continue
		}
		for _, s := range rules {
			if !strings.Contains(d.Prompt, s) {
				t.Errorf("consigne absente : %s", s)
			}
		}
	}
}

// The Relecteur, Architecte and Analyste do not run again what the Développeur runs and the CI runs; no other agent is
// told so, and the rule names no command of a given project.
func TestTargetedTestsOnly(t *testing.T) {
	const ban = "Ne lance pas la suite de tests complète, ni le lint, ni la construction du projet entier"
	want := map[string][]string{
		"relecteur": {"le Développeur en a montré la sortie et la CI les rejoue", "trancher une remarque précise",
			"Si la sortie des tests manque dans la partie du Développeur, signale-le en remarque bloquante",
			"Ne lance pas la suite à sa place"},
		"architecte": {"le Développeur les lancera et la CI les rejouera", "trancher un point précis"},
		"analyste": {"le Développeur les lancera et la CI les rejouera", "trancher un point précis",
			"pour reproduire un bug, lance ce qu'il faut, y compris plus que des tests ciblés"},
	}
	for _, name := range append(agents.Names(), "eclaireur", "auditeur") {
		d, err := agents.Get(name)
		if err != nil {
			t.Fatal(name, err)
		}
		rules, concerned := want[name]
		if got := strings.Contains(d.Prompt, ban); got != concerned {
			t.Errorf("%s : interdiction présente = %v", name, got)
		}
		if !concerned {
			continue
		}
		for _, s := range append(rules, "Lance seulement les tests ciblés") {
			if !strings.Contains(d.Prompt, s) {
				t.Errorf("%s : consigne absente : %s", name, s)
			}
		}
		for _, command := range []string{"go test", "make check"} {
			if strings.Contains(d.Prompt, command) {
				t.Errorf("%s : commande propre à un projet : %s", name, command)
			}
		}
	}
}

func TestSchemaHasQuestionList(t *testing.T) {
	var s struct {
		Properties map[string]struct {
			Type  string `json:"type"`
			Items struct {
				Type string `json:"type"`
			} `json:"items"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(agents.Schema), &s); err != nil {
		t.Fatal(err)
	}
	if q := s.Properties["questions"]; q.Type != "array" || q.Items.Type != "string" {
		t.Fatalf("%+v", q)
	}
	for _, audit := range []string{agents.AuditSchema, agents.AuditErgonomieSchema, agents.AuditSelectionSchema} {
		if strings.Contains(audit, `"questions"`) {
			t.Fatal(audit)
		}
	}
}

// Every agent of the workflow is told to return its independent questions together; those which cannot ask keep their
// prohibition.
func TestGroupedQuestionRules(t *testing.T) {
	for _, name := range agents.Names() {
		d, err := agents.Get(name)
		if err != nil {
			t.Fatal(name, err)
		}
		for _, want := range []string{"`questions` = la liste de toutes les questions indépendantes", "une par entrée",
			"Rends ensemble toutes tes questions indépendantes", "dépend de la réponse à une autre se pose ensuite",
			"dont la réponse ne changerait pas ton travail"} {
			if !strings.Contains(d.Prompt, want) {
				t.Errorf("%s : consigne absente : %s", name, want)
			}
		}
		if strings.Contains(d.Prompt, "une seule question précise") {
			t.Errorf("%s : ancienne règle encore présente", name)
		}
	}
	d, _ := agents.Get("analyste")
	for _, want := range []string{"relève tous les points flous avant de rendre tes questions", "une ligne chacune"} {
		if !strings.Contains(d.Prompt, want) {
			t.Errorf("analyste : consigne absente : %s", want)
		}
	}
	for name, want := range map[string]string{"auditeur": "tu ne poses aucune question", "eclaireur": "Tu ne peux pas poser de question"} {
		d, err := agents.Get(name)
		if err != nil {
			t.Fatal(name, err)
		}
		if !strings.Contains(d.Prompt, want) {
			t.Errorf("%s : consigne absente : %s", name, want)
		}
	}
}
