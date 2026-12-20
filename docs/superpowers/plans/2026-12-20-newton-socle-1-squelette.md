# Newton, socle 1/4 : squelette qui exécute un agent — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `newton serve` permet d'ajouter un abonnement Claude et un projet GitHub, de créer un ticket, de lancer l'Analyste dessus et de lire la spec produite dans la fiche, avec tokens, coût, durée et quota enregistrés.

**Architecture:** Un seul exécutable Go. Le serveur web, le moteur et la base SQLite vivent dans le même processus. Chaque exécution d'agent est un sous-processus `claude -p` lancé dans le worktree du ticket, dont le flux `stream-json` est lu jusqu'au résultat structuré.

**Tech Stack:** Go 1.27 (bibliothèque standard : `net/http`, `html/template`, `embed`, `os/exec`), `modernc.org/sqlite` (seule dépendance, sans cgo), git, CLI `claude` 2.1.353, HTML/CSS/JavaScript sans framework.

**Spec:** `docs/superpowers/specs/2026-12-20-newton-design.md`

## Place dans l'étape 1

L'étape 1 du design (« Socle ») est trop grosse pour un seul plan. Elle est découpée en quatre plans, chacun livrant un logiciel qui fonctionne :

| Plan | Contenu | État |
|---|---|---|
| 1/4 Squelette | Ce document : un agent exécuté de bout en bout | À faire |
| 2/4 Workflow | Les six agents, colonnes, points d'arrêt, mode autonome, plafonds, échecs, priorités, deux agents à la fois, pause sur quota | À écrire après le 1/4 |
| 3/4 Interface | « À traiter », « Projets », Kanban, fiche en onglets, journal, mise à jour en direct | À écrire après le 2/4 |
| 4/4 Intégration | PR, CI et fusion, contrôle des interdits, Éclaireur, ports, Docker réservé, instance de test, CI de Newton, avis de mise à jour | À écrire après le 3/4 |

Les plans suivants sont écrits une fois le précédent construit, pour s'appuyer sur le code réel.

## Global Constraints

- Back en Go, un seul exécutable. Seule dépendance externe autorisée : `modernc.org/sqlite`.
- Front en HTML et CSS sans framework, JavaScript sans framework. Textes de l'interface en français.
- Module Go : `newton`.
- Écoute sur `127.0.0.1` uniquement. Port par défaut : `7777`.
- Dossier de données : `$XDG_DATA_HOME/newton`, sinon `$HOME/.local/share/newton`. Droits `0700`. Base `newton.db` en `0600`.
- Le modèle Fable n'est autorisé que pour l'Analyste. L'Analyste utilise `fable` pour une feature et `opus` pour un bug.
- Lancement d'un agent, options exactes et dans cet ordre (vérifiées par essai le 2026-12-20) :
  `-p <consigne> --model <modèle> --output-format stream-json --verbose --setting-sources project --strict-mcp-config --permission-mode acceptEdits --permission-prompts none --allowedTools Bash --tools <outils,séparés,par,virgules> --append-system-prompt <consignes de l'agent> --json-schema <schéma>` puis, pour une reprise, `--resume <session>`.
- Ne jamais passer `--bare` : elle ignore le token d'abonnement.
- Environnement du sous-processus : `CLAUDE_CONFIG_DIR` et `CLAUDE_CODE_OAUTH_TOKEN` de l'abonnement. Retirer de l'environnement hérité `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`, `CLAUDECODE` et toute variable commençant par `CLAUDE_CODE_` ou `CLAUDE_CONFIG_`.
- Entrée standard du sous-processus fermée.
- Durée maximale d'une exécution : 60 minutes.
- Un token d'abonnement n'est jamais réaffiché dans une page ni écrit dans un journal.
- TDD : chaque test échoue avant l'écriture du code. Un commit par tâche.

## Review Focus

Cinq situations que le design implique et qui cassent facilement. Chacune a son test dans la tâche qui possède le code.

1. **Token invalide ou expiré** : le CLI répond « Not logged in · Please run /login » avec `is_error: true` et un code de sortie 1. Le ticket doit afficher cette erreur et redevenir relançable, pas rester « en cours ». Tâches 6 et 8.
2. **Newton redémarré pendant une exécution** : au démarrage suivant, l'exécution est marquée interrompue et le ticket redevient relançable. Tâches 3 et 10.
3. **Résultat d'agent absent ou invalide** (flux coupé, résultat sans partie structurée, spec vide) : l'exécution échoue avec un message clair et rien n'est écrit dans la fiche. Tâches 5 et 8.
4. **Double clic sur « Démarrer »** : une seule exécution démarre. Tâches 3 et 8.
5. **Ligne du flux de plus de 64 Ko** (un agent qui lit un gros fichier) : le flux est lu jusqu'au bout. Tâche 5.

---

## Structure des fichiers

| Fichier | Responsabilité |
|---|---|
| `cmd/newton/main.go` | Point d'entrée, sous-commande `serve` |
| `cmd/fakeclaude/main.go` | Faux CLI `claude` pour les tests |
| `internal/config/config.go` | Réglages de lancement (dossier, adresse, binaire) |
| `internal/store/store.go`, `schema.sql` | Ouverture de la base, schéma |
| `internal/store/{subscriptions,projects,tickets,runs,questions}.go` | Lecture et écriture par entité |
| `internal/agents/agents.go`, `defs/_commun.md`, `defs/analyste.md` | Définitions d'agents embarquées, règle des modèles |
| `internal/runner/stream.go` | Lecture du flux `stream-json` |
| `internal/runner/command.go`, `run.go` | Construction et exécution de la commande `claude` |
| `internal/gitops/gitops.go` | Clone, worktree, nom de branche |
| `internal/engine/engine.go`, `prompt.go` | Démarrer l'Analyste, répondre à une question, reprise au démarrage |
| `internal/web/server.go`, `handlers.go`, `templates/*.html`, `static/newton.css`, `static/newton.js` | Pages et formulaires |

Valeurs partagées par toutes les tâches :

- Types de ticket : `feature`, `bug`.
- Étapes (`Step`) : `backlog`, `specification`, `developpement`, `revue`, `recette`, `integration`, `termine`. Ce plan n'utilise que les deux premières.
- États d'un ticket (`State`) : `idle`, `running`, `question`, `failed`, `done`.
- États d'une exécution : `running`, `done`, `question`, `failed`, `interrupted`.
- Parties de la fiche : `spec`, `design`, `architecture`, `developpement`, `revue`, `recette`.
- Chemins sous le dossier de données : `newton.db`, `subs/<id abonnement>/`, `repos/<nom du projet>/`, `worktrees/<nom du projet>/<id ticket>/`.

---

### Task 1: Essai préalable du token d'abonnement

C'est le seul point dont tout dépend et qui n'a pas été essayé. Aucun code. Si l'essai échoue, arrêter le plan et le signaler.

**Files:** aucun.

- [ ] **Step 1: Demander à l'utilisateur de générer un token**

Il lance `claude setup-token` dans son terminal et enregistre le token dans un fichier lisible par lui seul, par exemple `~/.config/newton-essai/token` (`chmod 600`). Le token ne doit pas apparaître dans la conversation.

- [ ] **Step 2: Lancer une exécution avec un dossier de configuration vide**

```bash
D=$(mktemp -d)
env -u ANTHROPIC_API_KEY -u ANTHROPIC_AUTH_TOKEN \
  CLAUDE_CONFIG_DIR="$D" CLAUDE_CODE_OAUTH_TOKEN="$(cat ~/.config/newton-essai/token)" \
  claude -p "Réponds seulement OK" --model haiku --output-format json \
  --setting-sources project --strict-mcp-config < /dev/null | jq '{is_error, result}'
```

Expected: `{"is_error": false, "result": "OK"}`.

- [ ] **Step 3: En cas d'échec, essayer le repli**

Repli prévu par le design : connexion interactive faite une fois dans le dossier (`CLAUDE_CONFIG_DIR="$D" claude`, puis `/login`), puis la même commande sans `CLAUDE_CODE_OAUTH_TOKEN`. Si le repli est nécessaire, s'arrêter et le dire à l'utilisateur : les tâches 6 et 9 changent (plus de token à saisir).

---

### Task 2: Dépôt, réglages et serveur minimal

**Files:**
- Create: `.gitignore`, `go.mod`, `Makefile`, `cmd/newton/main.go`
- Create: `internal/config/config.go`, `internal/web/server.go`
- Test: `internal/config/config_test.go`, `internal/web/server_test.go`

