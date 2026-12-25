-- With its end, tells how long the certificate of a gateway lives. Null for a pod.
ALTER TABLE data_planes ADD COLUMN certificate_starts_at timestamptz;
