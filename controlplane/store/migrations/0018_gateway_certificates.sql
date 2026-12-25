-- When the certificate that a gateway shows to the control plane expires. Null for a pod.
ALTER TABLE data_planes ADD COLUMN certificate_expires_at timestamptz;