**Interfaces:**
- Produces:
  - `config.Config{DataDir, Addr, ClaudeBin string}`
  - `config.Load(args []string, getenv func(string) string) (config.Config, error)`
  - `web.Deps` (struct vide pour l'instant, étendue à la tâche 9)
  - `web.New(d web.Deps) http.Handler`

- [ ] **Step 1: Initialiser le dépôt**

```bash
git init -b main
printf '.superpowers/\nbin/\n' > .gitignore
go mod init newton
```

`Makefile` : cibles `build` (`go build -o bin/newton ./cmd/newton`), `test` (`go test ./...`), `vet` (`go vet ./...`).

- [ ] **Step 2: Écrire les tests qui échouent**

```go
// internal/config/config_test.go
func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestLoadDefaults(t *testing.T) {
	c, err := config.Load(nil, env(map[string]string{"HOME": "/h"}))
	if err != nil { t.Fatal(err) }
	if c.Addr != "127.0.0.1:7777" || c.DataDir != "/h/.local/share/newton" || c.ClaudeBin != "claude" {
		t.Fatalf("%+v", c)
	}
}

func TestLoadXDGAndOverrides(t *testing.T) {
	c, _ := config.Load(nil, env(map[string]string{"HOME": "/h", "XDG_DATA_HOME": "/x"}))
	if c.DataDir != "/x/newton" { t.Fatal(c.DataDir) }
	c, _ = config.Load([]string{"--data", "/d", "--addr", "localhost:9000"},
		env(map[string]string{"HOME": "/h", "NEWTON_CLAUDE_BIN": "/bin/fake"}))
	if c.DataDir != "/d" || c.Addr != "localhost:9000" || c.ClaudeBin != "/bin/fake" { t.Fatalf("%+v", c) }
}

func TestLoadRejectsNonLoopback(t *testing.T) {
	for _, a := range []string{"0.0.0.0:7777", "192.168.1.10:7777", ":7777"} {
		if _, err := config.Load([]string{"--addr", a}, env(map[string]string{"HOME": "/h"})); err == nil {
			t.Fatalf("%s accepté", a)
		}
	}
}
```

```go
// internal/web/server_test.go
func TestHealthz(t *testing.T) {
	rec := httptest.NewRecorder()
	web.New(web.Deps{}).ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 200 || rec.Body.String() != "ok" { t.Fatalf("%d %q", rec.Code, rec.Body.String()) }
}
```

- [ ] **Step 3: Vérifier l'échec**

Run: `go test ./...` — Expected: FAIL, paquets `config` et `web` introuvables.

- [ ] **Step 4: Implémenter**

- `config.Load` : drapeaux `--data` et `--addr`, variables `NEWTON_DATA`, `NEWTON_ADDR`, `NEWTON_CLAUDE_BIN`. Les drapeaux priment sur les variables. Hôtes acceptés : `127.0.0.1`, `::1`, `localhost`.
- `web.New` : `http.ServeMux` avec `GET /healthz`.
- `main` : sous-commande `serve`. Elle charge les réglages, crée le dossier de données en `0700`, écoute sur `Addr`. Toute autre sous-commande affiche l'usage et sort avec le code 2.

- [ ] **Step 5: Vérifier le succès**

Run: `go test ./... && go vet ./...` — Expected: PASS.
Run: `make build && ./bin/newton serve --data /tmp/newton-t2 & sleep 1; curl -s 127.0.0.1:7777/healthz; kill %1` — Expected: `ok`.

- [ ] **Step 6: Commit**

```bash
git add -A && git commit -m "feat: squelette du dépôt, réglages et serveur minimal"
```

---

### Task 3: Base de données

**Files:**
- Create: `internal/store/store.go`, `internal/store/schema.sql`
- Create: `internal/store/subscriptions.go`, `projects.go`, `tickets.go`, `runs.go`, `questions.go`
- Test: `internal/store/store_test.go`

**Interfaces:**
- Produces:

```go
var ErrDuplicate, ErrNotFound error

type Subscription struct {
	ID int64; Name, Token, QuotaStatus string
	FiveHourUtil, SevenDayUtil float64
	FiveHourResetsAt, SevenDayResetsAt int64 // secondes Unix, 0 si inconnu
}
type QuotaUpdate struct {
	Status string; FiveHourUtil, SevenDayUtil float64; FiveHourResetsAt, SevenDayResetsAt int64
}
type Project struct { ID int64; Name, RemoteURL, DefaultBranch string }
type Ticket struct { ID, ProjectID int64; Kind, Title, Description, Step, State, Branch, Error string }
type Run struct {
	ID, TicketID, SubscriptionID int64
	Agent, Model, SessionID, Status, Error string
	DurationMS, InputTokens, OutputTokens, CacheReadTokens, CacheCreationTokens int64
	CostUSD float64
}
type RunOutcome struct {
	SessionID, Error string
	DurationMS, InputTokens, OutputTokens, CacheReadTokens, CacheCreationTokens int64
	CostUSD float64
}
type Question struct { ID, TicketID, RunID int64; Text, Answer string }

func Open(path string) (*Store, error)
func (s *Store) Close() error

func (s *Store) CreateSubscription(name, token string) (Subscription, error)
func (s *Store) Subscriptions() ([]Subscription, error)
func (s *Store) Subscription(id int64) (Subscription, error)
func (s *Store) UpdateQuota(id int64, q QuotaUpdate) error

func (s *Store) CreateProject(name, remoteURL, defaultBranch string) (Project, error)
func (s *Store) Projects() ([]Project, error)
func (s *Store) Project(id int64) (Project, error)

func (s *Store) CreateTicket(projectID int64, kind, title, description string) (Ticket, error)
func (s *Store) Ticket(id int64) (Ticket, error)
func (s *Store) TicketsByProject(projectID int64) ([]Ticket, error)
func (s *Store) Claim(id int64, from ...string) (bool, error) // passe à "running" si l'état courant est dans from
func (s *Store) SetTicket(id int64, step, state, branch, errMsg string) error

func (s *Store) PutSection(ticketID int64, part, content string) error
func (s *Store) Sections(ticketID int64) (map[string]string, error)

func (s *Store) StartRun(ticketID, subscriptionID int64, agent, model string) (Run, error)
func (s *Store) FinishRun(id int64, status string, o RunOutcome) error
func (s *Store) Run(id int64) (Run, error)
func (s *Store) RunsByTicket(ticketID int64) ([]Run, error)
func (s *Store) InterruptRunning() (int, error)

func (s *Store) AskQuestion(ticketID, runID int64, text string) (Question, error)
func (s *Store) OpenQuestion(ticketID int64) (Question, bool, error)
func (s *Store) AnswerQuestion(id int64, answer string) error
```

- [ ] **Step 1: Écrire les tests qui échouent**

```go
func open(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil { t.Fatal(err) }
	t.Cleanup(func() { s.Close() })
	return s
}

func TestOpenIsIdempotentAndPrivate(t *testing.T) {
	p := filepath.Join(t.TempDir(), "newton.db")
	a, err := store.Open(p); if err != nil { t.Fatal(err) }
	a.CreateProject("p", "u", "main"); a.Close()
	b, err := store.Open(p); if err != nil { t.Fatal(err) }
	defer b.Close()
	if ps, _ := b.Projects(); len(ps) != 1 { t.Fatal(len(ps)) }
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 { t.Fatal(fi.Mode()) }
}

func TestDuplicateNames(t *testing.T) {
	s := open(t)
	s.CreateProject("p", "u", "main")
	if _, err := s.CreateProject("p", "u2", "main"); !errors.Is(err, store.ErrDuplicate) { t.Fatal(err) }
	s.CreateSubscription("a", "tok")
	if _, err := s.CreateSubscription("a", "tok2"); !errors.Is(err, store.ErrDuplicate) { t.Fatal(err) }
}

func TestTicketLifecycleAndClaim(t *testing.T) {
	s := open(t); p, _ := s.CreateProject("p", "u", "main")
	if _, err := s.CreateTicket(p.ID, "tache", "t", "d"); err == nil { t.Fatal("type invalide accepté") }
	tk, _ := s.CreateTicket(p.ID, "feature", "Filtre", "desc")
	if tk.Step != "backlog" || tk.State != "idle" { t.Fatalf("%+v", tk) }
	ok, _ := s.Claim(tk.ID, "idle", "failed"); if !ok { t.Fatal("premier claim refusé") }
	ok, _ = s.Claim(tk.ID, "idle", "failed"); if ok { t.Fatal("second claim accepté") }
	if got, _ := s.Ticket(tk.ID); got.State != "running" { t.Fatal(got.State) }
	if _, err := s.Ticket(999); !errors.Is(err, store.ErrNotFound) { t.Fatal(err) }
}

func TestSectionsUpsert(t *testing.T) {
	s := open(t); p, _ := s.CreateProject("p", "u", "main"); tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	s.PutSection(tk.ID, "spec", "v1"); s.PutSection(tk.ID, "spec", "v2")
	if m, _ := s.Sections(tk.ID); len(m) != 1 || m["spec"] != "v2" { t.Fatalf("%v", m) }
	if err := s.PutSection(tk.ID, "autre", "x"); err == nil { t.Fatal("partie invalide acceptée") }
}

func TestRunOutcomeAndQuota(t *testing.T) {
	s := open(t); p, _ := s.CreateProject("p", "u", "main"); tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, _ := s.CreateSubscription("a", "tok")
	r, _ := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	s.FinishRun(r.ID, "done", store.RunOutcome{SessionID: "s1", DurationMS: 5672, InputTokens: 4, OutputTokens: 115, CostUSD: 0.0027})
	got, _ := s.Run(r.ID)
	if got.Status != "done" || got.SessionID != "s1" || got.OutputTokens != 115 || got.CostUSD != 0.0027 { t.Fatalf("%+v", got) }
	s.UpdateQuota(sub.ID, store.QuotaUpdate{Status: "allowed", FiveHourUtil: 0.05, FiveHourResetsAt: 1797810000})
	if g, _ := s.Subscription(sub.ID); g.FiveHourUtil != 0.05 || g.FiveHourResetsAt != 1797810000 { t.Fatalf("%+v", g) }
}

// Review Focus 2
func TestInterruptRunning(t *testing.T) {
	s := open(t); p, _ := s.CreateProject("p", "u", "main"); tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, _ := s.CreateSubscription("a", "tok")
	s.Claim(tk.ID, "idle"); r, _ := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	n, err := s.InterruptRunning(); if err != nil || n != 1 { t.Fatal(n, err) }
	if g, _ := s.Run(r.ID); g.Status != "interrupted" { t.Fatal(g.Status) }
	g, _ := s.Ticket(tk.ID)
	if g.State != "failed" || g.Error != "interrompu par un redémarrage de Newton" { t.Fatalf("%+v", g) }
}

func TestQuestionRoundTrip(t *testing.T) {
	s := open(t); p, _ := s.CreateProject("p", "u", "main"); tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, _ := s.CreateSubscription("a", "tok"); r, _ := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	if _, ok, _ := s.OpenQuestion(tk.ID); ok { t.Fatal("question fantôme") }
	q, _ := s.AskQuestion(tk.ID, r.ID, "15 minutes ?")
	if g, ok, _ := s.OpenQuestion(tk.ID); !ok || g.Text != "15 minutes ?" || g.RunID != r.ID { t.Fatalf("%+v", g) }
	s.AnswerQuestion(q.ID, "oui")
	if _, ok, _ := s.OpenQuestion(tk.ID); ok { t.Fatal("question encore ouverte") }
}
```

- [ ] **Step 2: Vérifier l'échec**

Run: `go test ./internal/store/` — Expected: FAIL, paquet introuvable.

- [ ] **Step 3: Implémenter**

- `go get modernc.org/sqlite`. Pilote `sqlite`. À l'ouverture : `PRAGMA journal_mode=WAL`, `foreign_keys=ON`, `busy_timeout=5000`. Le fichier est créé en `0600` avant l'ouverture.
- `schema.sql` embarqué, exécuté à chaque ouverture avec `CREATE TABLE IF NOT EXISTS` :

```sql
CREATE TABLE IF NOT EXISTS subscriptions (
  id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, token TEXT NOT NULL,
  quota_status TEXT NOT NULL DEFAULT '',
  five_hour_util REAL NOT NULL DEFAULT 0, five_hour_resets_at INTEGER NOT NULL DEFAULT 0,
  seven_day_util REAL NOT NULL DEFAULT 0, seven_day_resets_at INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS projects (
  id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, remote_url TEXT NOT NULL,
  default_branch TEXT NOT NULL, created_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS tickets (
  id INTEGER PRIMARY KEY, project_id INTEGER NOT NULL REFERENCES projects(id),
  kind TEXT NOT NULL CHECK (kind IN ('feature','bug')),
  title TEXT NOT NULL, description TEXT NOT NULL,
  step TEXT NOT NULL DEFAULT 'backlog', state TEXT NOT NULL DEFAULT 'idle',
  branch TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS sections (
  ticket_id INTEGER NOT NULL REFERENCES tickets(id),
  part TEXT NOT NULL CHECK (part IN ('spec','design','architecture','developpement','revue','recette')),
  content TEXT NOT NULL, updated_at TEXT NOT NULL, PRIMARY KEY (ticket_id, part));
CREATE TABLE IF NOT EXISTS runs (
  id INTEGER PRIMARY KEY, ticket_id INTEGER NOT NULL REFERENCES tickets(id),
  subscription_id INTEGER NOT NULL REFERENCES subscriptions(id),
  agent TEXT NOT NULL, model TEXT NOT NULL, session_id TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL, error TEXT NOT NULL DEFAULT '',
  duration_ms INTEGER NOT NULL DEFAULT 0, input_tokens INTEGER NOT NULL DEFAULT 0,
  output_tokens INTEGER NOT NULL DEFAULT 0, cache_read_tokens INTEGER NOT NULL DEFAULT 0,
  cache_creation_tokens INTEGER NOT NULL DEFAULT 0, cost_usd REAL NOT NULL DEFAULT 0,
  started_at TEXT NOT NULL, ended_at TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS questions (
  id INTEGER PRIMARY KEY, ticket_id INTEGER NOT NULL REFERENCES tickets(id),
  run_id INTEGER NOT NULL REFERENCES runs(id), text TEXT NOT NULL,
  answer TEXT NOT NULL DEFAULT '', asked_at TEXT NOT NULL, answered_at TEXT NOT NULL DEFAULT '');
```

- Dates en RFC 3339, UTC.
- `Claim` : une seule requête `UPDATE … WHERE id = ? AND state IN (…)`, vrai si une ligne est modifiée.
- `InterruptRunning` : dans une transaction, passe les exécutions `running` à `interrupted` et leurs tickets `running` à `failed` avec l'erreur `interrompu par un redémarrage de Newton`. Renvoie le nombre d'exécutions.
- Violation d'unicité → `ErrDuplicate`. Ligne absente → `ErrNotFound`.

- [ ] **Step 4: Vérifier le succès**

Run: `go test ./internal/store/` — Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add -A && git commit -m "feat: base SQLite et accès aux données"
```

---

### Task 4: Définitions d'agents et règle des modèles

**Files:**
- Create: `internal/agents/agents.go`, `internal/agents/defs/_commun.md`, `internal/agents/defs/analyste.md`
- Test: `internal/agents/agents_test.go`

**Interfaces:**
- Produces:

```go
var ErrFableReserved, ErrUnknownAgent error

type Def struct { Name, Part string; Tools []string; Prompt string } // Prompt = règles communes + consignes de l'agent
func Get(name string) (Def, error)
func DefaultModel(agent, kind string) string
func CheckModel(agent, model string) error
```

- [ ] **Step 1: Écrire les tests qui échouent**

```go
func TestDefaultModel(t *testing.T) {
	cases := []struct{ agent, kind, want string }{
		{"analyste", "feature", "fable"}, {"analyste", "bug", "opus"},
		{"architecte", "feature", "opus"}, {"relecteur", "bug", "opus"}, {"auditeur", "feature", "opus"},
		{"designer", "feature", "sonnet"}, {"developpeur", "bug", "sonnet"}, {"testeur", "feature", "sonnet"},
		{"eclaireur", "feature", "haiku"},
	}
	for _, c := range cases {
		if got := agents.DefaultModel(c.agent, c.kind); got != c.want { t.Errorf("%s/%s: %s", c.agent, c.kind, got) }
	}
}

func TestFableOnlyForAnalyste(t *testing.T) {
	if err := agents.CheckModel("analyste", "fable"); err != nil { t.Fatal(err) }
	for _, a := range []string{"designer", "architecte", "developpeur", "relecteur", "testeur", "eclaireur", "auditeur"} {
		if err := agents.CheckModel(a, "fable"); !errors.Is(err, agents.ErrFableReserved) { t.Errorf("%s: %v", a, err) }
		if err := agents.CheckModel(a, "opus"); err != nil { t.Errorf("%s: %v", a, err) }
	}
}

func TestGetAnalyste(t *testing.T) {
	d, err := agents.Get("analyste"); if err != nil { t.Fatal(err) }
	if d.Part != "spec" || !slices.Equal(d.Tools, []string{"Read", "Glob", "Grep", "Bash"}) { t.Fatalf("%+v", d) }
	for _, s := range []string{"Critères d'acceptation", "Hors périmètre", "pose une question", "Interdit de modifier ou supprimer un test"} {
		if !strings.Contains(d.Prompt, s) { t.Errorf("consigne absente : %s", s) }
	}
	if _, err := agents.Get("inconnu"); !errors.Is(err, agents.ErrUnknownAgent) { t.Fatal(err) }
}
```

- [ ] **Step 2: Vérifier l'échec**

Run: `go test ./internal/agents/` — Expected: FAIL, paquet introuvable.

- [ ] **Step 3: Écrire les fichiers d'agents**

Format d'un fichier : un en-tête `clé: valeur` (`name`, `part`, `tools` séparés par des virgules), une ligne `---`, puis les consignes. `_commun.md` n'a pas d'en-tête.

`defs/_commun.md` :

```markdown
Règles communes à tous les agents de Newton

- Reste dans le dossier de travail du ticket.
- En cas de doute sur ce que veut l'utilisateur, pose une question au lieu de supposer.
- N'affirme jamais qu'une chose est faite sans en montrer la preuve : sortie de commande, fichier, capture.
- Interdit de modifier ou supprimer un test pour le faire passer.
- Interdit de désactiver un contrôle de la CI.
- Écris en français.
```

`defs/analyste.md` :

```markdown
name: analyste
part: spec
tools: Read,Glob,Grep,Bash
---
Tu es l'Analyste. Tu transformes la demande d'un ticket en spécification. Tu n'écris aucun fichier : ton seul livrable est la spec.

Avant d'écrire, lis le code concerné par la demande.

Pour une feature
- Décris le besoin, pas la solution technique.

Pour un bug
- Reproduis le bug d'abord, puis trouve sa cause. Ne propose rien avant.
- Si tu ne peux pas le reproduire, pose une question.

Forme de la spec, en Markdown, avec ces titres dans cet ordre
- `## Besoin`
- `## Reproduction` et `## Cause` (bug seulement)
- `## Critères d'acceptation` : liste numérotée, chaque critère vérifiable seul
- `## Hors périmètre` : ce que le ticket ne fait pas, écrit noir sur blanc

Résultat à rendre
- `status: "done"`, `section` = la spec complète, `touches_ui` = vrai si le ticket change quelque chose de visible à l'écran.
- ou `status: "question"`, `question` = une seule question précise, quand il te manque une information que le code ne donne pas.
```

- [ ] **Step 4: Implémenter `agents.go`**

Fichiers embarqués par `//go:embed defs/*.md`. `Get` renvoie `ErrUnknownAgent` pour un nom sans fichier ou commençant par `_`. `CheckModel` ne refuse que `fable` hors `analyste`.

- [ ] **Step 5: Vérifier le succès**

Run: `go test ./internal/agents/` — Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add -A && git commit -m "feat: définition de l'Analyste et règle des modèles"
```

---

### Task 5: Lecture du flux du CLI

**Files:**
- Create: `internal/runner/stream.go`
- Create: `internal/runner/testdata/ok.jsonl`, `not-logged-in.jsonl`, `truncated.jsonl`
- Test: `internal/runner/stream_test.go`

**Interfaces:**
- Produces:

```go
var ErrNoResult error

type Window struct { Utilization float64; ResetsAt int64 }
type Quota struct { Status string; FiveHour, SevenDay Window }
type Usage struct { Input, Output, CacheRead, CacheCreation int64 }
type Result struct {
	SessionID string; IsError bool; Text string
	Structured json.RawMessage // vide si le CLI n'a pas rendu de partie structurée
	DurationMS int64; CostUSD float64; Usage Usage
	Quota *Quota // nil si aucun événement de quota
}
func ParseStream(r io.Reader) (Result, error)
```

- [ ] **Step 1: Écrire les jeux d'essai**

Noms de champs relevés sur le vrai CLI. Une ligne JSON par événement.

`testdata/ok.jsonl` :

```
{"type":"system","subtype":"init","session_id":"11111111-1111-4111-8111-111111111111","model":"claude-haiku-5-5","tools":["Bash","Read"]}
{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1797810000,"rateLimitType":"five_hour","unifiedWindows":{"five_hour":{"utilization":0.05,"resetsAt":1797810000,"status":"allowed"},"seven_day":{"utilization":0.02,"resetsAt":1798308000,"status":"allowed"}}},"session_id":"11111111-1111-4111-8111-111111111111"}
{"type":"assistant","message":{"content":[{"type":"text","text":"Je lis le code."}]},"session_id":"11111111-1111-4111-8111-111111111111"}
{"type":"evenement_inconnu","x":1}
{"type":"result","subtype":"success","is_error":false,"result":"{\"status\":\"done\"}","structured_output":{"status":"done","section":"## Besoin\nFiltrer.","touches_ui":true},"session_id":"11111111-1111-4111-8111-111111111111","duration_ms":5672,"total_cost_usd":0.00266918,"usage":{"input_tokens":4,"cache_creation_input_tokens":11308,"cache_read_input_tokens":34968,"output_tokens":115}}
```

`testdata/not-logged-in.jsonl` :

```
{"type":"system","subtype":"init","session_id":"22222222-2222-4222-8222-222222222222"}
{"type":"result","subtype":"success","is_error":true,"result":"Not logged in · Please run /login","session_id":"22222222-2222-4222-8222-222222222222","duration_ms":12,"total_cost_usd":0,"usage":{"input_tokens":0,"output_tokens":0}}
```

`testdata/truncated.jsonl` : les trois premières lignes de `ok.jsonl`.

- [ ] **Step 2: Écrire les tests qui échouent**

```go
func parse(t *testing.T, name string) (runner.Result, error) {
	f, err := os.Open(filepath.Join("testdata", name)); if err != nil { t.Fatal(err) }
	defer f.Close()
	return runner.ParseStream(f)
}

