package update

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"
)

// Product is the manifest's product; a manifest of anything else is refused.
const Product = "rangka-edge"

// sigContext is signed in front of the payload, so a signature over a manifest is never valid for another use of
// the same key.
const sigContext = "rangka-edge release manifest v1\n"

// Manifest describes one release.
type Manifest struct {
	Product     string              `json:"product"`
	Version     string              `json:"version"` // what `rangka-edge version` of this release prints
	PublishedAt time.Time           `json:"published_at"`
	Artifacts   map[string]Artifact `json:"artifacts"` // GOOS/GOARCH -> binary
	Rollout     *Rollout            `json:"rollout,omitempty"`
	Notes       string              `json:"notes,omitempty"`
}

// Artifact is one platform's binary.
type Artifact struct {
	URL    string `json:"url"` // absolute, or relative to the manifest's URL
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// Rollout says who installs the release; nil is everyone. Outlets are outlet codes or names as the device was
// registered; Percent (0 to 100) takes a stable share of the other devices, so a staged release reaches 5 %, then
// 25 %, then everyone by signing the same version again with a higher percent.
type Rollout struct {
	Outlets []string `json:"outlets,omitempty"`
	Percent *int     `json:"percent,omitempty"`
}

// Envelope is the file published as manifest.json.
type Envelope struct {
	Payload    string      `json:"payload"` // base64 of the manifest JSON
	Signatures []Signature `json:"signatures"`
}

// Signature is one key's signature over sigContext + payload bytes.
type Signature struct {
	KeyID string `json:"keyid"`
	Sig   string `json:"sig"` // base64
}

var (
	rePlatform = regexp.MustCompile(`^[a-z0-9]+/[a-z0-9]+$`)
	reSHA      = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// MaxBinary bounds a release binary.
const MaxBinary = 256 << 20

// Check validates a manifest's shape.
func (m Manifest) Check() error {
	if m.Product != Product {
		return fmt.Errorf("update: manifest is for %q, not %s", m.Product, Product)
	}
	if _, err := ParseVersion(m.Version); err != nil {
		return err
	}
	if len(m.Artifacts) == 0 {
		return errors.New("update: manifest has no artifacts")
	}
	for p, a := range m.Artifacts {
		if !rePlatform.MatchString(p) {
			return fmt.Errorf("update: artifact platform %q", p)
		}
		if a.URL == "" || !reSHA.MatchString(a.SHA256) || a.Size <= 0 || a.Size > MaxBinary {
			return fmt.Errorf("update: artifact %s needs url, sha256 (64 hex) and a size up to %d", p, MaxBinary)
		}
	}
	if r := m.Rollout; r != nil && r.Percent != nil && (*r.Percent < 0 || *r.Percent > 100) {
		return fmt.Errorf("update: rollout percent %d", *r.Percent)
	}
	return nil
}

// Sign makes the envelope of m signed by each key.
func Sign(m Manifest, keys ...ed25519.PrivateKey) ([]byte, error) {
	if err := m.Check(); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	env := Envelope{Payload: base64.StdEncoding.EncodeToString(payload)}
	for _, k := range keys {
		sig := ed25519.Sign(k, append([]byte(sigContext), payload...))
		env.Signatures = append(env.Signatures, Signature{KeyID: KeyID(k.Public().(ed25519.PublicKey)),
			Sig: base64.StdEncoding.EncodeToString(sig)})
	}
	return json.MarshalIndent(env, "", "  ")
}

// ErrBadSignature means no trusted key signed the manifest (or it was changed after signing).
var ErrBadSignature = errors.New("update: manifest signature is not valid for any release key")

// Verify checks the envelope against the trusted keys and answers the manifest.
func Verify(data []byte, keys []ed25519.PublicKey) (Manifest, error) {
	var env Envelope
	if err := json.Unmarshal(data, &env); err != nil || env.Payload == "" {
		return Manifest{}, errors.New("update: manifest is not a signed envelope")
	}
	payload, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		return Manifest{}, errors.New("update: manifest payload is not base64")
	}
	ok := false
	for _, s := range env.Signatures {
		sig, err := base64.StdEncoding.DecodeString(s.Sig)
		if err != nil || len(sig) != ed25519.SignatureSize {
			continue
		}
		for _, k := range keys {
			if KeyID(k) == s.KeyID && ed25519.Verify(k, append([]byte(sigContext), payload...), sig) {
				ok = true
			}
		}
	}
	if !ok {
		return Manifest{}, ErrBadSignature
	}
	var m Manifest
	if err := json.Unmarshal(payload, &m); err != nil {
		return Manifest{}, fmt.Errorf("update: signed manifest does not parse: %w", err)
	}
	return m, m.Check()
}

// Eligible says whether the device (its id and outlet) is in the release's rollout.
func (m Manifest) Eligible(deviceID, outlet string) bool {
	r := m.Rollout
	if r == nil {
		return true
	}
	if outlet != "" && slices.Contains(r.Outlets, outlet) {
		return true
	}
	if r.Percent == nil {
		return len(r.Outlets) == 0
	}
	return Bucket(m.Version, deviceID) < *r.Percent
}

// Bucket places a device in 0..99 for a version: stable across checks, different per version, so the first 5 % of
// one release is not always the same outlets.
func Bucket(version, deviceID string) int {
	s := sha256.Sum256([]byte(version + "\x00" + deviceID))
	return int(binary.BigEndian.Uint32(s[:4]) % 100)
}

// SHA256Hex is the hex SHA-256 of b.
func SHA256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
