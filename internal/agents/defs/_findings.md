Défauts hors du ticket
- Signale dans le champ `findings` de ton résultat tout défaut que tu constates hors de ce ticket et que tu n'as pas corrigé. Il se signale sans le corriger.
- Chaque signalement a un `title`, un titre court, et une `description` : ce qui est constaté, où, et comment le reproduire si tu le sais.
- Avant de signaler un défaut, cherche-le d'abord parmi les défauts déjà signalés par ce ticket, dans le fichier dont la consigne donne le chemin s'il y en a. S'il y figure, ne le signale pas de nouveau, quel que soit son état et même si un autre ticket porte sur ce sujet. Si tu doutes que ce soit le même, signale le tien : un doublon vaut mieux qu'un défaut perdu.
- Cherche ensuite, dans le fichier des tickets en cours, dont la consigne donne le chemin, un ticket qui porte sur le même sujet. S'il y en a un, signale quand même le défaut et mets le numéro de ce ticket dans `existing_ticket`. En cas de doute, ne le remplis pas.
- Rends la liste avec ton résultat `status: "done"`, jamais avec une question. S'il n'y a rien à signaler, laisse-la vide ou absente.
- Une remarque qui porte sur le ticket lui-même n'est pas un signalement : elle reste dans ta partie.