func TestParseOK(t *testing.T) {
	r, err := parse(t, "ok.jsonl"); if err != nil { t.Fatal(err) }
	if r.SessionID != "11111111-1111-4111-8111-111111111111" || r.IsError { t.Fatalf("%+v", r) }
	if r.DurationMS != 5672 || r.CostUSD != 0.00266918 { t.Fatalf("%+v", r) }
	if r.Usage != (runner.Usage{Input: 4, Output: 115, CacheRead: 34968, CacheCreation: 11308}) { t.Fatalf("%+v", r.Usage) }
	if r.Quota == nil || r.Quota.Status != "allowed" ||
		r.Quota.FiveHour != (runner.Window{Utilization: 0.05, ResetsAt: 1797810000}) ||
		r.Quota.SevenDay != (runner.Window{Utilization: 0.02, ResetsAt: 1798308000}) { t.Fatalf("%+v", r.Quota) }
	var s struct{ Status, Section string }
	if json.Unmarshal(r.Structured, &s) != nil || s.Status != "done" || s.Section != "## Besoin\nFiltrer." { t.Fatalf("%s", r.Structured) }
}

// Review Focus 1
func TestParseNotLoggedIn(t *testing.T) {
	r, err := parse(t, "not-logged-in.jsonl"); if err != nil { t.Fatal(err) }
	if !r.IsError || r.Text != "Not logged in · Please run /login" || len(r.Structured) != 0 || r.Quota != nil { t.Fatalf("%+v", r) }
}

