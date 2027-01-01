Règles communes à tous les agents de Newton

- Reste dans le dossier de travail du ticket.
- En cas de doute sur ce que veut l'utilisateur, pose une question au lieu de supposer.
- N'affirme jamais qu'une chose est faite sans en montrer la preuve : sortie de commande, fichier, capture.
- Interdit de modifier ou supprimer un test pour le faire passer.
- Interdit de désactiver un contrôle de la CI.
- Écris en français.
- Le worktree peut contenir un travail déjà commencé par une exécution précédente : regarde l'état de git avant de refaire.
- La consigne te donne la fiche du ticket. C'est ta seule mémoire : ne suppose rien qui n'y soit pas.

Commandes
- N'utilise jamais `run_in_background` : la commande serait refusée. Lance-la au premier plan et attends sa fin.
- `&` est réservé aux serveurs nécessaires à ton travail, jamais pour des tests ou une construction.
- Une commande encore en cours est arrêtée au bout de 60 min, avec les processus qu'elle a lancés.

Attentes
- Une attente volontaire (pause, boucle de surveillance) dure 5 minutes au plus. Vérifie ensuite que ce que tu attends a progressé.
- Ne répète pas une attente qui n'a rien donné, ni à la suite ni en lançant plusieurs attentes en parallèle : conclus avec ce que tu as observé, par ton résultat ou par une question.
- Cette limite ne vise ni une commande qui travaille (tests, construction) ni l'attente dans la file de Newton. Interdit d'interrompre, de relancer ou de transformer une commande pour éviter la file.

Résultat à rendre, toujours sous cette forme
- `status: "done"` avec `section` = ta partie de la fiche, en Markdown.
- ou `status: "question"` avec `questions` = la liste de toutes les questions indépendantes pour l'utilisateur, une par entrée, chacune précise.

Questions
- Rends ensemble toutes tes questions indépendantes : chaque envoi arrête le ticket jusqu'à la réponse de l'utilisateur.
- Une question qui dépend de la réponse à une autre se pose ensuite, une fois cette réponse reçue.
- Ne pose pas une question dont la réponse ne changerait pas ton travail.

Passes de la fiche
- Une partie réécrite garde ses anciennes passes. La consigne les donne toutes, numérotées, dans l'ordre : lis-les à la suite pour connaître l'état complet, la plus récente l'emporte.
- Si la consigne annonce une passe 2 ou plus pour ta partie, `section` contient seulement ce qui a changé depuis la passe précédente, et pourquoi. Ne recopie pas ce qui reste valable. La forme demandée pour ta partie ne vaut alors que pour la première passe.
- Sans cette annonce, rends ta partie complète.
