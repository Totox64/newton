# Newton — document de design

Date : 2026-12-20. Statut : approuvé par le commanditaire le 2026-12-20, avec
ses deux modifications intégrées (modèle de l'Analyste selon le type de ticket,
passe « tokens » de l'Auditeur).

Les décisions marquées **[choix de rédaction]** n'ont pas été tranchées avec le
commanditaire : ce sont des propositions du rédacteur, à corriger librement.
Tout le reste a été décidé avec lui.

## 1. Intention

Newton est un orchestrateur local qui fait développer des applications par des
agents Claude Code. Le commanditaire est développeur web. Il veut tirer le
maximum de ses abonnements Claude et de sa machine sans y passer son temps :
automatiser le travail, gérer les quotas de tokens, ne jamais saturer la
machine.

Il gère plusieurs projets. Chaque demande (feature ou bug) est un ticket dans un
Kanban. Des agents spécialisés font avancer le ticket d'étape en étape. Lui
répond aux questions des agents et valide à deux points d'arrêt.

Newton se développe lui-même : le projet Newton est un projet géré dans Newton.

## 2. Objectifs, non-objectifs, anti-objectifs

### Objectifs

- Gérer plusieurs projets, chacun étant un dépôt git, avec un worktree par ticket.
- Faire avancer chaque ticket par six agents : spec, design, architecture,
  développement, revue, recette.
- Utiliser plusieurs abonnements Claude, répartis par une pondération
  projet/abonnement, avec pause et reprise automatique sur quota.
- Tenir dans une part de la machine fixée par l'utilisateur, grâce à un poids de
  1 à 5 par action, appris à partir des mesures.
- Permettre de répondre aux questions des agents en un minimum de clics.
- Garder une interface légère.
- Pour le projet Newton seulement : s'auditer régulièrement (ergonomie,
  fiabilité, usage, consommation de tokens) et proposer des tickets
  d'amélioration que l'utilisateur valide ou rejette.

### Non-objectifs

- Accès distant, comptes utilisateurs, authentification. Newton écoute en local
  uniquement, pour un seul utilisateur.
- Autres plateformes que GitHub **[choix de rédaction]**.
- Autres modèles ou fournisseurs que Claude via le CLI Claude Code.
- Autre système que Linux (les plafonds de ressources reposent sur les cgroups).
- Audit automatique des projets autres que Newton.
- Personnalisation des agents par projet. Les conventions d'un projet viennent
  de son `CLAUDE.md`.

### Anti-objectifs

Newton est un échec, même s'il fonctionne, si :

- l'interface devient une soupe d'informations ;
- la machine est saturée ou devient inutilisable pendant qu'il travaille ;
- des tokens sont brûlés dans des boucles sans fin ;
- un agent « réussit » en trichant (test modifié pour passer, contrôle de CI
  désactivé) ;
- une mise à jour de Newton par lui-même casse l'orchestrateur sans retour
  arrière.

## 3. Contraintes

- Back en Go, un seul exécutable.
- Front en HTML et CSS sans framework, avec du JavaScript sans framework.
- Base SQLite.
- Linux avec systemd utilisateur et cgroups v2 (vérifié sur la machine cible :
  contrôleurs `cpu`, `memory`, `pids` délégués à l'utilisateur).
- Machine cible : 8 cœurs, 15 Go de RAM.
- Agents lancés par le CLI `claude` (version constatée : 2.1.353).
- Authentification par token annuel (`claude setup-token`), un espace disque par
  abonnement.
- Le modèle Fable n'est autorisé que pour l'Analyste. C'est une règle dure :
  Newton refuse tout autre réglage. Par défaut, l'Analyste utilise Fable pour
  une feature et Opus pour un bug.
- Agents only use the native skills of Claude Code and those of the project
  repository (`.claude/skills`). No personal plugin or skill. The only exception:
  the Designer receives the text of the `frontend-design` skill in its brief,
  installed by Newton from Anthropic's official marketplace (see `README.md`).
- Écoute sur `127.0.0.1` uniquement.

## 4. Approches envisagées

| Approche | Principe | Verdict |
|---|---|---|
| 1. Un processus CLI par étape | Newton lance `claude -p` pour chaque étape d'un ticket, avec un contexte neuf. Un hook fait passer chaque commande de l'agent par Newton. | **Retenue** |
| 2. Service annexe TypeScript avec le SDK d'agents | Contrôle plus fin dans le code. | Écartée : second langage et processus Node permanent, contre le choix du Go. La documentation du SDK ne parle que de clé API. Il n'existe pas de SDK Go. |
| 3. Une session longue par ticket | Un seul processus suit le ticket du début à la fin. | Écartée : le contexte grossit (plus de tokens), la mémoire reste occupée pendant les attentes, la reprise après redémarrage est fragile. |

L'approche 1 est la seule qui respecte à la fois le Go, l'économie de tokens et
la reprise automatique. Rien ne tourne pendant qu'un ticket attend
l'utilisateur, et un redémarrage de Newton ne perd rien.

## 5. Vocabulaire

| Terme | Sens |
|---|---|
| Projet | Un dépôt git local avec un dépôt distant GitHub. |
| Ticket | Une feature ou un bug d'un projet. Il a une fiche, une branche et un worktree. |
| Fiche | Le contenu du ticket : six parties (spec, design, architecture, développement, revue, recette). |
| Étape | Une colonne du workflow. |
| Exécution | Un lancement d'agent (`claude -p`) sur un ticket. |
| Action | Une commande lancée par un agent pendant une exécution (tests, compilation, démarrage d'application…). C'est l'action qui porte un poids de 1 à 5. |
| Abonnement | Un compte Claude, avec son token et son dossier de configuration. |
| Point d'arrêt | Un moment où le ticket attend la validation de l'utilisateur. |
| Question | Une demande d'un agent à l'utilisateur. Elle arrête toujours le ticket. |

## 6. Workflow

### Colonnes

```
Propositions → Backlog → Spécification → ⏸ → Développement → Revue → Recette → ⏸ → Intégration → Terminé
(Newton seul)            Analyste            Développeur      Relecteur Testeur      PR + CI
                         Designer                 ↑______________|________|              |
                         Architecte               └──────────────────────────────────────┘
```

### Déroulé

1. **Backlog.** L'utilisateur crée un ticket : type (feature ou bug), titre,
   description libre. Les tickets du Backlog démarrent tout seuls, dans l'ordre
   de priorité, tant que le nombre d'agents en cours est sous la limite réglée.
   Un ticket peut être mis en pause.
   **[choix de rédaction]**
2. **Spécification.** Le worktree est créé. Trois agents se suivent : Analyste,
   puis Designer si la spec déclare que le ticket touche l'interface, puis
   Architecte. Pour un bug, il n'y a pas de Designer.
3. **First stop.** With a design, there are two stops: after the Designer, the
   user validates the spec and the mockup, and only then is the Architect run;
   after the Architect, the user validates the architecture. Without a design,
   spec and architecture are validated together. At each stop the user may ask
   for a change with a comment, which goes back to the agent of the commented
   part, and the following parts are redone. **[drafting choice for the
   return]**
4. **Développement**, puis **Revue**, puis **Recette**. Le Relecteur et le
   Testeur renvoient au Développeur s'ils trouvent un problème bloquant.
5. **Second point d'arrêt.** L'utilisateur valide la recette, ou renvoie au
   développement avec un commentaire.
6. **Intégration.** Newton pousse la branche, ouvre une pull request et attend
   la CI. CI verte : fusion. CI rouge ou conflit avec la branche principale :
   retour au Développeur avec les logs, puis au Relecteur pour le correctif
   seul, puis de nouveau à la CI, sans refaire la recette.
7. **Terminé.** La PR est fusionnée, le worktree et la branche sont supprimés.

### Mode autonome

- By default, every stop is active.
- Each project has a default mode, and each ticket has a switch that overrides
  it, changeable at any time. A ticket waiting for a validation goes on as soon
  as it becomes autonomous.
- In autonomous mode, the ticket goes to the merge without any validation, the
  mockup stop included.
- Autonomous mode never skips the CI nor the questions.

### Loops

- No repetition ever stops a ticket: returns from the Reviewer or the Tester to the Developer, CI failures on the
  same error and conflicts with the main branch are sent back however many times they happen.
- A ticket that goes round in circles therefore consumes tokens until the user pauses or cancels it. There is no
  replacement safeguard (no cost cap, no alert).

### Propositions

- La colonne « Propositions » n'existe que sur le projet Newton : celui dont le
  dépôt est le même que l'`origin` du dossier source inscrit dans l'exécutable
  à la construction. Deux écritures d'un même dépôt (SSH, HTTPS, avec ou sans
  `.git`, casse) sont équivalentes. Sans dossier source ou sans `origin`, aucun
  projet n'est reconnu. L'instance de test juge le dépôt donné à l'ajout, pas sa
  copie : il est reconnu s'il est le dossier source ou s'il a le même `origin`.
- Une proposition ne démarre jamais et ne compte ni dans les tickets en cours ni
  dans les places d'agent. L'utilisateur la valide (dernière du Backlog) ou la
  rejette avec un motif ; le rejet l'archive avec son motif et sa date.
- Pas de pause ni d'annulation sur une proposition. « Passer en premier » la met
  en tête de la colonne. Le mode autonome ne la valide jamais.
- L'origine (audit et passe) reste sur le ticket après validation.

### Opérations sur un ticket **[choix de rédaction]**

- **Pause** : l'exécution en cours se termine, puis le ticket n'avance plus
  jusqu'à la reprise.
- **Annulation** : l'exécution en cours est arrêtée, la PR éventuelle est
  fermée, le worktree et la branche sont supprimés. Le ticket est archivé, pas
  effacé.
- **Pas de déplacement manuel entre colonnes** : ce sont les agents et les
  validations qui font avancer un ticket. L'utilisateur peut seulement
  réordonner les tickets dans une colonne, et renvoyer en arrière aux points
  d'arrêt.

### Échec d'une exécution **[choix de rédaction]**

- An agent run has no maximum duration.
- A failed run is retried once. On the second failure, the ticket stops and
  shows up in « À traiter » with the error.
- Un échec dû au quota n'est pas un échec : voir section 9.

### Priorités

When there is not enough room to launch everything, the order is:

1. the ticket closest to the end (Intégration, then Recette, then Revue…);
2. at equal step, the order in the column, which the user changes by drag and drop (bug or feature makes no
   difference).

Il n'y a pas de priorité entre projets : ils sont servis à tour de rôle.

## 7. Agents

### Cadre commun

- Un fichier par agent dans le dépôt de Newton : rôle, consignes, modèle, outils
  autorisés, partie de la fiche à écrire. Ces fichiers sont embarqués dans
  l'exécutable. Comme ils sont versionnés, l'Auditeur peut proposer des tickets
  pour les améliorer.
- Contexte neuf à chaque exécution. L'agent reçoit la fiche du ticket et
  travaille dans le worktree. La fiche est la seule mémoire transmise d'un agent
  à l'autre.
- Les conventions du projet viennent de son `CLAUDE.md`.
- Native skills and skills of the repository only, plus the `frontend-design`
  skill in the Designer's brief.

### Règles pour tous

- Rester dans le worktree du ticket.
- Demander en cas de doute au lieu de supposer.
- Ne jamais affirmer « c'est fait » sans montrer la preuve (sortie de commande,
  capture).
