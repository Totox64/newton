# Newton, socle 2/4 : workflow complet — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Un ticket créé dans le Backlog avance tout seul de la spécification à la recette, porté par six agents, en s'arrêtant aux deux points d'arrêt, sur les questions et sur les échecs, sans jamais dépasser deux agents à la fois.

**Architecture:** Les règles du workflow sont des fonctions pures (`internal/workflow`) : elles prennent un ticket et un événement et rendent le ticket suivant. Le moteur (`internal/engine`) devient une boucle d'ordonnancement qui choisit les tickets à faire avancer, lance un agent par ticket choisi et applique le résultat par ces fonctions. Les pages ne font plus que des actions courtes sur la base, puis réveillent la boucle.

**Tech Stack:** Go 1.27, `modernc.org/sqlite`, git, CLI `claude` 2.1.353, HTML/CSS/JavaScript sans framework. Aucune nouvelle dépendance.

**Spec:** `docs/superpowers/specs/2026-12-20-newton-design.md` (sections 6, 7, 8, 9 pour le quota d'un seul abonnement, 15)

## Place dans l'étape 1

| Plan | Contenu | État |
|---|---|---|
| 1/4 Squelette | Un agent exécuté de bout en bout | Fusionné |
| 2/4 Workflow | Ce document | À faire |
| 3/4 Interface | « À traiter », « Projets », Kanban, fiche en onglets, journal, mise à jour en direct | À écrire après le 2/4 |
| 4/4 Intégration | PR, CI et fusion, contrôle des interdits, Éclaireur, ports, Docker réservé, instance de test, CI de Newton, avis de mise à jour | À écrire après le 3/4 |

Hors de ce plan : l'étape « Intégration » elle-même (un ticket validé en recette attend à l'étape `integration`), la fiche de lancement et les ports, le réglage des modèles par l'utilisateur, plusieurs abonnements, les poids. Les pages restent provisoires.

## Global Constraints

- Toutes les contraintes du plan 1/4 restent valables, sauf celle-ci, remplacée : **la consigne passe par l'entrée standard** du CLI, plus en argument (vérifié par essai le 2026-12-20, y compris avec `--resume`). Les arguments commencent donc par `-p --model <modèle>`. Cela lève la limite de 128 Kio par argument et le problème des consignes commençant par un tiret.
- Nouvelle option de lancement : `--add-dir <dossier>` pour chaque dossier supplémentaire, placée après `--tools` (vérifié par essai : un agent peut y écrire).
- Variables d'environnement données à chaque agent : `NEWTON_AGENT=<nom>` et `NEWTON_TICKET=<id>`.
- Agents et colonnes : `analyste`, `designer`, `architecte` → `specification` ; `developpeur` → `developpement` ; `relecteur` → `revue` ; `testeur` → `recette`.
- Modèles par défaut : Analyste `fable` (feature) ou `opus` (bug) ; Architecte et Relecteur `opus` ; Designer, Développeur et Testeur `sonnet`. Fable interdit hors Analyste.
- Deux points d'arrêt : après l'Architecte, après le Testeur. Le mode autonome les saute, jamais les questions.
- Mode autonome : réglage par projet, surchargé par ticket (`oui`, `non`, ou suivre le projet), modifiable à tout moment.
- Au plus **2** agents en même temps, tous projets confondus. Au plus **3** tickets en cours par projet (étapes `specification` à `recette`).
- Au plus **3** retours du Relecteur ou du Testeur vers le Développeur par ticket. Au-delà, le ticket s'arrête.
- Une exécution qui échoue est relancée **une** fois. Au second échec, le ticket s'arrête. Durée maximale d'une exécution : 60 minutes.
- Quota atteint : ce n'est pas un échec. Plus aucune exécution ne démarre jusqu'à l'heure de réinitialisation, puis tout reprend seul. Sans heure connue : nouvelle tentative après 15 minutes.
- Priorité : étape la plus proche de la fin, puis bugs avant features, puis projets à tour de rôle, puis ordre dans la colonne.
- Statuts de quota du CLI : `allowed`, `allowed_warning`, `rejected`.
- Tailles maximales saisies : description 20 000 caractères, réponse ou commentaire 10 000.
- TDD : chaque test échoue avant l'écriture du code. Un commit par tâche.

## Review Focus

1. **Quota atteint pendant une exécution** : le ticket ne passe pas en échec et ne consomme pas sa relance ; rien ne démarre avant la réinitialisation ; ensuite la même session reprend. Tâches 4 et 6.
2. **Bascule de mode pendant le parcours** : un ticket en attente à un point d'arrêt repart dès qu'il devient autonome (par le ticket ou par le projet) ; un ticket repassé en non autonome s'arrête au point d'arrêt suivant. Tâches 2 et 6.
3. **Annulation pendant une exécution** : le processus de l'agent est arrêté, rien n'est écrit dans la fiche après coup, le worktree et la branche sont supprimés. Tâche 7.
4. **Boucle revue/recette** : au quatrième retour le ticket s'arrête avec un message clair, et « Relancer » remet le compteur à zéro. Tâches 2 et 6.
5. **Charge** : avec beaucoup de tickets prêts, jamais plus de 2 agents, jamais plus de 3 tickets en cours par projet, y compris juste après la fin d'une exécution. Tâches 2 et 6.

---

## Structure des fichiers

| Fichier | Responsabilité |
|---|---|
| `internal/store/migrate.go`, `migrations/002_workflow.sql` | Migrations numérotées |
| `internal/store/*.go` | Nouveaux champs et accès |
| `internal/workflow/workflow.go` | Transitions d'un ticket (pur) |
| `internal/workflow/pick.go` | Choix des tickets à lancer (pur) |
| `internal/agents/defs/*.md`, `agents.go` | Cinq nouveaux agents, schéma commun |
| `internal/runner/command.go`, `stream.go` | Entrée standard, `--add-dir`, environnement, quota atteint |
| `internal/engine/prompt.go` | Consigne d'un agent à partir de la fiche |
| `internal/engine/execute.go` | Une exécution : lancer, appliquer |
| `internal/engine/engine.go` | Boucle d'ordonnancement |
| `internal/engine/actions.go` | Actions de l'utilisateur |
| `internal/web/*` | Routes et pages provisoires |
| `cmd/fakeclaude/main.go` | Script par agent |

Valeurs partagées :

- États d'un ticket : `idle` (prêt, attend son tour), `running`, `question`, `validation` (attend l'utilisateur à un point d'arrêt), `failed` (arrêté, attend l'utilisateur). L'état `done` du plan 1/4 disparaît.
- États d'une exécution : `running`, `done`, `question`, `failed`, `interrupted`, `quota`.
- `Ticket.Agent` : l'agent qui doit travailler ou travaille. Vide dans le Backlog, aux points d'arrêt et à l'étape `integration`.
- Dossier des pièces jointes d'un ticket : `<données>/pieces/<id ticket>/`.

---

### Task 1: Migrations et nouveaux champs

**Files:**
- Create: `internal/store/migrate.go`, `internal/store/migrations/002_workflow.sql`
- Modify: `internal/store/store.go`, `subscriptions.go`, `projects.go`, `tickets.go`, `runs.go`, `questions.go`
- Test: `internal/store/migrate_test.go` (paquet `store`), `internal/store/store_test.go`

**Interfaces:**
- Produces:

```go
type Project struct { ID int64; Name, RemoteURL, DefaultBranch string; Autonomous bool; LastServedAt int64 }
type Subscription struct { /* champs existants */ ExhaustedUntil int64 } // secondes Unix, 0 = disponible
type Ticket struct {
	ID, ProjectID int64
	Kind, Title, Description, Step, State, Branch, Error string
	Agent      string // agent qui doit travailler, vide sinon
	Autonomous *bool  // nil = suit le projet
	Paused, Archived, TouchesUI bool
	Returns, Retries int
	Position   int64
	Feedback   string // commentaire de l'utilisateur pour la prochaine exécution
}

func (s *Store) UpdateTicket(id int64, fn func(*Ticket)) (Ticket, error) // lecture, fn, écriture, dans une transaction
func (s *Store) ActiveTickets() ([]Ticket, error)                          // non archivés, tous projets
func (s *Store) MoveFirst(ticketID int64) error                            // en tête de sa colonne
func (s *Store) DeleteSections(ticketID int64, parts ...string) error
func (s *Store) SetProjectAutonomous(id int64, on bool) error
func (s *Store) TouchProject(id, unix int64) error
func (s *Store) SetExhaustedUntil(subscriptionID, unix int64) error
func (s *Store) LastRun(ticketID int64) (Run, bool, error)
func (s *Store) QuestionByRun(runID int64) (Question, bool, error)
func (s *Store) AnsweredQuestions(ticketID int64) ([]Question, error)
```

- `SetTicket` est gardé pour l'instant, réécrit au-dessus de `UpdateTicket`. Il est supprimé à la tâche 6, avec l'ancien moteur.
- `CreateTicket` place le ticket en dernier de son projet (`Position` = plus grande position + 1).
- `InterruptRunning` ne change pas dans cette tâche (voir tâche 6).
- `TicketsByProject` ne renvoie que les tickets non archivés, triés par `Position`.

- [ ] **Step 1: Écrire les tests qui échouent**

```go
// migrate_test.go, paquet store : part d'une base au schéma du plan 1/4.
func TestMigrateFromV1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, _ := sql.Open("sqlite", "file:"+path)
	if _, err := db.Exec(schema); err != nil { t.Fatal(err) }
	db.Exec(`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`)
	db.Exec(`INSERT INTO tickets (project_id, kind, title, description, step, state, branch, created_at)
		VALUES (1,'feature','ancien','d','specification','done','newton/1-ancien','x')`)
	db.Close()
	s, err := Open(path); if err != nil { t.Fatal(err) }
	defer s.Close()
	var v int; s.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v != len(migrations) || v < 2 { t.Fatal("version", v) }
	tk, _ := s.Ticket(1)
	// Les tickets de l'ancien modèle repartent du Backlog.
	if tk.Step != "backlog" || tk.State != "idle" || tk.Agent != "" || tk.Autonomous != nil { t.Fatalf("%+v", tk) }
	s2, err := Open(path); if err != nil { t.Fatal("seconde ouverture :", err) }
	s2.Close()
}
```

```go
// store_test.go
func TestUpdateTicketRoundTrip(t *testing.T) {
	s := open(t); p, _ := s.CreateProject("p", "u", "main"); tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	yes := true
	got, err := s.UpdateTicket(tk.ID, func(x *store.Ticket) {
		x.Step, x.State, x.Agent, x.Branch, x.Error = "revue", "idle", "relecteur", "b", "e"
		x.Autonomous, x.Paused, x.TouchesUI, x.Returns, x.Retries, x.Feedback = &yes, true, true, 2, 1, "plus court"
	})
	if err != nil { t.Fatal(err) }
	again, _ := s.Ticket(tk.ID)
	for _, g := range []store.Ticket{got, again} {
		if g.Step != "revue" || g.Agent != "relecteur" || g.Autonomous == nil || !*g.Autonomous || !g.Paused ||
			!g.TouchesUI || g.Returns != 2 || g.Retries != 1 || g.Feedback != "plus court" || g.Error != "e" { t.Fatalf("%+v", g) }
	}
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Autonomous = nil })
	if g, _ := s.Ticket(tk.ID); g.Autonomous != nil { t.Fatal("surcharge non retirée") }
	if _, err := s.UpdateTicket(999, func(*store.Ticket) {}); !errors.Is(err, store.ErrNotFound) { t.Fatal(err) }
}

func TestPositionsAndArchive(t *testing.T) {
	s := open(t); p, _ := s.CreateProject("p", "u", "main")
	a, _ := s.CreateTicket(p.ID, "bug", "a", ""); b, _ := s.CreateTicket(p.ID, "bug", "b", ""); c, _ := s.CreateTicket(p.ID, "bug", "c", "")
	if !(a.Position < b.Position && b.Position < c.Position) { t.Fatal(a.Position, b.Position, c.Position) }
	s.MoveFirst(c.ID)
	list, _ := s.TicketsByProject(p.ID)
	if list[0].ID != c.ID || list[1].ID != a.ID { t.Fatalf("%+v", list) }
	s.UpdateTicket(a.ID, func(x *store.Ticket) { x.Archived = true })
	if list, _ := s.TicketsByProject(p.ID); len(list) != 2 { t.Fatal(len(list)) }
	if all, _ := s.ActiveTickets(); len(all) != 2 { t.Fatal(len(all)) }
}

func TestRunsQuestionsAndFlags(t *testing.T) {
	s := open(t); p, _ := s.CreateProject("p", "u", "main"); tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, _ := s.CreateSubscription("a", "tok")
	if _, ok, _ := s.LastRun(tk.ID); ok { t.Fatal("exécution fantôme") }
	r1, _ := s.StartRun(tk.ID, sub.ID, "analyste", "opus"); r2, _ := s.StartRun(tk.ID, sub.ID, "architecte", "opus")
	if last, ok, _ := s.LastRun(tk.ID); !ok || last.ID != r2.ID { t.Fatalf("%+v", last) }
	q, _ := s.AskQuestion(tk.ID, r1.ID, "15 minutes ?")
	if list, _ := s.AnsweredQuestions(tk.ID); len(list) != 0 { t.Fatal("question sans réponse listée") }
	s.AnswerQuestion(q.ID, "oui")
	if g, ok, _ := s.QuestionByRun(r1.ID); !ok || g.Answer != "oui" { t.Fatalf("%+v", g) }
	if list, _ := s.AnsweredQuestions(tk.ID); len(list) != 1 || list[0].Answer != "oui" { t.Fatalf("%+v", list) }
	s.PutSection(tk.ID, "spec", "a"); s.PutSection(tk.ID, "design", "b"); s.PutSection(tk.ID, "architecture", "c")
	s.DeleteSections(tk.ID, "design", "architecture")
	if m, _ := s.Sections(tk.ID); len(m) != 1 || m["spec"] != "a" { t.Fatalf("%v", m) }
	s.SetProjectAutonomous(p.ID, true); s.TouchProject(p.ID, 42); s.SetExhaustedUntil(sub.ID, 1797810000)
	if g, _ := s.Project(p.ID); !g.Autonomous || g.LastServedAt != 42 { t.Fatalf("%+v", g) }
	if g, _ := s.Subscription(sub.ID); g.ExhaustedUntil != 1797810000 { t.Fatalf("%+v", g) }
}
```

