CREATE TABLE users (
    name           text PRIMARY KEY,
    password_hash  text NOT NULL,
    administrator  boolean NOT NULL,
    -- Role by workspace. "*" stands for all of them.
    roles          jsonb NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    last_seen_at   timestamptz
);

-- A token without name is the session of a person.
CREATE TABLE tokens (
    hash       text PRIMARY KEY,
    user_name  text NOT NULL REFERENCES users (name) ON DELETE CASCADE,
    name       text,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    UNIQUE (user_name, name)
);

-- Names, not references: the trace outlives what it is about.
CREATE TABLE audit_log (
    id        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at        timestamptz NOT NULL DEFAULT now(),
    author    text NOT NULL,
    action    text NOT NULL,
    workspace text,
    kind      text NOT NULL,
    name      text NOT NULL,
    before    jsonb,
    after     jsonb
);

CREATE INDEX audit_log_workspace ON audit_log (workspace, id DESC);
