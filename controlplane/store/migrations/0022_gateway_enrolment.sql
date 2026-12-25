-- What lets a gateway without certificate join.
CREATE TABLE join_tokens (
    hash         text PRIMARY KEY,
    -- The one of the gateway, or of the token of a cluster. Empty for the tokens that the
    -- control plane writes for the gateways of its machine.
    name         text NOT NULL,
    -- NULL: for a gateway that receives the whole configuration.
    cluster      text REFERENCES clusters (name) ON DELETE CASCADE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    last_used_at timestamptz,
    -- Fingerprint of the key of the gateway that used it, for a token that works once.
    used_by      text
);

CREATE UNIQUE INDEX join_tokens_name ON join_tokens (name) WHERE name <> '';

-- Certificates of the gateways that an administrator removed, by the serial number of the
-- first one that each gateway had.
CREATE TABLE removed_certificates (
    line       text PRIMARY KEY,
    removed_at timestamptz NOT NULL DEFAULT now()
);

-- The same number, for a gateway that shows a certificate.
ALTER TABLE data_planes ADD COLUMN certificate_line text NOT NULL DEFAULT '';