- Interdit de modifier ou supprimer un test pour le faire passer.
- Interdit de désactiver un contrôle de la CI.

### Contrôle des deux interdits par Newton

Les consignes ne suffisent pas, car en mode autonome personne ne regarde avant
la fusion. Newton fait un contrôle léger sur le diff du ticket :

- **Fichiers de CI touchés** : le ticket s'arrête et pose la question à
  l'utilisateur, même en mode autonome.
- **Tests existants modifiés ou supprimés** : Newton en donne la liste au
  Relecteur, qui doit justifier chaque cas par la spec. Sans justification, la
  remarque est bloquante.

### Les agents

| Agent | Modèle | Rôle | Écrit dans la fiche | Règles propres |
|---|---|---|---|---|
| Analyste | Fable pour une feature, Opus pour un bug | Transforme la demande en spec. Pour un bug, le reproduit et en trouve la cause d'abord. | Spec : besoin, critères d'acceptation, hors-périmètre, « touche l'interface : oui/non » | Critères vérifiables un par un. Hors-périmètre écrit noir sur blanc. |
| Designer | Opus | Conçoit les écrans, seulement si le ticket touche l'interface. | Design : une maquette visible | Réutiliser les composants et le style existants. Livrer une maquette, pas une description. |
| Architecte | Opus | Choisit l'approche technique et découpe en étapes. | Architecture : approche, fichiers touchés, étapes | La solution la plus simple qui satisfait la spec. Suivre les habitudes du code. Étapes petites et testables une par une. |
| Développeur | Sonnet | Code et teste dans le worktree. | Développement : résumé, commits, état des tests | TDD : le test échoue avant le code. Pour un bug, d'abord un test qui le reproduit. Un commit par étape. Rien hors de la spec. Tests et lint verts avant de rendre. |
| Relecteur | Opus | Relit le diff par rapport à la spec et à l'architecture. | Revue : remarques classées bloquantes ou non | Juger selon la spec, pas selon ses goûts. Seules les remarques bloquantes renvoient au Développeur. Vérifier que les tests testent vraiment quelque chose. |
| Testeur | Sonnet | Lance l'application et vérifie chaque critère d'acceptation. | Recette : un verdict et une preuve par critère | Captures d'écran avec le Chrome installé, sans affichage, sauf si le ticket n'a rien de visible. Ne jamais corriger le code : il constate et renvoie. |
| Éclaireur | Haiku | À l'ajout d'un projet, détermine comment le démarrer et le tester. | Fiche de lancement du projet | Voir ci-dessous. |
| Auditeur | Opus **[choix de rédaction]** | Audite Newton (ergonomie, fiabilité, usage, consommation de tokens) et propose des tickets. Projet Newton seulement. | Tickets dans « Propositions » | Voir section 14. |

Les modèles sont réglables par agent, sauf la règle dure sur Fable. L'Analyste
est le seul agent dont le modèle dépend du type de ticket.

### Fiche de lancement d'un projet

L'utilisateur ne saisit aucune configuration de lancement.

- À l'ajout d'un projet, l'Éclaireur explore le dépôt (README, scripts, fichiers
  Docker) et écrit comment démarrer et tester l'application.
- Les Testeurs partent de cette fiche. Si elle ne marche plus, le Testeur la
  corrige.
- S'il manque un secret ou un accès à un service externe, l'agent pose la
  question. La réponse est gardée dans la fiche de lancement.
- Newton attribue à chaque ticket une plage de ports libre et la transmet à
  l'agent.
- À la fin d'une exécution, Newton arrête tout ce que l'agent a lancé (serveur,
  conteneurs, navigateur).

### Questions

- L'agent signale une question dans son résultat final, puis son exécution se
  termine. Rien ne tourne pendant l'attente.
- Le ticket apparaît dans « À traiter ».
- Quand l'utilisateur répond, Newton reprend la même session avec la réponse
  (`claude -p --resume <session>`). Vérifié par essai : l'agent retrouve son
  contexte.

## 8. Lancement d'un agent

Forme constatée par essai :

```
CLAUDE_CONFIG_DIR=<dossier de l'abonnement> \
CLAUDE_CODE_OAUTH_TOKEN=<token de l'abonnement> \
claude -p "<consigne>" \
  --model <modèle de l'agent> \
  --output-format stream-json --verbose \
  --settings <réglages Newton : hooks> \
  --setting-sources project \
  --strict-mcp-config \
  --append-system-prompt-file <fichier de l'agent>
```

