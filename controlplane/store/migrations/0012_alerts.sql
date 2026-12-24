-- Who receives the problems by email. NULL: those of every workspace and of the control
-- plane itself.
CREATE TABLE alerts (
    workspace    text REFERENCES workspaces (name) ON DELETE CASCADE,
    addresses    text[] NOT NULL,
    min_severity text NOT NULL
);

CREATE UNIQUE INDEX alerts_workspace ON alerts (coalesce(workspace, ''));

-- The last event that became emails. Without a row, no email was ever written.
CREATE TABLE alerts_cursor (
    event bigint NOT NULL
);

-- Emails that the server has not accepted yet.
CREATE TABLE emails (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    recipient   text NOT NULL,
    subject     text NOT NULL,
    body        text NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    attempts    integer NOT NULL DEFAULT 0,
    next_try_at timestamptz NOT NULL DEFAULT now()
);
