# Newton — Socle 4a : intégration — Plan d'implémentation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Un ticket validé en recette va seul jusqu'à « Terminé » : branche poussée, PR ouverte, CI suivie, fusion, nettoyage. Une CI rouge ou un conflit le renvoie au Développeur. Newton contrôle les deux interdits sur le diff du ticket, et le dépôt Newton a sa propre CI.

**Architecture:** L'intégration n'est pas un agent : c'est un travail de Newton, lancé par la boucle d'ordonnancement, qui ne compte pas dans la limite de deux agents. Un nouveau paquet `internal/forge` cache la plateforme : GitHub par `gh`, ou un dépôt local (chemin ou `file://`) pour les tests et l'instance de test. Les décisions (que faire de l'état d'une PR, où renvoyer le ticket) sont des fonctions pures de `internal/workflow`. Le contrôle des interdits est dans un petit paquet pur `internal/guard`, appelé par le moteur avec le diff fourni par `internal/gitops`.

**Tech Stack:** Go 1.27, git 2.47 (`git merge-tree --write-tree`), `gh` 2.108, SQLite, GitHub Actions. Aucune nouvelle dépendance Go.

**Spec:** `docs/superpowers/specs/2026-12-20-newton-design.md` (sections 6 « Déroulé » point 6, « Limites contre les boucles », « Opérations sur un ticket » ; 7 « Contrôle des deux interdits par Newton » ; 11 ; 15 « CI du dépôt Newton »).

## Place dans l'étape 1

| Plan | Contenu | État |
|---|---|---|
| 1/4 Squelette | Un agent exécuté de bout en bout | Fusionné |
| 2/4 Workflow | Les six agents, points d'arrêt, mode autonome, limites | Fusionné |
| 3/4 Interface | « À traiter », « Projets », Kanban, fiche, journal, mise à jour en direct | Fusionné |
| 4a Intégration | Ce document | À faire |
| 4b Exécution encadrée | Éclaireur et fiche de lancement, ports, arrêt de ce qu'un agent a lancé, Docker réservé, instance de test, avis de mise à jour | À écrire après le 4a |

Découpage du 4/4 en 4a et 4b accepté par l'utilisateur le 2026-12-20.

Hors de ce plan : tout ce qui est listé pour le 4b, l'appel de `agents.CheckModel` au lancement (4b, avec l'Éclaireur), le bac à sable des agents (4b ou étape dédiée). Écarté : la vérification de la forme réelle du résultat du CLI au quota atteint (impossible à provoquer sans épuiser le quota ; la double détection actuelle reste).

## Global Constraints

- Toutes les contraintes des plans 1/4 à 3/4 restent valables (Fable réservé à l'Analyste, écoute sur 127.0.0.1, aucun texte d'agent inséré tel quel dans une page, token jamais affiché ni journalisé, TDD, un commit par tâche).
- Tout ce qui touche GitHub passe par `gh` (exécutable réglable par `NEWTON_GH_BIN`, défaut `gh`). git pour le reste.
- Une commande `gh` a un délai maximal de 2 minutes, git de 5 minutes (valeur existante). Aucune ne doit attendre de saisie (`GH_PROMPT_DISABLED=1`, `GIT_TERMINAL_PROMPT=0`).
- Les retours dus à la CI ou à un conflit ne comptent **pas** dans le plafond de 3 allers-retours. Filet séparé : 3 échecs de CI de suite sur la même erreur arrêtent le ticket.
- Le mode autonome ne saute jamais la CI ni le point d'arrêt « Fichiers de CI modifiés ».
- Méthode de fusion : `squash` par défaut, `merge` ou `rebase` par projet.
- Fusion seulement sur le commit dont la CI a été lue (`--match-head-commit`).
- Textes de l'interface en français.

## Choix de ce plan (validés avec l'utilisateur le 2026-12-20)

1. **L'intégration n'est pas un agent.** Elle ne compte pas dans la limite de 2 agents. Newton lit l'état de la PR au plus toutes les 30 s par ticket.
2. **Projet sans CI** : aucun contrôle signalé 3 minutes après l'ouverture (ou la mise à jour) de la PR → fusion directe, et le projet porte « sans CI ». Le drapeau tombe dès qu'une PR du projet a des contrôles.
3. **CI rouge** : les journaux des jobs en échec (`gh run view <id> --log-failed`, 200 dernières lignes, 20 000 caractères au plus) vont au Développeur, puis le Relecteur relit seulement le correctif (`git diff <commit en échec>..HEAD`), puis retour à la CI sans refaire la recette. **Conflit** : même circuit, consigne d'intégrer `origin/<branche principale>`. **Filet** : 3 échecs de suite avec la même liste de contrôles en échec → arrêté.
4. **Fusion** : `gh pr merge <n> --<méthode> --match-head-commit <sha>`, puis suppression de la branche distante, du worktree et de la branche locale, puis « Terminé ».
5. **Fichiers de CI touchés** : point d'arrêt « Fichiers de CI modifiés », deux boutons (autoriser, renvoyer au développement). Contrôlé après chaque passage du Développeur et juste avant de pousser. L'autorisation vaut pour un contenu précis (empreinte du diff de ces fichiers).
6. **Tests existants modifiés ou supprimés** : la liste est donnée au Relecteur ; sa revue doit citer chaque chemin, sinon elle est refusée (une relance, puis arrêt).
7. **Dépôt distant local** (chemin absolu ou `file://`) : intégration sans GitHub. « PR » numéro 0, aucun contrôle (donc « sans CI »), conflit détecté par `git merge-tree`, fusion squash locale puis push.
8. **Ticket sans commit** à l'intégration : arrêté avec « Le ticket n'a produit aucun commit par rapport à <branche> », sans PR.