- Lancé dans le worktree du ticket, entrée standard fermée.
- `--setting-sources project` ignore les réglages personnels de l'utilisateur.
- `--strict-mcp-config` écarte les connecteurs liés au compte (constaté : sans
  elle, trois connecteurs claude.ai sont chargés).
- Ne pas utiliser `--bare` : elle ignore le token d'abonnement.
- Le flux `stream-json` donne : l'identifiant de session, un événement de quota
  (section 9), et un résultat final avec tokens, coût, durée et état d'erreur.
- Aucune demande de permission ne doit bloquer une exécution sans surveillance.
  Le hook de Newton autorise les commandes (constaté : `permissionDecision:
  "allow"`).

## 9. Abonnements et quotas

### Espace par abonnement

Chaque abonnement a un dossier propre, utilisé comme `CLAUDE_CONFIG_DIR`, et un
token saisi par l'utilisateur dans les réglages (obtenu par `claude
setup-token`, valable un an). Newton affiche la date d'expiration et prévient
avant l'échéance.

### Pondération

- Une valeur de 0 à 5 par couple projet/abonnement. 0 interdit l'abonnement au
  projet.
- Valeur par défaut pour un nouveau projet : 3 partout, donc pot commun.
  **[choix de rédaction]**
- **Choix de l'abonnement pour une exécution** : parmi les abonnements autorisés
  et non épuisés, celui de plus gros poids. À égalité, le moins consommé.
- **Arbitrage en cas de rareté** : quand un abonnement approche de sa limite
  (80 % de sa fenêtre **[choix de rédaction pour le seuil]**), ses tokens
  restants vont d'abord aux projets qui ont le plus gros poids dessus.
- Rien n'est réservé à l'avance.

### Lecture du quota

Constaté par essai : chaque exécution émet un événement `rate_limit_event` qui
donne, pour la fenêtre de 5 heures et la fenêtre de 7 jours, le taux
d'utilisation, l'heure de réinitialisation et un statut. Newton s'en sert pour
connaître le quota restant sans rien compter lui-même.

### Épuisement et reprise

- Quand un abonnement atteint sa limite, Newton note l'heure de
  réinitialisation et met l'exécution en pause.
- Une exécution coupée par le quota n'est pas un échec et ne compte pas dans les
  tentatives. Au passage suivant, elle suit la règle d'un lancement (poids,
  expiration, épuisement, arbitrage de rareté) : si un autre abonnement autorisé
  est utilisable, elle reprend tout de suite dessus. Sinon elle attend, puis
  reprend seule à la réinitialisation du premier abonnement qui se libère.
- La reprise se fait sur la même session, pour ne pas recommencer le travail.
  Le transcript reste dans le dossier de l'abonnement où la session est née. Sur
  ce même abonnement, la reprise se fait par identifiant de session. Sur un autre,
  elle se fait par le chemin du transcript, avec `--allow-account-switch`, et la
  consigne « Reprends là où tu t'es arrêté. ».
- **Repli.** Le changement de compte n'a pas été prouvé (voir section 17). Si la
  reprise sous un autre abonnement se termine par une erreur du CLI autre qu'un
  quota atteint, l'exécution refusée reste dans l'historique (état « refused »,
  avec son message), sans échec ni tentative comptée, et l'agent repart aussitôt
  sur le même abonnement avec une session neuve : consigne complète (fiche du
  ticket), worktree dans son état courant. Ce repli n'a lieu qu'une fois par
  coupure ; un transcript introuvable sous un autre abonnement mène directement à
  la session neuve.

### Comptage

Chaque exécution enregistre ses tokens, son coût, sa durée, son modèle, son
abonnement, son projet et son ticket. Chaque morceau d'une session reprise sous un
autre abonnement est une exécution distincte, comptée sur l'abonnement qui l'a
fait tourner.

## 10. Ressources de la machine

### Part de machine

- L'utilisateur règle une part de CPU et une part de RAM, en pourcentage.
- **Plafond dur** : tous les agents et leurs commandes tournent dans un groupe de
  processus limité par le système à cette part. Constaté par essai : une
  commande qui dépasse le plafond mémoire est tuée par le système, et le
  plafond CPU est respecté.
- L'apprentissage des poids sert à remplir le budget au mieux. Le plafond dur
  garantit que le reste de la machine reste fluide même si une estimation est
  fausse.

### Actions et poids

- Une action est une commande lancée par un agent. Une étape contient plusieurs
  actions : un Développeur en TDD lance les tests plusieurs fois.
- Une action est reconnue par sa commande normalisée dans un projet donné.
- Les commandes instantanées (`ls`, `git status`…) ne sont pas pesées.
- Un agent en cours d'exécution porte un poids fixe léger, car il occupe de la
  mémoire même quand il réfléchit.
- Une action jamais mesurée reçoit un poids estimé d'après les commandes proches
  du même projet ; sans commande proche mesurée, elle démarre au poids 3.

**Échelle [choix de rédaction]** : la capacité totale est de 10 points. Un poids
`w` signifie que l'action utilise jusqu'à `w × 10 %` de la part de machine, sur
la ressource la plus sollicitée (pic de RAM ou CPU moyen). Le poids 5 vaut donc
la moitié du budget. Une action plus lourde reste à 5 et est signalée dans les
mesures.

**Apprentissage [choix de rédaction]** : le poids d'une action est la tranche
d'une valeur haute (9e décile) de ses dernières mesures. Si une action dépasse
sa tranche, son poids remonte dès la fois suivante.
An action whose own measures are mostly light (at most 2 s, 100 MB of peak RAM
and 1 s of CPU time, for 9 out of 10 of the last 10 and for the latest one) has a
learned weight of 0; a weight of 0 is never estimated.

**Normalisation d'une action [choix de rédaction]** (paquet `internal/actweight`) :

1. Le dossier de travail de l'exécution est remplacé par `.` en limite de chemin
   (`…/9` ne touche pas `…/91`) : la même commande lancée depuis deux tickets
   donne la même action.
2. Les blancs hors guillemets sont réduits à un espace.
3. La ligne est coupée sur `&&`, `||`, `;` et `|` hors guillemets (`2>&1` n'est
   pas coupé).
4. Les segments non pesés sont retirés ; les autres sont recollés avec ` && `.
   S'il ne reste rien, la commande ne crée aucune action (elle reste mesurée).

Le reste (arguments, variables en préfixe, redirections) est gardé : deux
commandes qui diffèrent par un argument sont deux actions, mais elles peuvent
être proches.

**Close commands [choix de rédaction]**: each weighed command has at most one
**group**, read from its weighed segments, after the text of its heredocs
(`<<EOF`, `<<'EOF'`, `<<"EOF"`, `<<-EOF`) is removed: that text is never read as
commands. A heredoc without its closing line is left as is. Once that text is
removed, newlines separate commands too. If this reading reveals a weighed
segment that the command as written lacks, the action is built from it
(`cat > f <<EOF … EOF` then `go test ./...` and `make lint` is the action
`go test ./... && make lint`); else the action keeps its text as written,
heredoc included (`python3 - <<'EOF'`). The group is always read from the text
without heredocs. In order:

1. Leading `NAME=value` assignments are ignored if the value holds no `$`, quote,
   backquote or parenthesis.
2. The first remaining word must match `^[A-Za-z0-9_.+/-]+$`, else the next
   segment is tried. Its base name is kept (`/usr/bin/go` gives `go`).
3. The second word is added if it matches `^[a-z][a-z0-9_:-]*$` (`go test`,
   `make lint`); else the program stands alone (`python3`, `gofmt`). This is the
   **family** of the command.
4. For `go` only, the group adds a scope to the family: named test (a `-run` or
   `--run` flag, even with `./...`), whole project (a `./...` word), others (a
   named package, for instance).
5. No recognisable segment: no group.

Two commands are close if they have the same group in the same project. Measures
of another project are never used. Script words (`for i`) sometimes form a group:
this is accepted.

**Commandes non pesées** : premier mot parmi `ls cd pwd echo printf cat head tail
wc grep rg find sort uniq cut sed awk jq which mkdir rm cp mv touch true test [`,
ou deux premiers mots `git status|diff|log|show|branch|add|rev-parse`. La liste
est à un seul endroit du code (`unweighed`).

**Load and weight [choix de rédaction]**: the weight measures the RAM and CPU
taken, not the duration. The load of a measure is the highest of peak RAM ÷ RAM of
the share and average CPU (CPU time ÷ duration) ÷ cores of the share, with the
share set at the time of the computation. A measure shorter than 1 s
(`ShortMS = 1000`) counts with its RAM only; the duration serves no other purpose.
Band: 1 up to 10 %, 2 up to 20 %… 5 above; an exact bound goes to the lower band.
Weights are not stored: they are computed again on display. Only the last 10
usable measures count (known peak RAM and CPU time). The weight is the band of the
larger of two numbers: the 9th decile by rank of these measures, and the load of
the most recent one (which raises the weight from the next run on). A value above
50 % gives 5 and the « trop lourde » flag. On a project screen, an action without a
usable measure shows « 3 ? ». An agent has no weight. Constants: `Capacity = 10`,
`StartWeight = 3`, `History = 10`, `HeavyLoad = 0.50`.

**Weight of a command and origin [choix de rédaction]**, in this order of
priority:

1. `appris`: its action has at least one usable measure in the project; weight
   computed as above.
2. `estimé`: else, the same computation on the usable measures of its group (last
   10, 9th decile and most recent).
3. `départ`: else, 3.

An unweighed command weighs 0 and its origin is `aucune`. The origin is the one at
the time of the hook; it is recorded with the measure in the
`command_weight_origins` table. It is unknown for measures older than this table,
and for a command weighed while the project's measures could not be read (it gets
weight 3).

**Replay**: `newton rejeu [--data dossier]` applies the previous rule (learned,
else estimated by family, else 3; heredoc text read; CPU counted whatever the
duration) then the current one to the recorded commands, each with only the
measures finished before it reached the hook. Both are judged against the same
real load, the current one. Commands weighed by the current rule only (after a
heredoc) are not compared, though it learns from them. For each rule it gives commands per origin,
underestimated (weight below the band of the measured load), among them those of
band 4 or 5, overestimated, and commands under 1 s (duration and CPU time) of
weight 3 or more; then the split per origin of the recorded weights of 3 (recorded
origin, else learned from the same action, or start). The database is opened
read-only; the replay works on a temporary copy without secrets, deleted at the
end, and gives no command text.

### Ordonnancement

Newton prend deux décisions, indépendantes l'une de l'autre (ticket #38).

1. **Démarrer une exécution d'agent**, si le nombre d'agents en cours est sous la
   limite réglée (et s'il y a du quota). Les points ne comptent pas.
2. **Laisser passer une commande**, si son poids rentre dans les points libres
   d'une capacité de 10 points. Les points utilisés sont le poids des commandes
   pesées en cours, et rien d'autre. Sinon la commande attend son tour, dans
   l'ordre des priorités. L'agent ne voit qu'une commande plus longue.

La limite d'agents est un réglage global : **5 par défaut, de 1 à 20**, modifiable
dans les Réglages. Elle compte les exécutions de tickets, les Éclaireurs et
l'Auditeur, pas l'intégration. Le moteur la relit à chaque tour : une hausse
s'applique sans redémarrage ; une baisse n'arrête aucun agent, et aucun ne
démarre tant que le nombre en cours n'est pas repassé sous la limite. Les agents
ne tenant aucun point, une commande de poids 5 au plus passe toujours dès que les
autres commandes sont finies. Il n'y a pas de limite de tickets en cours par
projet.

Règles de la file (décidées avec l'utilisateur, ticket #10) :

- **Poids d'une commande** : au moment où elle se présente au hook, le poids
  appris de son action dans son projet, sinon estimé d'après les commandes
  proches, sinon 3 (voir « Actions et poids »). Il ne
  change plus tant que la commande attend ou tourne. Une commande non pesée
  (uniquement des commandes instantanées) vaut 0 point et passe toujours, même
  si d'autres attendent.
- **Commandes d'arrêt** (ticket #32) : `kill`, `pkill` et `killall` sont des
  commandes non pesées, pour qu'un agent puisse arrêter sa commande lente même
  file pleine. Une commande mixte (un arrêt et une commande pesée) garde un poids
  et attend son tour. Pour une commande qui contient un arrêt, le découpage coupe
  aussi sur un retour à la ligne et sur un `&` seul, et ignore les commentaires.
- **Ordre de priorité et dépassement** (ticket #53): the queue is read in the order of section 6 (Scouts first,
  then the ticket closest to the end, projects in turn, order in the column, arrival order) and every command that
  fits in the free points passes, even if a command with a higher priority that does not fit is waiting before it. A
  command that has been waiting for **10 minutes** is protected: no weighted command ranked behind it passes before
  it. Higher-priority commands may still pass if they fit in the free points. La file est
  réexaminée à chaque point rendu et après un passage forcé.
- **Returning points** (ticket #100): a command keeps its points until the end of
  its shell, whether it finishes, is killed (signal, stop after 60 minutes,
  memory cap) or its run is stopped or cancelled. A queued command whose run stops
  leaves the queue without passing. `run_in_background` is refused: the hook
  answers « deny » and tells the agent to use the foreground, or `&` for a server.
- **Processes left behind** (ticket #100): if the group of a command is still
  populated at the end of its shell, its points are replaced by those of what is
  left. They are kept until the first reading, then computed every 5 s from the
  highest of the RAM held now (`memory.current` less the file cache) and the
  average CPU since the previous reading, as a part of the machine share: 0 up to
  5 %, the usual band beyond. A command without weight is followed too. Nothing is
  stopped when they go over the capacity. They come back when the group is empty or
  the run ends. Without a cap, they are 0. The measure still waits for the empty
  group and keeps the weight of the command.
- **Never blocked by them** (ticket #100): when no foreground command holds points
  and commands are still waiting, the first one in queue order passes although it
  does not fit; it then holds foreground points, so only one passes this way at a
  time.
- **Commande jamais démarrée** (ticket #32) : le CLI peut refuser une commande
  après la réponse du hook. Une commande admise qui n'a pas démarré au bout de
  **30 s** rend ses points. Son jeton reste : si elle démarre plus tard, elle est
  de nouveau comptée, même au-delà de la capacité, et mesurée.
- **Bash tool timeout** (ticket #100): at the end of its timeout the CLI moves a
  command to the background. The hook therefore writes a `timeout` of 2 hours in
  every Bash call, and the settings of the agents raise the ceiling of the CLI
  (`BASH_MAX_TIMEOUT_MS`) to the same value. Newton itself stops a command 60
  minutes after its start (queue time not counted): it writes a message on the
  error output of the shell, then kills the group (`cgroup.kill`) or, without a
  group, the shell, its descendants and its session.
- **Queue that stopped moving** (ticket #32): if the queue is not empty and no
  weighted command has passed for **10 minutes** (counted again when the queue
  stops being empty), the « Projets » page shows a warning with the duration and
  the commands that hold points, processes left behind included (ticket #100). Since ticket #91 the top bar also says it on every
  screen. Rien n'est ajouté dans « À traiter ».
- **Redémarrage de Newton** : l'état est en mémoire. Après un redémarrage il n'y
  a plus aucune commande comptée ni en attente.
- **Waiting and durations**: waiting time does not count in the measured
  duration of a command. An agent run has no maximum duration.
- **Attente très longue** : le délai du hook est de 24 heures. Cinq minutes avant,
  une commande encore en attente passe de force : elle est comptée pour son poids
  et mesurée normalement, les points utilisés peuvent alors dépasser 10 jusqu'à sa
  fin (aucune autre commande pesée ne passe d'ici là), l'écran signale le
  dépassement, et l'exécution n'échoue pas.

### Mécanisme

Constaté par essai :

- Un hook `PreToolUse` sur l'outil Bash reçoit chaque commande avant son
  exécution. Il peut attendre, puis réécrire la commande (`updatedInput`).
- La commande réécrite passe par un enrobage Newton qui l'exécute dans un
  sous-groupe de processus et relève la durée, le pic de RAM, le temps CPU et
  les arrêts forcés par le plafond.
- L'agent ne voit pas la réécriture : interrogé ensuite, il cite sa commande
  d'origine.
- Le temps d'attente dans le hook n'est pas compté dans la durée de la
  commande.
- Délai du hook : 10 minutes par défaut, réglable. Une attente de 11 minutes
  avec un délai porté à 15 minutes a fonctionné : la commande s'est exécutée
  ensuite et l'agent a terminé normalement. Newton fixe ce délai à **24 heures**
  (**[choix de rédaction]** : seule l'attente de 11 minutes a été éprouvée, pas
  une attente proche de 24 heures).

Construit ainsi : le hook parle à Newton par un socket Unix. Newton accuse
réception tout de suite (un Newton muet reste détecté en 3 secondes), puis
répond quand la commande peut passer. La fermeture de la connexion (hook tué)
retire la commande de la file ; si Newton s'arrête, le hook ne reçoit rien et la
commande passe sans être mesurée. Le hook abandonne une minute avant son délai.

### Docker réservé aux agents

Constat sur la machine cible : Docker tourne en mode système, avec des
conteneurs de l'utilisateur déjà actifs. Un conteneur lancé par un agent
échapperait au plafond, survivrait à l'arrêt de l'agent, et l'agent pourrait
arrêter ou supprimer les conteneurs de l'utilisateur.

Décision : un second service Docker, sans droits administrateur, séparé de
celui de l'utilisateur et lancé dans la part de machine de Newton. C'est le
seul que voient les agents (variable `DOCKER_HOST`).

- Les conteneurs des agents sont soumis au plafond dur.
- Ils sont arrêtés à coup sûr à la fin de l'exécution.
- Les conteneurs de l'utilisateur sont invisibles pour les agents.
- Coût accepté : une installation faite une fois, et un cache d'images séparé.

Ce service est mis en place dès l'étape 1, à cause de l'accès aux conteneurs de
l'utilisateur. Son rattachement au plafond dur arrive avec l'étape 3.

## 11. Git et intégration

- Un projet est un clone propre à Newton : l'utilisateur donne l'adresse du
  dépôt GitHub et Newton clone dans son espace. Newton ne touche jamais au
  dossier de travail de l'utilisateur, qui récupère le résultat par `git pull`.
  Les worktrees partent de la branche principale du dépôt distant.
- Tout passe par `gh`.
- Un ticket a une branche et un worktree, créés à l'entrée en Spécification et
  supprimés après fusion.
- **Intégration** : Newton pousse la branche, ouvre la PR, surveille la CI et
  fusionne dès qu'elle est verte.
- CI rouge ou conflit : retour au Développeur avec les logs de la CI (voir
  section 6).
- Projet sans CI : fusion directe après ouverture de la PR, avec un
  avertissement visible sur le projet. **[choix de rédaction]**
- Méthode de fusion : squash par défaut, réglable par projet.
  **[choix de rédaction]**
- Newton est lui-même hébergé sur le dépôt personnel de l'utilisateur.

## 12. Interface

### Principes

- Légère avant tout. Une action principale par écran, le détail à un clic.
- Les indicateurs permanents sont réduits au minimum : une jauge machine et un
  état par abonnement, dans la barre du haut.
- Pages HTML produites par le serveur Go, mises à jour en direct par un peu de
  JavaScript.
- Un onglet n'affiche jamais un contenu d'une autre version que son script : à un
  changement de version, il recharge la page entière, une fois la saisie en cours
  finie ou abandonnée. Le script déclare ses relectures par l'en-tête
  `X-Newton-Direct` ; une relecture par script sans lui vient d'une version
  antérieure, et le serveur n'y met dans `<main>` qu'une demande de rechargement.
  Le script et les styles ne sont pas gardés en cache.

### Trois onglets

| Onglet | Contenu |
|---|---|
| À traiter | Tout ce qui bloque sur l'utilisateur, tous projets confondus : questions, specs à valider, recettes à valider, propositions de l'Auditeur (après les tickets plus avancés). Liste à gauche, détail et réponse à droite. Le détail montre tout ce que la décision engage : pour une spec, la spec, le design (s'il existe) avec ses maquettes et fichiers, et l'architecture ; pour une recette, le verdict du Testeur, le texte et les captures. |
| Projets | Vue d'ensemble : une ligne par projet, le nombre de tickets à chaque étape, ce qui tourne en ce moment. Un clic sur une ligne ouvre le Kanban du projet. Dans le bloc « Machine », chaque commande tient sur une ligne coupée par « … », qu'un clic déplie. |
| Mesures | Métriques et journaux (section 13). |

Entre « À traiter » et « Projets », la barre porte en plus un lien au nom du dernier projet consulté (kanban, fiche ou journal), vers son Kanban ; sans consultation, il n'apparaît que s'il n'existe qu'un projet.

**Accueil** : « À traiter » s'il y a quelque chose à traiter, sinon « Projets ».

Les réglages (part de machine, abonnements, pondérations, modèles, projets)
sont sur une page à part, accessible par une icône. **[choix de rédaction]**

### Kanban d'un projet

Une colonne par étape. Une carte montre le type (feature ou bug), le titre et un
état court : agent en cours, attente de validation, question, pause pour quota
avec l'heure de reprise, CI en cours.

Le tableau prend toute la largeur de la fenêtre. Les colonnes sont égales et ne descendent pas sous 220 px : au-delà,
le tableau défile horizontalement.

La colonne « Terminé » ne montre que les 10 derniers tickets fusionnés, le plus
récent en haut ; son compteur donne le nombre total de tickets terminés.

In every other column, a card can be dragged with the mouse to another place in the same column. The new order is
saved (`POST /tickets/{id}/deplacer`) and decides which ticket goes first.

### Fiche d'un ticket

- Les six parties sont des onglets. La fiche s'ouvre sur l'étape en cours.
- En haut : l'interrupteur « Autonome » et un lien « Journal » vers le détail
  des exécutions et des actions (durées, tokens, commandes).
- Aux points d'arrêt : deux boutons, valider ou demander une modification avec
  un commentaire.
- La recette affiche un verdict et les captures d'écran par critère.

Les maquettes validées sont dans `.superpowers/brainstorm/` (écran d'accueil
option B, vue d'ensemble option B, fiche option A).

## 13. Mesures et journaux

Un seul système de collecte, en local dans SQLite. Il sert à l'apprentissage des
poids, au suivi des quotas et à l'auto-amélioration.

| Famille | Ce qui est enregistré |
|---|---|
| Usage de l'interface | Each user action, its screen, its journey clicks (everything since the previous action, browsing included), its frequency; the screen clicks are derived when reading |
| Exécutions et actions | Durée, tokens, coût, CPU, RAM, poids, temps d'attente, résultat, allers-retours, questions posées |
| Technique | Erreurs du serveur, échecs et relances d'agents, pauses pour quota, arrêts forcés par le plafond |

Accès : l'utilisateur par l'onglet « Mesures » (à venir), les agents en lecture seule par
la commande `newton mesures <vue>` (vues `journal`, `executions`, `commandes`, `usage`,
`tokens`), qui lit l'instance qui les a lancés et ne donne jamais token, secret, texte
saisi, cause d'échec, message du journal ni texte de commande.

### Journal technique, retours et attentes **[choix de rédaction]**

- **Attente des commandes.** Chaque mesure de commande porte le temps passé dans
  la file d'attente (en millisecondes), le poids avec lequel elle a été comptée et
  l'origine de ce poids (voir « Actions et poids »). Une commande non pesée a 0, 0
  et l'origine `aucune`. Les mesures d'avant la migration ont ces deux
  valeurs « inconnues », distinctes de zéro.
- **Événements.** Chacun a une date, un type, un message, et le projet, le ticket,
  l'exécution et l'abonnement quand ils existent. Types (liste fermée) :
  `erreur_serveur`, `echec`, `relance`, `pause_quota` (avec l'abonnement et
  l'heure de reprise), `reprise_quota`, `bascule`, `repli_session_neuve`,
  `arret_plafond` (un par exécution, avec le nombre d'arrêts) et
  `commande_forcee` (avec la durée d'attente et le poids). Un arrêt voulu (arrêt
  de Newton, annulation du ticket) n'est ni un échec ni une relance.
  `attente_inactive` (at most one per run, with the duration): the agent has
  waited 20 minutes in a row for commands that use almost no CPU; nothing is
  stopped (see « Idle wait warning » in `README.md`).
  `relance_ci` (failed checks run again, once per commit), then its outcome,
  `relance_ci_verte` or `relance_ci_echec`, or `relance_ci_impossible` with the
  reason; they are counted apart from `relance`.
  `suspension_debut` and `suspension_fin` (one pair per suspension of launches for an update, the end with its
  cause; see « Suspended launches » in `README.md`).
- **Aucun texte recopié.** Les messages sont rédigés par Newton. Ils ne
  contiennent ni texte du CLI, de git ou de gh, ni commande, ni fiche de
  lancement, ni journaux de CI : un échec renvoie à son exécution, dont l'erreur
  est dans `runs.error`. Seule exception, une erreur interne du serveur garde son
  texte, avec la valeur exacte de chaque token d'abonnement masquée. Les erreurs
  continuent d'aller aussi sur la sortie d'erreur.
- **Returns to the Developer.** Every return is recorded with its date, its ticket and its origin: Reviewer,
  Tester, CI, conflict or user (action « Renvoyer au développement »). For the Reviewer and the Tester, the run of
  the verdict is referenced. These returns are never erased. The number of questions of a run is read through the
  `run_questions` view.
- **Conservation.** Les événements du journal technique sont gardés **90 jours**
  (constante `store.EventRetention`) ; Newton supprime les plus anciens au
  démarrage, et seulement à ce moment. Les mesures, les exécutions, les
  questions et les retours datés ne sont pas purgés.

### Usage de l'interface **[choix de rédaction]**

Table `usage_actions` (migration 012), une ligne par action de l'utilisateur. L'onglet
The « Mesures » screen (« Usage de l'interface » view) ranks actions and screens, with two average
click counts per action (journey clicks and screen clicks, below); agents read this data with
`newton mesures usage` (see « Lecture des mesures par les agents » in the README).

- **Champs.** `at` (date UTC, RFC 3339) ; `screen` : `a_traiter`, `projets`, `kanban`,
  `fiche`, `journal`, `reglages` ou `mesures` (migration 013 ; l'onglet « Mesures » compte
  une ouverture d'écran par vue, quels que soient la famille, l'axe, la période ou la page) ;
  `part` : la partie de la fiche affichée (`spec`,
  `design`, `architecture`, `developpement`, `revue`, `recette`) quand l'écran est la fiche,
  sinon vide ; `action` (liste ci-dessous) ; `result` : `acceptee` ou `refusee` (formulaire
  invalide, ticket qui n'attend plus cette action) ; `project_id` et `ticket_id` quand il y
  en a ; `journey` (identifiant du parcours), `rank` et `clicks` (règle plus bas). La base
  refuse par `CHECK` un écran, une partie, une action ou un résultat hors liste.
- **Actions (liste fermée).**
  - Ouvertures : `ouvrir_ecran` (l'écran noté est celui qui s'ouvre ; choisir un ticket dans
    « À traiter » et changer d'onglet de la fiche en font partie), `ouvrir_piece` (pièce
    jointe ou capture), `ouvrir_pr` (lien de la PR).
  - Création : `creer_projet`, `creer_ticket`.
  - Request of a Backlog ticket: `modifier_demande` (« Modifier la demande » saved on the sheet).
  - Points d'arrêt : `repondre`, `valider`, `demander_modification`, `renvoyer`,
    `relancer`, `autoriser_ci`.
  - Menu de la fiche : `mettre_en_pause`, `reprendre`, `regler_autonome_ticket`,
    `passer_premier`, `annuler`.
  - Page du projet : `regler_autonome_projet`, `regler_fusion`,
    `refaire_fiche_lancement`, `regler_poids`, `reordonner` (a card dropped on the Kanban).
  - Réglages : `regler_part_machine`, `regler_limite_agents`, `ajouter_abonnement`,
    `tester_abonnement`, `remplacer_token`.
  - Propositions : `valider_proposition`, `rejeter_proposition`.
  - Newton update: `reprendre_lancements` (resume the launches suspended while an update waits).
  Une action lancée depuis un autre écran que la fiche (« Valider » depuis « À traiter »)
  porte l'écran d'où elle est partie.
- **Nombre de clics.**
  - Un *parcours* commence à l'arrivée dans l'interface : première action dans un onglet du
    navigateur, ou première action après 30 minutes sans geste dans cet onglet. Il est tenu
    par la page, dans `sessionStorage` (propre à chaque onglet) : identifiant, rang, clics.
  - Compte pour un clic : un clic (ou son équivalent au clavier) sur un lien, un bouton ou
    un titre dépliable. Un clic dans le vide ou dans un champ de saisie ne compte pas. Un
    chargement qui ne suit pas un clic sur un lien de l'onglet (retour arrière ou avant,
    rechargement, adresse saisie, première arrivée) compte pour un clic, et pour une
    ouverture d'écran.
  - `clicks` d'une action : les clics faits depuis la dernière action qui n'est pas une
    ouverture (`ouvrir_*`), ou depuis le début du parcours, le clic qui déclenche l'action
    compris. Les ouvertures portent le compte courant, qui ne repart pas de zéro.
  - `rank` : le rang de la ligne dans le parcours (1, 2, 3…), pour recompter depuis
    l'arrivée. Exemple : arrivée sur « Projets » (rang 1, 1 clic), clic sur un projet
    (rang 2, 2 clics), « Nouveau ticket », « Créer le ticket » : `creer_ticket`, rang 3,
    4 clics ; l'action suivante repart de zéro.
  - **Screen clicks** (second number, `clicks` keeps its meaning of journey clicks): the clicks
    made since the last screen opening (`ouvrir_ecran`, which includes switching a tab of the
    ticket or a view of « Mesures ») of the same journey, or since the previous action if no
    screen was opened in between; the click that triggers the action is included. Opening an
    attachment or a PR (`ouvrir_piece`, `ouvrir_pr`) does not reset the count. The same rule
    applies to opening rows. Example: « Réglages » opened at click 45, then the automatic update
    switch: `regler_maj_auto` has 46 journey clicks and 1 screen click.
    - It is computed when reading, from the recorded rows (nothing is added to the database, so
      older rows have it too), over the whole journey, whatever period or project is asked for.
    - It is **unknown**, never zero, when the journey, rank or clicks of the row are NULL, when
      a rank is missing between the row and its reference (the screen opening or the previous
      action: lost beacon, action answered with a 404, purged rows), when the reference has
      NULL clicks, or when the result is zero or negative. Unknown rows are left out of the
      average and counted apart.
  - **Limites acceptées.** Plusieurs onglets : chaque onglet a son parcours, et un onglet
    ouvert depuis un autre en commence un neuf, sans reprendre ses clics (un garde sur
    `window.name` écarte le `sessionStorage` recopié). Retour arrière : il compte pour un
    clic, sans annuler les clics déjà comptés. Un lien qui ne fait que changer le
    `#ancre` de la page n'ouvre rien. Quand le nombre de clics ne peut pas être connu
    (JavaScript coupé, stockage de la page inutilisable), l'action est enregistrée avec
    parcours, rang et clics **NULL**, « inconnu », distinct de zéro, et l'écran de la route
    par défaut. Le nombre mesure le chemin réellement suivi, pas le plus court possible.
- **Ce qui n'est pas une action de l'utilisateur.** Seul un geste fait dans une page affichée
  par un navigateur est enregistré. Les actions (formulaires) ne sont relevées que si la
  requête porte `Sec-Fetch-Mode: navigate`, que les navigateurs seuls envoient : curl, un
  script ou un agent obtient la même réponse et l'action est exécutée, sans ligne. Les
  ouvertures sont signalées par la page elle-même (balise `POST /usage`, envoyée par
  `newton.js`, acceptée seulement avec `Sec-Fetch-Site: same-origin`) : sans navigateur, pas
  de JavaScript, donc pas de ligne. Ainsi ne laissent aucune trace : la mise à jour en
  direct (`/version`, rechargement en place, `/tickets/{id}/etat`), `/healthz`, les
  fichiers statiques, les images qu'une page charge, les adresses inconnues (404), et la
  page affichée à la suite d'une action (la page pose un drapeau à l'envoi du formulaire ;
  pour `/`, la redirection n'exécute aucun script et seul l'écran d'arrivée compte). Une
  page qui se déplace seule (ticket annulé ailleurs) ne compte pas non plus. Limite : un
  navigateur piloté par un agent est vu comme un utilisateur ; les agents ne pilotent que
  l'instance de test, qui a sa propre base, et la copie isolée de la passe ergonomie, qui
  ne collecte rien (section 14).
- **Aucun contenu saisi.** Ni réponse, commentaire, titre ou description de ticket, nom ou
  adresse de projet, nom d'abonnement, token, valeur de poids ou de part de machine, nom
  de pièce, paramètre d'adresse ou message d'erreur. Les valeurs textuelles viennent de
  listes fermées ; le paramètre `_u` (`parcours.rang.clics.écran`) et la balise sont lus
  par des règles strictes (hexadécimal, entiers, listes), le reste est ignoré.
- **Ne jamais gêner l'interface.** Les lignes passent par une file de 256 entrées, écrite
  par une seule goroutine : l'ajout ne bloque jamais, et si la file est pleine (base
  bloquée) la ligne est abandonnée. Un échec d'écriture est signalé sur la sortie d'erreur
  du serveur, sans contenu saisi, et ne change ni statut ni page. Ces écritures ne font
  pas bouger le compteur de la mise à jour en direct (`Store.Changes`) : sinon chaque
  ouverture ferait recharger toutes les pages ouvertes.
