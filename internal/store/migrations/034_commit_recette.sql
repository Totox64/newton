-- Commit covered by the last recette pass of a ticket. No row or an empty value: the next recette is a full one.
CREATE TABLE ticket_recettes (
    ticket_id INTEGER PRIMARY KEY REFERENCES tickets(id),
    sha       TEXT NOT NULL
);