## Review Focus

1. **Redémarrage de Newton pendant l'intégration** (après le push, après la création de la PR, pendant la CI, juste après la fusion) : aucune PR en double, aucune fusion perdue ; une PR déjà fusionnée est reconnue et le ticket passe à « Terminé ». Tâches 6 et 8.
2. **PR fermée ou fusionnée à la main sur GitHub** : fusionnée → « Terminé » avec nettoyage ; fermée → ticket arrêté avec un message clair, « Relancer » rouvre une nouvelle PR. Tâches 7 et 8.
3. **Branche principale qui avance pendant la CI** : un conflit renvoie au Développeur ; un nouveau commit poussé entre la lecture de la CI et la fusion n'est pas fusionné sans CI (`--match-head-commit`). Tâches 6, 7 et 8.
4. **`gh` absent, non connecté ou réseau coupé** : erreur lisible (message de `gh`), une relance, puis arrêt dans « À traiter » ; jamais de boucle ni de ticket bloqué « en cours ». Tâches 6 et 8.
5. **Pause ou annulation pendant la CI** : en pause, rien n'est fusionné ; annulé, la PR est fermée et la branche distante supprimée, et un nettoyage raté est retenté plus tard. Tâches 8 et 9.

---

## Structure des fichiers

| Fichier | Responsabilité |
|---|---|
| `.github/workflows/ci.yml`, `Makefile` | CI du dépôt Newton |
| `internal/store/migrations/003_integration.sql`, `internal/store/*.go` | Nouveaux champs et accès |
| `internal/engine/log.go` | Journal des erreurs du moteur |
| `internal/gitops/diff.go` | Diff du ticket, push, branche distante, fusion locale |
| `internal/guard/guard.go` | Fichiers de CI et tests touchés (pur) |
| `internal/forge/forge.go`, `github.go`, `local.go` | PR et CI : GitHub par `gh`, ou dépôt local |
| `cmd/fakegh/main.go` | Faux `gh` pour les tests |
| `internal/workflow/integration.go` | Décisions et transitions de l'intégration (pur) |
| `internal/engine/integrate.go` | Travail d'intégration, suivi de la CI, nettoyage |
| `internal/web/*` | États, point d'arrêt CI, lien de PR, « sans CI », méthode de fusion |

Valeurs partagées :

- Nouvel état de ticket `ci` : la PR est ouverte, Newton attend la CI. Nouvel état `cifiles` : arrêté au point d'arrêt « Fichiers de CI modifiés ».
- Nouvelle étape `termine`.
- Origines d'un commentaire (`Ticket.FeedbackFrom`) : `spec` (demande de modification au premier point d'arrêt), `recette` (renvoi depuis la recette), `ci` (CI rouge), `conflit`, `cifiles` (fichiers de CI refusés).

---

### Task 1: CI du dépôt Newton

**Files:**
- Create: `.github/workflows/ci.yml`
- Modify: `Makefile`, `README.md` (section Développement)

- [ ] **Step 1:** Ajouter au `Makefile` la cible `lint` : échoue si `gofmt -l .` liste un fichier, puis `go vet ./...`. Ajouter `check: lint test build`.
- [ ] **Step 2:** Lancer `make lint` → doit échouer s'il reste un fichier mal formaté (le corriger par `gofmt -w`), puis passer.
- [ ] **Step 3:** Écrire `ci.yml` : déclenché sur `push` vers `main` et sur `pull_request` ; un job `ubuntu-latest` : `actions/checkout`, `actions/setup-go` avec `go-version-file: go.mod`, identité git factice (`git config --global user.name/email`), puis `make lint`, `go test -race -short ./...`, `make build`. Délai du job : 15 minutes.
- [ ] **Step 4:** `make check` en local → PASS.
- [ ] **Step 5:** Commit `ci: tests, lint et construction sur GitHub Actions`.

La CI tourne réellement à l'ouverture de la PR du plan (tâche 10).

### Task 2: Base — champs de l'intégration

**Files:**
- Create: `internal/store/migrations/003_integration.sql`
- Modify: `internal/store/migrate.go`, `tickets.go`, `projects.go`, `runs.go`
- Test: `internal/store/store_test.go`, `internal/store/migrate_test.go`

**Interfaces:**
- Produces:
  - `Ticket` : `PRNumber int`, `PRURL string`, `CISince int64` (secondes Unix de la dernière ouverture ou mise à jour de la PR), `CIFix bool`, `FixBase string`, `CIFailures int`, `CISignature string`, `CIPending string`, `CIApproved string`, `FeedbackFrom string`. Tous écrits par `UpdateTicket`.
  - `Project` : `MergeMethod string` (`squash` par défaut), `NoCI bool`. `func (s *Store) SetMergeMethod(id int64, method string) error` (refuse toute autre valeur que `squash`, `merge`, `rebase`) ; `func (s *Store) SetNoCI(id int64, on bool) error`.
  - `RunOutcome.Verdict`, `Run.Verdict string` ; `func (s *Store) LastVerdict(ticketID int64, agent string) (string, error)` : verdict de la dernière exécution `done` de cet agent, `""` sinon.
  - `func (s *Store) ArchivedWithBranch() ([]Ticket, error)` : tickets annulés dont `Branch` n'est pas vide.
  - `func (s *Store) InIntegration() ([]Ticket, error)` : tickets non annulés à l'étape `integration`.