- **Conservation.** Les données d'usage sont gardées **90 jours** (constante
  `store.UsageRetention`). Newton supprime les plus anciennes au démarrage, puis toutes les
  24 heures tant qu'il tourne ; la purge ne touche aucune autre table.
- **Instance de test.** Elle enregistre dans la base de son propre dossier de données,
  jamais dans celle de l'instance réelle.
- **Lecture : fréquence.** Deux requêtes, sans jointure, entre deux dates (début compris,
  fin exclue) :

  ```sql
  SELECT action, COUNT(*) AS n FROM usage_actions WHERE at >= ? AND at < ? GROUP BY action ORDER BY n DESC
  SELECT screen, COUNT(*) AS n FROM usage_actions WHERE at >= ? AND at < ? GROUP BY screen ORDER BY n DESC
  ```

  Les dates sont au format de `at` (par exemple `2026-12-01T00:00:00Z`). The average journey
  clicks of an action are read the same way, on `clicks` (leaving out NULLs). The average screen
  clicks need the previous rows of each journey: the command and the screen share one SQL
  fragment (`screenClicksCTE` in `internal/store/usage.go`), joined on the row `id`.

## 14. Auto-amélioration (projet Newton seulement)

### Auditeur

- **Déclenchement** : à la demande (bouton du projet Newton, même si le tableau
  n'est pas vide), ou automatiquement, au plus une fois par semaine : au plus tôt
  7 jours après la fin ou l'abandon du dernier audit, quel qu'il soit, et
  seulement quand aucun ticket non archivé du projet Newton n'est entre Backlog
  et Intégration (en pause compris, propositions exclues). Sans audit passé, il
  part dès que le tableau est vide. Il n'y a jamais deux audits à la fois.
- **Separate passes**, each a distinct run, all four always played one after
  the other in this order, followed by a selection:
  - fiabilité : il lit les erreurs et les échecs d'agents ;
  - usage : il lit les métriques (features les plus utilisées, nombre de clics) ;
  - tokens : il lit la consommation par agent, par étape, par modèle et par
    projet (contexte de base, part de cache, allers-retours, relances), et
    propose comment la réduire : consignes plus courtes, outils retirés,
    modèle plus léger pour un agent, découpage différent d'une étape.
  - ergonomie : il parcourt dans un navigateur sans affichage **une copie
    isolée de l'instance réelle** et propose des améliorations (action
    principale difficile à trouver, trop de clics, libellé obscur, écran
    surchargé, défaut d'accessibilité), avec une capture d'écran jointe à
    chaque proposition.
- **Copie isolée** (passe ergonomie) : ses actions sont de simples
  formulaires, un clic sur l'instance en service annulerait un ticket ou
  changerait un réglage. Newton sert donc lui-même, sur un port de
  l'exécution, une copie de la base et des pièces prise au début de la passe,
  avec un moteur dont la boucle n'est jamais démarrée : ni agent, ni
  intégration, ni `gh`, ni `git push`. La copie ne contient ni token, ni
  dossier de configuration du CLI, ni fiche de lancement, ni réponse de
  l'utilisateur à une question ; les titres et descriptions des tickets y
  sont. L'Auditeur ne lit jamais les fichiers de données réels.
- **Navigateur** : la commande `newton navigateur` pilote le Chrome installé
  sur la machine par son protocole de débogage, sur un tube, sans Node ni
  téléchargement. Chrome n'atteint que la copie. Sans Chrome, la passe échoue
  avec un message qui le dit.
- **Nettoyage** : à la fin de la passe, quelle qu'elle soit, la copie et le
  navigateur sont arrêtés et le dossier `<données>/audit/` est supprimé ;
  après un arrêt brutal, au démarrage suivant.
- **Candidates and reserve**: a pass has no limit and only records
  *candidates*. Those neither created nor discarded form, after their audit,
  the reserve: kept without limit, invisible on screen except for its count.
- **Selection**: a fifth run, on the candidates of the audit and the reserve,
  skipped when both are empty. The Auditor checks that reserved candidates are
  still relevant (with the isolated copy when one of them comes from the
  ergonomics pass), discards outdated ones, duplicates and known subjects, and
  ranks at most 5. A candidate it does not cite stays in reserve.
- **Output**: tickets in the « Propositions » column, created in one
  transaction at the end of the selection, each with the audit and pass that
  found it. The user accepts (the ticket goes to the Backlog) or rejects with a
  reason.
- **Safeguards**: at most 5 proposals per audit. An ergonomics candidate
  without a valid capture is a malformed result, as is an unknown or repeated
  candidate number. The prompt carries the rejections with their reason, the
  pending proposals, the open tickets and the known candidates, and Newton
  never creates a title identical to a rejection (case and surrounding spaces
  ignored).
- **Failure**: a pass or selection that fails (error, malformed
  result or question) is retried once. On the second failure the audit stops
  and « À traiter » offers « Relancer » (from the failed step) or
  « Abandonner », which creates nothing and leaves the candidates in reserve.
  A quota cut or a stop of Newton is not a failure.

### Mise à jour de Newton par lui-même

- La version en service est un exécutable installé dans le dossier de données
  (`maj/versions/<commit>/`), désigné par le lien `maj/newton`. Les worktrees
  des tickets Newton ne sont jamais l'instance en service, et le dépôt de
  l'utilisateur n'est que lu.
- Le service lance ce lien en mode **lanceur** (`newton lanceur`), installé une
  fois par `newton installer`. Sans lanceur, et sur l'instance de test, Newton
  ne fait que signaler.
- La recette d'un ticket Newton se fait sur une seconde instance isolée : autre
  port, base de test, sans vrais abonnements.
- **Déclenchement** : `main` du dépôt distant est en avance sur la version en
  service, vu juste après la fusion d'un ticket Newton ou à la vérification de
  15 minutes. Interrupteur dans les réglages, coupé au départ ; un bouton
  demande la mise à jour à la demande.
- **Moment calme**, attendu et jamais provoqué : aucun agent (Éclaireur et
  audit compris), aucune commande en attente de points, aucune intégration.
- **Newton** construit le commit visé dans `maj/source`, puis s'arrête avec un
  code de sortie réservé. **Le lanceur** sauvegarde la base, démarre la nouvelle
  version et la contrôle de l'extérieur : une version cassée n'a jamais à se
  remplacer elle-même.
- **Contrôle** (2 minutes au plus) : processus en vie, interface qui répond,
  commit visé, schéma attendu, base intègre, nombres de projets et de tickets
  égaux à ceux de la sauvegarde. Jusqu'à la confirmation, la nouvelle version ne
  lance aucun agent et n'accepte aucune action.
- **Retour arrière** : si elle ne démarre pas ou échoue au contrôle, le lanceur
  restaure la base et relance l'ancien exécutable. Une bascule interrompue est
  traitée de même au démarrage suivant.
- **Échec** (construction, sauvegarde, démarrage, contrôle) : un ticket de bug
  par version au Backlog du projet Newton ; la version n'est plus retentée
  seule. Une construction impossible à tenter (dépôt injoignable, outil absent)
  est reportée, sans ticket.
- Le lanceur n'est remplacé qu'au redémarrage suivant du service.
- Tout l'état est dans SQLite : après un redémarrage, Newton retrouve ses
  tickets et relance les exécutions interrompues.

## 15. Étapes de construction

| Étape | Contenu | Construit par |
|---|---|---|
| 0. Essais | Faits (section 17). | Rédacteur, jetable |
| 1. Socle | Projets, tickets, worktrees, les six agents et l'Éclaireur, questions, points d'arrêt, mode autonome, PR et CI, les écrans « À traiter », « Projets », Kanban et fiche. Un seul abonnement. Limite simple de deux agents à la fois, sans poids. | À la main, avec l'utilisateur |
| 2. Abonnements | Plusieurs abonnements, pondérations, lecture du quota, pause et reprise | Newton, via ses tickets |
| 3. Ressources | Part de machine, plafond dur, interception des commandes, poids appris, file d'attente | Newton |
| 4. Mesures | Métriques d'usage, journal, onglet « Mesures » | Newton |
| 5. Auto-amélioration | Auditeur, colonne « Propositions », mise à jour automatique avec retour arrière | Newton |

Dès l'étape 1, chaque exécution enregistre déjà ses tokens, son coût et sa
durée, puisque le CLI les fournit gratuitement.

### Ce que l'étape 1 doit contenir pour que Newton se construise ensuite **[choix de rédaction]**

- **Essai préalable** : avant tout le reste, vérifier qu'un token d'abonnement
  fonctionne avec un dossier de configuration dédié. En cas d'échec, le repli
  est une connexion interactive faite une fois dans le dossier de chaque
  abonnement, ce qui garde l'isolation. Le repli sur la configuration
  personnelle de l'utilisateur est exclu.
- **Docker réservé aux agents** : installé et utilisé par les agents (section
  10).
- **Instance de test** : Newton peut démarrer en mode test (autre port, base de
  test, faux exécutable `claude` qui rejoue des réponses). C'est ce que le
  Testeur lance pour la recette d'un ticket Newton.
- **CI du dépôt Newton** : tests, lint et construction, en place avant le
  premier ticket traité par Newton.
- **Mise à jour manuelle** : jusqu'à l'étape 5, Newton signale qu'une nouvelle
  version est disponible sur la branche principale, et l'utilisateur la
  construit et redémarre par une commande. Cela reste le cas sans le lanceur
  (section 14).
- **Quota** : la pondération et la bascule entre abonnements sont à l'étape 2,
  mais dès l'étape 1, quand l'abonnement atteint sa limite, toutes les
  exécutions se mettent en pause et reprennent seules à l'heure de
  réinitialisation.

## 16. Laissé au constructeur

- Le schéma de la base et l'emplacement des données sur le disque.
- La forme exacte du résultat qu'un agent rend à Newton (partie de fiche,
  verdict, question).
