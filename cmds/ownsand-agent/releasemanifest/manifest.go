// SPDX-License-Identifier: FSL-1.1-ALv2

// Package releasemanifest verifies the signed agent release manifest for
// both the OwnSand control plane and the device updater.
package releasemanifest

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/releasekeys"
	"github.com/delinoio/mono/internal/semver"
)

// DefaultURL is the signed manifest of the published agent executables.
const DefaultURL = "https://releases.delino.io/ownsand-agent/manifest.json"

// Download limits shared by the agent and the control plane.
const (
	MaxManifestBytes  = 1 << 20
	MaxSignatureBytes = 4096
)

// PublicKeys returns the agent's built-in verification keys.
func PublicKeys() ([]ed25519.PublicKey, error) {
	return releasekeys.PublicKeys()
}

// ManifestSchema is the manifest schema version this agent reads.
const ManifestSchema = 1

// Manifest is the signed release manifest.
type Manifest struct {
	Schema          int       `json:"schema"`
	Sequence        uint64    `json:"sequence"`
	Releases        []Release `json:"releases"`
	RevokedVersions []string  `json:"revoked_versions"`
}

// Release is one agent version.
type Release struct {
	Version string `json:"version"`
	// Default marks the default target of its platforms.
	Default   bool       `json:"default"`
	Artifacts []Artifact `json:"artifacts"`
}

// Artifact is the agent executable of one platform.
type Artifact struct {
	// Platform is GOOS-GOARCH, for example "linux-amd64".
	Platform string `json:"platform"`
	URL      string `json:"url"`
	// SHA256 is the lowercase hex SHA-256 of the executable.
	SHA256 string `json:"sha256"`
}

// Verification errors.
var (
	ErrBadSignature = errors.New("update: release manifest signature does not verify")
	ErrNoKeys       = errors.New("update: no release public key is configured")
	ErrNoArtifact   = errors.New("update: manifest has no artifact of this platform for the target version")
)

// DecodeSignature decodes the base64 content of a .sig file.
func DecodeSignature(b []byte) ([]byte, error) {
	s := strings.TrimSpace(string(b))
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding} {
		if sig, err := enc.DecodeString(s); err == nil && len(sig) == ed25519.SignatureSize {
			return sig, nil
		}
	}
	return nil, ErrBadSignature
}

// Verify checks the signature of the manifest bytes with any of keys and
// decodes the manifest.
func Verify(manifest, signature []byte, keys []ed25519.PublicKey) (*Manifest, error) {
	if len(keys) == 0 {
		return nil, ErrNoKeys
	}
	ok := false
	for _, k := range keys {
		if len(k) == ed25519.PublicKeySize && ed25519.Verify(k, manifest, signature) {
			ok = true
			break
		}
	}
	if !ok {
		return nil, ErrBadSignature
	}
	var m Manifest
	if err := json.Unmarshal(manifest, &m); err != nil {
		return nil, fmt.Errorf("update: decode manifest: %w", err)
	}
	if m.Schema != ManifestSchema {
		return nil, fmt.Errorf("update: unsupported manifest schema %d", m.Schema)
	}
	return &m, nil
}

// Revoked reports whether v is a revoked version.
func (m *Manifest) Revoked(v string) bool {
	for _, r := range m.RevokedVersions {
		if c, err := semver.CompareStrings(r, v); err == nil && c == 0 {
			return true
		}
	}
	return false
}

// Artifact returns the artifact of platform for version v.
func (m *Manifest) Artifact(v, platform string) (Artifact, error) {
	for _, r := range m.Releases {
		if c, err := semver.CompareStrings(r.Version, v); err != nil || c != 0 {
			continue
		}
		for _, a := range r.Artifacts {
			if a.Platform == platform {
				return a, nil
			}
		}
	}
	return Artifact{}, ErrNoArtifact
}
