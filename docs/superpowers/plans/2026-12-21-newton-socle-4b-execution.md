# Newton — Socle 4b : exécution encadrée — Plan d'implémentation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Les agents travaillent dans un cadre que Newton maîtrise : une fiche de lancement écrite par l'Éclaireur, une plage de ports par ticket, rien qui survive à une exécution, un Docker à part, un bac à sable qui protège Newton et l'utilisateur, une instance de test pour la recette des tickets Newton, et un avis quand une nouvelle version est sur `main`.

**Architecture:** L'Éclaireur est un agent rattaché à un projet, pas à un ticket : la table des exécutions accepte désormais une exécution sans ticket. Chaque exécution reçoit un marqueur d'environnement (`NEWTON_RUN`) qui permet d'arrêter à coup sûr tout ce qu'elle a lancé, et un proxy Docker propre (paquet `internal/dockerproxy`) qui relaie vers le Docker réservé et note les conteneurs créés pour les supprimer à la fin. Le bac à sable est celui de Claude Code, réglé par un fichier de réglages que Newton génère. L'instance de test est un mode de démarrage de Newton (`serve --test`) qui joue un scénario par défaut avec le faux CLI.

**Tech Stack:** Go 1.27, SQLite, `net/http/httputil` (proxy Docker), Docker 29 sans droits administrateur (`dockerd-rootless.sh`, rootlesskit 3.4, slirp4netns), systemd utilisateur, git. Aucune nouvelle dépendance Go.

**Spec:** `docs/superpowers/specs/2026-12-20-newton-design.md` (sections 7 « Fiche de lancement », 10 « Docker réservé aux agents », 14 « Mise à jour » pour l'instance de test, 15 « Ce que l'étape 1 doit contenir », 16 pour le bac à sable).

## Place dans l'étape 1

| Plan | Contenu | État |
|---|---|---|
| 1/4, 2/4, 3/4, 4a | Squelette, workflow, interface, intégration | Fusionnés (PR 1 à 4) |
| 4b Exécution encadrée | Ce document | À faire |

Hors de ce plan : le rattachement du Docker réservé au plafond dur (étape 3), la mise à jour automatique avec retour arrière (étape 5), les défauts mineurs du 4a (ticket #1 du projet « newton », traité par Newton lui-même).

## Global Constraints

- Toutes les contraintes des plans précédents restent valables (Fable réservé à l'Analyste, écoute sur 127.0.0.1, aucun texte d'agent inséré tel quel, token jamais affiché ni journalisé, TDD, un commit par tâche, textes en français).
- Éclaireur : modèle `haiku`, outils `Read,Glob,Grep,Bash`.
- Plage de ports d'un ticket : 10 ports consécutifs, de 20000 à 29999, base multiple de 10.
- Variables données à chaque agent en plus de `NEWTON_AGENT` et `NEWTON_TICKET` : `NEWTON_RUN=<id d'exécution>`, `NEWTON_PORTS=<début>-<fin>` (exécutions de ticket), `DOCKER_HOST=unix://<socket du proxy de l'exécution>`, `DOCKER_CONFIG=<données>/docker-config`.
- Socket du Docker réservé : `$XDG_RUNTIME_DIR/newton-docker.sock` (réglable par `NEWTON_DOCKER_SOCK`). Données : `~/.local/share/newton-docker`. Service : `newton-docker.service` (systemd utilisateur). Le contexte `docker` de l'utilisateur n'est jamais modifié.
- Instance de test : `newton serve --test`, adresse par défaut `127.0.0.1:7778`, dossier de données temporaire supprimé à l'arrêt, faux CLI `bin/fakeclaude`, dépôts distants locaux seulement.
- Avis de mise à jour : lecture toutes les 15 minutes, sans jamais modifier le dépôt source (`git ls-remote`, `git cat-file`, `git merge-base --is-ancestor` seulement).
- L'installation du Docker réservé touche la machine : elle n'est faite qu'avec l'accord de l'utilisateur (tâche 10).

## Choix de ce plan (à valider)

1. **L'Éclaireur ne pose pas de question** : il n'a pas de ticket où attendre une réponse. Ce qui manque (secret, accès externe) va dans une rubrique « À demander » de la fiche. C'est le Testeur qui pose la question dans son ticket, et qui écrit la réponse dans la fiche corrigée.
2. **Fiche de lancement** : écrite à l'ajout du projet (et pour les projets existants qui n'en ont pas), visible et refaisable depuis le Kanban. Donnée au Développeur et au Testeur. Le Testeur rend une fiche corrigée complète quand elle ne marche plus.
3. **Ports** : 10 ports par ticket, attribués au premier lancement d'agent et gardés jusqu'à la fin du ticket ; une plage n'est donnée que si ses 10 ports sont libres sur la machine.
4. **Tout arrêter à la fin d'une exécution** : le groupe de processus de l'agent, puis tout processus qui porte son marqueur `NEWTON_RUN` (un serveur détaché, Chrome), puis les conteneurs et réseaux créés par son proxy Docker.
5. **Docker réservé** : service utilisateur dédié écrit par un script versionné (`scripts/docker-agents.sh`), pas l'outil d'installation de Docker, qui change le contexte par défaut de l'utilisateur. Seul prérequis système : `sudo apt install uidmap slirp4netns`, lancé par l'utilisateur.
6. **Bac à sable de Claude Code écarté** (tâche 8) : il casserait le travail des agents sous Linux sans être une frontière de sécurité. À la place : règles qui interdisent aux outils de fichiers la base et les abonnements de Newton, et une étape d'isolement à part, à décider.
7. **Instance de test** : `newton serve --test` joue un scénario par défaut (tous les agents réussissent, le Développeur commite un fichier), affiche « Instance de test » dans la barre, refuse les dépôts GitHub et le dossier de données réel.
8. **Avis de mise à jour** : la construction (`make build`) inscrit dans l'exécutable le commit et le dossier source. Newton compare avec `main` du dépôt distant ; si `main` contient des commits absents de l'exécutable, la barre affiche « ⬆ nouvelle version » et les réglages donnent la commande.
9. `agents.CheckModel` est appelé à chaque lancement.

