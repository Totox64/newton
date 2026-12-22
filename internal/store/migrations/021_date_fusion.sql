-- La date de fusion d'un ticket, en secondes Unix. Sans ligne : ticket non fusionné, ou fusionné avant cette
-- migration (date inconnue).
CREATE TABLE ticket_merges (
    ticket_id INTEGER PRIMARY KEY REFERENCES tickets(id),
    at        INTEGER NOT NULL
);