- [ ] **Step 1: Tests qui échouent** — `TestIntegrationFieldsRoundTrip` : chaque nouveau champ de `Ticket` écrit par `UpdateTicket` est relu à l'identique. `TestMergeMethod` : défaut `squash` ; `merge` accepté ; `fusion` refusé avec une erreur, valeur inchangée. `TestNoCI`. `TestLastVerdict` : deux exécutions du Testeur terminées `done` avec `ok` puis `retour` → `retour` ; une exécution `failed` ensuite ne change rien ; aucun Testeur → `""`. `TestArchivedWithBranch`, `TestInIntegration`. `TestMigration003` : une base en version 2 avec un ticket passe en version 3 sans perte.
- [ ] **Step 2:** `go test ./internal/store/` → FAIL.
- [ ] **Step 3:** Écrire la migration (`ALTER TABLE … ADD COLUMN`, valeurs par défaut neutres) et les accès.
- [ ] **Step 4:** `go test ./internal/store/` → PASS.
- [ ] **Step 5:** Commit `feat: champs de l'intégration en base`.

### Task 3: Reports — journal du moteur, verdict gardé, commentaire de renvoi conservé

**Files:**
- Create: `internal/engine/log.go`
- Modify: `internal/engine/engine.go`, `execute.go`, `actions.go`, `prompt.go`, `internal/workflow/workflow.go`, `internal/web/sheet.go`, `cmd/newton/main.go`
- Test: `internal/engine/engine_test.go`, `internal/engine/prompt_test.go`, `internal/workflow/workflow_test.go`, `internal/web/sheet_test.go`

**Interfaces:**
- Consumes: `RunOutcome.Verdict`, `LastVerdict`, `Ticket.FeedbackFrom` (tâche 2).
- Produces:
  - `engine.Deps.Log *slog.Logger` (nil → `slog.Default()`) ; `func (e *Engine) logErr(what string, err error)` : ne fait rien si `err` est nil, sinon `Error` avec `what` et l'erreur. Toute erreur de base aujourd'hui ignorée dans `engine` passe par là. `main.go` donne un journal texte sur la sortie d'erreur.
  - `workflow.Done` ne vide plus `Feedback` à chaque étape : `Feedback` et `FeedbackFrom` sont vidés quand le ticket atteint un point d'arrêt ou l'étape `integration`. `RequestChange` et `SendBack` posent `FeedbackFrom` (`spec`, `recette`).
  - `BuildPrompt` titre le commentaire selon son origine : « Commentaire de l'utilisateur — demande de modification de la spécification », « … — renvoi depuis la recette », « Échec de la CI — journaux », « Conflit avec la branche principale », « Commentaire de l'utilisateur — fichiers de CI refusés ».
  - La fiche affiche le verdict du dernier Testeur (`LastVerdict`) : « Verdict du Testeur : conforme » ou « Verdict du Testeur : non conforme », quelle que soit l'étape ; rien s'il n'y en a pas.

- [ ] **Step 1: Tests qui échouent** —
  - `TestEngineLogsStoreErrors` : journal sur un tampon ; base fermée puis `Tick` → le tampon contient « tickets » et l'erreur ; aucun panic.
  - `TestSendBackCommentReachesReviewerAndTester` : renvoi depuis la recette avec « bouton trop petit » → les consignes du Développeur, puis du Relecteur, puis du Testeur contiennent « renvoi depuis la recette » et « bouton trop petit » ; après la validation suivante de la recette, la consigne d'un agent ne le contient plus.
  - `TestRequestChangeCommentReachesFollowingAgents` : demande de modification sur la spec → l'Analyste puis l'Architecte la voient.
  - `TestVerdictStored` : un Testeur qui rend `retour` enregistre `retour` sur son exécution.
  - `TestSheetShowsStoredVerdict` : ticket revenu au Développeur après un verdict `retour` → « non conforme » ; après un verdict `ok`, ticket à l'intégration → « conforme » ; aucun Testeur → pas de verdict.
- [ ] **Step 2:** `go test ./internal/...` → FAIL.
- [ ] **Step 3:** Implémenter.
- [ ] **Step 4:** `go test ./internal/... ./cmd/...` → PASS.
- [ ] **Step 5:** Commit `fix: journal des erreurs du moteur, verdict gardé, commentaire de renvoi transmis`.

### Task 4: gitops — diff du ticket, push, branche distante, fusion locale

**Files:**
- Create: `internal/gitops/diff.go`, `internal/gitops/diff_test.go`
- Modify: `internal/gitops/gitops.go` (`RemoveWorktree`)

**Interfaces:**
- Produces:
  - `type Change struct{ Status byte; Path, OldPath string }` — `Status` parmi `A`, `M`, `D`, `R` (renommage, `OldPath` rempli), `C`, `T`.
  - `func ChangedFiles(ctx, worktree, base string) ([]Change, error)` : `git diff --name-status -M <base>...HEAD`.
  - `func DiffHash(ctx, worktree, base string, paths []string) (string, error)` : SHA-256 hexadécimal de `git diff <base>...HEAD -- <paths>` ; `""` si `paths` est vide.
  - `func Ahead(ctx, worktree, base string) (int, error)` : `git rev-list --count <base>..HEAD`.
  - `func Head(ctx, worktree string) (string, error)`.
  - `func Push(ctx, worktree, branch string) error` : `git push --force-with-lease origin <branch>:<branch>` (le Développeur peut avoir repris `origin/<principale>` par rebase).
  - `func DeleteRemoteBranch(ctx, repoDir, branch string) error` : sans erreur si la branche n'existe plus.
  - `func Conflicts(ctx, repoDir, base, branch string) (bool, error)` : `git merge-tree --write-tree origin/<base> <branch>` (code 1 = conflit).
  - `func SquashMerge(ctx, repoDir, base, branch, message string) error` : dans un worktree temporaire détaché sur `origin/<base>`, `git merge --squash <branch>`, commit avec `message`, `git push origin HEAD:<base>`, worktree temporaire supprimé dans tous les cas.
  - `RemoveWorktree` devient idempotent : worktree déjà absent ou branche déjà supprimée → pas d'erreur.