- [ ] **Step 2: Vérifier l'échec**

Run: `go test ./internal/store/` — Expected: FAIL, `UpdateTicket`, `migrations` et les nouveaux champs non définis.

- [ ] **Step 3: Implémenter**

- `migrate.go` : `var migrations = []string{schema, migration002}`. À l'ouverture, lire `PRAGMA user_version`, exécuter chaque migration manquante dans sa transaction, puis écrire la nouvelle version. La première migration est `schema.sql`, inchangé (ses `IF NOT EXISTS` la rendent sans effet sur une base du plan 1/4, dont la version vaut 0).
- `migrations/002_workflow.sql` :

```sql
ALTER TABLE projects ADD COLUMN autonomous INTEGER NOT NULL DEFAULT 0;
ALTER TABLE projects ADD COLUMN last_served_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE subscriptions ADD COLUMN exhausted_until INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tickets ADD COLUMN agent TEXT NOT NULL DEFAULT '';
ALTER TABLE tickets ADD COLUMN autonomous INTEGER;
ALTER TABLE tickets ADD COLUMN paused INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tickets ADD COLUMN archived INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tickets ADD COLUMN touches_ui INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tickets ADD COLUMN returns INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tickets ADD COLUMN retries INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tickets ADD COLUMN position INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tickets ADD COLUMN feedback TEXT NOT NULL DEFAULT '';
UPDATE tickets SET position = id;
UPDATE tickets SET step = 'backlog', state = 'idle', error = '' WHERE state IN ('done', 'failed', 'running', 'question');
```

