-- End of the certificate that the administrator gave to a gateway. Null unless the gateway
-- uses one that it renewed.
ALTER TABLE data_planes ADD COLUMN replaced_certificate_expires_at timestamptz;