- [ ] **Step 1: Tests qui échouent** (dépôt nu local, comme les tests existants) — `TestChangedFiles` : ajout, modification, suppression et renommage d'un fichier dans le worktree commités → les quatre `Change` attendus, rien de plus ; une modification non commitée n'apparaît pas. `TestDiffHash` : même contenu → même empreinte ; changement d'une ligne d'un fichier listé → autre empreinte ; changement d'un autre fichier → empreinte inchangée. `TestAhead`. `TestPushAndDeleteRemote` : après `Push`, `git ls-remote` montre la branche ; après un `commit --amend` local, `Push` réussit encore ; `DeleteRemoteBranch` deux fois → aucune erreur la seconde. `TestConflicts` : même ligne modifiée sur `main` distant et sur la branche → vrai ; fichiers différents → faux. `TestSquashMerge` : `main` distant gagne un seul commit portant le message, contenant les changements de la branche ; aucun worktree temporaire ne reste (`git worktree list`). `TestRemoveWorktreeTwice` : second appel sans erreur.
- [ ] **Step 2:** `go test ./internal/gitops/` → FAIL.
- [ ] **Step 3:** Implémenter.
- [ ] **Step 4:** `go test ./internal/gitops/` → PASS.
- [ ] **Step 5:** Commit `feat: diff du ticket, push et fusion locale`.

### Task 5: Contrôle des deux interdits

**Files:**
- Create: `internal/guard/guard.go`, `internal/guard/guard_test.go`
- Modify: `internal/workflow/workflow.go`, `internal/engine/execute.go`, `internal/engine/prompt.go`, `internal/engine/actions.go`, `internal/agents/defs/relecteur.md`
- Test: `internal/workflow/workflow_test.go`, `internal/engine/engine_test.go`, `internal/engine/actions_test.go`, `internal/engine/prompt_test.go`

**Interfaces:**
- Consumes: `gitops.ChangedFiles`, `gitops.DiffHash` (tâche 4) ; `Ticket.CIPending`, `CIApproved` (tâche 2).
- Produces:
  - `func guard.CIFiles(changes []gitops.Change) []string` : chemins (anciens et nouveaux) sous `.github/workflows/`, `.github/actions/`, `.circleci/`, ou nommés `.gitlab-ci.yml`, `.travis.yml`, `Jenkinsfile`, `azure-pipelines.yml`, `bitbucket-pipelines.yml`. Triés, sans doublon.
  - `func guard.TouchedTests(changes []gitops.Change) []string` : chemins de tests **existants** modifiés (`M`, `T`), supprimés (`D`) ou renommés (`R`, ancien chemin). Est un test : nom en `_test.go`, `test_*.py`, `*_test.py`, `*.test.{js,jsx,ts,tsx,mjs}`, `*.spec.{js,jsx,ts,tsx,mjs}`, `*Test.java`, `*Test.kt`, `*_spec.rb`, ou un dossier du chemin nommé `test`, `tests`, `__tests__`, `spec`. Un ajout (`A`) n'en est jamais un.
  - `workflow.StopForCIFiles(t, hash, files string) store.Ticket` : `State = "cifiles"`, `CIPending = hash`, `Error = "Fichiers de CI modifiés : " + files`. `workflow.AllowCIFiles(t) (store.Ticket, error)` : seulement en `cifiles` ; `CIApproved = CIPending`, `State = "idle"`, `Error = ""`. `workflow.SendBack` est accepté aussi en état `cifiles` (toute étape) avec `FeedbackFrom = "cifiles"`, sans toucher `Returns`.
  - `func (e *Engine) AllowCIFiles(ticketID int64) error`.
  - Moteur : après un passage réussi du Développeur, `e.ciCheck(ctx, p, t) (hash, files string, err error)` ; si des fichiers de CI sont touchés et que `hash != t.CIApproved`, le ticket s'arrête en `cifiles` au lieu d'aller au Relecteur, **même en autonome**. Ensuite il va au Relecteur.
  - `Brief.TouchedTests []string` et `Brief.FixBase string` ; `BuildPrompt` ajoute pour le Relecteur « # Tests existants modifiés ou supprimés — justifie chacun par la spec » suivi de la liste.
  - Après un Relecteur `done`, chaque chemin de `TouchedTests` doit apparaître dans sa partie ; sinon le résultat est invalide : `ErrBadOutcome` « la revue ne justifie pas la modification de : <chemins> » (relance une fois, puis arrêt, comme tout résultat invalide).
  - `relecteur.md` : la consigne dit de citer chaque chemin listé avec sa justification, et qu'un cas sans justification est une remarque bloquante.

