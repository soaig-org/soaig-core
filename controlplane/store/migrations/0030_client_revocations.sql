-- The revocation lists of the client authorities of a workspace, in PEM. Null revokes nobody.
ALTER TABLE workspaces ADD COLUMN client_revocations text;
