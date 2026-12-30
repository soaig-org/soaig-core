-- The logo of an installed plugin, an SVG image. NULL when its package has none.
ALTER TABLE installed_plugins ADD COLUMN logo bytea;