// Review Focus 3
func TestParseTruncated(t *testing.T) {
	if _, err := parse(t, "truncated.jsonl"); !errors.Is(err, runner.ErrNoResult) { t.Fatal(err) }
}

func TestParseSkipsGarbage(t *testing.T) {
	in := "pas du json\n\n" + `{"type":"result","is_error":false,"result":"ok","session_id":"s"}` + "\n"
	r, err := runner.ParseStream(strings.NewReader(in))
	if err != nil || r.Text != "ok" || r.SessionID != "s" { t.Fatal(r, err) }
}

// Review Focus 5
func TestParseLongLine(t *testing.T) {
	big := `{"type":"assistant","message":{"content":[{"type":"text","text":"` + strings.Repeat("a", 1<<20) + `"}]}}`
	in := big + "\n" + `{"type":"result","is_error":false,"result":"ok","session_id":"s"}` + "\n"
	if r, err := runner.ParseStream(strings.NewReader(in)); err != nil || r.Text != "ok" { t.Fatal(err) }
}
```

- [ ] **Step 3: Vérifier l'échec**

Run: `go test ./internal/runner/` — Expected: FAIL, `ParseStream` non défini.

- [ ] **Step 4: Implémenter `ParseStream`**

Lecture ligne par ligne sans limite de longueur (`bufio.Reader.ReadBytes`, pas `bufio.Scanner`). Les lignes vides, non JSON ou de type inconnu sont ignorées. Le dernier `rate_limit_event` et le dernier `result` font foi. Sans ligne `result` : `ErrNoResult`.

- [ ] **Step 5: Vérifier le succès**

Run: `go test ./internal/runner/` — Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add -A && git commit -m "feat: lecture du flux stream-json du CLI"
```

---

### Task 6: Lancement du CLI et faux CLI de test

**Files:**
- Create: `internal/runner/command.go`, `internal/runner/run.go`, `cmd/fakeclaude/main.go`
- Test: `internal/runner/command_test.go`, `internal/runner/run_test.go`

**Interfaces:**
- Consumes: `runner.ParseStream`, `runner.Result` (tâche 5).
- Produces:

```go
var ErrTimeout error

type Spec struct {
	Binary, WorkDir, ConfigDir, Token string
	Model, Prompt, SystemPrompt, Schema, Resume string
	Tools   []string
	Timeout time.Duration // 0 = 60 minutes
}
func Command(ctx context.Context, s Spec, environ []string) *exec.Cmd
func Run(ctx context.Context, s Spec) (Result, error)
```

- `fakeclaude`, piloté par des variables d'environnement :
  - `FAKECLAUDE_SCRIPT` : fichier dont le contenu est recopié sur la sortie standard ;
  - `FAKECLAUDE_RECORD` : fichier où il écrit `{"args":[…],"cwd":"…","env":{…}}`, avec dans `env` les variables `CLAUDE_CONFIG_DIR`, `CLAUDE_CODE_OAUTH_TOKEN`, `ANTHROPIC_API_KEY` quand elles sont définies ;
  - `FAKECLAUDE_SLEEP_MS` : attente avant d'écrire ;
  - `FAKECLAUDE_EXIT` : code de sortie.

- [ ] **Step 1: Écrire les tests qui échouent**

