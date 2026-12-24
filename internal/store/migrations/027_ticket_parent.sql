-- Parent ticket chosen at creation: the child stays in the Backlog until its parent is done or cancelled.
CREATE TABLE ticket_parents (
    ticket_id INTEGER PRIMARY KEY REFERENCES tickets(id),
    parent_id INTEGER NOT NULL REFERENCES tickets(id)
);
