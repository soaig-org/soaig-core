-- Plugins that an administrator sent as a file. Nobody signed them.
ALTER TABLE installed_plugins
    -- Who sent the file. NULL for a plugin of a marketplace.
    ADD COLUMN uploaded_by text,
    -- The workspaces that may use it. NULL for all of them.
    ADD COLUMN workspaces text[];