```go
// command_test.go
var spec = runner.Spec{
	Binary: "claude", WorkDir: "/wt", ConfigDir: "/data/subs/1", Token: "tok",
	Model: "fable", Prompt: "consigne", SystemPrompt: "règles", Schema: `{"type":"object"}`,
	Tools: []string{"Read", "Bash"},
}

func TestCommandArgs(t *testing.T) {
	c := runner.Command(context.Background(), spec, nil)
	want := []string{"claude", "-p", "consigne", "--model", "fable",
		"--output-format", "stream-json", "--verbose",
		"--setting-sources", "project", "--strict-mcp-config",
		"--permission-mode", "acceptEdits", "--permission-prompts", "none",
		"--allowedTools", "Bash", "--tools", "Read,Bash",
		"--append-system-prompt", "règles", "--json-schema", `{"type":"object"}`}
	if !slices.Equal(c.Args, want) { t.Fatalf("%q", c.Args) }
	if c.Dir != "/wt" || c.Stdin != nil { t.Fatalf("dir=%s stdin=%v", c.Dir, c.Stdin) }
	if slices.Contains(c.Args, "--bare") { t.Fatal("--bare interdit") }
}

func TestCommandResume(t *testing.T) {
	s := spec; s.Resume = "sess-1"
	a := runner.Command(context.Background(), s, nil).Args
	if !slices.Equal(a[len(a)-2:], []string{"--resume", "sess-1"}) { t.Fatalf("%q", a) }
}

func TestCommandEnv(t *testing.T) {
	in := []string{"PATH=/bin", "HOME=/h", "ANTHROPIC_API_KEY=k", "ANTHROPIC_AUTH_TOKEN=a",
		"CLAUDECODE=1", "CLAUDE_CODE_ENTRYPOINT=cli", "CLAUDE_CONFIG_DIR=/perso", "CLAUDE_CODE_OAUTH_TOKEN=ancien"}
	env := runner.Command(context.Background(), spec, in).Env
	slices.Sort(env)
	want := []string{"CLAUDE_CODE_OAUTH_TOKEN=tok", "CLAUDE_CONFIG_DIR=/data/subs/1", "HOME=/h", "PATH=/bin"}
	if !slices.Equal(env, want) { t.Fatalf("%q", env) }
}
```

```go
// run_test.go
func buildFake(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "fakeclaude")
	if out, err := exec.Command("go", "build", "-o", bin, "newton/cmd/fakeclaude").CombinedOutput(); err != nil { t.Fatalf("%s", out) }
	return bin
}

func TestRunWithFake(t *testing.T) {
	wd, rec := t.TempDir(), filepath.Join(t.TempDir(), "rec.json")
	script, _ := filepath.Abs("testdata/ok.jsonl")
	t.Setenv("FAKECLAUDE_SCRIPT", script); t.Setenv("FAKECLAUDE_RECORD", rec)
	s := spec; s.Binary, s.WorkDir = buildFake(t), wd
	r, err := runner.Run(context.Background(), s)
	if err != nil || r.IsError || r.SessionID == "" { t.Fatal(r, err) }
	var got struct{ Cwd string; Env map[string]string }
	b, _ := os.ReadFile(rec); json.Unmarshal(b, &got)
	if got.Cwd != wd || got.Env["CLAUDE_CODE_OAUTH_TOKEN"] != "tok" || got.Env["CLAUDE_CONFIG_DIR"] != "/data/subs/1" { t.Fatalf("%+v", got) }
}

// Review Focus 1 : code de sortie 1 avec un résultat lisible
func TestRunNotLoggedIn(t *testing.T) {
	script, _ := filepath.Abs("testdata/not-logged-in.jsonl")
	t.Setenv("FAKECLAUDE_SCRIPT", script); t.Setenv("FAKECLAUDE_EXIT", "1")
	s := spec; s.Binary, s.WorkDir = buildFake(t), t.TempDir()
	r, err := runner.Run(context.Background(), s)
	if err != nil || !r.IsError || !strings.Contains(r.Text, "Not logged in") { t.Fatal(r, err) }
}

func TestRunCrashWithoutResult(t *testing.T) {
	t.Setenv("FAKECLAUDE_EXIT", "3")
	s := spec; s.Binary, s.WorkDir = buildFake(t), t.TempDir()
	if _, err := runner.Run(context.Background(), s); !errors.Is(err, runner.ErrNoResult) { t.Fatal(err) }
}

func TestRunTimeout(t *testing.T) {
	t.Setenv("FAKECLAUDE_SLEEP_MS", "5000")
	s := spec; s.Binary, s.WorkDir, s.Timeout = buildFake(t), t.TempDir(), 200*time.Millisecond
	start := time.Now()
	_, err := runner.Run(context.Background(), s)
	if !errors.Is(err, runner.ErrTimeout) || time.Since(start) > 2*time.Second { t.Fatal(err, time.Since(start)) }
}

func TestRunMissingBinary(t *testing.T) {
	s := spec; s.Binary, s.WorkDir = "/nexiste/pas", t.TempDir()
	if _, err := runner.Run(context.Background(), s); err == nil { t.Fatal("erreur attendue") }
}
```

- [ ] **Step 2: Vérifier l'échec**

Run: `go test ./internal/runner/` — Expected: FAIL, `Command` et `Run` non définis.

- [ ] **Step 3: Implémenter**

- `Command` : arguments dans l'ordre de « Global Constraints ». `environ` filtré puis complété par les deux variables de l'abonnement. `Stdin` laissé à `nil`.
- `Run` : appelle `Command` avec `os.Environ()`. Le sous-processus est lancé dans son propre groupe de processus. Au dépassement du délai, tout le groupe est tué et l'erreur est `ErrTimeout`. Un code de sortie non nul avec un résultat lisible renvoie ce résultat sans erreur. Sans résultat, l'erreur enveloppe `ErrNoResult` et contient les 2 000 derniers octets de la sortie d'erreur.
- `fakeclaude` : comportement décrit dans « Interfaces ».

- [ ] **Step 4: Vérifier le succès**

Run: `go test ./internal/runner/` — Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add -A && git commit -m "feat: lancement du CLI claude et faux CLI de test"
```

---

### Task 7: Git, clone et worktree

**Files:**
- Create: `internal/gitops/gitops.go`
- Test: `internal/gitops/gitops_test.go`

**Interfaces:**
- Produces:

```go
func Clone(ctx context.Context, remoteURL, dir string) (defaultBranch string, err error)
func Fetch(ctx context.Context, repoDir string) error
func AddWorktree(ctx context.Context, repoDir, worktreeDir, branch, baseBranch string) error
func RemoveWorktree(ctx context.Context, repoDir, worktreeDir, branch string) error
func BranchName(ticketID int64, title string) string
```

- [ ] **Step 1: Écrire les tests qui échouent**

```go
// remote crée un dépôt nu avec un commit sur main et renvoie son chemin.
func remote(t *testing.T) string {
	t.Helper()
	src, bare := t.TempDir(), filepath.Join(t.TempDir(), "remote.git")
	run := func(dir string, args ...string) {
		c := exec.Command("git", args...); c.Dir = dir
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := c.CombinedOutput(); err != nil { t.Fatalf("%v: %s", args, out) }
	}
	run(src, "init", "-b", "main"); os.WriteFile(filepath.Join(src, "README.md"), []byte("x"), 0o644)
	run(src, "add", "."); run(src, "commit", "-m", "init")
	run(src, "clone", "--bare", src, bare)
	return bare
}

func TestCloneReturnsDefaultBranch(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	b, err := gitops.Clone(context.Background(), remote(t), dir)
	if err != nil || b != "main" { t.Fatal(b, err) }
	if _, err := os.Stat(filepath.Join(dir, "README.md")); err != nil { t.Fatal(err) }
}

func TestCloneFailureLeavesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	if _, err := gitops.Clone(context.Background(), "/nexiste/pas.git", dir); err == nil { t.Fatal("erreur attendue") }
	if _, err := os.Stat(dir); !os.IsNotExist(err) { t.Fatal("dossier laissé derrière") }
}

func TestWorktreeLifecycle(t *testing.T) {
	ctx, repo, wt := context.Background(), filepath.Join(t.TempDir(), "repo"), filepath.Join(t.TempDir(), "wt", "12")
	gitops.Clone(ctx, remote(t), repo)
	if err := gitops.AddWorktree(ctx, repo, wt, "newton/12-filtre", "main"); err != nil { t.Fatal(err) }
	out, _ := exec.Command("git", "-C", wt, "branch", "--show-current").Output()
	if strings.TrimSpace(string(out)) != "newton/12-filtre" { t.Fatalf("%s", out) }
	if err := gitops.AddWorktree(ctx, repo, wt, "newton/12-filtre", "main"); err != nil { t.Fatal("second appel :", err) }
	if err := gitops.RemoveWorktree(ctx, repo, wt, "newton/12-filtre"); err != nil { t.Fatal(err) }
	if _, err := os.Stat(wt); !os.IsNotExist(err) { t.Fatal("worktree encore là") }
}

func TestBranchName(t *testing.T) {
	cases := map[string]string{
		"Filtre par date": "newton/12-filtre-par-date", "Été 2027 : ça marche": "newton/12-ete-2027-ca-marche",
		"!!!": "newton/12", "": "newton/12", "  Espaces  ": "newton/12-espaces",
		strings.Repeat("a", 80): "newton/12-" + strings.Repeat("a", 40),
	}
	for in, want := range cases {
		if got := gitops.BranchName(12, in); got != want { t.Errorf("%q: %s", in, got) }
	}
}
```

- [ ] **Step 2: Vérifier l'échec**

Run: `go test ./internal/gitops/` — Expected: FAIL, paquet introuvable.

- [ ] **Step 3: Implémenter**

- Tout passe par la commande `git` (`os/exec`). Une erreur contient la sortie d'erreur de git.
- `Clone` : en cas d'échec, supprime `dir`. La branche par défaut est lue sur `origin/HEAD`.
- `AddWorktree` : la branche part de `origin/<baseBranch>`. Si le worktree existe déjà sur cette branche, ne rien faire et renvoyer `nil`.
- `RemoveWorktree` : supprime le worktree (`--force`) puis la branche locale.
- `BranchName` : minuscules, accents français remplacés par la lettre de base, tout autre caractère hors `a-z0-9` devient `-`, tirets répétés fusionnés et retirés aux extrémités, 40 caractères au plus.

- [ ] **Step 4: Vérifier le succès**

Run: `go test ./internal/gitops/` — Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add -A && git commit -m "feat: clone, worktree et nom de branche"
```

