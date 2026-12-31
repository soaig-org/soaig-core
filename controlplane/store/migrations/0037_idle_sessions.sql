-- When a session was used, to end the ones that nobody uses any more.
ALTER TABLE tokens ADD COLUMN last_used_at timestamptz NOT NULL DEFAULT now();
