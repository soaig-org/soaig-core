-- Pages that anybody who has the link may read, one by workspace at most.
CREATE TABLE status_pages (
    workspace text PRIMARY KEY REFERENCES workspaces (name) ON DELETE CASCADE,
    -- The end of the link. It opens nothing else: it is kept as it is, to be shown again.
    token     text NOT NULL UNIQUE,
    title     text NOT NULL,
    time_zone text NOT NULL,
    services  jsonb NOT NULL
);

-- The hours when something looked for problems. Outside them, nobody knows.
CREATE TABLE watched_hours (
    hour timestamptz PRIMARY KEY
);