---

### Task 8: Moteur, démarrer l'Analyste et répondre à une question

**Files:**
- Create: `internal/engine/engine.go`, `internal/engine/prompt.go`
- Test: `internal/engine/engine_test.go`

**Interfaces:**
- Consumes: `store` (tâche 3), `agents.Get`, `agents.DefaultModel` (tâche 4), `runner.Spec`, `runner.Result` (tâches 5 et 6), `gitops.Fetch`, `gitops.AddWorktree`, `gitops.BranchName` (tâche 7).
- Produces:

```go
var ErrBusy error

const AnalystSchema = `{"type":"object","properties":{"status":{"type":"string","enum":["done","question"]},"section":{"type":"string"},"question":{"type":"string"},"touches_ui":{"type":"boolean"}},"required":["status"]}`

type RunFunc func(context.Context, runner.Spec) (runner.Result, error)
type Deps struct { Store *store.Store; DataDir, ClaudeBin string; Run RunFunc }

func New(d Deps) *Engine
func (e *Engine) Start(ctx context.Context, ticketID int64) error  // bloque jusqu'à la fin de l'exécution
func (e *Engine) Answer(ctx context.Context, ticketID int64, answer string) error
func (e *Engine) Recover() error
func (e *Engine) TestSubscription(ctx context.Context, subscriptionID int64) (runner.Result, error)
func BuildPrompt(p store.Project, t store.Ticket) string
```

- [ ] **Step 1: Écrire les tests qui échouent**

Le fichier de test réutilise l'aide `remote(t)` de la tâche 7 (à recopier dans ce paquet de test).

```go
type fixture struct { e *engine.Engine; s *store.Store; data string; calls []runner.Spec; mu sync.Mutex; next []runner.Result }

func setup(t *testing.T, results ...runner.Result) (*fixture, store.Ticket) {
	t.Helper()
	data := t.TempDir()
	s, _ := store.Open(filepath.Join(data, "newton.db")); t.Cleanup(func() { s.Close() })
	f := &fixture{s: s, data: data, next: results}
	f.e = engine.New(engine.Deps{Store: s, DataDir: data, ClaudeBin: "claude", Run: func(_ context.Context, sp runner.Spec) (runner.Result, error) {
		f.mu.Lock(); defer f.mu.Unlock()
		f.calls = append(f.calls, sp)
		r := f.next[0]; f.next = f.next[1:]
		return r, nil
	}})
	if _, err := gitops.Clone(context.Background(), remote(t), filepath.Join(data, "repos", "boutique")); err != nil { t.Fatal(err) }
	p, _ := s.CreateProject("boutique", "inutile", "main")
	s.CreateSubscription("perso", "tok")
	tk, _ := s.CreateTicket(p.ID, "feature", "Filtre par date", "Filtrer les commandes")
	return f, tk
}

func done(section string) runner.Result {
	return runner.Result{SessionID: "s1", DurationMS: 5672, CostUSD: 0.0027,
		Usage: runner.Usage{Input: 4, Output: 115, CacheRead: 34968, CacheCreation: 11308},
		Quota: &runner.Quota{Status: "allowed", FiveHour: runner.Window{Utilization: 0.05, ResetsAt: 1797810000}},
		Structured: json.RawMessage(`{"status":"done","section":` + strconv.Quote(section) + `}`)}
}

func TestStartWritesSpec(t *testing.T) {
	f, tk := setup(t, done("## Besoin\nFiltrer."))
	if err := f.e.Start(context.Background(), tk.ID); err != nil { t.Fatal(err) }
	got, _ := f.s.Ticket(tk.ID)
	if got.Step != "specification" || got.State != "done" || got.Branch != "newton/1-filtre-par-date" { t.Fatalf("%+v", got) }
	if m, _ := f.s.Sections(tk.ID); m["spec"] != "## Besoin\nFiltrer." { t.Fatalf("%v", m) }
	sp := f.calls[0]
	if sp.Model != "fable" || sp.Schema != engine.AnalystSchema || sp.Token != "tok" || sp.Resume != "" { t.Fatalf("%+v", sp) }
	if sp.ConfigDir != filepath.Join(f.data, "subs", "1") || sp.WorkDir != filepath.Join(f.data, "worktrees", "boutique", "1") { t.Fatalf("%+v", sp) }
	if _, err := os.Stat(filepath.Join(sp.WorkDir, "README.md")); err != nil { t.Fatal("worktree absent") }
	if fi, _ := os.Stat(sp.ConfigDir); fi == nil || fi.Mode().Perm() != 0o700 { t.Fatal("dossier d'abonnement") }
	if !strings.Contains(sp.Prompt, "Filtre par date") || !strings.Contains(sp.Prompt, "Filtrer les commandes") || !strings.Contains(sp.Prompt, "feature") { t.Fatal(sp.Prompt) }
	runs, _ := f.s.RunsByTicket(tk.ID)
	if len(runs) != 1 || runs[0].Status != "done" || runs[0].Agent != "analyste" || runs[0].OutputTokens != 115 || runs[0].CostUSD != 0.0027 { t.Fatalf("%+v", runs) }
	if sub, _ := f.s.Subscription(1); sub.FiveHourUtil != 0.05 || sub.QuotaStatus != "allowed" { t.Fatalf("%+v", sub) }
}

func TestStartBugUsesOpus(t *testing.T) {
	f, _ := setup(t, done("x"))
	bug, _ := f.s.CreateTicket(1, "bug", "Total faux", "d")
	f.e.Start(context.Background(), bug.ID)
	if f.calls[0].Model != "opus" { t.Fatal(f.calls[0].Model) }
}

// Review Focus 4
func TestStartConcurrentOnlyOneRun(t *testing.T) {
	f, tk := setup(t, done("x"))
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ { go func() { errs <- f.e.Start(context.Background(), tk.ID) }() }
	a, b := <-errs, <-errs
	if len(f.calls) != 1 { t.Fatalf("%d exécutions", len(f.calls)) }
	if !(errors.Is(a, engine.ErrBusy) != errors.Is(b, engine.ErrBusy)) { t.Fatal(a, b) }
}

// Review Focus 3
func TestStartInvalidOutput(t *testing.T) {
	for _, raw := range []string{``, `{"status":"done","section":"  "}`, `{"status":"autre"}`, `{"status":"question"}`, `pas du json`} {
		f, tk := setup(t, runner.Result{SessionID: "s", Structured: json.RawMessage(raw)})
		f.e.Start(context.Background(), tk.ID)
		got, _ := f.s.Ticket(tk.ID)
		if got.State != "failed" || !strings.Contains(got.Error, "résultat de l'agent invalide") { t.Errorf("%q: %+v", raw, got) }
		if m, _ := f.s.Sections(tk.ID); len(m) != 0 { t.Errorf("%q: fiche écrite", raw) }
	}
}

// Review Focus 1
func TestStartAgentError(t *testing.T) {
	f, tk := setup(t, runner.Result{IsError: true, Text: "Not logged in · Please run /login"})
	f.e.Start(context.Background(), tk.ID)
	got, _ := f.s.Ticket(tk.ID)
	if got.State != "failed" || !strings.Contains(got.Error, "Not logged in") { t.Fatalf("%+v", got) }
	if ok, _ := f.s.Claim(tk.ID, "idle", "failed"); !ok { t.Fatal("ticket non relançable") }
}

func TestStartWithoutSubscription(t *testing.T) {
	data := t.TempDir(); s, _ := store.Open(filepath.Join(data, "newton.db")); defer s.Close()
	p, _ := s.CreateProject("p", "u", "main"); tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	e := engine.New(engine.Deps{Store: s, DataDir: data, Run: func(context.Context, runner.Spec) (runner.Result, error) { t.Fatal("ne doit pas lancer"); return runner.Result{}, nil }})
	e.Start(context.Background(), tk.ID)
	if got, _ := s.Ticket(tk.ID); got.State != "failed" || got.Error != "aucun abonnement configuré" { t.Fatalf("%+v", got) }
}

func TestQuestionThenAnswer(t *testing.T) {
	q := runner.Result{SessionID: "s1", Structured: json.RawMessage(`{"status":"question","question":"15 minutes ?"}`)}
	f, tk := setup(t, q, done("## Besoin\nOK"))
	f.e.Start(context.Background(), tk.ID)
	if got, _ := f.s.Ticket(tk.ID); got.State != "question" { t.Fatal(got.State) }
	if oq, ok, _ := f.s.OpenQuestion(tk.ID); !ok || oq.Text != "15 minutes ?" { t.Fatalf("%+v", oq) }
	if err := f.e.Answer(context.Background(), tk.ID, "oui, 15 minutes"); err != nil { t.Fatal(err) }
	sp := f.calls[1]
	if sp.Resume != "s1" || sp.Prompt != "oui, 15 minutes" || sp.ConfigDir != f.calls[0].ConfigDir || sp.Model != "fable" { t.Fatalf("%+v", sp) }
	if got, _ := f.s.Ticket(tk.ID); got.State != "done" { t.Fatal(got.State) }
	if _, ok, _ := f.s.OpenQuestion(tk.ID); ok { t.Fatal("question encore ouverte") }
	if err := f.e.Answer(context.Background(), tk.ID, "encore"); !errors.Is(err, engine.ErrBusy) { t.Fatal(err) }
}
```

