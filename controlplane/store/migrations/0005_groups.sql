-- Groups of the OpenID Connect provider, with the rights that they give.
CREATE TABLE groups (
    name           text PRIMARY KEY,
    administrator  boolean NOT NULL,
    roles          jsonb NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);

-- Who the user is for the provider. NULL for a user who has a password.
ALTER TABLE users ADD COLUMN subject text UNIQUE;

-- A person comes back from the provider with a code, exchanged once for a session.
CREATE TABLE sign_in_codes (
    hash       text PRIMARY KEY,
    user_name  text NOT NULL REFERENCES users (name) ON DELETE CASCADE,
    challenge  text NOT NULL,
    expires_at timestamptz NOT NULL
);
