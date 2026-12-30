package certificates

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"slices"
	"strings"
)

const revocationsBlock = "X509 CRL"

// MaxRevocations is the size of the revocation lists of a workspace, in bytes of PEM. Every
// snapshot holds them.
const MaxRevocations = 256 << 10

// Errors of the revocation lists. Their text completes the name of the field.
var (
	ErrNoRevocations      = errors.New("must be revocation lists (CRL) of version 2, in PEM")
	ErrTooManyRevocations = errors.New("must not be over 256 KiB")
	ErrForeignRevocations = errors.New("must be signed by the client authorities: add the one that signed this list")
)

// ParseRevocations reads the revocation lists of some authorities, in PEM. It returns them
// without what is around them. A list that waits for its next update still counts: what it
// revokes stays revoked.
func ParseRevocations(content, authorities string) (string, error) {
	if len(content) > MaxRevocations {
		return "", ErrTooManyRevocations
	}
	_, signers := decode(authorities)
	var text strings.Builder
	rest := []byte(content)
	for {
		var block *pem.Block
		if block, rest = pem.Decode(rest); block == nil {
			break
		}
		if block.Type != revocationsBlock {
			return "", ErrNoRevocations
		}
		list, err := x509.ParseRevocationList(block.Bytes)
		if err != nil {
			return "", ErrNoRevocations
		}
		if !slices.ContainsFunc(signers, func(signer *x509.Certificate) bool { return list.CheckSignatureFrom(signer) == nil }) {
			return "", ErrForeignRevocations
		}
		text.Write(pem.EncodeToMemory(&pem.Block{Type: revocationsBlock, Bytes: block.Bytes}))
	}
	if text.Len() == 0 {
		return "", ErrNoRevocations
	}
	return text.String(), nil
}
