-- Commit covered by the last review pass of a ticket. No row or an empty value: the next review covers the whole diff.
CREATE TABLE ticket_reviews (
    ticket_id INTEGER PRIMARY KEY REFERENCES tickets(id),
    sha       TEXT NOT NULL
);
