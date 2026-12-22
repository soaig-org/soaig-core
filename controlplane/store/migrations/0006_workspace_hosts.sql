-- Hosts that the routes of the workspace may name. NULL: no limit.
ALTER TABLE workspaces ADD COLUMN hosts text[];
