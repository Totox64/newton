# Newton

Newton est un orchestrateur local qui fait développer des applications par des agents Claude Code.
Chaque demande (feature ou bug) est un ticket, que des agents spécialisés font avancer d'étape en étape.
Tu réponds à leurs questions et tu valides aux points d'arrêt.

État actuel : socle 4a. Un ticket créé dans le Backlog avance tout seul de la spécification jusqu'à la fusion :
six agents (Analyste, Designer, Architecte, Développeur, Relecteur, Testeur) le portent jusqu'à la recette,
puis Newton pousse la branche, ouvre la pull request, suit la CI et fusionne. L'Éclaireur, les ports par ticket,
le Docker réservé aux agents, l'instance de test et l'avis de mise à jour arrivent avec le socle 4b.

## Prérequis

- Go 1.27
- git
- le CLI `claude` (Claude Code)
- le CLI `gh` (GitHub), connecté au compte qui peut pousser sur les dépôts des projets (`gh auth status`)
- Linux

## Lancer

```bash
make build
./bin/newton serve
```

Puis ouvrir <http://127.0.0.1:7777>. Newton n'écoute qu'en local.

| Option | Variable | Défaut |
|---|---|---|
| `--data` | `NEWTON_DATA` | `$XDG_DATA_HOME/newton`, sinon `~/.local/share/newton` |
| `--addr` | `NEWTON_ADDR` | `127.0.0.1:7777` |
| | `NEWTON_CLAUDE_BIN` | `claude` |
| | `NEWTON_GH_BIN` | `gh` |

## Premier usage

1. Générer un token d'abonnement dans un terminal : `claude setup-token` (valable un an).
2. Dans « Réglages », ajouter l'abonnement avec ce token, puis cliquer « Tester ».
3. Sur la page d'accueil, ajouter un projet par l'adresse de son dépôt.
4. Créer un ticket. Il démarre tout seul.

## Ce que fait un ticket

| Étape | Agents | Ce qui t'est demandé |
|---|---|---|
| Spécification | Analyste, puis Designer si le ticket touche l'interface, puis Architecte | Valider la spec, le design et l'architecture, ou demander une modification |
| Développement | Développeur | Rien |
| Revue | Relecteur | Rien |
| Recette | Testeur | Valider la recette, ou renvoyer au développement |
| Intégration | Newton | Rien, sauf si un agent a modifié la configuration de la CI |
| Terminé | | La PR est fusionnée, la branche et le worktree sont supprimés |

- Un agent qui a un doute pose une question : le ticket attend ta réponse, puis l'agent reprend.
- **Mode autonome** : réglable par projet et par ticket, à tout moment. Il saute les deux validations, jamais les questions.
- **Limites** : 2 agents en même temps au plus, 3 tickets en cours par projet au plus, 3 retours au plus
  du Relecteur ou du Testeur vers le Développeur.
- **Échec** : une exécution qui échoue est relancée une fois. Au second échec, le ticket s'arrête et attend que tu le relances.
- **Quota atteint** : plus rien ne démarre jusqu'à la réinitialisation, puis tout reprend seul.
- **Arrêt de Newton** (Ctrl+C, fermeture du terminal) : les agents en cours sont arrêtés, et leurs tickets repartent au redémarrage.
  Après un arrêt brutal, les agents restés seuls sont arrêtés au démarrage suivant.
- **Une seule instance** par dossier de données : une seconde refuse de démarrer.

### L'intégration

- Newton pousse la branche du ticket, ouvre la pull request avec `gh`, lit l'état de la CI toutes les 30 secondes,
  et fusionne dès qu'elle est verte, sur le commit exact dont la CI a été lue. Méthode de fusion : squash par défaut,
  réglable par projet sur le Kanban (squash, merge ou rebase). Ensuite la branche distante, le worktree et la branche
  locale sont supprimés.
- **CI rouge ou conflit** : retour au Développeur avec les journaux des contrôles en échec (ou la consigne d'intégrer
  la branche principale), puis le Relecteur relit seulement le correctif, puis retour à la CI, sans refaire la recette.
  Ces retours ne comptent pas dans les 3 allers-retours. Trois échecs de suite sur les mêmes contrôles, ou trois conflits
  de suite, arrêtent le ticket. Newton attend la fin de tous les contrôles avant de renvoyer une CI rouge.
- **Commit étranger** : si quelqu'un a poussé sur la branche du ticket, Newton ne l'écrase pas ; le ticket s'arrête
  avec un message.
- **Projet sans CI** : si aucun contrôle n'apparaît 3 minutes après l'ouverture de la PR, Newton fusionne quand même
  et le projet porte la marque « sans CI ».
- **CI en attente trop longtemps** : si la CI reste « en attente » plus de 2 heures après l'ouverture ou la
  dernière mise à jour de la PR (runner auto-hébergé absent, environnement qui attend une approbation), le ticket
  s'arrête avec un message, sans relance automatique. « Relancer » rouvre un délai de 2 heures.
- **Ticket sans commit** : il s'arrête à l'intégration, sans PR. « Relancer » reproduit le même arrêt ;
  « Renvoyer au développement » (avec un commentaire) le remet au Développeur, puis il suit le chemin normal.
