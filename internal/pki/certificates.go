package pki

import "crypto/ed25519"

// certificatesContext keeps the signature of a list of certificates from being the one of
// a snapshot, which the same key signs.
const certificatesContext = "soaig certificates\n"

// SignCertificates signs a list of public certificates for the gateways.
func SignCertificates(key ed25519.PrivateKey, body []byte) []byte {
	return ed25519.Sign(key, append([]byte(certificatesContext), body...))
}

// VerifyCertificates tells whether SignCertificates returned this signature.
func VerifyCertificates(key ed25519.PublicKey, body, signature []byte) bool {
	return ed25519.Verify(key, append([]byte(certificatesContext), body...), signature)
}
