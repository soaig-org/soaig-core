-- What people watch in the portal, and what the gateways captured for them. Both only live for
-- a few seconds, and carry it from one instance of the control plane to another. Unlogged: they
-- cost less to write, and nothing of them goes to a replica or to the archive of the database.
CREATE UNLOGGED TABLE watches (
    id text PRIMARY KEY,
    filter jsonb NOT NULL,
    expires_at timestamptz NOT NULL
);

CREATE UNLOGGED TABLE live_requests (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    gateway text NOT NULL,
    cluster text NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now(),
    -- As the gateway sent it: a document with a text that PostgreSQL refuses must not be lost.
    content bytea NOT NULL
);