- [ ] **Step 2: Vérifier l'échec**

Run: `go test ./internal/engine/` — Expected: FAIL, paquet introuvable.

- [ ] **Step 3: Implémenter**

`Start`, dans cet ordre :

1. `Claim(id, "idle", "failed")`. Refus → `ErrBusy`.
2. Premier abonnement de la liste. Aucun → ticket `failed`, erreur `aucun abonnement configuré`.
3. Créer `subs/<id>` en `0700`. `gitops.Fetch` puis `AddWorktree` sur la branche `BranchName(ticket.ID, ticket.Title)`. Passer le ticket à l'étape `specification` avec sa branche.
4. `StartRun` avec l'agent `analyste` et `agents.DefaultModel("analyste", ticket.Kind)`.
5. Appeler `Run` avec : `Prompt = BuildPrompt(…)`, `SystemPrompt` et `Tools` de `agents.Get("analyste")`, `Schema = AnalystSchema`.
6. Appliquer le résultat (partagé avec `Answer`) :
   - quota présent → `UpdateQuota` ;
   - `FinishRun` avec la session, la durée, les tokens et le coût, dans tous les cas ;
   - erreur de `Run` ou `IsError` → exécution `failed`, ticket `failed` avec le texte de l'erreur ;
   - partie structurée absente, illisible, `status` hors `done`/`question`, `done` avec une `section` vide ou blanche, `question` avec une `question` vide → exécution `failed`, ticket `failed` avec `résultat de l'agent invalide : <raison>`, rien n'est écrit dans la fiche ;
   - `done` → `PutSection(ticket, "spec", section)`, exécution `done`, ticket `done` ;
   - `question` → `AskQuestion`, exécution `question`, ticket `question`.

Toute erreur d'une étape 3 à 5 met le ticket en `failed` avec son message.

`Answer` : `Claim(id, "question")`, refus → `ErrBusy`. Reprend l'exécution de la question ouverte : même abonnement, même modèle, même worktree, `Resume` = sa session, `Prompt` = la réponse. Marque la question répondue, crée une nouvelle exécution, puis applique le résultat comme au point 6.

`Recover` : `store.InterruptRunning()`.

`TestSubscription` : exécution dans un dossier temporaire vide, modèle `haiku`, consigne `Réponds seulement OK`, sans schéma ni outils, délai de 2 minutes. Met à jour le quota de l'abonnement si le résultat en donne un. N'écrit aucune exécution en base.

`BuildPrompt` : nom du projet, numéro, type et titre du ticket, puis la description de l'utilisateur.

- [ ] **Step 4: Vérifier le succès**

Run: `go test -race ./internal/engine/` — Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add -A && git commit -m "feat: moteur, exécution de l'Analyste et réponse aux questions"
```

---

### Task 9: Pages minimales

Ces pages sont provisoires : le plan 3/4 les remplace par les écrans du design. Elles doivent rester sobres.

**Files:**
- Modify: `internal/web/server.go`
- Create: `internal/web/handlers.go`, `internal/web/templates/{layout,accueil,ticket,reglages}.html`, `internal/web/static/newton.css`, `internal/web/static/newton.js`
- Test: `internal/web/handlers_test.go`

**Interfaces:**
- Consumes: `store` (tâche 3), `runner.Result` (tâche 5).
- Produces:

```go
type Engine interface {
	Start(ctx context.Context, ticketID int64) error
	Answer(ctx context.Context, ticketID int64, answer string) error
	TestSubscription(ctx context.Context, subscriptionID int64) (runner.Result, error)
}
type Deps struct {
	Store   *store.Store
	Engine  Engine
	DataDir string
	Clone   func(ctx context.Context, remoteURL, dir string) (defaultBranch string, err error)
}
```

Routes :

| Route | Effet |
|---|---|
| `GET /` | Liste des projets et de leurs tickets (type, titre, état), formulaire d'ajout de projet, formulaire d'ajout de ticket par projet, lien « Réglages » |
| `POST /projets` | Champs `name`, `remote_url`. Clone dans `repos/<name>`, crée le projet, redirige vers `/` |
| `POST /projets/{id}/tickets` | Champs `kind`, `title`, `description`. Redirige vers `/tickets/{id}` |
| `GET /tickets/{id}` | Fiche : titre, état, erreur éventuelle, spec, question ouverte avec champ de réponse, tableau des exécutions (agent, modèle, durée, tokens, coût), bouton « Démarrer » si l'état est `idle` ou `failed` |
| `POST /tickets/{id}/demarrer` | Lance `Engine.Start` en arrière-plan, redirige vers la fiche |
| `POST /tickets/{id}/repondre` | Champ `answer`. Lance `Engine.Answer` en arrière-plan, redirige vers la fiche |
| `GET /tickets/{id}/etat` | JSON `{"step":"…","state":"…"}` |
| `GET /reglages` | Abonnements : nom, quota sur 5 heures et sur 7 jours en pourcentage, heure de réinitialisation, bouton « Tester ». Formulaire d'ajout (`name`, `token`) |
| `POST /reglages/abonnements` | Crée l'abonnement, redirige vers `/reglages` |
| `POST /reglages/abonnements/{id}/tester` | Appelle `Engine.TestSubscription`, réaffiche `/reglages` avec « Abonnement fonctionnel » ou le texte de l'erreur |
| `GET /static/…` | Fichiers embarqués |

- [ ] **Step 1: Écrire les tests qui échouent**

```go
type fakeEngine struct{ started, answered chan int64; test runner.Result }
func (f *fakeEngine) Start(_ context.Context, id int64) error { f.started <- id; return nil }
func (f *fakeEngine) Answer(_ context.Context, id int64, _ string) error { f.answered <- id; return nil }
func (f *fakeEngine) TestSubscription(context.Context, int64) (runner.Result, error) { return f.test, nil }

func app(t *testing.T) (http.Handler, *store.Store, *fakeEngine) {
	t.Helper()
	data := t.TempDir(); s, _ := store.Open(filepath.Join(data, "newton.db")); t.Cleanup(func() { s.Close() })
	fe := &fakeEngine{started: make(chan int64, 1), answered: make(chan int64, 1)}
	clone := func(_ context.Context, url, dir string) (string, error) {
		if strings.Contains(url, "mauvais") { return "", errors.New("dépôt introuvable") }
		return "main", os.MkdirAll(dir, 0o755)
	}
	return web.New(web.Deps{Store: s, Engine: fe, DataDir: data, Clone: clone}), s, fe
}

func do(h http.Handler, method, path string, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder(); h.ServeHTTP(rec, req); return rec
}

func TestProjectAndTicketFlow(t *testing.T) {
	h, s, fe := app(t)
	if rec := do(h, "POST", "/projets", url.Values{"name": {"boutique"}, "remote_url": {"git@github.com:x/boutique.git"}}); rec.Code != 303 { t.Fatal(rec.Code) }
	rec := do(h, "POST", "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"<b>Filtre</b>"}, "description": {"desc"}})
	if rec.Code != 303 || rec.Header().Get("Location") != "/tickets/1" { t.Fatal(rec.Code, rec.Header()) }
	s.PutSection(1, "spec", "## Besoin\nFiltrer.")
	body := do(h, "GET", "/tickets/1", nil).Body.String()
	if !strings.Contains(body, "&lt;b&gt;Filtre&lt;/b&gt;") || strings.Contains(body, "<b>Filtre</b>") { t.Fatal("titre non échappé") }
	if !strings.Contains(body, "## Besoin") || !strings.Contains(body, "Démarrer") { t.Fatal(body) }
	if rec := do(h, "POST", "/tickets/1/demarrer", nil); rec.Code != 303 { t.Fatal(rec.Code) }
	select { case id := <-fe.started: if id != 1 { t.Fatal(id) }; case <-time.After(time.Second): t.Fatal("moteur non appelé") }
	if got := do(h, "GET", "/tickets/1/etat", nil).Body.String(); strings.TrimSpace(got) != `{"step":"backlog","state":"idle"}` { t.Fatal(got) }
}

func TestAddProjectCloneFailure(t *testing.T) {
	h, s, _ := app(t)
	rec := do(h, "POST", "/projets", url.Values{"name": {"x"}, "remote_url": {"mauvais"}})
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "dépôt introuvable") { t.Fatal(rec.Code) }
	if ps, _ := s.Projects(); len(ps) != 0 { t.Fatal("projet créé malgré l'échec") }
}

