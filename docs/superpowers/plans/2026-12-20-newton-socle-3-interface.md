# Newton — Socle 3/4 : interface — Plan d'implémentation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Remplacer les pages provisoires par l'interface validée en maquette : « À traiter », « Projets », Kanban d'un projet, fiche d'un ticket en onglets, journal, mise à jour en direct.

**Architecture:** Tout reste dans `internal/web` : pages HTML produites par le serveur, un seul fichier CSS, un seul fichier JavaScript sans dépendance. Les parties de fiche écrites par les agents sont du Markdown, rendu en HTML sûr côté serveur. La mise à jour en direct interroge un compteur de changements de la base toutes les 2 secondes et, s'il a bougé, recharge le contenu de la page en place.

**Tech Stack:** Go 1.27, `net/http`, `html/template`, `github.com/yuin/goldmark` (rendu Markdown, nouvelle dépendance), SQLite.

**Spec:** `docs/superpowers/specs/2026-12-20-newton-design.md` (sections 12 et 6 « Opérations sur un ticket »). Maquettes validées : `.superpowers/brainstorm/*/content/` (accueil option B, vue d'ensemble option B, fiche option A).

## Place dans l'étape 1

| Plan | Contenu | État |
|---|---|---|
| 1/4 Squelette | Un agent exécuté de bout en bout | Fusionné |
| 2/4 Workflow | Les six agents, points d'arrêt, mode autonome, limites | Fusionné |
| 3/4 Interface | Ce document | À faire |
| 4/4 Intégration | PR, CI et fusion, contrôle des interdits, Éclaireur, ports, Docker réservé, instance de test, CI de Newton, avis de mise à jour | À écrire après le 3/4 |

Hors de ce plan : l'onglet « Mesures » et la jauge machine (étapes 3 et 4), les propositions de l'Auditeur (étape 5), le réglage des modèles, plusieurs abonnements, le détail des commandes dans le journal (étape 3), le réordonnancement libre dans une colonne (seul « Passer en premier » existe).

## Global Constraints

- Toutes les contraintes des plans 1/4 et 2/4 restent valables.
- HTML et CSS sans framework ; JavaScript sans dépendance ; l'interface reste utilisable sans JavaScript (seule la mise à jour en direct disparaît).
- Textes de l'interface en français, clairs pour quelqu'un qui n'a pas lu le code.
- Un token n'apparaît jamais dans une page.
- Le texte écrit par un agent n'est jamais inséré tel quel : HTML brut supprimé, liens `javascript:` neutralisés, aucune image chargée depuis l'extérieur.
- Thème clair et sombre selon le système. Contraste lisible dans les deux.
- Les routes d'action du plan 2/4 (`POST /tickets/{id}/valider`, etc.) gardent leur adresse et leur comportement.
- TDD : chaque test échoue avant l'écriture du code. Un commit par tâche.

## Choix de ce plan (à corriger si besoin)

1. **Barre du haut** : « Newton », les onglets « À traiter · N » et « Projets », l'état de l'abonnement (pastille verte, orange « bientôt à la limite », ou « ⏳ quota, reprise 14:05 », ou « aucun abonnement »), et une icône vers les réglages. Pas d'onglet « Mesures » ni de jauge machine tant qu'ils n'existent pas.
2. **« À traiter »** contient quatre sortes de lignes : question, spec à valider, recette à valider, ticket arrêté. Tri : l'étape la plus proche de la fin d'abord.
3. **Accueil** (`/`) : redirige vers `/a-traiter` s'il y a quelque chose, sinon vers `/projets`.
4. **Fiche** : la demande d'origine reste accessible au-dessus des onglets. Un onglet sans contenu est grisé. Le bloc d'action (répondre, valider, relancer) est affiché sous le contenu, quel que soit l'onglet.
5. **Interrupteur « Autonome »** : un clic inverse le mode effectif du ticket. « Suivre le projet », pause, « passer en premier » et annulation sont dans un menu « ⋯ ».
6. **Pièces** : les fichiers `.html` (maquettes) sont listés dans l'onglet Design ; les images sont affichées en vignettes dans l'onglet Recette, avec leur nom (`critere-3.png`).
7. **Journal** : les exécutions (heure, agent, modèle, état, durée, tokens, coût, erreur), leurs totaux, et les questions avec leurs réponses. Les commandes lancées par les agents arriveront avec l'étape 3.
8. **Mise à jour en direct** : interrogation toutes les 2 secondes plutôt qu'une connexion ouverte en permanence — plus simple, sans effet sur l'arrêt du serveur. Une saisie en cours n'est jamais écrasée.

## Review Focus

1. **Contenu hostile écrit par un agent** : `<script>`, `<img onerror>`, lien `javascript:`, image distante dans une partie de fiche ou une question — rien ne s'exécute ni ne se charge. Tâche 2.
2. **Mise à jour en direct pendant une saisie** : un texte commencé, un champ actif ou un formulaire déplié ne sont pas perdus quand la page se met à jour. Tâche 7.
3. **Ticket disparu sous les yeux** : fiche ou ligne « À traiter » d'un ticket annulé ou résolu entre-temps — pas d'erreur, retour à une page utile. Tâches 4 et 7.
4. **Adresse de retour** : le champ `retour` d'un formulaire ne peut renvoyer que vers une page de Newton. Tâche 4.
5. **Écrans vides** : aucun projet, aucun ticket, aucun abonnement, rien à traiter — chaque écran dit quoi faire. Tâches 4 et 5.

---

### Task 1: Base — compteur de changements et dates des exécutions

**Files:**
- Modify: `internal/store/store.go`, `internal/store/runs.go`
- Test: `internal/store/store_test.go`

**Interfaces:**
- Produces: `func (s *Store) Changes() (int64, error)` — nombre total de lignes modifiées depuis l'ouverture (`SELECT total_changes()`), croissant à chaque écriture ; `Run.StartedAt, Run.EndedAt time.Time` (zéro si absent).

- [ ] **Step 1: Tests qui échouent** — `TestChangesGrowsOnWrite` : valeur stable entre deux lectures, strictement plus grande après `CreateProject`, puis après `UpdateTicket`. `TestRunDates` : après `StartRun` puis `FinishRun`, `StartedAt` et `EndedAt` non nuls, `EndedAt >= StartedAt` ; exécution en cours : `EndedAt` zéro.
- [ ] **Step 2:** `go test ./internal/store/` → FAIL (méthode et champs absents).
- [ ] **Step 3:** Implémenter. Les dates sont lues depuis `started_at` et `ended_at` (RFC 3339 UTC).
- [ ] **Step 4:** `go test ./internal/store/` → PASS.
- [ ] **Step 5:** Commit `feat: compteur de changements et dates des exécutions`.

### Task 2: Rendu sûr du Markdown

**Files:**
- Create: `internal/web/markdown.go`, `internal/web/markdown_test.go`
- Modify: `go.mod`, `go.sum`, `internal/web/format.go`

**Interfaces:**
- Produces: `func markdown(src string) template.HTML`, exposé aux pages sous le nom `markdown`.

- [ ] **Step 1: Tests qui échouent** — `TestMarkdownRendersStructure` : titre `##` → `<h2>`, liste → `<li>`, gras → `<strong>`, code en ligne → `<code>`, bloc de code → `<pre>`, tableau → `<table>`. `TestMarkdownIsSafe` (Review Focus 1) : pour `<script>alert(1)</script>`, `<img src=x onerror=alert(1)>`, `[x](javascript:alert(1))`, `![x](https://exemple.invalid/a.png)`, `<iframe src=//exemple.invalid>` : la sortie ne contient ni `<script`, ni `onerror`, ni `javascript:`, ni `<img`, ni `<iframe` ; le texte alternatif de l'image reste lisible. Un lien `https://` reste un lien, avec `rel="noopener noreferrer"`.
- [ ] **Step 2:** `go test ./internal/web/ -run Markdown` → FAIL.
- [ ] **Step 3:** `go get github.com/yuin/goldmark`. Implémenter avec l'extension GFM (tableaux, barré, listes à cocher), sans l'option de HTML brut. Un rendu propre aux images n'écrit que leur texte alternatif ; un rendu propre aux liens ajoute `rel`.
- [ ] **Step 4:** `go test ./internal/web/ -run Markdown` → PASS.
- [ ] **Step 5:** Commit `feat: rendu sûr du Markdown des fiches`.

### Task 3: Ossature — barre du haut, accueil, compteur

**Files:**
- Modify: `internal/web/server.go`, `internal/web/handlers.go`, `internal/web/format.go`, `internal/web/templates/layout.html`, `internal/web/templates/reglages.html`
- Create: `internal/web/pending.go`
- Test: `internal/web/handlers_test.go`

**Interfaces:**
- Produces:
  - `type pendingItem struct{ Ticket store.Ticket; Project store.Project; Kind string }` avec `Kind` parmi `question`, `spec`, `recette`, `arrete` ; `func (s *server) pending() ([]pendingItem, error)` trié (rang d'étape décroissant, puis identifiant).
  - `type chrome struct{ Title, Error, Active string; Pending int; Sub subView }` embarqué dans les données de chaque page ; `Active` parmi `a-traiter`, `projets`, `reglages`, `` ; `subView{ Label, Class, Title string }`.
  - Routes : `GET /` (redirection 302), `GET /version` → `{"v":<Changes>}` en JSON, sans cache.

- [ ] **Step 1: Tests qui échouent** — `TestHomeRedirects` : `/` → `/projets` sans rien à traiter, → `/a-traiter` avec un ticket en question. `TestVersionChanges` : deux lectures égales, différente après une écriture ; `Cache-Control: no-store`. `TestBarShowsPendingAndSubscription` : la barre de `/reglages` contient « À traiter · 2 » avec deux tickets en attente ; « aucun abonnement » sans abonnement ; « quota, reprise » quand `ExhaustedUntil` est dans le futur ; rien de tel quand il est passé.
- [ ] **Step 2:** `go test ./internal/web/` → FAIL.
- [ ] **Step 3:** Implémenter. La page « Réglages » garde son contenu et passe sur la nouvelle ossature.
- [ ] **Step 4:** `go test ./internal/web/` → PASS (les tests des pages remplacées aux tâches 4 à 6 sont réécrits dans ces tâches ; d'ici là ils sont retirés avec les pages qu'ils couvraient).
- [ ] **Step 5:** Commit `feat: barre du haut, accueil et compteur de changements`.

### Task 4: Page « À traiter »

**Files:**
- Create: `internal/web/templates/a-traiter.html`, `internal/web/templates/actions.html` (blocs d'action partagés avec la fiche)
- Modify: `internal/web/handlers.go`, `internal/web/server.go`
- Test: `internal/web/handlers_test.go`

**Interfaces:**
- Consumes: `pending()`, `markdown`, routes d'action du plan 2/4.
- Produces:
  - `GET /a-traiter[?ticket=ID]` : liste à gauche, détail à droite. Sans `ticket`, ou si ce ticket n'attend plus rien, le premier de la liste est affiché.
  - Blocs nommés `action-question`, `action-gate1`, `action-gate2`, `action-retry`, prenant `{Ticket, Question, HasDesign, Retour}`.
  - Champ de formulaire `retour` accepté par toutes les routes d'action : `func safeReturn(v string) string` rend `v` s'il commence par `/`, ne commence pas par `//` et ne contient ni `\` ni retour à la ligne ; sinon chaîne vide (redirection par défaut).

- [ ] **Step 1: Tests qui échouent** —
  - `TestInboxListsWhatBlocks` : quatre tickets (question, spec à valider, recette à valider, arrêté) et un cinquième en cours : la liste contient les quatre libellés « Question », « Spec à valider », « Recette à valider », « Arrêté » avec le nom du projet, pas le cinquième ticket ; la recette est en tête.
  - `TestInboxDetail` : question → son texte rendu en Markdown, le champ de réponse, « Répondre et relancer », « Ouvrir la fiche » ; spec à valider → la spec rendue, « Valider et lancer le développement », « Demander une modification » ; recette → « Valider la recette », « Renvoyer au développement » ; arrêté → le message d'erreur et « Relancer ».
  - `TestInboxSelection` : `?ticket=` d'un ticket qui n'attend rien, annulé, ou inexistant → 200 avec le premier élément (Review Focus 3).
  - `TestInboxEmpty` (Review Focus 5) : « Rien ne bloque sur toi » et un lien vers « Projets ».
  - `TestReturnAddress` (Review Focus 4) : `retour=/a-traiter` → redirection vers `/a-traiter` ; `retour=//exemple.invalid`, `https://exemple.invalid`, `/\exemple.invalid` → redirection par défaut vers la fiche.
- [ ] **Step 2:** `go test ./internal/web/` → FAIL.
- [ ] **Step 3:** Implémenter.
- [ ] **Step 4:** `go test ./internal/web/` → PASS.
- [ ] **Step 5:** Commit `feat: page « À traiter »`.

### Task 5: Vue d'ensemble « Projets » et Kanban

**Files:**
- Create: `internal/web/templates/projets.html`, `internal/web/templates/kanban.html`
- Delete: `internal/web/templates/accueil.html`
- Modify: `internal/web/handlers.go`, `internal/web/server.go`, `internal/web/format.go`
- Test: `internal/web/handlers_test.go`

**Interfaces:**
- Produces:
  - `GET /projets` : une ligne par projet — nom (lien vers son Kanban), nombre de tickets par étape (Backlog, Spec, Dév, Revue, Recette, Intégr.), et « en ce moment » : « ● N agent(s) actif(s) », sinon « ⏳ quota, reprise HH:MM » si le quota est atteint et que des tickets attendent leur tour, sinon « N à traiter », sinon « — ». Formulaire « Ajouter un projet », déplié quand il n'y a aucun projet.
  - `GET /projets/{id}` : sept colonnes (Backlog, Spécification, Développement, Revue, Recette, Intégration, Terminé). Carte : type, titre, lien vers la fiche, état court — `func cardState(t store.Ticket, quotaUntil int64, now time.Time) (label, class string)` : « ● Développeur », « ? question », « ⏸ spec à valider », « ⏸ recette à valider », « ✕ arrêté », « en pause », « ⏳ quota, reprise HH:MM », ou rien. Formulaire « Nouveau ticket » ; interrupteur « Autonome par défaut ».
  - `POST /projets`, `POST /projets/{id}/tickets`, `POST /projets/{id}/autonome` : en cas d'erreur, réaffichent la page d'où vient le formulaire avec le message ; `POST /projets/{id}/autonome` redirige vers le Kanban.

- [ ] **Step 1: Tests qui échouent** —
  - `TestOverviewCounts` : deux projets, tickets répartis : chaque ligne porte les bons nombres ; « 1 agent actif » pour un ticket en cours ; « 2 agents actifs » ; « quota, reprise » ; « 1 à traiter ».
  - `TestOverviewEmpty` (Review Focus 5) : aucun projet → « Aucun projet » et le formulaire déplié ; aucun abonnement → l'avertissement et un lien vers les réglages.
  - `TestKanbanColumnsAndCards` : les sept titres de colonne ; un ticket par état court attendu, chacun dans la bonne colonne (vérifié par un attribut `data-step` sur la colonne) ; titre échappé ; un ticket annulé n'apparaît pas.
  - `TestKanbanForms` : création d'un ticket → redirection vers sa fiche et moteur réveillé ; titre vide → 422 sur la page du Kanban ; projet inconnu → 404.
  - Les tests existants de création de projet et de ticket, de limites de taille et d'entrées invalides sont adaptés aux nouvelles pages.
- [ ] **Step 2:** `go test ./internal/web/` → FAIL.
- [ ] **Step 3:** Implémenter.
- [ ] **Step 4:** `go test ./internal/web/` → PASS.
- [ ] **Step 5:** Commit `feat: vue d'ensemble des projets et Kanban`.

### Task 6: Fiche en onglets et journal

**Files:**
- Modify: `internal/web/templates/ticket.html`, `internal/web/handlers.go`, `internal/web/server.go`, `internal/web/format.go`
- Create: `internal/web/templates/journal.html`
- Test: `internal/web/handlers_test.go`

**Interfaces:**
- Consumes: blocs d'action de la tâche 4, `markdown`, `Run.StartedAt`.
- Produces:
  - `GET /tickets/{id}[?partie=spec|design|architecture|developpement|revue|recette]`. Sans `partie` : la partie de l'agent en cours ; au premier point d'arrêt `spec` ; au second et après, `recette` ; au Backlog, aucune. Une `partie` inconnue est ignorée.
  - Onglets : `on` (affiché), `done` (a un contenu, lien), `todo` (vide, grisé, sans lien), `now` (l'agent y travaille).
  - En-tête : type, titre, « projet · #id · étape · état », interrupteur « Autonome » (`POST /tickets/{id}/autonome` avec `mode=oui` ou `non`, l'inverse du mode effectif), lien « Journal », menu « ⋯ » (suivre le projet, pause ou reprise, passer en premier, annuler).
  - Contenu : la partie rendue en Markdown ; « L'agent X y travaille. » ou « Pas encore écrite. » si elle est vide ; dans Design, la liste des maquettes `.html` ; dans Recette, les vignettes des images des pièces.
  - `GET /tickets/{id}/journal` : tableau des exécutions (début, agent, modèle, état, durée, tokens entrée / sortie, coût, erreur), ligne de totaux, puis questions et réponses dans l'ordre.

- [ ] **Step 1: Tests qui échouent** —
  - `TestSheetOpensOnCurrentPart` : pour chaque situation (Backlog, Architecte en cours, premier point d'arrêt, Relecteur en cours, second point d'arrêt, Intégration), l'onglet `on` attendu ; `?partie=architecture` l'emporte ; `?partie=nimporte` est ignoré.
  - `TestSheetTabs` : une partie écrite est un lien `?partie=` ; une partie vide n'en est pas un ; la partie affichée est rendue en Markdown (`<h2>`), pas les autres.
  - `TestSheetActions` : mêmes attentes que `TestTicketPageShowsWhatIsExpected` et `TestQuestionForm` du plan 2/4, sur la nouvelle page ; le bloc d'action est présent quel que soit l'onglet.
  - `TestSheetAutonomousSwitch` : ticket non autonome → le formulaire envoie `mode=oui` ; autonome par son projet → `mode=non`.
  - `TestSheetPieces` : `maquette.html` listée dans Design et pas dans Recette ; `critere-1.png` affichée en `<img>` dans Recette avec son nom ; un fichier caché ou un dossier ne sont pas listés.
  - `TestJournal` : deux exécutions et une question répondue → les lignes, les totaux (durée, tokens, coût additionnés), la question et sa réponse ; ticket annulé → 404.
- [ ] **Step 2:** `go test ./internal/web/` → FAIL.
- [ ] **Step 3:** Implémenter.
- [ ] **Step 4:** `go test ./internal/web/` → PASS.
- [ ] **Step 5:** Commit `feat: fiche en onglets et journal`.

### Task 7: Style et mise à jour en direct

**Files:**
- Modify: `internal/web/static/newton.css`, `internal/web/static/newton.js`, `internal/web/handlers.go`
- Test: `internal/web/handlers_test.go`, `cmd/newton/main_test.go`

**Interfaces:**
- Consumes: `GET /version`.
- Produces: `newton.js` — toutes les 2 secondes, lit `/version` ; si la valeur a changé, recharge l'adresse courante et remplace le contenu de `<main>` et de la barre ; ne remplace rien tant qu'un champ est actif ou qu'un texte est commencé (nouvel essai au tour suivant) ; garde dépliés les `<details>` qui l'étaient (repérés par leur `id`) ; si la page n'existe plus, va à l'accueil. La route `GET /tickets/{id}/etat` et l'ancien rafraîchissement sont supprimés.

- [ ] **Step 1: Tests qui échouent** — `TestDetailsHaveStableIds` : chaque `<details>` des pages « À traiter », Kanban et fiche porte un `id`, unique dans la page (Review Focus 2). `TestEtatRouteIsGone` : `GET /tickets/1/etat` → 404. Dans `cmd/newton`, les tests de bout en bout suivent l'avancement par `/version` et par la fiche au lieu de `/etat`.
- [ ] **Step 2:** `go test ./internal/web/ ./cmd/newton/` → FAIL.
- [ ] **Step 3:** Implémenter le script, puis réécrire la feuille de style d'après les maquettes : barre et onglets, liste et détail de « À traiter », tableau des projets, colonnes et cartes du Kanban (défilement horizontal sur écran étroit), onglets de la fiche, vignettes, journal, états en couleur, thème sombre.
- [ ] **Step 4:** `go test -race ./...` → PASS ; `go vet ./...` propre.
- [ ] **Step 5:** Commit `feat: style définitif et mise à jour en direct`.

### Task 8: Vérification réelle et documentation

**Files:**
- Modify: `README.md`

- [ ] **Step 1:** Construire Newton et le lancer sur un dossier de données d'essai avec le faux exécutable `claude` (aucun token, aucun coût) et un dépôt de démonstration local.
- [ ] **Step 2:** Mettre en place de quoi remplir chaque écran : deux projets, des tickets à chaque état (question, spec à valider, recette à valider avec des images dans les pièces, arrêté, en cours, en pause).
- [ ] **Step 3:** Avec Chrome sans affichage, capturer chaque écran en thème clair et sombre, en largeur 1280 et 420 : « À traiter » (plein et vide), « Projets » (plein et vide), Kanban, fiche (onglets Spec, Design, Recette), journal, réglages. Regarder chaque capture et corriger ce qui ne va pas.
- [ ] **Step 4:** Vérifier la mise à jour en direct dans un vrai navigateur piloté : une page ouverte change seule quand un ticket avance ; un texte commencé dans un champ survit à un changement (Review Focus 2) ; un contenu hostile dans une partie n'exécute rien (Review Focus 1).
- [ ] **Step 5:** Mettre à jour le README (écrans, état « socle 3/4 »). Arrêter l'instance d'essai et supprimer ses données.
- [ ] **Step 6:** Commit `docs: interface du socle 3/4`.
