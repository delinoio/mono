// SPDX-License-Identifier: FSL-1.1-ALv2

// Package secrets binds encrypted values to their owner and record.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

type Kind string

const (
	VendorCredential Kind = "vendor_credential"
	SessionSecret    Kind = "session_secret"
	PushSubscription Kind = "push_subscription"
	BridgeControl    Kind = "bridge_control"
)

// Binding fields are Postgres text or UUIDs, which cannot contain NUL.
// Push subscriptions have no organization. Organization credentials have no user.
type Binding struct {
	OrganizationID, OwnerUserID string
	Kind                        Kind
	EntityID                    string
}

func (b Binding) aad() []byte {
	return []byte(strings.Join([]string{b.OrganizationID, b.OwnerUserID, string(b.Kind), b.EntityID}, "\x00"))
}

type Sealed struct {
	KeyID      string
	Ciphertext []byte
}
type Keyring struct {
	primary string
	keys    map[string]cipher.AEAD
}

const keySize = 32

var keyID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,32}$")
var errKeys = errors.New("invalid SANDCREW_SECRET_KEYS")

// ParseKeys parses SANDCREW_SECRET_KEYS. An error names an invalid entry only
// by its position, counted from 1 over every comma-separated field. It contains
// no part of the entry, not even the key ID, because any field of an invalid
// entry can hold key material.
func ParseKeys(value string) (*Keyring, error) {
	r := &Keyring{keys: make(map[string]cipher.AEAD)}
	positions := make(map[string]int)
	trim := func(s string) string { return strings.Trim(s, " \t\n\v\f\r") }
	for i, entry := range strings.Split(value, ",") {
		if trim(entry) == "" {
			continue
		}
		position := i + 1
		id, encoded, ok := strings.Cut(entry, ":")
		if !ok {
			return nil, fmt.Errorf("%w: entry %d must have the form <key ID>:<base64 key>", errKeys, position)
		}
		id, encoded = trim(id), trim(encoded)
		if !keyID.MatchString(id) {
			return nil, fmt.Errorf("%w: entry %d: the key ID must be 1 to 32 characters of letters, digits, '-' and '_'", errKeys, position)
		}
		if first, ok := positions[id]; ok {
			return nil, fmt.Errorf("%w: entry %d repeats the key ID of entry %d", errKeys, position, first)
		}
		var key []byte
		// The decoders skip line breaks, so a key that contains one is refused
		// here.
		if !strings.ContainsAny(encoded, "\r\n") {
			for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
				if raw, err := enc.DecodeString(encoded); err == nil {
					key = raw
					break
				}
			}
		}
		if len(key) != keySize {
			return nil, fmt.Errorf("%w: entry %d: the key must be %d bytes in base64", errKeys, position, keySize)
		}
		block, err := aes.NewCipher(key)
		clear(key)
		if err != nil {
			return nil, fmt.Errorf("%w: entry %d: the key is not usable", errKeys, position)
		}
		r.keys[id], err = cipher.NewGCMWithRandomNonce(block)
		if err != nil {
			return nil, fmt.Errorf("%w: entry %d: the key is not usable", errKeys, position)
		}
		positions[id] = position
		if r.primary == "" {
			r.primary = id
		}
	}
	if r.primary == "" {
		return nil, fmt.Errorf("%w: it has no entry", errKeys)
	}
	return r, nil
}

func (r *Keyring) Seal(value []byte, b Binding) Sealed {
	return Sealed{KeyID: r.primary, Ciphertext: r.keys[r.primary].Seal(nil, nil, value, b.aad())}
}
func (r *Keyring) Open(s Sealed, b Binding) ([]byte, error) {
	a := r.keys[s.KeyID]
	if a == nil {
		return nil, errors.New("unknown encryption key")
	}
	return a.Open(nil, nil, s.Ciphertext, b.aad())
}