func TestInvalidInputs(t *testing.T) {
	h, _, _ := app(t)
	do(h, "POST", "/projets", url.Values{"name": {"p"}, "remote_url": {"u"}})
	for _, c := range []struct{ path string; form url.Values }{
		{"/projets", url.Values{"name": {"../evasion"}, "remote_url": {"u"}}},
		{"/projets", url.Values{"name": {""}, "remote_url": {"u"}}},
		{"/projets", url.Values{"name": {"p"}, "remote_url": {"u"}}}, // nom déjà pris
		{"/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"  "}, "description": {"d"}}},
		{"/projets/1/tickets", url.Values{"kind": {"tache"}, "title": {"t"}, "description": {"d"}}},
		{"/reglages/abonnements", url.Values{"name": {"a"}, "token": {""}}},
	} {
		if rec := do(h, "POST", c.path, c.form); rec.Code != 422 { t.Errorf("%s %v: %d", c.path, c.form, rec.Code) }
	}
	if rec := do(h, "GET", "/tickets/999", nil); rec.Code != 404 { t.Fatal(rec.Code) }
}

func TestSettingsNeverShowsToken(t *testing.T) {
	h, s, fe := app(t)
	do(h, "POST", "/reglages/abonnements", url.Values{"name": {"perso"}, "token": {"sk-secret-123"}})
	s.UpdateQuota(1, store.QuotaUpdate{Status: "allowed", FiveHourUtil: 0.05, SevenDayUtil: 0.02})
	body := do(h, "GET", "/reglages", nil).Body.String()
	if strings.Contains(body, "sk-secret-123") { t.Fatal("token affiché") }
	if !strings.Contains(body, "perso") || !strings.Contains(body, "5 %") || !strings.Contains(body, "2 %") { t.Fatal(body) }
	fe.test = runner.Result{IsError: true, Text: "Not logged in · Please run /login"}
	if b := do(h, "POST", "/reglages/abonnements/1/tester", nil).Body.String(); !strings.Contains(b, "Not logged in") || strings.Contains(b, "sk-secret-123") { t.Fatal(b) }
	fe.test = runner.Result{Text: "OK"}
	if b := do(h, "POST", "/reglages/abonnements/1/tester", nil).Body.String(); !strings.Contains(b, "Abonnement fonctionnel") { t.Fatal(b) }
}

func TestQuestionForm(t *testing.T) {
	h, s, fe := app(t)
	p, _ := s.CreateProject("p", "u", "main"); tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, _ := s.CreateSubscription("a", "tok"); r, _ := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	s.AskQuestion(tk.ID, r.ID, "15 minutes ?"); s.SetTicket(tk.ID, "specification", "question", "b", "")
	if body := do(h, "GET", "/tickets/1", nil).Body.String(); !strings.Contains(body, "15 minutes ?") || strings.Contains(body, "Démarrer") { t.Fatal(body) }
	do(h, "POST", "/tickets/1/repondre", url.Values{"answer": {"oui"}})
	select { case <-fe.answered: case <-time.After(time.Second): t.Fatal("moteur non appelé") }
}
```

- [ ] **Step 2: Vérifier l'échec**

Run: `go test ./internal/web/` — Expected: FAIL, champs de `web.Deps` et routes absents.

- [ ] **Step 3: Implémenter**

- Gabarits `html/template` embarqués, un gabarit commun `layout.html`. Les parties de la fiche sont affichées en texte brut avec les retours à la ligne conservés (pas de rendu Markdown dans ce plan).
- Nom de projet accepté : `^[a-z0-9][a-z0-9-]{0,39}$`. Il sert de nom de dossier.
- `POST /projets` : cloner d'abord, créer le projet ensuite. Si la création en base échoue, supprimer le dossier cloné.
- Erreur de saisie → code 422 et la même page avec le message.
- Les lancements du moteur partent dans une goroutine avec un contexte indépendant de la requête.
- `newton.js` : sur la fiche, tant que l'état est `running`, interroge `/tickets/{id}/etat` toutes les 2 secondes et recharge la page quand l'état change.
- `newton.css` : police du système, largeur de lecture limitée, une couleur d'accent, mode sombre par `prefers-color-scheme`. Pas d'autre décoration.

- [ ] **Step 4: Vérifier le succès**

Run: `go test ./internal/web/` — Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add -A && git commit -m "feat: pages minimales (projets, tickets, fiche, réglages)"
```

---

### Task 10: Assemblage, reprise au démarrage et vérification réelle

**Files:**
- Modify: `cmd/newton/main.go`
- Create: `cmd/newton/main_test.go`, `README.md`

**Interfaces:**
- Consumes: `config.Load`, `store.Open`, `engine.New`, `(*Engine).Recover`, `runner.Run`, `gitops.Clone`, `web.New`.
- Produces: `func run(ctx context.Context, cfg config.Config, ready chan<- string) error` dans `cmd/newton`, qui démarre tout et envoie l'adresse d'écoute sur `ready`.

- [ ] **Step 1: Écrire le test de bout en bout qui échoue**

Il utilise le vrai moteur, la vraie base, un vrai dépôt git local et `fakeclaude`.

```go
func TestEndToEndWithFakeClaude(t *testing.T) {
	data := t.TempDir()
	script, _ := filepath.Abs("../../internal/runner/testdata/ok.jsonl")
	t.Setenv("FAKECLAUDE_SCRIPT", script)
	cfg := config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: buildFake(t)}
	ctx, cancel := context.WithCancel(context.Background()); defer cancel()
	ready := make(chan string, 1)
	go run(ctx, cfg, ready)
	base := "http://" + <-ready
	post := func(path string, v url.Values) { r, err := http.PostForm(base+path, v); if err != nil { t.Fatal(err) }; r.Body.Close() }
	post("/reglages/abonnements", url.Values{"name": {"perso"}, "token": {"tok"}})
	post("/projets", url.Values{"name": {"boutique"}, "remote_url": {remote(t)}})
	post("/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"Filtre"}, "description": {"d"}})
	post("/tickets/1/demarrer", nil)
	deadline := time.Now().Add(10 * time.Second)
	for {
		r, _ := http.Get(base + "/tickets/1/etat"); b, _ := io.ReadAll(r.Body); r.Body.Close()
		if strings.Contains(string(b), `"state":"done"`) { break }
		if time.Now().After(deadline) { t.Fatalf("état final : %s", b) }
		time.Sleep(100 * time.Millisecond)
	}
	r, _ := http.Get(base + "/tickets/1"); b, _ := io.ReadAll(r.Body); r.Body.Close()
	if !strings.Contains(string(b), "## Besoin") { t.Fatal("spec absente de la fiche") }
}

// Review Focus 2
func TestRecoverAtBoot(t *testing.T) {
	data := t.TempDir()
	s, _ := store.Open(filepath.Join(data, "newton.db"))
	p, _ := s.CreateProject("p", "u", "main"); tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, _ := s.CreateSubscription("a", "tok"); s.Claim(tk.ID, "idle"); s.StartRun(tk.ID, sub.ID, "analyste", "opus"); s.Close()
	ctx, cancel := context.WithCancel(context.Background()); defer cancel()
	ready := make(chan string, 1)
	go run(ctx, config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: "claude"}, ready)
	r, _ := http.Get("http://" + <-ready + "/tickets/1/etat"); b, _ := io.ReadAll(r.Body); r.Body.Close()
	if !strings.Contains(string(b), `"state":"failed"`) { t.Fatal(string(b)) }
}
```

`buildFake` et `remote` sont les aides des tâches 6 et 7, recopiées dans ce paquet de test.

- [ ] **Step 2: Vérifier l'échec**

Run: `go test ./cmd/newton/` — Expected: FAIL, `run` non défini.

- [ ] **Step 3: Implémenter `run`**

Ordre : créer le dossier de données en `0700`, ouvrir la base `newton.db`, construire le moteur avec `runner.Run` et `cfg.ClaudeBin`, appeler `Recover`, construire le serveur avec `gitops.Clone`, écouter, envoyer l'adresse réelle sur `ready`, servir jusqu'à l'annulation du contexte. `main` appelle `run` et arrête proprement sur `SIGINT` et `SIGTERM`.

- [ ] **Step 4: Vérifier le succès**

Run: `go test -race ./... && go vet ./...` — Expected: PASS partout.

- [ ] **Step 5: Vérification manuelle avec le vrai CLI**

Avec le token de la tâche 1 et un petit dépôt GitHub de l'utilisateur :

```bash
make build && ./bin/newton serve --data /tmp/newton-reel
```

Dans le navigateur, sur `http://127.0.0.1:7777` :

1. « Réglages » : ajouter l'abonnement, cliquer « Tester ». Expected : « Abonnement fonctionnel », et les pourcentages de quota s'affichent.
2. Ajouter le projet par son adresse GitHub. Expected : il apparaît dans la liste.
3. Créer une feature simple, cliquer « Démarrer ». Expected : la fiche passe en cours, puis affiche une spec avec « Besoin », « Critères d'acceptation » et « Hors périmètre », ou une question à laquelle on peut répondre.
4. Vérifier dans le tableau des exécutions : modèle `fable`, durée, tokens et coût renseignés.
5. Vérifier que `/tmp/newton-reel/subs/1/` ne contient aucun plugin personnel : `ls /tmp/newton-reel/subs/1/plugins` ne liste ni `superpowers` ni autre plugin installé par l'utilisateur.

Si une étape échoue, corriger avant de poursuivre et ajouter le test qui aurait attrapé le problème.

- [ ] **Step 6: Écrire `README.md`**

Contenu : ce qu'est Newton en trois lignes, prérequis (Go 1.27, git, CLI `claude`), `make build`, `newton serve`, comment obtenir un token (`claude setup-token`), où sont les données, lien vers le design.

- [ ] **Step 7: Commit**

```bash
git add -A && git commit -m "feat: assemblage, reprise au démarrage et test de bout en bout"
```