- **PR fermée ou fusionnée à la main** sur GitHub : fusionnée, le ticket passe à « Terminé » ; fermée, il s'arrête,
  et « Relancer » ouvre une nouvelle PR.
- **Annulation** : elle répond tout de suite ; en tâche de fond, la PR est fermée, la branche distante et le
  worktree supprimés. La partie distante (PR, branche distante) ratée est retentée toutes les 10 minutes, 6 essais
  au plus ; Newton écrit alors un dernier message au journal et abandonne : la PR ou la branche distante restent
  peut-être sur GitHub, à supprimer à la main. Le worktree et la branche locale sont supprimés dans tous les cas.
- **Titre des commits fusionnés** : `#<id> <titre du ticket>` pour les méthodes squash et merge.
- Un dépôt distant local (un chemin ou `file://`) s'intègre sans GitHub : fusion squash directe, sans CI.

### Mise à jour vers le socle 4a

Au premier démarrage en socle 4a, les tickets que le socle 3/4 a laissés à l'étape « Intégration » sont poussés,
ouverts en PR et fusionnés automatiquement. Le CLI `gh` doit donc être installé et connecté avant de démarrer.

### Limite connue jusqu'au socle 4b

Les agents ne sont pas encore isolés (bac à sable Docker du socle 4b). En attendant, un agent peut appeler
l'interface locale de Newton, y compris l'autorisation des fichiers de CI (`POST /tickets/{id}/autoriser-ci`) qui
devrait revenir à l'utilisateur seul, et lire `newton.db`, qui contient les tokens des abonnements.

### Les deux interdits des agents

Newton contrôle le diff de chaque ticket, en plus des consignes données aux agents :

- **Fichiers de CI modifiés** (`.github/workflows/`, `.gitlab-ci.yml`, `Jenkinsfile`…) : le ticket s'arrête au point
  d'arrêt « Fichiers de CI modifiés », même en mode autonome. Tu autorises ces changements ou tu renvoies au
  développement. Une autorisation vaut pour ce contenu précis : une nouvelle modification redemande ton accord.
  Ce contrôle a lieu après le Développeur et juste avant de pousser.
- **Tests existants modifiés ou supprimés** : Newton en donne la liste au Relecteur, qui doit justifier chacun par la spec.
  Une revue qui n'en cite pas un est refusée.

## Les écrans

| Écran | Ce qu'on y fait |
|---|---|
| À traiter | Tout ce qui attend ta décision, tous projets confondus : questions des agents, specs et recettes à valider, fichiers de CI modifiés à autoriser, tickets arrêtés. La liste à gauche, le détail et la réponse à droite. C'est l'accueil dès qu'il y a quelque chose à traiter. |
| Projets | Une ligne par projet : le nombre de tickets à chaque étape et ce qui tourne en ce moment. C'est l'accueil quand rien ne t'attend. |
| Kanban d'un projet | Une colonne par étape, une carte par ticket avec son état. On y crée les tickets et on y règle le mode autonome par défaut et la méthode de fusion. La marque « sans CI » y apparaît si le projet n'a pas de CI. |
| Fiche d'un ticket | Les six parties en onglets, ouverte sur l'étape en cours. L'interrupteur « Autonome », le journal, et le menu « ⋯ » (pause, passer en premier, annuler). |
| Journal d'un ticket | Chaque exécution avec sa durée, ses tokens et son coût, les totaux, et les questions avec leurs réponses. |
| Réglages (icône ⚙) | Les abonnements et leur quota. |

Les pages se mettent à jour seules, environ toutes les 2 secondes, sans jamais écraser un texte en cours de saisie.
Les parties écrites par les agents sont du Markdown : Newton l'affiche sans exécuter de HTML ni charger d'image extérieure.

## Données

Tout est dans le dossier de données, lisible par toi seul :

| Chemin | Contenu |
|---|---|
| `newton.db` | Base SQLite : projets, tickets, fiches, exécutions, abonnements et leurs tokens |
| `subs/<id>/` | Dossier de configuration Claude propre à chaque abonnement |
| `repos/<projet>/` | Clone du dépôt, propre à Newton |
| `worktrees/<projet>/<ticket>/` | Worktree de chaque ticket |
| `pieces/<ticket>/` | Maquettes et captures d'écran du ticket |

Newton écrit son journal (erreurs du moteur, échecs de `gh` ou de git) sur la sortie d'erreur.

## Développement

```bash
make test   # tests
make lint   # formatage (gofmt) et analyse statique (go vet)
make check  # lint, tests et construction : ce que lance la CI
```

Les tests n'appellent jamais le vrai CLI : ils utilisent `cmd/fakeclaude`.
La CI du dépôt (GitHub Actions, `.github/workflows/ci.yml`) lance le lint, les tests avec le détecteur de
concurrence et la construction, à chaque push sur `main` et sur chaque pull request.

## Documentation

- Design : [docs/superpowers/specs/2026-12-20-newton-design.md](docs/superpowers/specs/2026-12-20-newton-design.md)
- Plans : [docs/superpowers/plans/](docs/superpowers/plans/)