- `UpdateTicket` : `fn` ne peut pas changer `ID`, `ProjectID`, `Kind`, `Title`, `Description` (valeurs relues ignorées à l'écriture).
- `MoveFirst` : `Position` = plus petite position du projet − 1.

- [ ] **Step 4: Vérifier le succès**

Run: `go test ./...` — Expected: PASS partout (rien d'autre n'a changé de signature).

- [ ] **Step 5: Commit**

```bash
git add -A && git commit -m "feat: migrations de la base et champs du workflow"
```

---

### Task 2: Règles du workflow

**Files:**
- Create: `internal/workflow/workflow.go`, `internal/workflow/pick.go`
- Test: `internal/workflow/workflow_test.go`, `internal/workflow/pick_test.go`

**Interfaces:**
- Consumes: `store.Ticket`, `store.Project` (tâche 1).
- Produces:

```go
const ( MaxReturns = 3; MaxRetries = 1; MaxWIP = 3; MaxAgents = 2 )

var ErrNotWaiting, ErrBadPart, ErrBadOutcome error

// Outcome est le résultat structuré rendu par un agent.
type Outcome struct {
	Status    string // "done" ou "question"
	Section   string
	Question  string
	TouchesUI bool   // Analyste
	Verdict   string // Relecteur et Testeur : "ok" ou "retour"
}

func StepOf(agent string) string                 // colonne d'un agent
func PartOf(agent string) string                 // partie de fiche qu'il écrit
func Autonomous(t store.Ticket, p store.Project) bool
func Check(agent string, o Outcome) error        // résultat valide pour cet agent ?
func Start(t store.Ticket) store.Ticket          // Backlog → Analyste
func Done(t store.Ticket, o Outcome, autonomous bool) store.Ticket
func Failed(t store.Ticket, msg string) store.Ticket
func Validate(t store.Ticket) (store.Ticket, error)
func RequestChange(t store.Ticket, part, comment string, hasDesign bool) (next store.Ticket, stale []string, err error)
func SendBack(t store.Ticket, comment string) (store.Ticket, error)
func Retry(t store.Ticket) (store.Ticket, error)
func Pick(tickets []store.Ticket, lastServed map[int64]int64, running int) []store.Ticket
```

Table des transitions de `Done` (toujours : `Retries = 0`, `Error = ""`, `Feedback = ""`) :

| Agent terminé | Condition | Ticket suivant |
|---|---|---|
| `analyste` | `TouchesUI` et feature | `specification`, agent `designer`, `idle` ; `TouchesUI` enregistré |
| `analyste` | sinon | `specification`, agent `architecte`, `idle` |
| `designer` | | `specification`, agent `architecte`, `idle` |
| `architecte` | non autonome | `specification`, agent vide, `validation` |
| `architecte` | autonome | `developpement`, agent `developpeur`, `idle` |
| `developpeur` | | `revue`, agent `relecteur`, `idle` |
| `relecteur` | verdict `ok` | `recette`, agent `testeur`, `idle` |
| `relecteur`, `testeur` | verdict `retour`, `Returns` < 3 | `developpement`, agent `developpeur`, `idle`, `Returns`+1 |
| `relecteur`, `testeur` | verdict `retour`, `Returns` = 3 | `developpement`, agent `developpeur`, `failed`, erreur `Plafond de 3 allers-retours atteint entre le développement, la revue et la recette.` |
| `testeur` | verdict `ok`, non autonome | `recette`, agent vide, `validation` |
| `testeur` | verdict `ok`, autonome | `integration`, agent vide, `idle` |

- [ ] **Step 1: Écrire les tests qui échouent**

```go
// workflow_test.go
func tk(step, state, agent string) store.Ticket {
	return store.Ticket{ID: 1, ProjectID: 1, Kind: "feature", Step: step, State: state, Agent: agent}
}
func done(v string) workflow.Outcome { return workflow.Outcome{Status: "done", Section: "x", Verdict: v} }

func TestDoneTransitions(t *testing.T) {
	cases := []struct {
		name string; in store.Ticket; o workflow.Outcome; auto bool
		step, state, agent string
	}{
		{"analyste sans interface", tk("specification", "running", "analyste"), done(""), false, "specification", "idle", "architecte"},
		{"analyste avec interface", tk("specification", "running", "analyste"), workflow.Outcome{Status: "done", Section: "x", TouchesUI: true}, false, "specification", "idle", "designer"},
		{"designer", tk("specification", "running", "designer"), done(""), false, "specification", "idle", "architecte"},
		{"architecte, point d'arrêt", tk("specification", "running", "architecte"), done(""), false, "specification", "validation", ""},
		{"architecte, autonome", tk("specification", "running", "architecte"), done(""), true, "developpement", "idle", "developpeur"},
		{"développeur", tk("developpement", "running", "developpeur"), done(""), false, "revue", "idle", "relecteur"},
		{"relecteur ok", tk("revue", "running", "relecteur"), done("ok"), false, "recette", "idle", "testeur"},
		{"relecteur retour", tk("revue", "running", "relecteur"), done("retour"), false, "developpement", "idle", "developpeur"},
		{"testeur retour", tk("recette", "running", "testeur"), done("retour"), true, "developpement", "idle", "developpeur"},
		{"testeur ok, point d'arrêt", tk("recette", "running", "testeur"), done("ok"), false, "recette", "validation", ""},
		{"testeur ok, autonome", tk("recette", "running", "testeur"), done("ok"), true, "integration", "idle", ""},
	}
	for _, c := range cases {
		c.in.Retries, c.in.Error, c.in.Feedback = 1, "ancienne erreur", "ancien commentaire"
		got := workflow.Done(c.in, c.o, c.auto)
		if got.Step != c.step || got.State != c.state || got.Agent != c.agent { t.Errorf("%s: %+v", c.name, got) }
		if got.Retries != 0 || got.Error != "" || got.Feedback != "" { t.Errorf("%s: compteurs non remis à zéro %+v", c.name, got) }
	}
}

func TestBugNeverGetsDesigner(t *testing.T) {
	in := tk("specification", "running", "analyste"); in.Kind = "bug"
	if got := workflow.Done(in, workflow.Outcome{Status: "done", Section: "x", TouchesUI: true}, false); got.Agent != "architecte" { t.Fatal(got.Agent) }
}

// Review Focus 4
func TestReturnCap(t *testing.T) {
	x := tk("revue", "running", "relecteur")
	for i := 1; i <= 3; i++ {
		x = workflow.Done(x, done("retour"), false)
		if x.State != "idle" || x.Returns != i { t.Fatalf("retour %d: %+v", i, x) }
		x.Step, x.Agent = "recette", "testeur" // le développeur a corrigé, la revue est passée
	}
	x = workflow.Done(x, done("retour"), false)
	if x.State != "failed" || x.Agent != "developpeur" || !strings.Contains(x.Error, "Plafond de 3 allers-retours") { t.Fatalf("%+v", x) }
	y, err := workflow.Retry(x)
	if err != nil || y.State != "idle" || y.Returns != 0 || y.Retries != 0 || y.Error != "" || y.Agent != "developpeur" { t.Fatalf("%+v %v", y, err) }
	if _, err := workflow.Retry(tk("revue", "idle", "relecteur")); !errors.Is(err, workflow.ErrNotWaiting) { t.Fatal(err) }
}

func TestFailedRetriesOnce(t *testing.T) {
	x := workflow.Failed(tk("developpement", "running", "developpeur"), "boum")
	if x.State != "idle" || x.Retries != 1 || x.Error != "boum" || x.Agent != "developpeur" { t.Fatalf("%+v", x) }
	x = workflow.Failed(x, "boum encore")
	if x.State != "failed" || x.Error != "boum encore" { t.Fatalf("%+v", x) }
}

func TestStartAndGates(t *testing.T) {
	s := workflow.Start(tk("backlog", "running", ""))
	if s.Step != "specification" || s.Agent != "analyste" { t.Fatalf("%+v", s) }
	g1, err := workflow.Validate(tk("specification", "validation", ""))
	if err != nil || g1.Step != "developpement" || g1.Agent != "developpeur" || g1.State != "idle" { t.Fatalf("%+v %v", g1, err) }
	g2, err := workflow.Validate(tk("recette", "validation", ""))
	if err != nil || g2.Step != "integration" || g2.Agent != "" || g2.State != "idle" { t.Fatalf("%+v %v", g2, err) }
	if _, err := workflow.Validate(tk("revue", "idle", "relecteur")); !errors.Is(err, workflow.ErrNotWaiting) { t.Fatal(err) }
}

func TestRequestChange(t *testing.T) {
	gate := tk("specification", "validation", "")
	cases := []struct{ part string; hasDesign bool; agent string; stale []string; err error }{
		{"spec", true, "analyste", []string{"design", "architecture"}, nil},
		{"design", true, "designer", []string{"architecture"}, nil},
		{"architecture", false, "architecte", nil, nil},
		{"design", false, "", nil, workflow.ErrBadPart},
		{"recette", true, "", nil, workflow.ErrBadPart},
	}
	for _, c := range cases {
		got, stale, err := workflow.RequestChange(gate, c.part, "plus court", c.hasDesign)
		if !errors.Is(err, c.err) { t.Errorf("%s: %v", c.part, err); continue }
		if c.err == nil && (got.Agent != c.agent || got.State != "idle" || got.Step != "specification" || got.Feedback != "plus court" || !slices.Equal(stale, c.stale)) {
			t.Errorf("%s: %+v %v", c.part, got, stale)
		}
	}
	if _, _, err := workflow.RequestChange(tk("recette", "validation", ""), "spec", "c", true); !errors.Is(err, workflow.ErrNotWaiting) { t.Fatal(err) }
	if _, _, err := workflow.RequestChange(gate, "spec", "  ", true); err == nil { t.Fatal("commentaire vide accepté") }
}

func TestSendBack(t *testing.T) {
	in := tk("recette", "validation", ""); in.Returns = 2
	got, err := workflow.SendBack(in, "le total est faux")
	if err != nil || got.Step != "developpement" || got.Agent != "developpeur" || got.State != "idle" || got.Feedback != "le total est faux" || got.Returns != 2 { t.Fatalf("%+v %v", got, err) }
	if _, err := workflow.SendBack(tk("specification", "validation", ""), "c"); !errors.Is(err, workflow.ErrNotWaiting) { t.Fatal(err) }
}

func TestCheck(t *testing.T) {
	bad := []struct{ agent string; o workflow.Outcome }{
		{"analyste", workflow.Outcome{Status: "autre"}}, {"analyste", workflow.Outcome{Status: "done", Section: "  "}},
		{"analyste", workflow.Outcome{Status: "question"}}, {"relecteur", workflow.Outcome{Status: "done", Section: "x"}},
		{"testeur", workflow.Outcome{Status: "done", Section: "x", Verdict: "bof"}},
	}
	for _, c := range bad {
		if err := workflow.Check(c.agent, c.o); !errors.Is(err, workflow.ErrBadOutcome) { t.Errorf("%s %+v: %v", c.agent, c.o, err) }
	}
	for _, c := range []struct{ agent string; o workflow.Outcome }{
		{"analyste", done("")}, {"relecteur", done("ok")}, {"testeur", done("retour")},
		{"developpeur", workflow.Outcome{Status: "question", Question: "?"}},
	} {
		if err := workflow.Check(c.agent, c.o); err != nil { t.Errorf("%s: %v", c.agent, err) }
	}
}

// Review Focus 2
func TestAutonomous(t *testing.T) {
	yes, no := true, false
	if workflow.Autonomous(store.Ticket{}, store.Project{}) { t.Fatal("défaut") }
	if !workflow.Autonomous(store.Ticket{}, store.Project{Autonomous: true}) { t.Fatal("projet") }
	if !workflow.Autonomous(store.Ticket{Autonomous: &yes}, store.Project{}) { t.Fatal("ticket oui") }
	if workflow.Autonomous(store.Ticket{Autonomous: &no}, store.Project{Autonomous: true}) { t.Fatal("ticket non") }
}

func TestStepAndPart(t *testing.T) {
	for agent, want := range map[string][2]string{
		"analyste": {"specification", "spec"}, "designer": {"specification", "design"}, "architecte": {"specification", "architecture"},
		"developpeur": {"developpement", "developpement"}, "relecteur": {"revue", "revue"}, "testeur": {"recette", "recette"},
	} {
		if workflow.StepOf(agent) != want[0] || workflow.PartOf(agent) != want[1] { t.Errorf("%s", agent) }
	}
}
```

```go
// pick_test.go
func cand(id, project int64, kind, step string, pos int64) store.Ticket {
	return store.Ticket{ID: id, ProjectID: project, Kind: kind, Step: step, State: "idle", Position: pos}
}
func ids(ts []store.Ticket) []int64 { var out []int64; for _, t := range ts { out = append(out, t.ID) }; return out }

func TestPickOrder(t *testing.T) {
	all := []store.Ticket{
		cand(1, 1, "feature", "backlog", 1), cand(2, 1, "feature", "revue", 2), cand(3, 1, "bug", "specification", 3),
		cand(4, 1, "feature", "specification", 0), cand(5, 1, "feature", "recette", 9),
	}
	// Plus proche de la fin d'abord ; à étape égale, les bugs ; puis la position.
	if got := ids(workflow.Pick(all, nil, 0)); !slices.Equal(got, []int64{5, 2}) { t.Fatal(got) }
	if got := ids(workflow.Pick(all[2:4], nil, 0)); !slices.Equal(got, []int64{3, 4}) { t.Fatal(got) }
}

func TestPickSkipsUnavailable(t *testing.T) {
	paused := cand(1, 1, "bug", "recette", 1); paused.Paused = true
	archived := cand(2, 1, "bug", "recette", 1); archived.Archived = true
	waiting := cand(3, 1, "bug", "recette", 1); waiting.State = "validation"
	integ := cand(4, 1, "bug", "integration", 1)
	ok := cand(5, 1, "feature", "backlog", 1)
	if got := ids(workflow.Pick([]store.Ticket{paused, archived, waiting, integ, ok}, nil, 0)); !slices.Equal(got, []int64{5}) { t.Fatal(got) }
}

// Review Focus 5
func TestPickLimits(t *testing.T) {
	var all []store.Ticket
	for i := int64(1); i <= 6; i++ { all = append(all, cand(i, 1, "feature", "backlog", i)) }
	if got := workflow.Pick(all, nil, 0); len(got) != 2 { t.Fatal("au plus 2 agents :", ids(got)) }
	if got := workflow.Pick(all, nil, 1); len(got) != 1 { t.Fatal(ids(got)) }
	if got := workflow.Pick(all, nil, 2); len(got) != 0 { t.Fatal(ids(got)) }
	// 2 tickets déjà en cours dans le projet (dont un en attente de validation) : un seul Backlog peut entrer.
	busy := cand(7, 1, "feature", "developpement", 0); busy.State = "running"
	gate := cand(8, 1, "feature", "specification", 0); gate.State = "validation"
	if got := ids(workflow.Pick(append(all, busy, gate), nil, 0)); !slices.Equal(got, []int64{1}) { t.Fatal(got) }
	// 3 en cours : plus aucun Backlog, mais les tickets en cours avancent toujours.
	third := cand(9, 1, "feature", "revue", 0)
	if got := ids(workflow.Pick(append(all, busy, gate, third), nil, 0)); !slices.Equal(got, []int64{9}) { t.Fatal(got) }
}

func TestPickRoundRobin(t *testing.T) {
	all := []store.Ticket{cand(1, 1, "feature", "backlog", 1), cand(2, 1, "feature", "backlog", 2), cand(3, 2, "feature", "backlog", 1)}
	// Le projet 1 vient d'être servi : le projet 2 passe devant, à priorité égale.
	if got := ids(workflow.Pick(all, map[int64]int64{1: 100, 2: 50}, 1)); !slices.Equal(got, []int64{3}) { t.Fatal(got) }
	// Sur un même passage, on alterne.
	if got := ids(workflow.Pick(all, map[int64]int64{1: 50, 2: 50}, 0)); !slices.Equal(got, []int64{1, 3}) { t.Fatal(got) }
}
```

- [ ] **Step 2: Vérifier l'échec**

Run: `go test ./internal/workflow/` — Expected: FAIL, paquet introuvable.

- [ ] **Step 3: Implémenter**

- `Check` : `done` exige une `Section` non blanche ; `question` exige une `Question` non blanche ; `relecteur` et `testeur` en `done` exigent un `Verdict` `ok` ou `retour`. Toute erreur enveloppe `ErrBadOutcome`.
- `Failed` : si `Retries < MaxRetries`, `Retries`+1 et `idle` ; sinon `failed`. L'erreur est gardée dans les deux cas.
- `Retry` : exige l'état `failed`, sinon `ErrNotWaiting`. Remet `Returns`, `Retries` et `Error` à zéro, état `idle`.
- `RequestChange` : exige `specification` + `validation`, sinon `ErrNotWaiting`. `hasDesign` dit si la fiche a une partie design. Le commentaire non blanc est obligatoire.
- `SendBack` : exige `recette` + `validation`. `Returns` inchangé.
- `Pick`, dans cet ordre :
  1. candidats : non archivés, non en pause, état `idle`, étape de `backlog` à `recette` ;
  2. tri : rang d'étape décroissant (`recette` 4, `revue` 3, `developpement` 2, `specification` 1, `backlog` 0), bug avant feature, `lastServed` du projet croissant, `Position` croissante, `ID` croissant ;
  3. parcours du tri en prenant au plus `MaxAgents − running` tickets ; un ticket du Backlog n'est pris que si son projet a moins de `MaxWIP` tickets non archivés aux étapes `specification` à `recette`, en comptant ceux déjà pris dans ce passage ;
  4. après chaque ticket pris, son projet est considéré comme servi à l'instant (pour alterner dans le même passage).

- [ ] **Step 4: Vérifier le succès**

Run: `go test ./internal/workflow/` — Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add -A && git commit -m "feat: règles du workflow et choix des tickets à lancer"
```

---

### Task 3: Les cinq autres agents

**Files:**
- Create: `internal/agents/defs/designer.md`, `architecte.md`, `developpeur.md`, `relecteur.md`, `testeur.md`
- Modify: `internal/agents/agents.go`, `internal/agents/defs/analyste.md`, `internal/agents/defs/_commun.md`
- Test: `internal/agents/agents_test.go`

**Interfaces:**
- Produces: `const agents.Schema` (schéma JSON commun), `func agents.Names() []string` (les six agents du workflow, dans l'ordre).

```go
const Schema = `{"type":"object","properties":{"status":{"type":"string","enum":["done","question"]},"section":{"type":"string"},"question":{"type":"string"},"touches_ui":{"type":"boolean"},"verdict":{"type":"string","enum":["ok","retour"]}},"required":["status"]}`
```

- [ ] **Step 1: Écrire les tests qui échouent**

```go
func TestSixAgents(t *testing.T) {
	want := map[string]struct{ part string; tools []string; must []string }{
		"analyste":    {"spec", []string{"Read", "Glob", "Grep", "Bash"}, []string{"Critères d'acceptation", "Hors périmètre", "ne tranche pas"}},
		"designer":    {"design", []string{"Read", "Glob", "Grep", "Bash", "Write", "Edit"}, []string{"maquette", "composants", "dossier des pièces"}},
		"architecte":  {"architecture", []string{"Read", "Glob", "Grep", "Bash"}, []string{"la plus simple", "étapes", "fichiers"}},
		"developpeur": {"developpement", []string{"Read", "Glob", "Grep", "Bash", "Write", "Edit"}, []string{"TDD", "Un commit par étape", "test qui le reproduit", "lint"}},
		"relecteur":   {"revue", []string{"Read", "Glob", "Grep", "Bash"}, []string{"bloquante", "verdict", "testent vraiment"}},
		"testeur":     {"recette", []string{"Read", "Glob", "Grep", "Bash", "Write"}, []string{"Playwright", "capture", "Ne corrige jamais", "verdict"}},
	}
	if !slices.Equal(agents.Names(), []string{"analyste", "designer", "architecte", "developpeur", "relecteur", "testeur"}) { t.Fatal(agents.Names()) }
	for name, w := range want {
		d, err := agents.Get(name); if err != nil { t.Fatal(name, err) }
		if d.Part != w.part || !slices.Equal(d.Tools, w.tools) { t.Errorf("%s: %+v", name, d) }
		for _, s := range append(w.must, "Interdit de modifier ou supprimer un test", "status") {
			if !strings.Contains(d.Prompt, s) { t.Errorf("%s: consigne absente : %s", name, s) }
		}
	}
	var schema map[string]any
	if json.Unmarshal([]byte(agents.Schema), &schema) != nil { t.Fatal("schéma illisible") }
}
```

- [ ] **Step 2: Vérifier l'échec**

Run: `go test ./internal/agents/` — Expected: FAIL, `agents.Names` et `agents.Schema` non définis.

- [ ] **Step 3: Écrire les fichiers d'agents**

Ajouter à `_commun.md` :

```markdown
- Le worktree peut contenir un travail déjà commencé par une exécution précédente : regarde l'état de git avant de refaire.
- La consigne te donne la fiche du ticket. C'est ta seule mémoire : ne suppose rien qui n'y soit pas.

Résultat à rendre, toujours sous cette forme
- `status: "done"` avec `section` = ta partie de la fiche, en Markdown.
- ou `status: "question"` avec `question` = une seule question précise pour l'utilisateur.
```

Dans `analyste.md`, remplacer le bloc « Résultat à rendre » par :

```markdown
Ne tranche pas à la place de l'utilisateur. Si un point de la demande est flou et que la réponse change ce qui sera construit (comportement, bornes, cas limites visibles), pose la question. N'écris la spec qu'une fois ces points levés.

En plus du résultat commun, rends `touches_ui` = vrai si le ticket change quelque chose de visible à l'écran.
```

`designer.md` :

```markdown
name: designer
part: design
tools: Read,Glob,Grep,Bash,Write,Edit
---
Tu es le Designer. Tu conçois les écrans du ticket à partir de la spec.

- Réutilise les composants et le style existants du projet. Lis-les avant de dessiner.
- Livre une maquette visible, pas une description : un fichier HTML autonome nommé `maquette.html`, écrit dans le dossier des pièces indiqué dans la consigne. N'écris rien d'autre, et rien dans le worktree.
- Ta partie de la fiche explique les choix de la maquette en quelques lignes et cite son nom de fichier.
```

`architecte.md` :

```markdown
name: architecte
part: architecture
tools: Read,Glob,Grep,Bash
---
Tu es l'Architecte. Tu choisis comment construire ce que la spec demande. Tu n'écris aucun fichier.

- Choisis la solution la plus simple qui satisfait la spec. Rien de plus.
- Suis les habitudes du code existant : lis-le avant de décider.
- Découpe en étapes petites et testables une par une, dans l'ordre où les faire.

Forme de ta partie, en Markdown
- `## Approche` : quelques lignes.
- `## Fichiers` : les fichiers à créer ou modifier, avec le rôle de chacun.
- `## Étapes` : liste numérotée ; pour chaque étape, ce qui est fait et le test qui le prouve.
```

`developpeur.md` :

```markdown
name: developpeur
part: developpement
tools: Read,Glob,Grep,Bash,Write,Edit
---
Tu es le Développeur. Tu réalises les étapes de l'architecture dans le worktree du ticket.

- TDD : écris le test, constate qu'il échoue, puis écris le code qui le fait passer.
- Pour un bug : d'abord un test qui le reproduit.
- Un commit par étape, avec un message qui dit ce que l'étape apporte.
- Ne fais rien hors de la spec.
- Avant de rendre : les tests et le lint du projet sont verts, et tu en montres la sortie.
- Si la fiche contient une revue ou une recette avec des remarques, ou un commentaire de l'utilisateur, corrige ces points et eux seuls.

Forme de ta partie, en Markdown
- `## Réalisé` : étape par étape, ce qui a été fait.
- `## Commits` : la liste des commits.
- `## Tests` : la commande lancée et son résultat.
```

`relecteur.md` :

```markdown
name: relecteur
part: revue
tools: Read,Glob,Grep,Bash
---
Tu es le Relecteur. Tu relis le travail du Développeur par rapport à la spec et à l'architecture. Tu ne modifies aucun fichier.

- Relis le diff de la branche du ticket par rapport à la branche principale (`git diff origin/<branche principale>...HEAD`).
- Juge par rapport à la spec et à l'architecture, pas selon tes goûts.
- Classe chaque remarque : bloquante (la spec n'est pas respectée, un défaut réel, un test manquant ou vide) ou non bloquante.
- Vérifie que les tests testent vraiment quelque chose : un test qui passerait sans le code ne compte pas.
- Vérifie les deux interdits : aucun test existant modifié ou supprimé sans raison tirée de la spec, aucun contrôle de CI désactivé.

En plus du résultat commun, rends `verdict` : `"ok"` s'il n'y a aucune remarque bloquante, `"retour"` sinon.

Forme de ta partie, en Markdown
- `## Remarques bloquantes` : chacune avec le fichier, la ligne et ce qu'il faut corriger. « Aucune » sinon.
- `## Remarques non bloquantes`
```

`testeur.md` :

```markdown
name: testeur
part: recette
tools: Read,Glob,Grep,Bash,Write
---
Tu es le Testeur. Tu vérifies chaque critère d'acceptation de la spec dans l'application réelle.

- Démarre l'application du projet comme le projet le prévoit (README, scripts, fichiers Docker).
- Vérifie les critères un par un, avec une preuve par critère.
- Quand le critère est visible à l'écran : fais une capture avec Playwright et Chrome sans affichage (`npx --yes playwright`, navigateur `chrome`, mode sans affichage), enregistrée dans le dossier des pièces indiqué dans la consigne, sous un nom qui cite le critère (`critere-3.png`). Quand rien n'est visible, la sortie d'une commande suffit.
- Ne corrige jamais le code : tu constates et tu renvoies. N'écris que dans le dossier des pièces.
- Arrête tout ce que tu as lancé avant de rendre.

En plus du résultat commun, rends `verdict` : `"ok"` si tous les critères sont vérifiés, `"retour"` si au moins un échoue.

Forme de ta partie, en Markdown : pour chaque critère, son numéro, « vérifié » ou « échec », la preuve (nom de la capture ou sortie de commande), et pour un échec ce qui a été observé.
```

- [ ] **Step 4: Implémenter `Names` et `Schema` dans `agents.go`**

- [ ] **Step 5: Vérifier le succès**

Run: `go test ./internal/agents/` — Expected: PASS (y compris les tests du plan 1/4).

- [ ] **Step 6: Commit**

```bash
git add -A && git commit -m "feat: définitions des cinq autres agents et schéma commun"
```

---

### Task 4: Lancement, entrée standard, dossiers ajoutés, quota atteint

**Files:**
- Modify: `internal/runner/command.go`, `internal/runner/stream.go`, `cmd/fakeclaude/main.go`
- Create: `internal/runner/testdata/quota.jsonl`
- Test: `internal/runner/command_test.go`, `stream_test.go`, `run_test.go`

**Interfaces:**
- Produces:

```go
type Spec struct { /* champs existants */ AddDirs []string; Env []string } // Env : variables ajoutées, "CLE=valeur"
type Quota struct { Status string; Type string; ResetsAt int64; FiveHour, SevenDay Window }
func (r Result) QuotaExhausted() bool // quota atteint : l'exécution n'a pas pu se faire
```

- `fakeclaude` : `FAKECLAUDE_SCRIPT_DIR` désigne un dossier ; le script joué est `<dossier>/<NEWTON_AGENT>.<n>.jsonl` s'il existe (n = numéro de l'appel pour cet agent, à partir de 1, compté dans `<dossier>/.compte-<agent>`), sinon `<dossier>/<NEWTON_AGENT>.jsonl`. `FAKECLAUDE_SCRIPT` garde la priorité s'il est défini. L'enregistrement contient en plus `"stdin"` (la consigne lue) et dans `env` les variables `NEWTON_AGENT` et `NEWTON_TICKET`. Avec `FAKECLAUDE_RECORD_DIR`, un enregistrement par appel : `<dossier>/<agent>.<n>.json`.

- [ ] **Step 1: Écrire le jeu d'essai `testdata/quota.jsonl`**

```
{"type":"system","subtype":"init","session_id":"33333333-3333-4333-8333-333333333333"}
{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":1797810000,"rateLimitType":"five_hour","unifiedWindows":{"five_hour":{"utilization":1,"resetsAt":1797810000,"status":"rejected"},"seven_day":{"utilization":0.4,"resetsAt":1798308000,"status":"allowed"}}},"session_id":"33333333-3333-4333-8333-333333333333"}
{"type":"result","subtype":"success","is_error":true,"result":"You've hit your session limit · resets 3:45pm","session_id":"33333333-3333-4333-8333-333333333333","duration_ms":40,"total_cost_usd":0,"usage":{"input_tokens":0,"output_tokens":0}}
```

La forme exacte de ce cas n'a pas pu être observée sur le vrai CLI (impossible à provoquer). Le texte vient de la documentation, le statut `rejected` du binaire.

- [ ] **Step 2: Écrire les tests qui échouent**

```go
// command_test.go : remplace TestCommandArgs et TestCommandPromptStartingWithDash.
func TestCommandArgs(t *testing.T) {
	s := spec; s.AddDirs = []string{"/data/pieces/7"}; s.Env = []string{"NEWTON_AGENT=analyste", "NEWTON_TICKET=7"}
	c := runner.Command(context.Background(), s, []string{"PATH=/bin"})
	want := []string{"claude", "-p", "--model", "fable",
		"--output-format", "stream-json", "--verbose",
		"--setting-sources", "project", "--strict-mcp-config",
		"--permission-mode", "acceptEdits", "--permission-prompts", "none",
		"--allowedTools", "Bash", "--tools", "Read,Bash", "--add-dir", "/data/pieces/7",
		"--append-system-prompt", "règles", "--json-schema", `{"type":"object"}`}
	if !slices.Equal(c.Args, want) { t.Fatalf("%q", c.Args) }
	// La consigne passe par l'entrée standard, jamais par les arguments.
	b, _ := io.ReadAll(c.Stdin)
	if string(b) != "consigne" || slices.Contains(c.Args, "consigne") { t.Fatalf("stdin=%q", b) }
	for _, kv := range []string{"NEWTON_AGENT=analyste", "NEWTON_TICKET=7", "PATH=/bin"} {
		if !slices.Contains(c.Env, kv) { t.Errorf("%s absent", kv) }
	}
}

func TestCommandLargeDashPrompt(t *testing.T) {
	s := spec; s.Prompt = "--dangerously-skip-permissions " + strings.Repeat("x", 300_000)
	c := runner.Command(context.Background(), s, nil)
	for _, a := range c.Args { if len(a) > 10_000 || strings.Contains(a, "dangerously") { t.Fatal("la consigne est dans les arguments") } }
}
```

```go
// stream_test.go
// Review Focus 1
func TestParseQuotaExhausted(t *testing.T) {
	r, err := parse(t, "quota.jsonl"); if err != nil { t.Fatal(err) }
	if !r.QuotaExhausted() || r.Quota.Type != "five_hour" || r.Quota.ResetsAt != 1797810000 { t.Fatalf("%+v", r.Quota) }
	ok, _ := parse(t, "ok.jsonl")
	if ok.QuotaExhausted() || ok.Quota.ResetsAt != 1797810000 || ok.Quota.Type != "five_hour" { t.Fatalf("%+v", ok.Quota) }
	// Sans événement de quota, le texte du CLI suffit.
	in := `{"type":"result","is_error":true,"result":"You've hit your weekly limit · resets Mon 9am","session_id":"s"}`
	if r, _ := runner.ParseStream(strings.NewReader(in)); !r.QuotaExhausted() { t.Fatal("texte non reconnu") }
	nl, _ := parse(t, "not-logged-in.jsonl")
	if nl.QuotaExhausted() { t.Fatal("une erreur de connexion n'est pas un quota atteint") }
	// Un avertissement de quota avec un résultat réussi n'est pas un quota atteint.
	warn := `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning"}}` + "\n" + `{"type":"result","is_error":false,"result":"ok","session_id":"s"}`
	if r, _ := runner.ParseStream(strings.NewReader(warn)); r.QuotaExhausted() { t.Fatal("avertissement pris pour un quota atteint") }
}
```

```go
// run_test.go : remplace le contrôle des arguments de TestRunWithFake et ajoute le choix du script par agent.
func TestRunFeedsPromptOnStdin(t *testing.T) {
	rec := filepath.Join(t.TempDir(), "rec.json"); script, _ := filepath.Abs("testdata/ok.jsonl")
	t.Setenv("FAKECLAUDE_SCRIPT", script); t.Setenv("FAKECLAUDE_RECORD", rec)
	s := spec; s.Binary, s.WorkDir, s.Prompt, s.Env = buildFake(t), t.TempDir(), "- consigne\nsur deux lignes", []string{"NEWTON_AGENT=analyste"}
	if _, err := runner.Run(context.Background(), s); err != nil { t.Fatal(err) }
	var got struct{ Stdin string; Env map[string]string }
	b, _ := os.ReadFile(rec); json.Unmarshal(b, &got)
	if got.Stdin != "- consigne\nsur deux lignes" || got.Env["NEWTON_AGENT"] != "analyste" { t.Fatalf("%+v", got) }
}

func TestFakeScriptPerAgentAndCall(t *testing.T) {
	dir, recs := t.TempDir(), t.TempDir()
	ok, _ := os.ReadFile("testdata/ok.jsonl"); nl, _ := os.ReadFile("testdata/not-logged-in.jsonl")
	os.WriteFile(filepath.Join(dir, "relecteur.jsonl"), ok, 0o644)
	os.WriteFile(filepath.Join(dir, "relecteur.2.jsonl"), nl, 0o644)
	t.Setenv("FAKECLAUDE_SCRIPT_DIR", dir); t.Setenv("FAKECLAUDE_RECORD_DIR", recs)
	s := spec; s.Binary, s.WorkDir, s.Env = buildFake(t), t.TempDir(), []string{"NEWTON_AGENT=relecteur"}
	want := []bool{false, true, false} // 1er appel : défaut ; 2e : script numéroté ; 3e : défaut
	for i, isErr := range want {
		r, err := runner.Run(context.Background(), s)
		if err != nil || r.IsError != isErr { t.Fatalf("appel %d: %+v %v", i+1, r, err) }
	}
	if _, err := os.Stat(filepath.Join(recs, "relecteur.3.json")); err != nil { t.Fatal("enregistrement du 3e appel absent") }
}
```

- [ ] **Step 3: Vérifier l'échec**

Run: `go test ./internal/runner/` — Expected: FAIL, `AddDirs`, `Env`, `QuotaExhausted` non définis.

- [ ] **Step 4: Implémenter**

- `Command` : `cmd.Stdin = strings.NewReader(s.Prompt)` ; plus de consigne dans les arguments ni de préfixe pour les tirets ; un couple `--add-dir <dossier>` par élément de `AddDirs`, juste après `--tools` ; `Env` ajouté après les deux variables de l'abonnement.
- `ParseStream` : remplir `Quota.Type` (`rateLimitType`) et `Quota.ResetsAt` (`resetsAt` de premier niveau).
- `QuotaExhausted` : vrai si `IsError` et (statut `rejected`, ou texte contenant `hit your` et `limit`, sans tenir compte de la casse).
- `fakeclaude` : lit toute l'entrée standard avant d'écrire.

- [ ] **Step 5: Vérifier le succès**

Run: `go test ./internal/runner/` — Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add -A && git commit -m "feat: consigne par l'entrée standard, dossiers ajoutés et détection du quota atteint"
```

---

### Task 5: Consigne d'un agent

**Files:**
- Modify: `internal/engine/prompt.go`
- Test: `internal/engine/prompt_test.go`

**Interfaces:**
- Consumes: `store.Project`, `store.Ticket`, `store.Question` (tâche 1), `workflow.Outcome` (tâche 2).
- Produces:

```go
type Brief struct {
	Project   store.Project
	Ticket    store.Ticket
	Agent     string
	Sections  map[string]string  // parties déjà écrites
	QA        []store.Question   // questions déjà répondues sur ce ticket
	PiecesDir string
}
func BuildPrompt(b Brief) string
func parseOutcome(raw json.RawMessage) (workflow.Outcome, error) // lecture seule, la validité est jugée par workflow.Check
```

`engine.AnalystSchema` et l'ancien `BuildPrompt(p, t)` sont supprimés. Les deux appels de l'ancien moteur (`Start`, `Answer`) sont adaptés pour passer un `Brief` et `agents.Schema`, sans autre changement, afin que tout compile encore.

- [ ] **Step 1: Écrire les tests qui échouent**

```go
func brief(agent string) engine.Brief {
	return engine.Brief{
		Project: store.Project{Name: "boutique", DefaultBranch: "main"},
		Ticket:  store.Ticket{ID: 7, Kind: "bug", Title: "Total faux", Description: "La TVA est doublée.", Branch: "newton/7-total-faux"},
		Agent:   agent, PiecesDir: "/data/pieces/7",
		Sections: map[string]string{"spec": "SPEC-TEXTE", "architecture": "ARCHI-TEXTE", "revue": "REVUE-TEXTE"},
		QA:       []store.Question{{Text: "Arrondi au centime ?", Answer: "Oui, au centime."}},
	}
}

func TestBuildPromptCarriesTheFiche(t *testing.T) {
	p := engine.BuildPrompt(brief("developpeur"))
	for _, s := range []string{"boutique", "#7", "bug", "Total faux", "La TVA est doublée.", "SPEC-TEXTE", "ARCHI-TEXTE", "REVUE-TEXTE",
		"Arrondi au centime ?", "Oui, au centime.", "/data/pieces/7", "newton/7-total-faux", "main"} {
		if !strings.Contains(p, s) { t.Errorf("%q absent de la consigne", s) }
	}
	// L'ordre suit le workflow : la spec avant l'architecture, avant la revue.
	if !(strings.Index(p, "SPEC-TEXTE") < strings.Index(p, "ARCHI-TEXTE") && strings.Index(p, "ARCHI-TEXTE") < strings.Index(p, "REVUE-TEXTE")) { t.Fatal("ordre des parties") }
}

func TestBuildPromptFeedback(t *testing.T) {
	b := brief("analyste"); b.Ticket.Feedback = "Ajoute le cas des remises."
	p := engine.BuildPrompt(b)
	if !strings.Contains(p, "Ajoute le cas des remises.") || !strings.Contains(p, "Commentaire de l'utilisateur") { t.Fatal(p) }
	// Une modification demandée : l'agent reçoit sa propre partie actuelle pour la corriger.
	if !strings.Contains(p, "SPEC-TEXTE") { t.Fatal("la partie à corriger est absente") }
	if strings.Contains(engine.BuildPrompt(brief("analyste")), "Commentaire de l'utilisateur") { t.Fatal("commentaire fantôme") }
}

func TestBuildPromptSaysWhatToProduce(t *testing.T) {
	for agent, part := range map[string]string{"analyste": "spec", "architecte": "architecture", "testeur": "recette"} {
		if p := engine.BuildPrompt(brief(agent)); !strings.Contains(p, "« "+part+" »") { t.Errorf("%s: partie attendue non nommée", agent) }
	}
}

func TestParseOutcome(t *testing.T) {
	o, err := engine.ParseOutcomeForTest(json.RawMessage(`{"status":"done","section":"x","touches_ui":true,"verdict":"retour"}`))
	if err != nil || o.Status != "done" || o.Section != "x" || !o.TouchesUI || o.Verdict != "retour" { t.Fatalf("%+v %v", o, err) }
	for _, raw := range []string{``, `pas du json`, `null`} {
		if _, err := engine.ParseOutcomeForTest(json.RawMessage(raw)); err == nil { t.Errorf("%q accepté", raw) }
	}
}
```

`ParseOutcomeForTest` est exporté par un fichier `export_test.go` du paquet `engine`.

- [ ] **Step 2: Vérifier l'échec**

Run: `go test ./internal/engine/ -run 'Prompt|Outcome'` — Expected: FAIL, `Brief` non défini.

- [ ] **Step 3: Implémenter `BuildPrompt`**

Texte, dans cet ordre : projet et branche principale ; ticket (numéro, type, titre, branche) ; demande de l'utilisateur ; questions déjà répondues ; parties de la fiche dans l'ordre `spec`, `design`, `architecture`, `developpement`, `revue`, `recette`, chacune sous un titre ; commentaire de l'utilisateur s'il y en a un ; dossier des pièces ; enfin une ligne `Ta partie à rendre : « <partie> »`.

- [ ] **Step 4: Vérifier le succès**

Run: `go test ./internal/engine/ -run 'Prompt|Outcome'` — Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add -A && git commit -m "feat: consigne d'un agent construite à partir de la fiche"
```

---

### Task 6: Moteur, exécution et ordonnancement

**Files:**
- Create: `internal/engine/execute.go`
- Modify: `internal/engine/engine.go` (réécrit)
- Test: `internal/engine/engine_test.go` (réécrit), `internal/engine/harness_test.go`

**Interfaces:**
- Consumes: tâches 1 à 5, `gitops`.
- Produces:

```go
type Deps struct {
	Store *store.Store; DataDir, ClaudeBin string
	Run RunFunc
	Now func() time.Time // nil = time.Now
}
func New(d Deps) *Engine
func (e *Engine) Run(ctx context.Context) // boucle : un passage à chaque réveil et toutes les 5 secondes ; rend la main après l'arrêt et la fin des exécutions
func (e *Engine) Wake()
func (e *Engine) Tick(ctx context.Context) int // un passage ; renvoie le nombre d'exécutions lancées
func (e *Engine) Wait()                        // attend la fin des exécutions lancées
func (e *Engine) Recover() error
func (e *Engine) TestSubscription(ctx context.Context, subscriptionID int64) (runner.Result, error)
func (e *Engine) PiecesDir(ticketID int64) string
```

`Start`, l'ancien `Answer` et `store.SetTicket` disparaissent (l'action `Answer` revient à la tâche 7). `store.InterruptRunning` change : les tickets `running` repassent à `idle`, sans erreur, puisqu'ils repartiront seuls.

**Compilation :** de cette tâche à la tâche 9, `internal/web` et `cmd/newton` ne compilent plus, car ils appellent l'ancien moteur. Les tests se lancent par paquet (`./internal/store/ ./internal/engine/`). La suite complète redevient verte à la tâche 9.

- [ ] **Step 1: Écrire le banc d'essai `harness_test.go`**

```go
// fake joue des résultats par agent et enregistre les lancements.
type fake struct {
	mu      sync.Mutex
	queue   map[string][]runner.Result // résultats successifs par agent ; le dernier est rejoué
	calls   []runner.Spec
	block   chan struct{}              // non nil : chaque exécution attend sa fermeture ou l'annulation
	running, peak int
}
func agentOf(sp runner.Spec) string // lit NEWTON_AGENT dans sp.Env
func (f *fake) run(ctx context.Context, sp runner.Spec) (runner.Result, error)
// run : compte les exécutions simultanées (peak) ; si block est non nil, attend ; sur annulation rend runner.ErrCanceled.
func (f *fake) callsOf(agent string) []runner.Spec

type bench struct { e *engine.Engine; s *store.Store; f *fake; data string; now time.Time }
func newBench(t *testing.T) *bench // dépôt distant local cloné dans repos/boutique, projet « boutique », abonnement « perso », horloge fixe
func (b *bench) ticket(t *testing.T, kind, title string) store.Ticket
func (b *bench) drain() // Tick puis Wait, jusqu'à ce que Tick rende 0
func out(extra string) runner.Result // résultat "done" avec section "PARTIE" ; extra ajoute des champs JSON, par exemple `,"verdict":"ok"`

// happy remplit la file : tous les agents réussissent, sans interface.
func (b *bench) happy() // analyste, designer, architecte, developpeur : out("") ; relecteur, testeur : out(`,"verdict":"ok"`)
```

- [ ] **Step 2: Écrire les tests qui échouent**

```go
func TestFullWorkflowWithGates(t *testing.T) {
	b := newBench(t); b.happy(); tk := b.ticket(t, "feature", "Filtre par date")
	b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.Step != "specification" || got.State != "validation" || got.Branch != "newton/1-filtre-par-date" { t.Fatalf("%+v", got) }
	if m, _ := b.s.Sections(tk.ID); m["spec"] != "PARTIE" || m["architecture"] != "PARTIE" || len(m) != 2 { t.Fatalf("%v", m) }
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = "developpement", "idle", "developpeur" }) // validation faite (tâche 7)
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.Step != "recette" || got.State != "validation" { t.Fatalf("%+v", got) }
	models := map[string]string{"analyste": "fable", "architecte": "opus", "developpeur": "sonnet", "relecteur": "opus", "testeur": "sonnet"}
	for agent, model := range models {
		c := b.f.callsOf(agent)
		if len(c) != 1 || c[0].Model != model || c[0].Schema != agents.Schema { t.Fatalf("%s: %d appels %+v", agent, len(c), c) }
		if !slices.Contains(c[0].Env, "NEWTON_TICKET=1") || !slices.Equal(c[0].AddDirs, []string{b.e.PiecesDir(1)}) { t.Errorf("%s: %+v", agent, c[0]) }
	}
	if len(b.f.callsOf("designer")) != 0 { t.Fatal("designer lancé sans interface") }
	if fi, err := os.Stat(b.e.PiecesDir(1)); err != nil || !fi.IsDir() { t.Fatal("dossier des pièces absent") }
	if runs, _ := b.s.RunsByTicket(tk.ID); len(runs) != 5 { t.Fatal(len(runs)) }
}

func TestDesignerWhenUI(t *testing.T) {
	b := newBench(t); b.happy(); b.f.queue["analyste"] = []runner.Result{out(`,"touches_ui":true`)}
	tk := b.ticket(t, "feature", "Mode sombre"); b.drain()
	if len(b.f.callsOf("designer")) != 1 { t.Fatal("designer non lancé") }
	if m, _ := b.s.Sections(tk.ID); m["design"] != "PARTIE" { t.Fatalf("%v", m) }
	if got, _ := b.s.Ticket(tk.ID); !got.TouchesUI { t.Fatal("touches_ui non enregistré") }
}

// Review Focus 2
func TestAutonomousSkipsAndReleasesGates(t *testing.T) {
	b := newBench(t); b.happy(); tk := b.ticket(t, "feature", "A"); b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.State != "validation" { t.Fatal(got.State) }
	b.s.SetProjectAutonomous(1, true) // le projet passe en autonome : le ticket en attente repart
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.Step != "integration" || got.State != "idle" { t.Fatalf("%+v", got) }
	// Surcharge « non » sur un ticket : il s'arrête au point d'arrêt malgré le projet autonome.
	no := false; tk2 := b.ticket(t, "feature", "B"); b.s.UpdateTicket(tk2.ID, func(x *store.Ticket) { x.Autonomous = &no }); b.drain()
	if got, _ := b.s.Ticket(tk2.ID); got.Step != "specification" || got.State != "validation" { t.Fatalf("%+v", got) }
}

// Review Focus 4
func TestReviewLoopStopsAtCap(t *testing.T) {
	b := newBench(t); b.happy(); b.s.SetProjectAutonomous(1, true)
	b.f.queue["relecteur"] = []runner.Result{out(`,"verdict":"retour"`)} // toujours un retour
	tk := b.ticket(t, "feature", "A"); b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "failed" || !strings.Contains(got.Error, "Plafond de 3 allers-retours") { t.Fatalf("%+v", got) }
	if n := len(b.f.callsOf("developpeur")); n != 4 { t.Fatal("développeur lancé", n, "fois") }
	if n := len(b.f.callsOf("relecteur")); n != 4 { t.Fatal("relecteur lancé", n, "fois") }
	// Le développeur reçoit la revue dans sa consigne.
	if !strings.Contains(b.f.callsOf("developpeur")[1].Prompt, "PARTIE") { t.Fatal("revue absente de la consigne du développeur") }
}

func TestRetryOnceThenStop(t *testing.T) {
	b := newBench(t); b.happy()
	b.f.queue["analyste"] = []runner.Result{{IsError: true, Text: "erreur passagère"}}
	tk := b.ticket(t, "feature", "A"); b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "failed" || got.Error != "erreur passagère" || len(b.f.callsOf("analyste")) != 2 { t.Fatalf("%+v, %d appels", got, len(b.f.callsOf("analyste"))) }
	if m, _ := b.s.Sections(tk.ID); len(m) != 0 { t.Fatal("fiche écrite malgré l'échec") }
	// Un résultat invalide suit le même chemin.
	b2 := newBench(t); b2.happy(); b2.f.queue["relecteur"] = []runner.Result{out("")} // pas de verdict
	b2.s.SetProjectAutonomous(1, true); tk2 := b2.ticket(t, "feature", "B"); b2.drain()
	if got, _ := b2.s.Ticket(tk2.ID); got.State != "failed" || !strings.Contains(got.Error, "résultat de l'agent invalide") { t.Fatalf("%+v", got) }
}

// Review Focus 1
func TestQuotaPauseAndResume(t *testing.T) {
	b := newBench(t); b.happy()
	reset := b.now.Add(time.Hour).Unix()
	b.f.queue["analyste"] = []runner.Result{
		{IsError: true, SessionID: "s-quota", Text: "You've hit your session limit", Quota: &runner.Quota{Status: "rejected", ResetsAt: reset}},
		out(""),
	}
	tk := b.ticket(t, "feature", "A"); b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "idle" || got.Retries != 0 || got.Error != "" { t.Fatalf("un quota atteint n'est pas un échec : %+v", got) }
	if sub, _ := b.s.Subscription(1); sub.ExhaustedUntil != reset { t.Fatalf("%+v", sub) }
	if runs, _ := b.s.RunsByTicket(tk.ID); len(runs) != 1 || runs[0].Status != "quota" { t.Fatalf("%+v", runs) }
	if n := b.e.Tick(context.Background()); n != 0 { t.Fatal("exécution lancée pendant la pause de quota") }
	b.now = b.now.Add(2 * time.Hour) // l'heure de réinitialisation est passée
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 2 || c[1].Resume != "s-quota" || !strings.Contains(c[1].Prompt, "Reprends") { t.Fatalf("%+v", c) }
	if got, _ := b.s.Ticket(tk.ID); got.State != "validation" { t.Fatalf("%+v", got) }
	// Sans heure de réinitialisation connue : nouvelle tentative 15 minutes plus tard.
	b2 := newBench(t); b2.happy(); b2.f.queue["analyste"] = []runner.Result{{IsError: true, Text: "You've hit your weekly limit"}}
	b2.ticket(t, "feature", "B"); b2.drain()
	if sub, _ := b2.s.Subscription(1); sub.ExhaustedUntil != b2.now.Add(15*time.Minute).Unix() { t.Fatalf("%+v", sub) }
}

func TestQuestionStopsTicket(t *testing.T) {
	b := newBench(t); b.happy()
	b.f.queue["analyste"] = []runner.Result{{SessionID: "s1", Structured: json.RawMessage(`{"status":"question","question":"15 minutes ?"}`)}}
	tk := b.ticket(t, "feature", "A"); b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.State != "question" || got.Agent != "analyste" { t.Fatalf("%+v", got) }
	if q, ok, _ := b.s.OpenQuestion(tk.ID); !ok || q.Text != "15 minutes ?" { t.Fatalf("%+v", q) }
}

// Review Focus 5
func TestNeverMoreThanTwoAgentsNorThreeInProgress(t *testing.T) {
	b := newBench(t); b.happy(); b.s.SetProjectAutonomous(1, true)
	for i := 0; i < 6; i++ { b.ticket(t, "feature", fmt.Sprintf("T%d", i)) }
	b.f.block = make(chan struct{})
	if n := b.e.Tick(context.Background()); n != 2 { t.Fatal("lancés :", n) }
	if n := b.e.Tick(context.Background()); n != 0 { t.Fatal("troisième agent lancé") }
	close(b.f.block); b.f.block = nil
	for i := 0; i < 200; i++ { // on avance pas à pas en vérifiant la limite de tickets en cours
		b.e.Wait()
		inProgress := 0
		all, _ := b.s.ActiveTickets()
		for _, x := range all { if x.Step != "backlog" && x.Step != "integration" { inProgress++ } }
		if inProgress > 3 { t.Fatal("tickets en cours :", inProgress) }
		if b.e.Tick(context.Background()) == 0 { break }
	}
	if b.f.peak > 2 { t.Fatal("agents simultanés :", b.f.peak) }
	all, _ := b.s.ActiveTickets()
	for _, x := range all { if x.Step != "integration" { t.Fatalf("ticket resté en route : %+v", x) } }
}

func TestPausedTicketWaits(t *testing.T) {
	b := newBench(t); b.happy(); tk := b.ticket(t, "feature", "A")
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Paused = true }); b.drain()
	if len(b.f.calls) != 0 { t.Fatal("ticket en pause lancé") }
}

