-- Whether the workspace serves production. NULL: nobody said it.
ALTER TABLE workspaces ADD COLUMN type text CHECK (type IN ('production', 'non-production'));