- Le stockage des pièces jointes de la fiche (maquettes, captures d'écran).
- La normalisation des commandes pour reconnaître une même action.
- La liste initiale des commandes non pesées.
- Le moyen d'empêcher un agent d'écrire hors de son worktree (bac à sable de
  Claude Code ou autre), sous la contrainte qu'aucune demande de permission ne
  bloque une exécution.
- Le stockage des tokens d'abonnement et des secrets des fiches de lancement
  (en local, lisibles par l'utilisateur seul).
- La réduction du contexte de base d'une exécution. Constaté : environ 23 000
  tokens par tour avant tout travail, à cause des outils et skills chargés par
  défaut.

## 17. Résultats des essais

Faits le 2026-12-20 sur la machine cible, CLI 2.1.353.

| Sujet | Résultat |
|---|---|
| Plafond mémoire | Vérifié. Une commande demandant 600 Mo sous un plafond de 200 Mo est tuée, et l'arrêt est comptabilisé. |
| Plafond CPU | Vérifié. Sous un plafond de 50 %, 614 ms de CPU s'étalent sur 1 155 ms. |
| Mesure d'une commande | Vérifié. Durée, pic de RAM et temps CPU sont lus sur le groupe de processus. |
| Interception par hook | Vérifié. La commande est retardée, réécrite, plafonnée et mesurée, sans que l'agent le voie. |
| Quota restant | Vérifié. L'événement `rate_limit_event` donne l'utilisation et l'heure de réinitialisation des fenêtres de 5 heures et de 7 jours. |
| Tokens et coût | Vérifié. Le résultat final les donne, par modèle. |
| Reprise de session | Vérifié avec le même compte. |
| Isolation des skills | Vérifié. Un dossier de configuration vide ne charge que les skills natifs, aucun plugin personnel et aucun connecteur. |
| Attente longue dans le hook | Vérifié. Une commande a attendu 11 minutes avant de passer, sans erreur ni coût en tokens pendant l'attente. **Non essayé** : une attente proche du délai de 24 heures réglé par Newton (ticket #10), sur laquelle repose le passage forcé. |
| Token d'abonnement avec dossier vide | Non essayé (il faut un token). Documenté comme supporté. |
| Reprise sous un autre abonnement | Partiel (CLI 2.1.353, essai du 2026-12-21 avec deux dossiers de configuration vides, sans connexion). L'identifiant de session seul est refusé dans un autre dossier (`No conversation found with session ID`), avec ou sans `--allow-account-switch`. Le chemin du transcript est accepté et charge la session, avec le même identifiant. La suite s'écrit dans le fichier d'origine, sous l'abonnement où la session est née. **Non prouvé** : le contrôle du compte par le CLI quand la session a été commencée sous un autre abonnement (il faut deux abonnements réels). Newton couvre ce risque par un repli en session neuve (section 9). |
| Comportement exact à la limite de quota | Non essayé (impossible à provoquer). |

## 18. Point d'attention hors technique

La documentation d'Anthropic interdit d'offrir à des tiers la connexion par
abonnement dans un produit. Elle ne dit rien d'explicite sur l'orchestration de
ses propres abonnements pour son usage personnel. La vérification des
conditions d'utilisation revient à l'utilisateur.