## Review Focus

1. **Processus qui échappent** : un serveur lancé en arrière-plan avec `setsid` ou `nohup`, un Chrome sans affichage, un conteneur `docker run -d` — tous arrêtés à la fin de l'exécution, y compris quand elle échoue ou dépasse son délai ; aucun processus de l'utilisateur ni de Newton n'est touché. Tâches 1 et 5.
2. **Docker réservé absent ou arrêté** : un agent qui lance `docker` reçoit une erreur claire et ne retombe jamais sur le Docker de l'utilisateur ; Newton continue sans lui et le signale dans les réglages. Tâche 5.
3. **Plage de ports occupée** par un programme de l'utilisateur, ou par un autre ticket : jamais donnée ; deux tickets n'ont jamais la même plage. Tâche 3.
4. **Instance de test lancée par erreur sur les vraies données** ou avec un dépôt GitHub : refus au démarrage ou à l'ajout du projet ; rien n'est poussé. Tâche 7.
5. **Dépôt source introuvable, sans réseau, ou construit depuis une branche** : pas d'avis faux, pas d'erreur visible ; un avis seulement si `main` contient des commits absents de l'exécutable. Tâche 9.

---

## Structure des fichiers

| Fichier | Responsabilité |
|---|---|
| `internal/store/migrations/004_execution.sql`, `migrate.go`, `runs.go`, `projects.go`, `tickets.go` | Exécutions sans ticket, fiche de lancement, plage de ports |
| `internal/runner/marked.go`, `run.go` | Marqueur d'exécution, arrêt de tout ce qu'elle a lancé |
| `internal/engine/ports.go` | Attribution des plages de ports |
| `internal/agents/defs/eclaireur.md`, `internal/engine/scout.go` | Éclaireur et fiche de lancement |
| `internal/dockerproxy/proxy.go` | Proxy Docker par exécution |
| `scripts/docker-agents.sh` | Installation du Docker réservé |
| `internal/engine/settings.go`, `internal/runner/command.go` | Règles interdisant aux outils de fichiers les données de Newton |
| `internal/testmode/*`, `cmd/newton/main.go`, `internal/config/config.go` | Instance de test |
| `internal/update/update.go` | Avis de mise à jour |
| `internal/web/*` | Fiche de lancement, état du Docker réservé, bandeau de test, avis de mise à jour |

---

### Task 1: Rien ne survit à une exécution ; modèle vérifié au lancement

**Files:**
- Create: `internal/runner/marked.go`, `internal/runner/marked_test.go`
- Modify: `internal/runner/run.go`, `internal/runner/command.go`, `internal/engine/execute.go`, `internal/engine/engine.go`
- Test: `internal/runner/run_test.go`, `internal/engine/engine_test.go`