func TestNoSubscriptionStartsNothing(t *testing.T) { /* banc sans abonnement : Tick rend 0, le ticket reste idle dans le Backlog */ }

func TestShutdownMakesTicketIdle(t *testing.T) {
	b := newBench(t); b.happy(); b.f.block = make(chan struct{}); tk := b.ticket(t, "feature", "A")
	ctx, cancel := context.WithCancel(context.Background())
	b.e.Tick(ctx); cancel(); b.e.Wait()
	if got, _ := b.s.Ticket(tk.ID); got.State != "idle" || got.Retries != 0 { t.Fatalf("%+v", got) }
	if runs, _ := b.s.RunsByTicket(tk.ID); runs[0].Status != "interrupted" { t.Fatalf("%+v", runs) }
}

func TestPanicIsContained(t *testing.T) {
	b := newBench(t)
	e := engine.New(engine.Deps{Store: b.s, DataDir: b.data, Now: func() time.Time { return b.now },
		Run: func(context.Context, runner.Spec) (runner.Result, error) { panic("boum") }})
	tk := b.ticket(t, "feature", "A"); e.Tick(context.Background()); e.Wait()
	if got, _ := b.s.Ticket(tk.ID); got.State == "running" || !strings.Contains(got.Error, "erreur interne") { t.Fatalf("%+v", got) }
}

