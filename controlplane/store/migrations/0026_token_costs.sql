-- Tokens that the models consumed. One line for each month, consumer, route, model, kind of
-- token and price, beside the calls of the table costs.
CREATE TABLE token_costs (
    month      text NOT NULL,
    workspace  text NOT NULL REFERENCES workspaces (name) ON DELETE CASCADE,
    service    text NOT NULL,
    route      text NOT NULL,
    -- Empty for the calls without consumer.
    consumer   text NOT NULL,
    -- The service that answered, which is another one than service after a failure.
    provider   text NOT NULL,
    -- Empty for the models that the prices do not name.
    model      text NOT NULL,
    token_type text NOT NULL,
    -- Of a million tokens.
    price      numeric NOT NULL,
    currency   text NOT NULL,
    tokens     bigint NOT NULL,
    PRIMARY KEY (month, workspace, service, route, consumer, provider, model, token_type, price, currency)
);
