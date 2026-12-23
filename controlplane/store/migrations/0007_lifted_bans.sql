-- The gateways ban addresses by themselves. An editor lifts the bans of an address:
-- the ones that began before this time do not count any more.
CREATE TABLE lifted_bans (
    workspace text NOT NULL REFERENCES workspaces (name) ON DELETE CASCADE,
    address   text NOT NULL,
    lifted_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace, address)
);