func TestGitFailureFollowsRetryRule(t *testing.T) { /* projet sans clone : après drain, ticket failed, erreur de git, aucun appel au CLI */ }

func TestRunLoopStopsCleanly(t *testing.T) {
	b := newBench(t); b.happy(); b.ticket(t, "feature", "A")
	ctx, cancel := context.WithCancel(context.Background()); done := make(chan struct{})
	go func() { b.e.Run(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for { if g, _ := b.s.Ticket(1); g.State == "validation" { break }; if time.Now().After(deadline) { t.Fatal("la boucle n'a pas fait avancer le ticket") }; time.Sleep(10 * time.Millisecond) }
	cancel()
	select { case <-done: case <-time.After(5 * time.Second): t.Fatal("la boucle ne s'arrête pas") }
}
```

Les tests du plan 1/4 `TestRecover` et `TestSubscriptionTrial` sont gardés, adaptés au banc (après `Recover`, le ticket est `idle`).

Dans `internal/store/store_test.go`, `TestInterruptRunning` est remplacé par :

```go
func TestInterruptRunningMakesIdle(t *testing.T) { // remplace TestInterruptRunning
	s := open(t); p, _ := s.CreateProject("p", "u", "main"); tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, _ := s.CreateSubscription("a", "tok"); s.Claim(tk.ID, "idle"); r, _ := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	if n, _ := s.InterruptRunning(); n != 1 { t.Fatal(n) }
	if g, _ := s.Ticket(tk.ID); g.State != "idle" || g.Error != "" { t.Fatalf("%+v", g) }
	if g, _ := s.Run(r.ID); g.Status != "interrupted" { t.Fatal(g.Status) }
}
```

- [ ] **Step 3: Vérifier l'échec**

Run: `go test ./internal/engine/` — Expected: FAIL, `Tick`, `Wait`, `PiecesDir` non définis.

- [ ] **Step 4: Implémenter**

`Tick`, dans cet ordre :

1. Premier abonnement ; aucun → 0. `ExhaustedUntil` dans le futur → 0.
2. Libérer les points d'arrêt : pour chaque ticket actif en `validation` dont `workflow.Autonomous` est vrai, appliquer `workflow.Validate`.
3. `workflow.Pick(tickets actifs, LastServedAt par projet, nombre de tickets running)`.
4. Pour chaque ticket choisi : `Claim(id, "idle")` ; s'il réussit, `TouchProject` à l'instant et lancer `execute` dans une goroutine suivie par un `sync.WaitGroup`.

`execute(ctx, ticket)` :

1. `defer` : un `recover` qui applique `workflow.Failed(t, "erreur interne : …")` ; puis `Wake`.
2. Si l'étape est `backlog` : `workflow.Start`, `gitops.Fetch`, `gitops.AddWorktree`, branche enregistrée. Une erreur de git → `workflow.Failed`.
3. Créer le dossier des pièces. Choisir la reprise :
   - dernière exécution du ticket par le même agent en état `question`, avec une question répondue → `Resume` = sa session, consigne = la réponse ;
   - dernière exécution par le même agent en état `quota`, avec une session → `Resume` = sa session, consigne = `Reprends là où tu t'es arrêté.` ;
   - sinon, consigne = `BuildPrompt`.
4. `StartRun`, puis `Run` avec un contexte propre au ticket (enregistré pour l'annulation, tâche 7).
5. Appliquer, par `UpdateTicket` :
   - `QuotaExhausted` → exécution `quota` ; `SetExhaustedUntil` à `Quota.ResetsAt`, ou à maintenant + 15 minutes ; ticket `idle`, sans toucher `Retries` ;
   - `runner.ErrCanceled` → exécution `interrupted` ; ticket `idle` ;
   - autre erreur, `IsError`, résultat illisible ou refusé par `workflow.Check` (message `résultat de l'agent invalide : …`) → exécution `failed` ; `workflow.Failed` ;
   - `question` → `AskQuestion`, exécution `question`, ticket `question` ;
   - `done` → `PutSection(PartOf(agent))`, exécution `done`, `workflow.Done` avec l'autonomie relue à cet instant.
   Si le ticket a été archivé entre-temps, ne rien écrire dans la fiche (tâche 7).

`Run` : `Tick`, puis attendre un réveil, 5 secondes ou l'arrêt ; à l'arrêt, `Wait` puis retour. `Wake` ne bloque jamais (canal de capacité 1).

`Recover` : `InterruptRunning`.

- [ ] **Step 5: Vérifier le succès**

Run: `go test -race ./internal/store/ ./internal/engine/ ./internal/workflow/ ./internal/runner/ ./internal/agents/` — Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add -A && git commit -m "feat: boucle d'ordonnancement, exécution des six agents, relance et pause sur quota"
```

---

### Task 7: Actions de l'utilisateur

**Files:**
- Create: `internal/engine/actions.go`
- Test: `internal/engine/actions_test.go`

**Interfaces:**
- Consumes: tâches 1, 2 et 6.
- Produces (toutes réveillent la boucle en cas de succès) :

```go
func (e *Engine) Answer(ticketID int64, answer string) error       // question → idle, la reprise se fait au passage suivant
func (e *Engine) Validate(ticketID int64) error
func (e *Engine) RequestChange(ticketID int64, part, comment string) error
func (e *Engine) SendBack(ticketID int64, comment string) error
func (e *Engine) Retry(ticketID int64) error
func (e *Engine) SetPaused(ticketID int64, paused bool) error
func (e *Engine) SetTicketAutonomous(ticketID int64, mode string) error // "oui", "non", "projet"
func (e *Engine) SetProjectAutonomous(projectID int64, on bool) error
func (e *Engine) MoveFirst(ticketID int64) error
func (e *Engine) Cancel(ctx context.Context, ticketID int64) error
```

Erreurs : `store.ErrNotFound` pour un ticket absent ou archivé ; `workflow.ErrNotWaiting` quand l'état ne permet pas l'action ; `workflow.ErrBadPart`.

- [ ] **Step 1: Écrire les tests qui échouent**

```go
func TestAnswerResumesSameSession(t *testing.T) {
	b := newBench(t); b.happy()
	b.f.queue["analyste"] = []runner.Result{{SessionID: "s1", Structured: json.RawMessage(`{"status":"question","question":"15 minutes ?"}`)}, out("")}
	tk := b.ticket(t, "feature", "A"); b.drain()
	if err := b.e.Answer(tk.ID, "oui, 15 minutes"); err != nil { t.Fatal(err) }
	if err := b.e.Answer(tk.ID, "encore"); !errors.Is(err, workflow.ErrNotWaiting) { t.Fatal(err) }
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 2 || c[1].Resume != "s1" || c[1].Prompt != "oui, 15 minutes" || c[1].Model != "fable" { t.Fatalf("%+v", c) }
	// L'agent suivant connaît la question et sa réponse.
	if p := b.f.callsOf("architecte")[0].Prompt; !strings.Contains(p, "15 minutes ?") || !strings.Contains(p, "oui, 15 minutes") { t.Fatal("échange absent de la consigne suivante") }
	if got, _ := b.s.Ticket(tk.ID); got.State != "validation" { t.Fatalf("%+v", got) }
}

func TestAnswerSurvivesFailedResume(t *testing.T) {
	b := newBench(t); b.happy()
	b.f.queue["analyste"] = []runner.Result{
		{SessionID: "s1", Structured: json.RawMessage(`{"status":"question","question":"15 minutes ?"}`)},
		{IsError: true, Text: "erreur passagère"}, // la reprise échoue
		out(""),                                    // la relance repart d'une session neuve
	}
	tk := b.ticket(t, "feature", "A"); b.drain(); b.e.Answer(tk.ID, "oui, 15 minutes"); b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 3 || c[2].Resume != "" || !strings.Contains(c[2].Prompt, "oui, 15 minutes") { t.Fatalf("la réponse est perdue : %+v", c[2]) }
}

func TestValidateBothGates(t *testing.T) {
	b := newBench(t); b.happy(); tk := b.ticket(t, "feature", "A"); b.drain()
	if err := b.e.Validate(tk.ID); err != nil { t.Fatal(err) }
	if err := b.e.Validate(tk.ID); !errors.Is(err, workflow.ErrNotWaiting) { t.Fatal(err) }
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.Step != "recette" || got.State != "validation" { t.Fatalf("%+v", got) }
	b.e.Validate(tk.ID)
	if got, _ := b.s.Ticket(tk.ID); got.Step != "integration" || got.State != "idle" { t.Fatalf("%+v", got) }
	if err := b.e.Validate(999); !errors.Is(err, store.ErrNotFound) { t.Fatal(err) }
}

func TestRequestChangeRedoesDownstream(t *testing.T) {
	b := newBench(t); b.happy(); b.f.queue["analyste"] = []runner.Result{out(`,"touches_ui":true`)}
	tk := b.ticket(t, "feature", "A"); b.drain()
	if err := b.e.RequestChange(tk.ID, "recette", "x"); !errors.Is(err, workflow.ErrBadPart) { t.Fatal(err) }
	if err := b.e.RequestChange(tk.ID, "spec", "Ajoute le cas des remises."); err != nil { t.Fatal(err) }
	if m, _ := b.s.Sections(tk.ID); len(m) != 1 || m["spec"] == "" { t.Fatalf("parties en aval non effacées : %v", m) }
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 2 || !strings.Contains(c[1].Prompt, "Ajoute le cas des remises.") || c[1].Resume != "" { t.Fatalf("%+v", c) }
	if len(b.f.callsOf("designer")) != 2 || len(b.f.callsOf("architecte")) != 2 { t.Fatal("parties en aval non refaites") }
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "validation" || got.Feedback != "" { t.Fatalf("%+v", got) }
}

func TestSendBackGoesToDeveloper(t *testing.T) {
	b := newBench(t); b.happy(); tk := b.ticket(t, "feature", "A"); b.drain(); b.e.Validate(tk.ID); b.drain()
	if err := b.e.SendBack(tk.ID, "le total est faux"); err != nil { t.Fatal(err) }
	b.drain()
	c := b.f.callsOf("developpeur")
	if len(c) != 2 || !strings.Contains(c[1].Prompt, "le total est faux") { t.Fatalf("%+v", c) }
	if got, _ := b.s.Ticket(tk.ID); got.Step != "recette" || got.State != "validation" { t.Fatalf("%+v", got) }
}

func TestRetryAfterFailure(t *testing.T) {
	b := newBench(t); b.happy(); b.f.queue["analyste"] = []runner.Result{{IsError: true, Text: "x"}, {IsError: true, Text: "x"}, out("")}
	tk := b.ticket(t, "feature", "A"); b.drain()
	if err := b.e.Retry(tk.ID); err != nil { t.Fatal(err) }
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.State != "validation" || got.Error != "" { t.Fatalf("%+v", got) }
}

func TestPauseAndResume(t *testing.T) {
	b := newBench(t); b.happy(); tk := b.ticket(t, "feature", "A")
	b.e.SetPaused(tk.ID, true); b.drain()
	if len(b.f.calls) != 0 { t.Fatal("lancé en pause") }
	b.e.SetPaused(tk.ID, false); b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.State != "validation" { t.Fatalf("%+v", got) }
}

func TestTicketAutonomousModes(t *testing.T) {
	b := newBench(t); b.happy(); tk := b.ticket(t, "feature", "A"); b.drain()
	if err := b.e.SetTicketAutonomous(tk.ID, "peut-être"); err == nil { t.Fatal("mode invalide accepté") }
	b.e.SetTicketAutonomous(tk.ID, "oui"); b.drain() // le ticket en attente repart et va au bout
	if got, _ := b.s.Ticket(tk.ID); got.Step != "integration" { t.Fatalf("%+v", got) }
	b.e.SetTicketAutonomous(tk.ID, "projet")
	if got, _ := b.s.Ticket(tk.ID); got.Autonomous != nil { t.Fatal("surcharge non retirée") }
}

func TestMoveFirstChangesOrder(t *testing.T) {
	b := newBench(t); b.happy(); b.f.block = make(chan struct{})
	b.ticket(t, "feature", "A"); b.ticket(t, "feature", "B"); c := b.ticket(t, "feature", "C")
	b.e.MoveFirst(c.ID); b.e.Tick(context.Background())
	if got, _ := b.s.Ticket(c.ID); got.State != "running" { t.Fatal("le ticket passé en premier n'a pas démarré") }
	close(b.f.block); b.e.Wait()
}

// Review Focus 3
func TestCancelDuringRun(t *testing.T) {
	b := newBench(t); b.happy(); b.f.block = make(chan struct{}); tk := b.ticket(t, "feature", "A")
	b.e.Tick(context.Background())
	deadline := time.Now().Add(5 * time.Second)
	for len(b.f.calls) == 0 { if time.Now().After(deadline) { t.Fatal("agent non démarré") }; time.Sleep(5 * time.Millisecond) }
	wt := b.f.calls[0].WorkDir
	if err := b.e.Cancel(context.Background(), tk.ID); err != nil { t.Fatal(err) }
	b.e.Wait()
	got, _ := b.s.Ticket(tk.ID)
	if !got.Archived || got.State == "running" { t.Fatalf("%+v", got) }
	if m, _ := b.s.Sections(tk.ID); len(m) != 0 { t.Fatal("fiche écrite après l'annulation") }
	if _, err := os.Stat(wt); !os.IsNotExist(err) { t.Fatal("worktree encore là") }
	if out, _ := exec.Command("git", "-C", filepath.Join(b.data, "repos", "boutique"), "branch", "--list", "newton/*").Output(); strings.TrimSpace(string(out)) != "" { t.Fatalf("branche encore là : %s", out) }
	if runs, _ := b.s.RunsByTicket(tk.ID); runs[0].Status != "interrupted" { t.Fatalf("%+v", runs) }
	if n := b.e.Tick(context.Background()); n != 0 { t.Fatal("ticket annulé relancé") }
	if err := b.e.Validate(tk.ID); !errors.Is(err, store.ErrNotFound) { t.Fatal("action acceptée sur un ticket annulé :", err) }
}

func TestCancelIdleTicket(t *testing.T) {
	b := newBench(t); b.happy(); tk := b.ticket(t, "feature", "A"); b.drain() // en attente de validation, worktree créé
	if err := b.e.Cancel(context.Background(), tk.ID); err != nil { t.Fatal(err) }
	if _, err := os.Stat(filepath.Join(b.data, "worktrees", "boutique", "1")); !os.IsNotExist(err) { t.Fatal("worktree encore là") }
	backlog := b.ticket(t, "feature", "B") // jamais démarré : pas de worktree à supprimer
	b.s.UpdateTicket(backlog.ID, func(x *store.Ticket) { x.Paused = true })
	if err := b.e.Cancel(context.Background(), backlog.ID); err != nil { t.Fatal(err) }
}
```

- [ ] **Step 2: Vérifier l'échec**

Run: `go test ./internal/engine/ -run 'Answer|Validate|RequestChange|SendBack|Retry|Pause|Autonomous|MoveFirst|Cancel'` — Expected: FAIL, méthodes non définies.

- [ ] **Step 3: Implémenter**

- Chaque action lit le ticket (absent ou archivé → `store.ErrNotFound`), applique la fonction de `workflow` correspondante dans `UpdateTicket`, puis `Wake`.
- `Answer` : exige l'état `question` (sinon `ErrNotWaiting`) et une réponse non blanche ; `AnswerQuestion`, puis ticket `idle`.
- `RequestChange` : `hasDesign` = la fiche a une partie `design` ; après la transition, `DeleteSections` des parties rendues par `workflow.RequestChange`.
- `Cancel` : marquer `Archived` ; s'il y a une exécution en cours pour ce ticket, annuler son contexte, et c'est la fin de `execute` qui supprime le worktree et la branche ; sinon les supprimer tout de suite quand le ticket a une branche. L'état final d'un ticket annulé est `idle`.
- Le moteur garde une table `ticket → annulation` protégée par un verrou, remplie et vidée par `execute`.

- [ ] **Step 4: Vérifier le succès**

Run: `go test -race ./internal/engine/` — Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add -A && git commit -m "feat: actions de l'utilisateur (réponse, validation, modification, renvoi, relance, pause, annulation, mode autonome)"
```

---

### Task 8: Pages provisoires du workflow

**Files:**
- Modify: `internal/web/server.go`, `handlers.go`, `format.go`, `templates/accueil.html`, `templates/ticket.html`, `static/newton.js`, `static/newton.css`
- Test: `internal/web/handlers_test.go`

**Interfaces:**
- Consumes: tâches 1, 6 et 7.
- Produces:

```go
type Engine interface {
	Wake()
	Answer(ticketID int64, answer string) error
	Validate(ticketID int64) error
	RequestChange(ticketID int64, part, comment string) error
	SendBack(ticketID int64, comment string) error
	Retry(ticketID int64) error
	SetPaused(ticketID int64, paused bool) error
	SetTicketAutonomous(ticketID int64, mode string) error
	SetProjectAutonomous(projectID int64, on bool) error
	MoveFirst(ticketID int64) error
	Cancel(ctx context.Context, ticketID int64) error
	TestSubscription(ctx context.Context, subscriptionID int64) (runner.Result, error)
	PiecesDir(ticketID int64) string
}
```

`web.Tasks` et `Deps.Tasks` sont supprimés. La route `POST /tickets/{id}/demarrer` disparaît.

Routes ajoutées ou changées (toutes les actions redirigent vers la fiche, ou vers `/` pour un projet) :

| Route | Champs | Effet |
|---|---|---|
| `POST /projets/{id}/tickets` | | crée le ticket puis `Wake` |
| `POST /projets/{id}/autonome` | `on` = `1` ou `0` | `SetProjectAutonomous` |
| `POST /tickets/{id}/repondre` | `answer` | `Answer` |
| `POST /tickets/{id}/valider` | | `Validate` |
| `POST /tickets/{id}/modifier` | `part`, `comment` | `RequestChange` |
| `POST /tickets/{id}/renvoyer` | `comment` | `SendBack` |
| `POST /tickets/{id}/relancer` | | `Retry` |
| `POST /tickets/{id}/pause` | `on` = `1` ou `0` | `SetPaused` |
| `POST /tickets/{id}/autonome` | `mode` = `oui`, `non`, `projet` | `SetTicketAutonomous` |
| `POST /tickets/{id}/premier` | | `MoveFirst` |
| `POST /tickets/{id}/annuler` | | `Cancel`, puis redirection vers `/` |
| `GET /tickets/{id}/etat` | | JSON `{"step","state","agent"}` |
| `GET /tickets/{id}/pieces/{fichier}` | | fichier du dossier des pièces |

Codes : ticket absent ou archivé → 404 ; action refusée par l'état (`ErrNotWaiting`, `ErrBadPart`) ou saisie invalide → 422 avec la fiche et un message.

- [ ] **Step 1: Écrire les tests qui échouent**

Le faux moteur des tests enregistre chaque appel (`calls []string`, par exemple `"Validate 1"`, `"RequestChange 1 spec plus court"`) et rend l'erreur `next` si elle est définie.

```go
func TestWorkflowActionsReachEngine(t *testing.T) {
	h, s, fe, _ := app(t); p, _ := s.CreateProject("p", "u", "main"); s.CreateTicket(p.ID, "feature", "t", "d")
	cases := []struct{ path string; form url.Values; call string }{
		{"/tickets/1/repondre", url.Values{"answer": {" oui "}}, "Answer 1 oui"},
		{"/tickets/1/valider", nil, "Validate 1"},
		{"/tickets/1/modifier", url.Values{"part": {"spec"}, "comment": {"plus court"}}, "RequestChange 1 spec plus court"},
		{"/tickets/1/renvoyer", url.Values{"comment": {"total faux"}}, "SendBack 1 total faux"},
		{"/tickets/1/relancer", nil, "Retry 1"},
		{"/tickets/1/pause", url.Values{"on": {"1"}}, "SetPaused 1 true"},
		{"/tickets/1/pause", url.Values{"on": {"0"}}, "SetPaused 1 false"},
		{"/tickets/1/autonome", url.Values{"mode": {"oui"}}, "SetTicketAutonomous 1 oui"},
		{"/tickets/1/premier", nil, "MoveFirst 1"},
		{"/tickets/1/annuler", nil, "Cancel 1"},
		{"/projets/1/autonome", url.Values{"on": {"1"}}, "SetProjectAutonomous 1 true"},
	}
	for _, c := range cases {
		fe.calls = nil
		if rec := do(h, "POST", c.path, c.form); rec.Code != 303 { t.Errorf("%s: %d", c.path, rec.Code) }
		if !slices.Equal(fe.calls, []string{c.call}) { t.Errorf("%s: %q", c.path, fe.calls) }
	}
}

func TestCreatingTicketWakesEngine(t *testing.T) {
	h, s, fe, _ := app(t); s.CreateProject("p", "u", "main")
	do(h, "POST", "/projets/1/tickets", url.Values{"kind": {"bug"}, "title": {"t"}, "description": {"d"}})
	if !slices.Contains(fe.calls, "Wake") { t.Fatal("moteur non réveillé") }
}

func TestRefusedActionsAndLimits(t *testing.T) {
	h, s, fe, _ := app(t); p, _ := s.CreateProject("p", "u", "main"); s.CreateTicket(p.ID, "feature", "t", "d")
	fe.next = workflow.ErrNotWaiting
	if rec := do(h, "POST", "/tickets/1/valider", nil); rec.Code != 422 || !strings.Contains(rec.Body.String(), "pas en attente") { t.Fatal(rec.Code) }
	fe.next = store.ErrNotFound
	if rec := do(h, "POST", "/tickets/1/valider", nil); rec.Code != 404 { t.Fatal(rec.Code) }
	fe.next = nil
	big := strings.Repeat("x", 10_001)
	for _, c := range []struct{ path string; form url.Values }{
		{"/tickets/1/repondre", url.Values{"answer": {big}}}, {"/tickets/1/repondre", url.Values{"answer": {"  "}}},
		{"/tickets/1/modifier", url.Values{"part": {"spec"}, "comment": {big}}}, {"/tickets/1/renvoyer", url.Values{"comment": {""}}},
		{"/tickets/1/autonome", url.Values{"mode": {"peut-être"}}},
		{"/projets/1/tickets", url.Values{"kind": {"bug"}, "title": {"t"}, "description": {strings.Repeat("x", 20_001)}}},
	} {
		fe.calls = nil
		if rec := do(h, "POST", c.path, c.form); rec.Code != 422 || len(fe.calls) != 0 { t.Errorf("%s: %d %q", c.path, rec.Code, fe.calls) }
	}
}

func TestTicketPageShowsWhatIsExpected(t *testing.T) {
	h, s, _, _ := app(t); p, _ := s.CreateProject("p", "u", "main"); tk, _ := s.CreateTicket(p.ID, "feature", "t", "d")
	page := func() string { return do(h, "GET", "/tickets/1", nil).Body.String() }
	set := func(step, state, agent string) { s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = step, state, agent }) }
	for _, part := range []string{"spec", "design", "architecture", "developpement", "revue", "recette"} { s.PutSection(tk.ID, part, "CONTENU-"+part) }
	set("specification", "validation", "")
	if b := page(); !strings.Contains(b, "Valider et lancer le développement") || !strings.Contains(b, "Demander une modification") || strings.Contains(b, "Renvoyer au développement") { t.Fatal("point d'arrêt 1") }
	set("recette", "validation", "")
	if b := page(); !strings.Contains(b, "Valider la recette") || !strings.Contains(b, "Renvoyer au développement") || strings.Contains(b, "Demander une modification") { t.Fatal("point d'arrêt 2") }
	set("developpement", "failed", "developpeur")
	if b := page(); !strings.Contains(b, "Relancer") { t.Fatal("relance") }
	set("revue", "running", "relecteur")
	b := page()
	for _, part := range []string{"spec", "design", "architecture", "developpement", "revue", "recette"} {
		if !strings.Contains(b, "CONTENU-"+part) { t.Errorf("partie %s absente", part) }
	}
	for _, s := range []string{"Relecteur", "Revue", "Mettre en pause", "Annuler le ticket", "Autonome"} {
		if !strings.Contains(b, s) { t.Errorf("%q absent", s) }
	}
	if strings.Contains(b, "Valider") || strings.Contains(b, "Relancer") { t.Fatal("bouton hors de propos") }
	if got := do(h, "GET", "/tickets/1/etat", nil).Body.String(); strings.TrimSpace(got) != `{"step":"revue","state":"running","agent":"relecteur"}` { t.Fatal(got) }
}

func TestHomeShowsQuotaHoldAndMissingSubscription(t *testing.T) {
	h, s, _, _ := app(t)
	if b := do(h, "GET", "/", nil).Body.String(); !strings.Contains(b, "Aucun abonnement") { t.Fatal("avertissement absent") }
	s.CreateSubscription("a", "tok"); s.SetExhaustedUntil(1, time.Now().Add(time.Hour).Unix())
	if b := do(h, "GET", "/", nil).Body.String(); !strings.Contains(b, "Quota atteint") || strings.Contains(b, "Aucun abonnement") { t.Fatal(b) }
}

func TestPiecesAreServedSafely(t *testing.T) {
	h, s, fe, data := app(t); p, _ := s.CreateProject("p", "u", "main"); s.CreateTicket(p.ID, "feature", "t", "d")
	dir := filepath.Join(data, "pieces", "1"); fe.pieces = dir
	os.MkdirAll(dir, 0o755); os.WriteFile(filepath.Join(dir, "maquette.html"), []byte("<script>x</script>"), 0o644)
	os.WriteFile(filepath.Join(data, "secret.txt"), []byte("non"), 0o644)
	rec := do(h, "GET", "/tickets/1/pieces/maquette.html", nil)
	// Une maquette écrite par un agent ne doit pas pouvoir agir sur Newton.
	if rec.Code != 200 || rec.Header().Get("Content-Security-Policy") != "sandbox" { t.Fatal(rec.Code, rec.Header()) }
	for _, f := range []string{"..%2Fsecret.txt", "%2E%2E%2F%2E%2E%2Fsecret.txt", "absent.png"} {
		if rec := do(h, "GET", "/tickets/1/pieces/"+f, nil); rec.Code != 404 { t.Errorf("%s: %d", f, rec.Code) }
	}
	if b := do(h, "GET", "/tickets/1", nil).Body.String(); !strings.Contains(b, "/tickets/1/pieces/maquette.html") { t.Fatal("pièce non listée dans la fiche") }
}

func TestNoFraming(t *testing.T) {
	h, _, _, _ := app(t)
	if rec := do(h, "GET", "/", nil); rec.Header().Get("X-Frame-Options") != "DENY" { t.Fatal("X-Frame-Options absent") }
}
```

Les tests du plan 1/4 sur « Démarrer » (`TestProjectAndTicketFlow`, `TestQuestionForm`, `TestTicketPageShowsErrorAndRuns`) sont adaptés : plus de bouton ni de route de démarrage, la réponse passe par `Answer`.

- [ ] **Step 2: Vérifier l'échec**

Run: `go test ./internal/web/` — Expected: FAIL, interface `Engine` et routes absentes.

- [ ] **Step 3: Implémenter**

- Page d'accueil : par projet, l'interrupteur « Autonome par défaut » et la liste des tickets avec leur étape et leur état en clair (`en attente`, `en cours — <Agent>`, `question`, `attend ta validation`, `arrêté`, `en pause`). En tête de page, un seul avertissement au plus : « Aucun abonnement » ou « Quota atteint, reprise à <heure> ».
- Fiche : les six parties, chacune dans un `<details>` ouvert pour la partie de l'étape en cours ; les pièces du ticket en liens ; les boutons selon l'état, comme dans les tests ; en bas, un `<details>` « Réglages du ticket » avec le mode autonome (oui, non, suivre le projet), pause, passer en premier, annuler.
- Noms d'agents affichés : Analyste, Designer, Architecte, Développeur, Relecteur, Testeur.
- Pièces : seul un nom de fichier simple est accepté (pas de séparateur de chemin, pas de `..`) ; en-tête `Content-Security-Policy: sandbox` sur toutes.
- En-tête `X-Frame-Options: DENY` sur toutes les réponses.
- `newton.js` : sur la fiche, interroge `/etat` toutes les 3 secondes et recharge la page quand la réponse change. Plus de paramètre `suivi`. Ne recharge pas si un champ de saisie de la page a le focus ou contient du texte.

- [ ] **Step 4: Vérifier le succès**

Run: `go test ./internal/web/` — Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add -A && git commit -m "feat: pages provisoires du workflow (points d'arrêt, réglages du ticket, pièces)"
```

---

### Task 9: Assemblage et parcours de bout en bout

**Files:**
- Modify: `cmd/newton/main.go`, `cmd/newton/main_test.go`, `README.md`

**Interfaces:**
- Consumes: `engine.New`, `(*Engine).Run`, `(*Engine).Recover`, `web.New`.
- Produces: `run(ctx, cfg, ready)` inchangé de signature. Il lance la boucle du moteur et attend sa fin avant de fermer la base.

- [ ] **Step 1: Écrire les tests qui échouent**

```go
// scripts écrit un script par agent dans un dossier : tous réussissent, sans interface.
func scripts(t *testing.T) string // analyste, architecte, developpeur : done ; relecteur, testeur : done + verdict ok

func waitState(t *testing.T, base, want string) // interroge /tickets/1/etat jusqu'à ce que la réponse contienne want, 15 s au plus

func TestWorkflowEndToEnd(t *testing.T) {
	data := t.TempDir(); t.Setenv("FAKECLAUDE_SCRIPT_DIR", scripts(t))
	base := serve(t, config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: buildFake(t)})
	post(t, base, "/reglages/abonnements", url.Values{"name": {"perso"}, "token": {"tok"}})
	post(t, base, "/projets", url.Values{"name": {"boutique"}, "remote_url": {remote(t)}})
	post(t, base, "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"Filtre"}, "description": {"d"}})
	waitState(t, base, `"step":"specification","state":"validation"`) // démarré tout seul, arrêté au premier point d'arrêt
	post(t, base, "/tickets/1/valider", nil)
	waitState(t, base, `"step":"recette","state":"validation"`)
	post(t, base, "/tickets/1/valider", nil)
	waitState(t, base, `"step":"integration","state":"idle"`)
	b := get(t, base+"/tickets/1")
	for _, s := range []string{"Spec", "Architecture", "Développement", "Revue", "Recette"} { if !strings.Contains(b, s) { t.Errorf("partie %s absente", s) } }
}

func TestAutonomousEndToEnd(t *testing.T) {
	// même mise en place, avec POST /projets/1/autonome on=1 avant de créer le ticket :
	// le ticket atteint "step":"integration" sans aucune validation.
}

func TestRestartResumesWorkflow(t *testing.T) {
	// Premier lancement avec FAKECLAUDE_SLEEP_MS=60000 : attendre "state":"running", arrêter Newton.
	// Second lancement sur le même dossier, sans attente : le ticket repart seul et atteint le premier point d'arrêt.
}
```

`TestEndToEndWithFakeClaude`, `TestRecoverAtBoot` et `TestShutdownStopsRunningAgent` du plan 1/4 sont remplacés par ces trois tests. Dans le troisième, après l'arrêt, le ticket est `idle` (et non `failed`) et l'agent n'est plus en vie.

- [ ] **Step 2: Vérifier l'échec**

Run: `go test ./cmd/newton/` — Expected: FAIL (compilation : `web.Deps.Tasks`, `engine.Deps`).

- [ ] **Step 3: Implémenter `run`**

Ordre : dossier de données, base, moteur, `Recover`, écoute, puis `go eng.Run(ctxMoteur)`. À l'arrêt : arrêter le serveur HTTP, annuler `ctxMoteur`, attendre la fin de `Run`, fermer la base.

- [ ] **Step 4: Vérifier le succès**

Run: `go test -race ./... && go vet ./...` — Expected: PASS partout.

- [ ] **Step 5: Mettre à jour `README.md`**

Remplacer « État actuel » et « Premier usage » : les tickets démarrent seuls, les deux points d'arrêt, le mode autonome, les limites (2 agents, 3 tickets en cours par projet), ce qui se passe quand le quota est atteint.

- [ ] **Step 6: Commit**

```bash
git add -A && git commit -m "feat: assemblage du workflow et parcours de bout en bout"
```

---

### Task 10: Vérification réelle

**Files:** aucun, sauf correction des consignes d'agents si la vérification le demande.

- [ ] **Step 1: Préparer un projet de démonstration**

Un petit dépôt local avec une page web et des données (comme pour le plan 1/4), cloné en dépôt nu pour servir de dépôt distant. Token : `~/.config/newton-essai/token`.

- [ ] **Step 2: Dérouler un ticket avec les deux points d'arrêt**

`newton serve` sur un dossier temporaire, abonnement ajouté et testé, projet ajouté, ticket « Filtre par date » créé.

Expected :
1. Le ticket démarre sans clic et l'Analyste pose une question ou rend une spec. S'il tranche un point flou sans demander, corriger sa consigne.
2. Le Designer passe (le ticket touche l'interface) et dépose `maquette.html` dans les pièces, consultable depuis la fiche.
3. Le ticket s'arrête au premier point d'arrêt. Après validation : Développeur (commits sur la branche du ticket), Relecteur, Testeur.
4. La recette contient un verdict par critère et des captures d'écran dans les pièces.
5. Le ticket s'arrête au second point d'arrêt. Après validation : étape `integration`.
6. Le tableau des exécutions montre un modèle par agent conforme à la règle.

- [ ] **Step 3: Vérifier les limites**

Créer cinq tickets d'un coup dans le même projet. Expected : jamais plus de 2 agents en cours (`pgrep -fc "claude -p"`), jamais plus de 3 tickets sortis du Backlog. Annuler un ticket en cours : son agent s'arrête, son worktree disparaît.

- [ ] **Step 4: Arrêter l'instance, supprimer ses données, noter les observations**

Tout ce qui ne marche pas et relève de ce plan est corrigé avec un test. Le reste est noté pour les plans 3/4 et 4/4.
