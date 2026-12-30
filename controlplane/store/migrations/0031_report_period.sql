-- Time between two reports of a gateway, which tells how long a silence is normal. The
-- gateways of the previous versions report every 10 seconds.
ALTER TABLE data_planes ADD COLUMN report_period interval NOT NULL DEFAULT '10 seconds';
