// SPDX-License-Identifier: Apache-2.0

package store

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
)

const secretBytes = 32

// Hash is the SHA-256 hash of a secret. The database stores no other form.
type Hash [sha256.Size]byte

// NewSecret returns a random secret as unpadded base64url text and its hash.
func NewSecret() (string, Hash) {
	var raw [secretBytes]byte
	// crypto/rand.Read never returns an error.
	_, _ = rand.Read(raw[:])
	return base64.RawURLEncoding.EncodeToString(raw[:]), sha256.Sum256(raw[:])
}

// ParseSecret returns the hash of a secret that NewSecret made. It reports false
// for text in another form, so that such text never reaches the database.
func ParseSecret(text string) (Hash, bool) {
	if len(text) != base64.RawURLEncoding.EncodedLen(secretBytes) {
		return Hash{}, false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(text)
	if err != nil || len(raw) != secretBytes {
		return Hash{}, false
	}
	return sha256.Sum256(raw), true
}