- [ ] **Step 1: Tests qui échouent** —
  - `TestCIFiles` : `.github/workflows/ci.yml` (M), `ci/.gitlab-ci.yml` (A), `Jenkinsfile` (D), renommage `.circleci/config.yml` → `build/config.yml` → les quatre chemins concernés ; `src/workflows.go` et `.github/CODEOWNERS` → rien.
  - `TestTouchedTests` : `a_test.go` (M), `tests/x.py` (D), `web/b.spec.ts` renommé en `web/c.spec.ts`, `src/test_util.py` (A), `src/main.go` (M) → `a_test.go`, `tests/x.py`, `web/b.spec.ts` seulement.
  - `TestCIFilesGate` (workflow) : `StopForCIFiles` puis `AllowCIFiles` → `idle`, `CIApproved` égal à l'empreinte ; `AllowCIFiles` hors `cifiles` → `ErrNotWaiting` ; `SendBack` en `cifiles` → Développeur, `FeedbackFrom = "cifiles"`, `Returns` inchangé.
  - `TestDeveloperTouchingCIStops` (moteur, faux CLI qui modifie et commite `.github/workflows/ci.yml` dans le worktree pendant l'exécution du Développeur, projet autonome) : le ticket s'arrête en `cifiles`, le Relecteur n'est pas lancé ; `AllowCIFiles` → le Relecteur est lancé ; un nouveau passage du Développeur qui rechange ce fichier arrête de nouveau ; un passage qui ne le rechange pas n'arrête pas.
  - `TestReviewerGetsTouchedTests` : le Développeur modifie un test existant → la consigne du Relecteur liste son chemin ; une revue qui ne le cite pas → l'exécution est en échec avec « ne justifie pas », relancée une fois ; une revue qui le cite → acceptée.
- [ ] **Step 2:** `go test ./internal/...` → FAIL.
- [ ] **Step 3:** Implémenter. Le faux CLI du banc de test du moteur reçoit une fonction optionnelle exécutée dans `Spec.WorkDir` avant de rendre son résultat.
- [ ] **Step 4:** `go test ./internal/...` → PASS.
- [ ] **Step 5:** Commit `feat: contrôle des fichiers de CI et des tests modifiés`.

### Task 6: forge — PR et CI, par `gh` ou en local

**Files:**
- Create: `internal/forge/forge.go`, `github.go`, `local.go`, `forge_test.go`, `cmd/fakegh/main.go`

**Interfaces:**
- Consumes: `gitops.Conflicts`, `gitops.SquashMerge`, `gitops.Push` (tâche 4).
- Produces:
  ```go
  type PR struct { Number int; URL string }
  type Check struct { Name, Bucket, Link string } // Bucket : pass, fail, pending, skipping, cancel
  type Status struct {
      State     string // OPEN, MERGED, CLOSED
      Mergeable string // MERGEABLE, CONFLICTING, UNKNOWN
      HeadSHA   string
      Checks    []Check
  }
  type Forge interface {
      // OpenPR ouvre la PR de branch vers base, ou rend celle déjà ouverte pour cette branche.
      OpenPR(ctx context.Context, repoDir, branch, base, title, body string) (PR, error)
      Status(ctx context.Context, repoDir string, pr PR, branch, base string) (Status, error)
      // FailedLogs rend la fin des journaux des contrôles en échec : 200 lignes et 20 000 caractères au plus.
      FailedLogs(ctx context.Context, repoDir string, checks []Check) (string, error)
      Merge(ctx context.Context, repoDir string, pr PR, branch, base, method, headSHA, title string) error
      Close(ctx context.Context, repoDir string, pr PR) error
  }
  func For(remoteURL, ghBin string) Forge // Local si remoteURL est un chemin absolu ou commence par file://, GitHub sinon
  ```
  - `GitHub{Bin string}` : `gh pr list --head <branch> --state open --json number,url` puis `gh pr create --head <branch> --base <base> --title … --body-file -` ; `gh pr view <n> --json state,mergeable,headRefOid` ; `gh pr checks <n> --json name,bucket,link` (sortie JSON lue quel que soit le code de sortie ; « no checks reported » → aucun contrôle) ; journaux : identifiant d'exécution tiré du lien `…/actions/runs/<id>/…`, `gh run view <id> --log-failed`, chaque exécution une seule fois ; `gh pr merge <n> --squash|--merge|--rebase --match-head-commit <sha>` ; `gh pr close <n>`. Commandes lancées dans `repoDir`, environnement avec `GH_PROMPT_DISABLED=1` et `NO_COLOR=1`, délai 2 minutes, groupe de processus tué au dépassement. Une erreur porte la sortie d'erreur de `gh`.
  - `Local{}` : `OpenPR` → `PR{}` ; `Status` → `OPEN`, `Mergeable` par `gitops.Conflicts`, `HeadSHA` de la branche, aucun contrôle ; `Merge` → `gitops.SquashMerge` (la méthode est ignorée), `Close` → rien.
  - `cmd/fakegh` : écrit ses arguments, son dossier courant et son entrée standard dans `FAKEGH_RECORD_DIR/<n>.json` ; rejoue `FAKEGH_DIR/<sous-commande>-<sous-sous-commande>[.<n>].out` (par exemple `pr-checks.2.out`) sur la sortie standard, avec le code de `….code` s'il existe et le texte de `….err` sur la sortie d'erreur.

- [ ] **Step 1: Tests qui échouent** (faux `gh` compilé par le test) —
  - `TestOpenPRReusesExisting` : `pr list` rend une PR → aucun `pr create` ; liste vide → `pr create` avec `--head`, `--base`, le titre, et le corps reçu sur l'entrée standard ; numéro et adresse lus.
  - `TestStatusReadsChecks` : `pr view` et `pr checks` rejoués → `Status` attendu ; `pr checks` qui sort en code 8 (en attente) avec son JSON → contrôles lus, pas d'erreur ; « no checks reported » en code 1 → aucun contrôle, pas d'erreur ; `pr view` en échec → erreur contenant la sortie d'erreur de `gh`.
  - `TestFailedLogs` : deux contrôles en échec du même run et un d'un autre run → deux appels `run view --log-failed` ; sortie de 500 lignes → 200 dernières gardées.
  - `TestMergeMatchesHead` : arguments `pr merge 7 --squash --match-head-commit abc` ; méthode `rebase` → `--rebase`.
  - `TestGhTimeout` : faux `gh` qui dort → erreur « délai » après le délai réglé pour le test, sans processus restant.
  - `TestForChoosesLocal` : `/tmp/x.git`, `file:///tmp/x.git` → `Local` ; `git@github.com:a/b.git`, `https://github.com/a/b` → `GitHub`.
  - `TestLocalForge` (dépôt nu) : `Status` sans conflit → `MERGEABLE`, aucun contrôle ; avec conflit → `CONFLICTING` ; `Merge` → `main` distant contient le squash.
- [ ] **Step 2:** `go test ./internal/forge/` → FAIL.
- [ ] **Step 3:** Implémenter.
- [ ] **Step 4:** `go test ./internal/forge/` → PASS.
- [ ] **Step 5:** Commit `feat: ouverture de PR, lecture de la CI et fusion`.

### Task 7: Règles de l'intégration (pur)

**Files:**
- Create: `internal/workflow/integration.go`, `internal/workflow/integration_test.go`
- Modify: `internal/workflow/workflow.go` (`Done`, `Retry`)

**Interfaces:**
- Consumes: `forge.Status`, `forge.Check` (tâche 6).
- Produces:
  ```go
  const (
      NoCIGrace     = 3 * time.Minute
      CIPoll        = 30 * time.Second
      MaxCIFailures = 3
  )
  type Decision int // Wait, Merge, MergeNoCI, Red, Conflict, MergedOutside, ClosedOutside
  func Decide(s forge.Status, sinceOpen time.Duration) Decision
  func CISignature(checks []forge.Check) string // noms des contrôles en échec ou annulés, triés, joints par ", "
  func OpenedPR(t store.Ticket, pr forge.PR, now int64) store.Ticket   // PRNumber, PRURL, CISince = now, State = "ci"
  func CIRed(t store.Ticket, logs, signature, head string) store.Ticket
  func Conflict(t store.Ticket, base, head string) store.Ticket
  func Merged(t store.Ticket) store.Ticket                             // Step "termine", State "idle", Agent "", Branch ""
  func ClosedOutside(t store.Ticket) store.Ticket                      // State "failed", Error « La PR #n a été fermée hors de Newton. »
  func NoCommit(t store.Ticket, base string) store.Ticket              // State "failed", Error « Le ticket n'a produit aucun commit par rapport à <base>. »
  ```
  - `Decide`, dans l'ordre : `MERGED` → `MergedOutside` ; `CLOSED` → `ClosedOutside` ; `CONFLICTING` → `Conflict` ; un contrôle `fail` ou `cancel` → `Red` ; un contrôle `pending` ou `Mergeable == "UNKNOWN"` → `Wait` ; aucun contrôle : `sinceOpen < NoCIGrace` → `Wait`, sinon `MergeNoCI` ; sinon `Merge`.
  - `CIRed` : vers le Développeur, `CIFix = true`, `FixBase = head`, `Feedback = logs`, `FeedbackFrom = "ci"`, `PR` gardée. Même signature que `CISignature` précédente → `CIFailures++`, sinon `CIFailures = 1`. À `MaxCIFailures` : `State = "failed"`, `Error` « La CI a échoué 3 fois de suite sur la même erreur (<signature>). ». `Returns` inchangé.
  - `Conflict` : vers le Développeur, `CIFix = true`, `FixBase = head`, `FeedbackFrom = "conflit"`, `Feedback` : « La branche est en conflit avec origin/<base>. Intègre origin/<base> dans la branche du ticket (fusion ou rebase), résous les conflits, vérifie que les tests passent et commite. ». Ne compte ni dans `Returns` ni dans `CIFailures`.
  - `Done` : un Relecteur `ok` avec `CIFix` → étape `integration`, `idle`, `CIFix = false`, `FixBase = ""`, sans Testeur ni point d'arrêt.
  - `Retry` remet aussi `CIFailures` et `CISignature` à zéro.

- [ ] **Step 1: Tests qui échouent** — `TestDecide` (table) : chaque cas de la règle ci-dessus, dont `MERGED` avec un contrôle en échec → `MergedOutside`, conflit avec contrôles verts → `Conflict`, `skipping` seul → `Merge`, aucun contrôle à 2 min 59 → `Wait` et à 3 min → `MergeNoCI`. `TestCIRedCountsSameError` : même signature trois fois → arrêté au troisième avec le message ; signatures alternées → jamais arrêté ; `Returns` jamais modifié ; `Retry` remet le compteur à zéro. `TestConflict`. `TestFixGoesBackToIntegration` : ticket en `CIFix` → Développeur `Done` → Relecteur ; Relecteur `ok` → `integration` sans Testeur, `CIFix` faux ; Relecteur `retour` → Développeur, `Returns` incrémenté comme d'habitude. `TestMerged`, `TestClosedOutside`, `TestNoCommit`, `TestOpenedPR`.
- [ ] **Step 2:** `go test ./internal/workflow/` → FAIL.
- [ ] **Step 3:** Implémenter.
- [ ] **Step 4:** `go test ./internal/workflow/` → PASS.
- [ ] **Step 5:** Commit `feat: règles de l'intégration`.

### Task 8: Moteur — intégration, suivi de la CI, annulation et nettoyage

**Files:**
- Create: `internal/engine/integrate.go`, `internal/engine/integrate_test.go`
- Modify: `internal/engine/engine.go`, `actions.go`, `execute.go`, `harness_test.go`, `cmd/newton/main.go`, `internal/config/config.go`, `cmd/fakeclaude/main.go`
- Test: `cmd/newton/main_test.go`, `internal/config/config_test.go`

**Interfaces:**
- Consumes: tout ce qui précède.
- Produces:
  - `engine.Deps.Forge func(remoteURL string) forge.Forge` (nil → `forge.For(remoteURL, "gh")`). `config.Config.GhBin` lu de `NEWTON_GH_BIN` (défaut `gh`), passé par `main.go`.
  - Dans `Tick`, avant le choix des agents :
    - tickets `integration` / `idle` non en pause : pris (`Claim(id, "idle")`) et confiés à `e.integrate(ctx, id)` dans une goroutine suivie. Ces tickets ne comptent pas dans les agents en cours (le décompte de `running` exclut l'étape `integration`).
    - tickets `integration` / `ci` non en pause, lus il y a plus de `workflow.CIPoll` (horloge du moteur, mémoire seulement), sans lecture déjà en cours : `e.poll(ctx, id)` dans une goroutine suivie. Une lecture qui ne change rien n'écrit rien en base.
    - tickets annulés avec une branche (`ArchivedWithBranch`), au plus une tentative toutes les 10 minutes chacun : `e.cleanup(ctx, t)`.
  - `integrate` : `Fetch`, contrôle des fichiers de CI (`ciCheck`, arrêt en `cifiles` comme après le Développeur), `Ahead == 0` → `NoCommit`, `Push`, `OpenPR` (titre `#<id> <titre>`, corps : la spec du ticket, puis « Ticket Newton #<id> »), puis `OpenedPR`. Toute erreur → `workflow.Failed` (une relance, puis arrêt).
  - `poll` : `Status` puis `Decide`. `Merge` / `MergeNoCI` : `Claim(id, "ci")`, `Merge` avec `HeadSHA` lu, puis `SetNoCI(projet, décision == MergeNoCI)`, `cleanup`, `Merged`. `Red` : `FailedLogs` (en cas d'échec de lecture : « Journaux indisponibles : <erreur> ») puis `CIRed`. `Conflict` : `Conflict`. `MergedOutside` : `cleanup` puis `Merged`. `ClosedOutside` : `ClosedOutside`. Erreur de `Status` : journalisée, nouvel essai au tour suivant ; 10 erreurs de suite → `workflow.Failed` avec la dernière.
  - `cleanup(ctx, t) error` : si `PRNumber != 0` et PR encore ouverte → `Close` ; `DeleteRemoteBranch` ; `removeWorkspace` ; puis `Branch = ""`. Idempotent. Chaque étape ratée est journalisée et arrête la suite.
  - `Cancel` appelle `cleanup` au lieu de `removeWorkspace` ; en cas d'échec il rend toujours son message actuel, et la boucle retentera.
  - Moteur : une écriture dans un ticket entre-temps annulé est ignorée (garde `Archived` dans chaque mise à jour de l'intégration).
  - `fakeclaude` : si `FAKECLAUDE_SCRIPT_DIR` contient `<agent>.<n>.sh` ou `<agent>.sh`, il le lance par `sh` dans son dossier courant avant d'écrire sa sortie.

- [ ] **Step 1: Tests qui échouent** (faux CLI du banc + faux `Forge` en mémoire qui enregistre ses appels et rend des `Status` programmés) —
  - `TestIntegrationGreenMerges` : ticket autonome, Développeur qui commite un fichier → PR ouverte avec le bon titre ; contrôles `pending` puis `pass` (horloge avancée de 30 s entre deux passages) → `Merge` avec la méthode du projet et le `HeadSHA` lu ; ticket `termine`, `Branch` vide, worktree et branche locale supprimés, branche distante supprimée ; le projet n'est pas « sans CI ».
  - `TestIntegrationDoesNotUseAgentSlots` : deux tickets en `ci` et deux tickets prêts pour un agent → deux agents lancés.
  - `TestPollingIsThrottled` : trois passages en moins de 30 s → une seule lecture d'état ; aucune écriture en base pendant l'attente (compteur `Changes` inchangé).
  - `TestRedCIGoesBackThenReturns` : contrôle `fail` → Développeur relancé avec les journaux dans sa consigne ; Relecteur relancé avec « git diff <sha>..HEAD » dans sa consigne ; Testeur **pas** relancé ; nouvelle poussée sur la même PR (aucun second `OpenPR` qui crée) ; puis `pass` → fusion. `Returns` reste à 0.
  - `TestRedCIThreeTimesStops`.
  - `TestConflictGoesBack`.
  - `TestNoChecksMergesAfterGrace` : aucun contrôle → attente avant 3 min, fusion après, projet marqué « sans CI » ; une PR suivante avec contrôles enlève la marque.
  - `TestNoCommitStops` : Développeur qui ne commite rien → arrêté avec « aucun commit », aucune PR.
  - `TestPausedDuringCIDoesNotMerge` : contrôles verts mais ticket en pause → pas de fusion ; reprise → fusion.
  - `TestMergedOutside`, `TestClosedOutsideThenRetry` : fermée hors de Newton → arrêté ; « Relancer » → nouvelle PR.
  - `TestRestartDuringIntegration` (Review Focus 1) : moteur neuf sur la même base pendant `ci` → poursuit sans rouvrir de PR ; ticket laissé `running` à l'intégration puis `Recover` → repart, `OpenPR` rend la PR existante ; PR déjà `MERGED` → `termine`.
  - `TestForgeErrorsStop` (Review Focus 4) : `OpenPR` en échec deux fois → arrêté avec le message, jamais « en cours » ; `Status` en échec 10 fois de suite → arrêté.
  - `TestCancelClosesPR` : annulation en `ci` → `Close` appelé, branche distante supprimée, worktree supprimé, `Branch` vide. `TestCancelCleanupRetried` : `Close` en échec → `Cancel` rend une erreur, `Branch` gardée ; 10 minutes plus tard (horloge du banc) le passage suivant retente et réussit.
  - `TestE2EToTermine` (dans `cmd/newton`, vrai exécutable `fakeclaude`, dépôt distant local) : script du Développeur qui commite un fichier ; projet autonome ; le ticket atteint « Terminé » et `main` du dépôt distant contient le fichier dans un seul commit `#1 …`.
- [ ] **Step 2:** `go test ./internal/engine/ ./cmd/...` → FAIL.
- [ ] **Step 3:** Implémenter.
- [ ] **Step 4:** `go test -race ./...` → PASS.
- [ ] **Step 5:** Commit `feat: intégration des tickets jusqu'à la fusion`.

### Task 9: Interface — intégration, point d'arrêt CI, « sans CI », méthode de fusion

**Files:**
- Modify: `internal/web/pending.go`, `format.go`, `projects.go`, `sheet.go`, `inbox.go`, `handlers.go`, `server.go`, `templates/actions.html`, `templates/ticket.html`, `templates/kanban.html`, `templates/projets.html`, `static/newton.css`
- Test: `internal/web/inbox_test.go`, `projects_test.go`, `sheet_test.go`, `details_test.go`

**Interfaces:**
- Consumes: `Engine.AllowCIFiles`, `Store.SetMergeMethod`, champs des tâches 2 et 7.
- Produces:
  - Interface `web.Engine` : `AllowCIFiles(ticketID int64) error`, `SetMergeMethod(projectID int64, method string) error` (moteur : enregistre puis réveille la boucle).
  - `pendingKind` : `cifiles` → libellé « Fichiers de CI modifiés ». Bloc `action-cifiles` : le message (liste des fichiers, texte échappé), une phrase « Un agent a modifié la configuration de la CI. Vérifie le diff avant d'autoriser. », « Autoriser ces changements » (`POST /tickets/{id}/autoriser-ci`) et « Renvoyer au développement » avec commentaire (`POST /tickets/{id}/renvoyer`).
  - `cardState` et `ticketStatus` : intégration `idle` → « → intégration » ; `running` à l'intégration → « ● intégration » ; `ci` → « ⏳ CI en cours » ; `cifiles` → « ⏸ fichiers de CI » ; `termine` → « ✓ fusionné ».
  - Fiche : « PR #n » en lien quand `PRURL` commence par `https://`, en texte sinon ; « intégration locale » pour un dépôt local.
  - Projets et Kanban : marque « sans CI » (classe `warn`, titre « Les tickets de ce projet sont fusionnés sans contrôle de CI. ») quand `NoCI`.
  - Kanban : choix « Fusion : squash / merge / rebase » (`POST /projets/{id}/fusion`, champ `methode`), valeur invalide → 422 sur le Kanban avec le message.

- [ ] **Step 1: Tests qui échouent** — `TestInboxCIFilesGate` : libellé, liste des fichiers échappée (`<script>` dans un nom n'est pas interprété), les deux boutons ; `POST /tickets/{id}/autoriser-ci` → appel du moteur et redirection ; hors `cifiles` → 422 « n'est pas en attente ». `TestCardStatesIntegration` : chaque état ci-dessus sur la carte et dans la fiche. `TestSheetPRLink` : `https://github.com/a/b/pull/3` → lien ; `javascript:x` → texte seul. `TestNoCIBadge` : sur la ligne du projet et sur le Kanban. `TestMergeMethodForm` : `rebase` → enregistré, redirection ; `fusion` → 422. `TestDetailsHaveStableIds` couvre le nouveau bloc.
- [ ] **Step 2:** `go test ./internal/web/` → FAIL.
- [ ] **Step 3:** Implémenter.
- [ ] **Step 4:** `go test -race ./...` → PASS ; `make lint` propre.
- [ ] **Step 5:** Commit `feat: intégration visible dans l'interface`.

### Task 10: Vérification réelle et documentation

**Files:**
- Modify: `README.md`

- [ ] **Step 1: Interface, sans token** — Newton construit et lancé sur un dossier de données d'essai et un autre port que 7777, avec `fakeclaude` et un dépôt distant local. Captures (Chrome sans affichage, clair et sombre) : carte et fiche à chaque état de l'intégration, point d'arrêt « Fichiers de CI modifiés », marque « sans CI », choix de la méthode de fusion. Regarder chaque capture, corriger.
- [ ] **Step 2: Dépôt GitHub de démonstration** — **demander l'accord de l'utilisateur avant de le créer.** Proposition : `Totox64/newton-demo`, privé, un petit programme Go avec un test et une CI GitHub Actions qui lance `go test`.
- [ ] **Step 3: Intégration réelle, faux agents** (aucun token) — sur ce dépôt, avec `fakeclaude` dont les scripts du Développeur commitent : (a) CI verte → PR ouverte, fusionnée en squash, branche supprimée ; (b) CI rouge (test cassé) → retour au Développeur avec les journaux, correctif, Relecteur, CI verte, fusion ; (c) conflit provoqué en poussant sur `main` pendant la CI → retour au Développeur ; (d) annulation pendant la CI → PR fermée, branche distante supprimée ; (e) modification de `.github/workflows/ci.yml` → point d'arrêt même en autonome ; (f) dépôt sans workflow → fusion directe et marque « sans CI » (branche de démonstration sans `.github/`, ou second dépôt si l'utilisateur l'accepte).
- [ ] **Step 4: Agents réels** — un ticket feature simple, en mode autonome, avec le vrai token lu par `$(tr -d '[:space:]' < ~/.config/newton-essai/token)` et saisi dans les réglages de l'instance d'essai (jamais affiché) : il va de la spécification à « Terminé » avec une vraie PR et une vraie CI. Noter tokens et coût.
- [ ] **Step 5:** README : état « socle 4a », étape « Intégration » dans le tableau, point d'arrêt « Fichiers de CI modifiés », tests modifiés, projet sans CI, méthode de fusion, `NEWTON_GH_BIN`, prérequis `gh` connecté, `make check`.
- [ ] **Step 6:** Arrêter l'instance d'essai, supprimer ses données. Supprimer le dépôt de démonstration, ou dire à l'utilisateur qu'il reste.
- [ ] **Step 7:** Commit `docs: intégration du socle 4a`.
