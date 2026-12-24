-- Plugins of a marketplace that the gateways receive from the control plane.
CREATE TABLE installed_plugins (
    name         text PRIMARY KEY,
    version      text NOT NULL,
    -- Where the source is: whoever reads the list must see who wrote the code.
    repository   text NOT NULL,
    manifest     bytea NOT NULL,
    schema       bytea NOT NULL,
    installed_at timestamptz NOT NULL DEFAULT now()
);

-- Their archives, as the marketplace signed them. The gateways check the signature too.
CREATE TABLE plugin_packages (
    plugin    text NOT NULL REFERENCES installed_plugins (name) ON DELETE CASCADE,
    platform  text NOT NULL,
    sha256    text NOT NULL,
    signature bytea NOT NULL,
    content   bytea NOT NULL,
    PRIMARY KEY (plugin, platform)
);
