// SPDX-License-Identifier: FSL-1.1-ALv2

// Package secrets binds encrypted values to their owner and record.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
)

type Kind string

const (
	VendorCredential Kind = "vendor_credential"
	SessionSecret    Kind = "session_secret"
	PushSubscription Kind = "push_subscription"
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

var keyID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,32}$")
var errKeys = errors.New("invalid SANDCREW_SECRET_KEYS")

func ParseKeys(value string) (*Keyring, error) {
	r := &Keyring{keys: make(map[string]cipher.AEAD)}
	trim := func(s string) string { return strings.Trim(s, " \t\n\v\f\r") }
	for _, entry := range strings.Split(value, ",") {
		if trim(entry) == "" {
			continue
		}
		id, encoded, ok := strings.Cut(entry, ":")
		id, encoded = trim(id), trim(encoded)
		if !ok || !keyID.MatchString(id) || r.keys[id] != nil || strings.ContainsAny(encoded, "\r\n") {
			return nil, errKeys
		}
		var key []byte
		for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
			if raw, err := enc.DecodeString(encoded); err == nil {
				key = raw
				break
			}
		}
		if len(key) != 32 {
			return nil, errKeys
		}
		block, err := aes.NewCipher(key)
		clear(key)
		if err != nil {
			return nil, errKeys
		}
		r.keys[id], err = cipher.NewGCMWithRandomNonce(block)
		if err != nil {
			return nil, errKeys
		}
		if r.primary == "" {
			r.primary = id
		}
	}
	if r.primary == "" {
		return nil, errKeys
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
