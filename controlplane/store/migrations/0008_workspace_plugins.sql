-- Plugins that the workspace may configure. NULL: no limit.
ALTER TABLE workspaces ADD COLUMN plugins text[];
