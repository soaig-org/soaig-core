-- Active settings of a gateway, without its secrets. Null for one that does not tell them.
ALTER TABLE data_planes ADD COLUMN settings jsonb;
