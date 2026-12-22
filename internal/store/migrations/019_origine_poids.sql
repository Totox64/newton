-- L'origine du poids d'une commande, telle qu'elle était au passage au hook. Sans ligne : inconnue (mesures
-- antérieures à cette migration).
CREATE TABLE command_weight_origins (
    measure_id INTEGER PRIMARY KEY REFERENCES command_measures(id),
    origin     TEXT NOT NULL CHECK (origin IN ('appris','estimé','départ','aucune'))
);
