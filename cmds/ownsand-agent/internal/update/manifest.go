// SPDX-License-Identifier: FSL-1.1-ALv2

// Package update implements the signed agent update flow: it downloads the
// signed release manifest and the release artifact of the platform,
// verifies the manifest signature with the release public keys and the
// artifact SHA-256, waits until the device is idle and installs the new
// executable.
//
// Release signing (recorded decision): the manifest is JSON, and its
// signature is a detached Ed25519 signature over the exact manifest bytes,
// served base64-encoded at the manifest URL plus ".sig". The release workflow
// signs it with cmds/ownsand-agent/release-manifest. BuiltinKeys comes from
// package releasekeys; while that list is empty, an operator configures the
// public keys with OWNSAND_AGENT_RELEASE_PUBLIC_KEYS, and without any key
// every update fails verification and reports FAILED.
package update

import (
	"crypto/ed25519"
	"errors"

	"github.com/delinoio/mono/cmds/ownsand-agent/releasemanifest"
)

// BuiltinKeys are the release public keys built into the agent. A release
// signed with the current key can introduce the next key by shipping an
// agent with both keys in package releasekeys.
var BuiltinKeys = mustBuiltinKeys()

// mustBuiltinKeys decodes the built-in keys. The releasekeys tests reject an
// invalid entry, so a panic here means that the agent was built from a
// broken key list.
func mustBuiltinKeys() []ed25519.PublicKey {
	keys, err := releasemanifest.PublicKeys()
	if err != nil {
		panic(err)
	}
	return keys
}

// Keep the updater and the release tool tests on the same manifest reader
// that the control plane uses.
const ManifestSchema = releasemanifest.ManifestSchema

type Manifest = releasemanifest.Manifest
type Release = releasemanifest.Release
type Artifact = releasemanifest.Artifact

// Verification errors.
var (
	ErrManifestNoSequence = errors.New("update: release manifest has no positive sequence")
	ErrManifestRollback   = errors.New("update: release manifest sequence is older or conflicts with the accepted manifest")
	ErrBadSignature       = releasemanifest.ErrBadSignature
	ErrNoKeys             = releasemanifest.ErrNoKeys
	ErrHashMismatch       = errors.New("update: release artifact SHA-256 does not match the manifest")
	ErrRevoked            = errors.New("update: target version is revoked")
	ErrNoArtifact         = releasemanifest.ErrNoArtifact
)

// DecodeSignature decodes the base64 content of a .sig file.
func DecodeSignature(b []byte) ([]byte, error) {
	return releasemanifest.DecodeSignature(b)
}

// Verify verifies and decodes the signed release manifest.
func Verify(manifest, signature []byte, keys []ed25519.PublicKey) (*Manifest, error) {
	return releasemanifest.Verify(manifest, signature, keys)
}
