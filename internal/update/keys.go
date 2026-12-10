package update

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// releaseKeys holds the release public keys, base64, comma separated; set at build time (see doc.go). More than one
// lets a new key be rolled out before the old one stops signing.
var releaseKeys string

// DefaultManifestURL is where a release build looks for the newest release when nothing else is configured; set at
// build time like releaseKeys.
var DefaultManifestURL string

// ErrNoKey means this build carries no release key, so it cannot verify (and never installs) a release.
var ErrNoKey = errors.New("update: this build carries no release key (a development build never updates itself)")

// Keys answers the built-in release keys.
func Keys() ([]ed25519.PublicKey, error) { return ParseKeys(releaseKeys) }

// ParseKeys reads base64 Ed25519 public keys, comma separated.
func ParseKeys(s string) ([]ed25519.PublicKey, error) {
	var out []ed25519.PublicKey
	for _, k := range strings.Split(s, ",") {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		b, err := base64.StdEncoding.DecodeString(k)
		if err != nil || len(b) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("update: release key %q is not a base64 Ed25519 public key", k)
		}
		out = append(out, ed25519.PublicKey(b))
	}
	if len(out) == 0 {
		return nil, ErrNoKey
	}
	return out, nil
}

// KeyID names a public key in a signature: the first 16 hex digits of its SHA-256.
func KeyID(pub ed25519.PublicKey) string {
	s := sha256.Sum256(pub)
	return hex.EncodeToString(s[:8])
}

// ParsePrivateKey reads a signing key: base64 of the 32-byte seed (what `rangka-edge-release keygen` writes) or of
// the 64-byte private key.
func ParsePrivateKey(s string) (ed25519.PrivateKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil, errors.New("update: signing key is not base64")
	}
	switch len(b) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(b), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(b), nil
	}
	return nil, fmt.Errorf("update: signing key has %d bytes, want 32 or 64", len(b))
}
