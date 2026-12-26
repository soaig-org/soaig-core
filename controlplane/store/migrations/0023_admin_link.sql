-- The link that creates the first administrator, or that gives a new password. One at most.
CREATE TABLE admin_link (
    hash       text PRIMARY KEY,
    expires_at timestamptz NOT NULL
);
