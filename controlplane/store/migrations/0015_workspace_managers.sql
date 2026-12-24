-- Who to contact about the workspace. NULL: nobody.
ALTER TABLE workspaces ADD COLUMN manager text REFERENCES users (name) ON DELETE SET NULL;
