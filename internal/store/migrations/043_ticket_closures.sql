-- When a closed ticket (done, cancelled or rejected) without a date of merge was closed, in Unix seconds: its files
-- are kept for a while from there on.
CREATE TABLE ticket_closures (
    ticket_id INTEGER PRIMARY KEY REFERENCES tickets(id),
    at        INTEGER NOT NULL
);
