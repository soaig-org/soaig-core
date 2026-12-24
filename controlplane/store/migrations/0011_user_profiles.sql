-- Who the user is, for the other people. Empty when unknown.
ALTER TABLE users
    ADD COLUMN first_name text NOT NULL DEFAULT '',
    ADD COLUMN last_name  text NOT NULL DEFAULT '',
    ADD COLUMN email      text NOT NULL DEFAULT '';

-- A user who has a password may sign in with their address, kept in lower case.
-- Nobody signs in with the one that the identity provider gives.
CREATE UNIQUE INDEX users_email ON users (email) WHERE subject IS NULL AND email <> '';
