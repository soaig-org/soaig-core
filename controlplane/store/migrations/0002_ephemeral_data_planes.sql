-- Pods never come back under the same name: the ones that left are forgotten.
ALTER TABLE data_planes ADD COLUMN ephemeral boolean NOT NULL DEFAULT false;
