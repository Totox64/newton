# Newton

Newton est un orchestrateur local qui fait développer des applications par des agents Claude Code.
Chaque demande (feature ou bug) est un ticket, que des agents spécialisés font avancer d'étape en étape.
Tu réponds à leurs questions et tu valides aux points d'arrêt.

État actuel : socle 1/4. Newton sait ajouter un abonnement et un projet, créer un ticket,
lancer l'Analyste dessus et afficher la spec produite.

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
4. Créer un ticket, puis cliquer « Démarrer » sur sa fiche.

## Données

Tout est dans le dossier de données, lisible par toi seul :

| Chemin | Contenu |
|---|---|
| `newton.db` | Base SQLite : projets, tickets, fiches, exécutions, abonnements et leurs tokens |
| `subs/<id>/` | Dossier de configuration Claude propre à chaque abonnement |
| `repos/<projet>/` | Clone du dépôt, propre à Newton |
| `worktrees/<projet>/<ticket>/` | Worktree de chaque ticket |

## Développement

```bash
make test   # tests
make vet    # analyse statique
```

Les tests n'appellent jamais le vrai CLI : ils utilisent `cmd/fakeclaude`.

## Documentation

- Design : [docs/superpowers/specs/2026-12-20-newton-design.md](docs/superpowers/specs/2026-12-20-newton-design.md)
- Plans : [docs/superpowers/plans/](docs/superpowers/plans/)
