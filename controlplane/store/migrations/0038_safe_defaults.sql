-- Whether the installation starts with the safe defaults. One that already worked keeps its
-- behavior: only its administrator may change it. A single row.
CREATE TABLE installation (
    safe_defaults boolean NOT NULL
);

CREATE UNIQUE INDEX installation_single ON installation ((true));
INSERT INTO installation SELECT NOT EXISTS (SELECT FROM snapshots);

-- A password alone is not enough: people add an application, with which they give a code.
UPDATE second_factor SET methods = '{app}' FROM installation WHERE safe_defaults;
