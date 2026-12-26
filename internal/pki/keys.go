package pki

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
)

func readPEM(file string) ([]byte, error) {
	content, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	der, err := decodePEM(content)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return der, nil
}

func decodePEM(content []byte) ([]byte, error) {
	block, _ := pem.Decode(content)
	if block == nil {
		return nil, errors.New("no PEM block")
	}
	return block.Bytes, nil
}

// LoadSigningKey reads the Ed25519 key that signs snapshots.
func LoadSigningKey(file string) (ed25519.PrivateKey, error) {
	der, err := readPEM(file)
	if err != nil {
		return nil, err
	}
	key, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	private, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%s: not an Ed25519 key", file)
	}
	return private, nil
}

// LoadVerifyingKey reads the public key that checks snapshots.
func LoadVerifyingKey(file string) (ed25519.PublicKey, error) {
	content, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	key, err := ParseVerifyingKey(content)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return key, nil
}

// ParseVerifyingKey reads a public key in PEM.
func ParseVerifyingKey(content []byte) (ed25519.PublicKey, error) {
	der, err := decodePEM(content)
	if err != nil {
		return nil, err
	}
	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, err
	}
	public, ok := key.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("not an Ed25519 key")
	}
	return public, nil
}

// EncodeVerifyingKey writes a public key in PEM.
func EncodeVerifyingKey(key ed25519.PublicKey) []byte {
	return encode("PUBLIC KEY", must(x509.MarshalPKIXPublicKey(key)))
}
