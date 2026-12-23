-- Calls that have a price. One line for each month, consumer, route and price,
-- whatever the number of calls. Names, and not references: a cost outlives its consumer.
CREATE TABLE costs (
    month     text NOT NULL,
    workspace text NOT NULL REFERENCES workspaces (name) ON DELETE CASCADE,
    service   text NOT NULL,
    route     text NOT NULL,
    -- Empty for the calls without consumer.
    consumer  text NOT NULL,
    price     numeric NOT NULL,
    currency  text NOT NULL,
    calls     bigint NOT NULL,
    PRIMARY KEY (month, workspace, service, route, consumer, price, currency)
);

-- The last totals of each gateway since it started, to add only what is new.
CREATE TABLE cost_reports (
    gateway     text NOT NULL,
    run         text NOT NULL,
    sequence    bigint NOT NULL DEFAULT 0,
    items       jsonb NOT NULL DEFAULT '[]',
    reported_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (gateway, run)
);
