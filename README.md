# Newton

Newton est un orchestrateur local qui fait développer des applications par des agents Claude Code.
Chaque demande (feature ou bug) est un ticket, que des agents spécialisés font avancer d'étape en étape.
Tu réponds à leurs questions et tu valides aux points d'arrêt.

État actuel : socle 3/4. Un ticket créé dans le Backlog avance tout seul de la spécification à la recette,
porté par six agents (Analyste, Designer, Architecte, Développeur, Relecteur, Testeur), et l'interface
définitive est en place. L'ouverture de la pull request et la CI arrivent avec le socle 4/4 : pour l'instant,
un ticket dont la recette est validée attend à l'étape « Intégration ».

## Prérequis

- Go 1.27
- git
- le CLI `claude` (Claude Code)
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

- Un agent qui a un doute pose une question : le ticket attend ta réponse, puis l'agent reprend.
- **Mode autonome** : réglable par projet et par ticket, à tout moment. Il saute les deux validations, jamais les questions.
- **Limites** : 2 agents en même temps au plus, 3 tickets en cours par projet au plus, 3 retours au plus
  du Relecteur ou du Testeur vers le Développeur.
- **Échec** : une exécution qui échoue est relancée une fois. Au second échec, le ticket s'arrête et attend que tu le relances.
- **Quota atteint** : plus rien ne démarre jusqu'à la réinitialisation, puis tout reprend seul.
- **Arrêt de Newton** (Ctrl+C, fermeture du terminal) : les agents en cours sont arrêtés, et leurs tickets repartent au redémarrage.
  Après un arrêt brutal, les agents restés seuls sont arrêtés au démarrage suivant.
- **Une seule instance** par dossier de données : une seconde refuse de démarrer.

## Les écrans

| Écran | Ce qu'on y fait |
|---|---|
| À traiter | Tout ce qui attend ta décision, tous projets confondus : questions des agents, specs et recettes à valider, tickets arrêtés. La liste à gauche, le détail et la réponse à droite. C'est l'accueil dès qu'il y a quelque chose à traiter. |
| Projets | Une ligne par projet : le nombre de tickets à chaque étape et ce qui tourne en ce moment. C'est l'accueil quand rien ne t'attend. |
| Kanban d'un projet | Une colonne par étape, une carte par ticket avec son état. On y crée les tickets et on y règle le mode autonome par défaut. |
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
