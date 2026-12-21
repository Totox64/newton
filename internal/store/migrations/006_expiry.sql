ALTER TABLE subscriptions ADD COLUMN expires_on TEXT NOT NULL DEFAULT '';
UPDATE subscriptions SET expires_on = COALESCE(date(created_at, 'localtime', '+1 year'), '');
