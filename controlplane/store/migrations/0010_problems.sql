-- What the control plane finds wrong. A row is about an object of the configuration or a
-- gateway, never about a client: nobody outside can make the table grow.
CREATE SEQUENCE problem_events;

CREATE TABLE problems (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind          text NOT NULL,
    -- Empty when the problem has none.
    workspace     text NOT NULL,
    cluster       text NOT NULL,
    object        text NOT NULL,
    severity      text NOT NULL,
    message       text NOT NULL,
    first_seen_at timestamptz NOT NULL DEFAULT now(),
    last_seen_at  timestamptz NOT NULL DEFAULT now(),
    -- A problem that is still there at this time is confirmed, and opens.
    confirm_at    timestamptz NOT NULL,
    opened_at     timestamptz,
    closed_at     timestamptz,
    -- Places of the opening and of the end in the list of events.
    opened_event  bigint,
    closed_event  bigint
);

CREATE UNIQUE INDEX problems_current ON problems (kind, workspace, cluster, object) WHERE closed_at IS NULL;

-- Empty for a token with all the rights of its user.
ALTER TABLE tokens ADD COLUMN scope text NOT NULL DEFAULT '';