**Interfaces:**
- Produces:
  - `runner.Spec.Mark string` : valeur du marqueur ; `Command` ajoute `NEWTON_RUN=<Mark>` à l'environnement quand il n'est pas vide.
  - `func runner.KillMarked(mark string) (int, error)` : arrête (SIGKILL) tout processus de l'utilisateur dont l'environnement contient `NEWTON_RUN=<mark>` exactement, sauf Newton lui-même ; rend le nombre arrêté. Sans `/proc`, ne fait rien.
  - `runner.Run` : après la fin du CLI, quelle qu'en soit l'issue, tue son groupe de processus puis appelle `KillMarked(spec.Mark)` si `Mark` n'est pas vide.
  - Moteur : `Mark` = identifiant de l'exécution en base ; `agents.CheckModel(agent, model)` avant le lancement, un refus fait échouer l'exécution avec son message (sans relance utile : `workflow.Failed` s'applique).
- [ ] **Step 1: Tests qui échouent** — `TestRunKillsBackgroundChildren` (faux CLI qui lance `sleep 300 &` puis rend son résultat) : après `Run`, le `sleep` n'existe plus. `TestRunKillsDetachedMarked` : faux CLI qui lance `setsid sleep 300 &` : arrêté aussi, grâce au marqueur. `TestKillMarkedSparesOthers` : un `sleep` lancé par le test avec `NEWTON_RUN=12` survit à `KillMarked("1")` et à `KillMarked("123")`, meurt avec `KillMarked("12")`. `TestRunKillsOnTimeout` : même chose quand l'exécution dépasse son délai. `TestCheckModelAtLaunch` (moteur) : un modèle `fable` forcé pour le Développeur → exécution en échec « réservé à l'Analyste », CLI jamais lancé.
- [ ] **Step 2:** `go test ./internal/runner/ ./internal/engine/` → FAIL.
- [ ] **Step 3:** Implémenter. Le faux CLI reçoit une variable `FAKECLAUDE_SHELL` (commande lancée par `sh -c` avant la sortie, sans attendre ses enfants) pour ces tests.
- [ ] **Step 4:** `go test -race ./internal/runner/ ./internal/engine/` → PASS.
- [ ] **Step 5:** Commit `feat: rien ne survit à une exécution d'agent`.

### Task 2: Base — exécutions sans ticket, fiche de lancement, ports

**Files:**
- Create: `internal/store/migrations/004_execution.sql`
- Modify: `internal/store/migrate.go`, `runs.go`, `projects.go`, `tickets.go`
- Test: `internal/store/migrate_test.go`, `internal/store/store_test.go`

**Interfaces:**
- Produces:
  - Migration 004 : table `runs` reconstruite avec `ticket_id` facultatif et une colonne `project_id` (remplie depuis le ticket pour les exécutions existantes) ; `projects` : `launch_sheet TEXT`, `launch_state TEXT` (`""` à faire, `running`, `done`, `failed`), `launch_error TEXT`, `launch_updated_at TEXT` ; `tickets.port_base INTEGER` (0 = aucune).
  - `migrate` désactive les clés étrangères le temps d'une migration (`PRAGMA foreign_keys=OFF` hors transaction), vérifie `PRAGMA foreign_key_check` avant de valider, puis les réactive.
  - `Run.ProjectID int64` ; `Run.TicketID` vaut 0 pour une exécution de projet. `func (s *Store) StartProjectRun(projectID, subscriptionID int64, agent, model string) (Run, error)`. `StartRun` remplit aussi `project_id`.
  - `Project.LaunchSheet, LaunchState, LaunchError string`, `Project.LaunchUpdatedAt time.Time` ; `func (s *Store) SetLaunch(id int64, state, sheet, errMsg string) error` (met à jour la date quand `sheet` change) ; `func (s *Store) ClaimLaunch(id int64) (bool, error)` (`""` ou `failed` → `running`, une seule requête) ; `func (s *Store) ResetLaunch(id int64) error` (→ `""`, pour refaire la fiche).
  - `Ticket.PortBase int`, écrit par `UpdateTicket` ; `func (s *Store) PortsInUse() (map[int]bool, error)` : bases des tickets non annulés et pas terminés.
  - `store.InterruptRunning` remet aussi `launch_state = ''` pour les projets restés `running`.
- [ ] **Step 1: Tests qui échouent** — `TestMigration004KeepsRuns` : base en version 3 avec un ticket, une exécution et une question liée → version 4, l'exécution garde ses valeurs et a le bon `project_id`, la question reste liée, `foreign_key_check` vide. `TestProjectRun` : `StartProjectRun` puis `FinishRun` → relue avec `TicketID == 0`, `ProjectID` rempli ; `RunsByTicket` ne la rend pas. `TestLaunchSheet` : `ClaimLaunch` deux fois → vrai puis faux ; `SetLaunch(done)` ; `ResetLaunch` ; date mise à jour. `TestPortsInUse` : un ticket terminé ou annulé ne compte pas. `TestInterruptRunningResetsLaunch`.
- [ ] **Step 2:** `go test ./internal/store/` → FAIL.
- [ ] **Step 3:** Implémenter.
- [ ] **Step 4:** `go test ./internal/store/` → PASS.
- [ ] **Step 5:** Commit `feat: exécutions de projet, fiche de lancement et ports en base`.

### Task 3: Plage de ports par ticket

**Files:**
- Create: `internal/engine/ports.go`, `internal/engine/ports_test.go`
- Modify: `internal/engine/execute.go`, `internal/engine/prompt.go`

**Interfaces:**
- Consumes: `Ticket.PortBase`, `PortsInUse` (tâche 2).
- Produces:
  - `const PortFirst, PortLast, PortSpan = 20000, 29999, 10`.
  - `func (e *Engine) allocPorts(t store.Ticket) (int, error)` : la plus petite base libre, multiple de 10, absente de `PortsInUse`, dont les 10 ports s'ouvrent en écoute sur 127.0.0.1 (ouverts puis refermés aussitôt) ; erreur « aucune plage de ports libre » sinon. Sous le verrou du moteur : deux attributions simultanées ne rendent jamais la même base.
  - `execute` attribue la plage au premier lancement d'un agent sur un ticket qui n'en a pas, la garde sur le ticket, ajoute `NEWTON_PORTS=<base>-<base+9>` à l'environnement ; `BuildPrompt` ajoute « Ports réservés à ce ticket : <base> à <base+9>. N'en utilise pas d'autres. »
- [ ] **Step 1: Tests qui échouent** — `TestAllocPortsSkipsBusy` : un port de la première plage tenu par le test → la base suivante. `TestAllocPortsSkipsOtherTickets`. `TestAllocPortsConcurrent` : 20 attributions en parallèle → 20 bases distinctes. `TestAgentGetsPorts` (banc) : l'environnement et la consigne contiennent la plage ; une seconde exécution du même ticket garde la même.
- [ ] **Step 2:** `go test ./internal/engine/ -run Port` → FAIL.
- [ ] **Step 3:** Implémenter.
- [ ] **Step 4:** `go test -race ./internal/engine/` → PASS.
- [ ] **Step 5:** Commit `feat: plage de ports par ticket`.

### Task 4: Éclaireur et fiche de lancement

**Files:**
- Create: `internal/agents/defs/eclaireur.md`, `internal/engine/scout.go`, `internal/engine/scout_test.go`
- Modify: `internal/agents/agents.go` (schéma : champ `launch_sheet`), `internal/agents/defs/testeur.md`, `internal/agents/defs/developpeur.md`, `internal/engine/engine.go`, `execute.go`, `prompt.go`, `internal/workflow/workflow.go` (`Outcome.LaunchSheet`), `internal/web/projects.go`, `templates/kanban.html`, `server.go`
- Test: `internal/agents/agents_test.go`, `internal/engine/prompt_test.go`, `internal/web/projects_test.go`

**Interfaces:**
- Consumes: `StartProjectRun`, `ClaimLaunch`, `SetLaunch`, `ResetLaunch` (tâche 2), marqueur (tâche 1).
- Produces:
  - `eclaireur.md` : explorer le dépôt (README, Makefile, `package.json`, fichiers Docker, CI) et rendre une fiche en Markdown : `## Prérequis`, `## Démarrer`, `## Tester` (commandes exactes), `## Vérifier que ça tourne` (adresse, commande), `## À demander` (secrets ou accès manquants, « Rien » sinon). Utiliser les ports de `NEWTON_PORTS` s'ils sont donnés, sinon écrire les commandes avec un port paramétrable. Ne rien modifier dans le dépôt.
  - `func (e *Engine) scout(ctx, projectID int64)` : worktree détaché temporaire sur `origin/<principale>` (`worktrees/<projet>/eclaireur`, sous le verrou du clone, supprimé dans tous les cas), exécution `eclaireur` / `haiku` avec `StartProjectRun`, consigne : nom du projet, branche, demande de rédiger la fiche. `done` → `SetLaunch(done, section)` ; `question` → fiche « ## À demander\n\n<question> », état `done` ; échec → une relance (comme les tickets), puis `failed` avec l'erreur ; quota atteint → `""` (repart à la réinitialisation).
  - `Tick` lance les Éclaireurs dus (`ClaimLaunch` réussi) avant les tickets ; ils comptent dans la limite de 2 agents.
  - `Outcome.LaunchSheet` (champ `launch_sheet` du schéma, facultatif) : un Testeur qui le rend remplace la fiche du projet.
  - Consignes du Développeur et du Testeur : « # Fiche de lancement du projet » suivie de la fiche, ou « La fiche de lancement n'est pas encore écrite : trouve comment démarrer et tester le projet. »
  - `testeur.md` : partir de la fiche ; si elle ne marche plus ou si l'utilisateur a donné un secret, rendre `launch_sheet` = la fiche complète corrigée.
  - Kanban : bloc dépliable `id="fiche-lancement"` : état (« en cours d'écriture », « écrite le … », « échec : … »), fiche rendue en Markdown, bouton « Refaire la fiche » (`POST /projets/{id}/fiche`, moteur `RedoLaunchSheet(projectID int64) error`).
- [ ] **Step 1: Tests qui échouent** — `TestEclaireurDefinition` : modèle par défaut `haiku`, outils sans `Write` ni `Edit`, `CheckModel` accepte. `TestScoutWritesSheet` (banc) : projet sans fiche → Éclaireur lancé avant les tickets, dans un worktree détaché supprimé ensuite, avec `haiku` ; fiche enregistrée ; exécution en base sans ticket. `TestScoutQuestionGoesToSheet`. `TestScoutFailureRetriesOnceThenFails`. `TestScoutCountsInAgentLimit` : un Éclaireur et deux tickets prêts → un seul agent de ticket lancé. `TestTesterUpdatesSheet`. `TestPromptCarriesLaunchSheet` (Développeur et Testeur, pas l'Analyste). `TestKanbanLaunchSheet` : état, fiche rendue sans HTML brut, bouton ; `POST /projets/1/fiche` → moteur appelé.
- [ ] **Step 2:** `go test ./internal/...` → FAIL.
- [ ] **Step 3:** Implémenter.
- [ ] **Step 4:** `go test -race ./...` → PASS.
- [ ] **Step 5:** Commit `feat: Éclaireur et fiche de lancement`.

### Task 5: Proxy Docker par exécution

**Files:**
- Create: `internal/dockerproxy/proxy.go`, `internal/dockerproxy/proxy_test.go`
- Modify: `internal/engine/execute.go`, `internal/engine/engine.go` (`Deps.DockerSock`, `Deps.RunDir`), `internal/config/config.go` (`DockerSock`), `cmd/newton/main.go`, `internal/web/handlers.go`, `templates/reglages.html`
- Test: `internal/config/config_test.go`, `internal/engine/engine_test.go`, `internal/web/handlers_test.go`

**Interfaces:**
- Produces:
  - `func dockerproxy.Start(socketPath, daemonSock string) (*Proxy, error)` : écoute sur `socketPath` (droits 0600), relaie chaque requête vers le démon par `httputil.ReverseProxy` (montée de protocole et flux compris, `FlushInterval: -1`). Note l'identifiant rendu par `POST [/vX.Y]/containers/create` et `POST [/vX.Y]/networks/create` (code 201).
  - `func (p *Proxy) Close(ctx) error` : ferme l'écoute, puis supprime les conteneurs notés (`DELETE /containers/{id}?force=1&v=1`) et les réseaux notés (`DELETE /networks/{id}`), ignore « introuvable », retire le fichier du socket.
  - `func dockerproxy.Available(daemonSock string) bool` : `GET /_ping` répond en moins de 2 s.
  - Moteur : pour chaque exécution, proxy sur `<RunDir>/docker-<run>.sock`, `DOCKER_HOST=unix://…`, `DOCKER_CONFIG=<données>/docker-config` (dossier vide créé en 0700) ; `Close` après la fin de l'exécution, même en échec. Si le démon est absent, le proxy démarre quand même (l'agent reçoit une erreur de connexion, jamais le Docker de l'utilisateur).
  - `RunDir` : `$XDG_RUNTIME_DIR/newton`, sinon `<données>/run` (chemin de socket court).
  - Réglages : section « Docker réservé aux agents » : « disponible » ou « absent — les agents n'ont pas de Docker », avec la commande d'installation `scripts/docker-agents.sh install`.
- [ ] **Step 1: Tests qui échouent** (faux démon HTTP sur un socket Unix) — `TestProxyRelaysAndRecords` : création de deux conteneurs et d'un réseau à travers le proxy, avec et sans préfixe de version → `Close` envoie les trois suppressions, avec `force=1`. `TestProxyStreamsAndUpgrades` : une réponse en flux arrive morceau par morceau ; une requête avec `Upgrade: tcp` à laquelle le démon répond 101 permet un échange dans les deux sens. `TestProxyDaemonMissing` : démon absent → la requête de l'agent reçoit une erreur 502, rien n'est relayé ailleurs. `TestCloseIgnoresMissing` : conteneur déjà supprimé (404) → pas d'erreur. `TestAvailable`. `TestRunGetsDockerHost` (banc) : l'environnement de l'agent contient `DOCKER_HOST` vers un socket qui n'existe plus après l'exécution, et `DOCKER_CONFIG`. `TestSettingsShowsDocker` : absent → la commande d'installation.
- [ ] **Step 2:** `go test ./internal/dockerproxy/ ./internal/engine/ ./internal/web/` → FAIL.
- [ ] **Step 3:** Implémenter.
- [ ] **Step 4:** `go test -race ./...` → PASS.
- [ ] **Step 5:** Commit `feat: proxy Docker par exécution, conteneurs supprimés à la fin`.

### Task 6: Script d'installation du Docker réservé

**Files:**
- Create: `scripts/docker-agents.sh`, `scripts/docker-agents_test.sh`
- Modify: `Makefile` (cible `test-scripts`), `.github/workflows/ci.yml` (lancer `make test-scripts`), `README.md`

**Interfaces:**
- Produces: `scripts/docker-agents.sh install|status|uninstall`.
  - `install` : vérifie `newuidmap`, `newgidmap` et `slirp4netns` (sinon s'arrête en donnant `sudo apt install uidmap slirp4netns`), vérifie les plages `/etc/subuid` et `/etc/subgid` de l'utilisateur, écrit `~/.config/systemd/user/newton-docker.service` et `~/.config/newton-docker/daemon.json` (`{}`), puis `systemctl --user daemon-reload`, `enable --now newton-docker`, et attend que `DOCKER_HOST=unix://$XDG_RUNTIME_DIR/newton-docker.sock docker info` réponde (60 s au plus).
  - Service : `ExecStart=/usr/bin/dockerd-rootless.sh --host=unix://%t/newton-docker.sock --data-root=%h/.local/share/newton-docker --exec-root=%t/newton-docker-exec --pidfile=%t/newton-docker.pid --config-file=%h/.config/newton-docker/daemon.json`, `Environment=DOCKERD_ROOTLESS_ROOTLESSKIT_STATE_DIR=%t/newton-docker-rootlesskit`, `Environment=DOCKERD_ROOTLESS_ROOTLESSKIT_NET=slirp4netns`, `Type=notify`, `NotifyAccess=all`, `Delegate=yes`, `KillMode=mixed`, `Restart=on-failure`, `WantedBy=default.target`.
  - `status` : dit si le service tourne et si le socket répond. `uninstall` : arrête et désactive le service, supprime ses deux fichiers ; les images (`~/.local/share/newton-docker`) ne sont supprimées qu'avec `--purge`.
  - Le script ne touche jamais au contexte `docker` de l'utilisateur, à `/var/run/docker.sock` ni à `~/.docker`. Variable `NEWTON_DOCKER_DRY=1` : écrit les fichiers dans un dossier donné par `NEWTON_DOCKER_ROOT` sans appeler systemd (pour les tests).
- [ ] **Step 1: Test qui échoue** — `scripts/docker-agents_test.sh` (lancé par `make test-scripts`) : en mode `NEWTON_DOCKER_DRY`, `install` écrit le service avec chacune des options ci-dessus et un `daemon.json` valide ; une seconde installation ne change rien ; `uninstall` retire les fichiers ; avec un `PATH` sans `newuidmap`, `install` sort en erreur en citant la commande `apt`.
- [ ] **Step 2:** `make test-scripts` → FAIL.
- [ ] **Step 3:** Écrire le script (`sh` POSIX, `set -eu`).
- [ ] **Step 4:** `make test-scripts` → PASS ; `shellcheck` s'il est installé.
- [ ] **Step 5:** Commit `feat: installation du Docker réservé aux agents`.

### Task 7: Instance de test

**Files:**
- Create: `internal/testmode/testmode.go`, `internal/testmode/scenario/*.jsonl`, `internal/testmode/scenario/developpeur.sh`, `internal/testmode/testmode_test.go`
- Modify: `internal/config/config.go`, `cmd/newton/main.go`, `internal/web/server.go`, `internal/web/projects.go`, `templates/layout.html`, `static/newton.css`, `Makefile` (cibles `build` : aussi `bin/fakeclaude` ; `essai`)
- Test: `internal/config/config_test.go`, `cmd/newton/main_test.go`, `internal/web/projects_test.go`

**Interfaces:**
- Produces:
  - `config.Config.Test bool` (drapeau `--test`). En mode test : adresse par défaut `127.0.0.1:7778` ; sans `--data`, dossier temporaire `newton-test-*` supprimé à l'arrêt ; `--data` égal au dossier de données par défaut réel → erreur « l'instance de test refuse les données réelles » ; `ClaudeBin` par défaut `fakeclaude` à côté de l'exécutable de Newton.
  - `func testmode.Prepare(dataDir string) (scriptDir string, err error)` : écrit le scénario embarqué dans `<données>/scenario`. `main` donne `FAKECLAUDE_SCRIPT_DIR` (sauf s'il est déjà défini) et crée l'abonnement « essai » (token « faux ») s'il n'y en a pas.
  - `web.Deps.Test bool` : bandeau « Instance de test — aucun vrai abonnement, aucun dépôt GitHub » dans la barre ; `POST /projets` refuse une adresse qui n'est pas un chemin local ou `file://` (422, « L'instance de test n'accepte que des dépôts locaux »).
  - `make essai` : construit puis lance `./bin/newton serve --test $(ARGS)`.
- [ ] **Step 1: Tests qui échouent** — `TestLoadTestMode` (adresse, refus des données réelles). `TestPrepareWritesScenario`. `TestTestInstanceEndToEnd` (dans `cmd/newton`) : `run` en mode test avec un dépôt distant local : l'abonnement « essai » existe, un ticket autonome va jusqu'à « Terminé », le dossier temporaire n'existe plus après l'arrêt. `TestTestModeRefusesGitHub` : `POST /projets` avec `git@github.com:a/b.git` → 422, aucun clone tenté. `TestTestBanner`.
- [ ] **Step 2:** `go test ./internal/... ./cmd/...` → FAIL.
- [ ] **Step 3:** Implémenter.
- [ ] **Step 4:** `go test -race ./...` → PASS.
- [ ] **Step 5:** Commit `feat: instance de test de Newton`.

### Task 8: Garde-fous des outils de fichiers (le bac à sable de Claude Code est écarté)

Décision, d'après la documentation de Claude Code (sandboxing, sandbox-reference, sandbox-troubleshooting, permissions) :
le bac à sable Bash de Claude Code n'est **pas** activé. Sous Linux, chaque commande y a son propre `localhost` (le Testeur
ne pourrait plus joindre le serveur qu'il a démarré dans une commande précédente), on ne peut pas autoriser un seul socket
Unix (le proxy Docker) sans les autoriser tous, `docker` et Chrome doivent en sortir, et la documentation dit elle-même
que ce n'est pas une frontière de sécurité. Le vrai isolement (agents sous un autre utilisateur, ou dans un conteneur
du Docker réservé) devient une étape à part, proposée à l'utilisateur.

Ce que ce plan fait : interdire aux outils de fichiers de Claude Code (Read, Edit, Write, Glob, Grep) la base et les
dossiers d'abonnement de Newton, par des règles `permissions.deny` dans un fichier de réglages passé à chaque exécution.

**Files:**
- Create: `internal/engine/settings.go`, `internal/engine/settings_test.go`
- Modify: `internal/runner/command.go` (`Spec.Settings`), `internal/engine/execute.go`, `internal/engine/scout.go`
- Test: `internal/runner/command_test.go`

**Interfaces:**
- Produces:
  - `runner.Spec.Settings string` : chemin d'un fichier de réglages ; `Command` ajoute `--settings <chemin>` quand il n'est pas vide.
  - `func agentSettings(dataDir string) ([]byte, error)` : JSON `{"permissions":{"deny":[…]}}` avec, pour chaque chemin, `Read(//…)` et `Edit(//…)` : `<données>/newton.db`, `<données>/newton.db-wal`, `<données>/newton.db-shm`, `<données>/subs/**`, `<données>/docker-config/**`, `~/.config/newton-essai/**`, `~/.local/share/newton/**` sauf si c'est le dossier de données lui-même (pour une instance d'essai, le vrai dossier reste interdit).
  - Le moteur écrit ce fichier une fois au démarrage dans `<données>/agent-settings.json` (0600) et le passe à chaque exécution.
- [ ] **Step 1: Tests qui échouent** — `TestAgentSettingsDeniesNewtonData` : JSON valide, contient `Read(//<données>/newton.db)`, `Edit(//<données>/subs/**)`, et rien qui couvre `worktrees/` ni `pieces/` (les agents y travaillent). `TestCommandPassesSettings`. `TestRunGetsSettings` (banc).
- [ ] **Step 2:** `go test ./internal/runner/ ./internal/engine/` → FAIL.
- [ ] **Step 3:** Implémenter.
- [ ] **Step 4:** `go test -race ./...` → PASS.
- [ ] **Step 5:** Commit `feat: les outils de fichiers des agents n'ont pas accès aux données de Newton`.

Limite à écrire dans le README : une commande Bash (`cat`, `sqlite3`, `curl 127.0.0.1:7777`) contourne ces règles, et un agent qui vise explicitement `/var/run/docker.sock` atteint le Docker de l'utilisateur (groupe `docker`). Seul l'isolement par utilisateur ou conteneur règle cela.

### Task 9: Avis de mise à jour

**Files:**
- Create: `internal/update/update.go`, `internal/update/update_test.go`
- Modify: `Makefile` (`-ldflags "-X main.commit=… -X main.sourceDir=…"`), `cmd/newton/main.go`, `internal/web/server.go`, `pending.go`, `templates/layout.html`, `templates/reglages.html`

**Interfaces:**
- Produces:
  - `type update.Checker struct{ SourceDir, Commit string; Git func(ctx, dir string, args ...string) (string, error) }` ; `func (c Checker) Check(ctx) (newer string, err error)` : `""` si `Commit` ou `SourceDir` est vide ; sinon `git ls-remote origin refs/heads/main` → `remote` ; `remote == Commit` → `""` ; si `remote` est connu localement (`git cat-file -e`) et ancêtre de `Commit` (`git merge-base --is-ancestor`) → `""` ; sinon `remote`.
  - `type update.Notice struct` (sûr entre goroutines) : `Set(sha string)`, `Get() string`. `main` lance une vérification au démarrage puis toutes les 15 minutes ; une erreur est journalisée et ne change pas l'avis.
  - `web.Deps.Update func() string` : barre « ⬆ nouvelle version » (lien vers `/reglages#version`) ; réglages : version en service (commit court), commit disponible, et la commande `git pull && make build`, puis redémarrer Newton.
- [ ] **Step 1: Tests qui échouent** (faux `Git`) — `TestCheckSameCommit`, `TestCheckNewerOnMain` (objet inconnu localement → avis), `TestCheckBuiltFromBranchAhead` (main ancêtre du commit → pas d'avis), `TestCheckUnknownBuild` (commit vide → pas d'avis, aucun appel git), `TestCheckNetworkError` (erreur rendue, pas d'avis). `TestBarShowsUpdate` (web).
- [ ] **Step 2:** `go test ./internal/update/ ./internal/web/` → FAIL.
- [ ] **Step 3:** Implémenter.
- [ ] **Step 4:** `go test -race ./...` → PASS.
- [ ] **Step 5:** Commit `feat: avis de nouvelle version`.

### Task 10: Installation, vérification réelle et documentation

**Files:**
- Modify: `README.md`

- [ ] **Step 1:** Expliquer à l'utilisateur l'installation du Docker réservé et attendre son accord. Lui faire lancer `sudo apt install uidmap slirp4netns`, puis lancer `scripts/docker-agents.sh install`. Vérifier : `docker context ls` inchangé, `docker ps` de l'utilisateur inchangé, `DOCKER_HOST=unix://$XDG_RUNTIME_DIR/newton-docker.sock docker run --rm hello-world` réussit.
- [ ] **Step 2: Interface, sans token** — instance de test (`make essai`, port 7778) : bandeau, refus d'un dépôt GitHub, ticket jusqu'à « Terminé ». Captures clair et sombre du Kanban (fiche de lancement), des réglages (Docker, version), de la barre (avis de mise à jour simulé par un commit local plus récent sur un clone).
- [ ] **Step 3: Agents réels, avec le token** (instance d'essai sur un autre port et un autre dossier) : un projet local de démonstration avec un petit serveur HTTP et un `docker-compose.yml` ; l'Éclaireur écrit la fiche ; un ticket autonome dont le Testeur démarre le serveur sur un port de sa plage et le conteneur. Après chaque exécution : aucun processus marqué restant (`grep NEWTON_RUN /proc/*/environ`), aucun conteneur restant sur le Docker réservé, aucun changement sur le Docker de l'utilisateur. Vérifier la tâche 8 : un agent Haiku à qui l'on demande de lire `newton.db` avec l'outil Read est refusé. Noter tokens et coût.
- [ ] **Step 4:** README : Éclaireur et fiche de lancement, ports, ce que Newton arrête, Docker réservé (installation, désinstallation, ce qu'il protège et ce qu'il ne protège pas), bac à sable, instance de test (`make essai`), avis de mise à jour, état « socle 4b ».
- [ ] **Step 5:** Arrêter les instances d'essai, supprimer leurs données ; laisser le Docker réservé installé et le dire.
- [ ] **Step 6:** Commit `docs: exécution encadrée du socle 4b`.
