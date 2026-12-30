// SPDX-License-Identifier: Apache-2.0

// Package secrets binds provider credentials to a workspace and key ID.
// A reference names an operator-approved destination, never a client-specified
// endpoint or environment variable. A provider reference also has an approved
// provider origin, and its secret goes to no other origin. Each dispatch reads
// the current value. No decrypted value is persisted or used as a fallback
// after a failed refresh.
package secrets

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	ErrInvalid     = errors.New("invalid credential or secret binding")
	ErrUnavailable = errors.New("credential refresh failed")
	ErrDelivery    = errors.New("secret delivery not confirmed")
	// ErrOriginMissing and ErrOriginMismatch report a provider reference that
	// its binding does not permit for the origin of the destination.
	ErrOriginMissing  = errors.New("secret reference has no approved origin")
	ErrOriginMismatch = errors.New("secret reference does not approve this origin")
)

// Credential belongs in encrypted storage. Only return Status to API clients.
type Credential struct {
	Ciphertext []byte
}

type Status struct {
	Mask        string
	LastAttempt time.Time
	LastSuccess time.Time
	Verified    bool
}

// Record applies to the revision that was resolved. Callers must compare that
// revision with the current one under the database lock before updating it.
func (s *Status) Record(now time.Time, err error) {
	if now.Before(s.LastAttempt) {
		return
	}
	s.Mask = "********"
	s.LastAttempt = now
	s.Verified = err == nil
	if s.Verified {
		s.LastSuccess = now
	}
}

type material struct {
	Value string
	Ref   string
}

func binding(key []byte, workspace, id string) (cipher.AEAD, []byte, error) {
	if len(key) != 32 || workspace == "" || id == "" || !utf8.ValidString(workspace) || !utf8.ValidString(id) {
		return nil, nil, ErrInvalid
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, ErrInvalid
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, nil, ErrInvalid
	}
	aad, _ := json.Marshal([3]string{"delino.gateway.provider.v1", workspace, id})
	return aead, aad, nil
}

// Provider secrets are single header values. Reject invalid bytes before they
// can reach transports or be silently replaced by JSON encoding.
func validValue(value string) bool {
	return len(value) > 0 && len(value) <= 65536 && utf8.ValidString(value) &&
		strings.TrimSpace(value) == value && strings.IndexFunc(value, unicode.IsControl) < 0
}

// Seal encrypts exactly one of plaintext and ref. Rotation creates a new
// credential for the same ID. The caller swaps the two in one transaction.
// destination is the base URL of the provider. A ref is accepted only if its
// binding approves the origin of that URL.
func Seal(key []byte, workspace, id, destination, plaintext, ref string) (Credential, error) {
	aead, aad, err := binding(key, workspace, id)
	if err != nil || (plaintext == "") == (ref == "") {
		return Credential{}, ErrInvalid
	}
	if ref != "" {
		store, err := lookup(workspace, ref, provider)
		if err != nil {
			return Credential{}, err
		}
		if err := store.approves(destination); err != nil {
			return Credential{}, err
		}
	} else if !validValue(plaintext) {
		return Credential{}, ErrInvalid
	}
	raw, _ := json.Marshal(material{plaintext, ref})
	return Credential{Ciphertext: aead.Seal(nil, nil, raw, aad)}, nil
}

// Resolve must run outside the transaction. Callers exclude the route on
// error, including on timeouts, configuration changes and missing bindings.
// destination is the URL that receives the returned value. The binding of a
// reference is checked again, before the store is read.
func Resolve(ctx context.Context, key []byte, workspace, id, destination string, c Credential) (string, error) {
	aead, aad, err := binding(key, workspace, id)
	if err != nil || ctx.Err() != nil {
		return "", ErrUnavailable
	}
	raw, err := aead.Open(nil, nil, c.Ciphertext, aad)
	if err != nil {
		return "", ErrUnavailable
	}
	var m material
	if json.Unmarshal(raw, &m) != nil {
		return "", ErrUnavailable
	}
	if m.Ref != "" {
		store, err := lookup(workspace, m.Ref, provider)
		if errors.Is(err, ErrInvalid) {
			return "", ErrUnavailable
		}
		if err == nil {
			err = store.approves(destination)
		}
		if err != nil {
			// The operator needs this to find an entry to approve. Never log the
			// reference or the destination.
			slog.WarnContext(ctx, "provider secret reference refused", "workspace", workspace, "credential", id, "reason", err)
			return "", fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		m.Value, err = store.exchange(ctx, "")
		if err != nil {
			return "", ErrUnavailable
		}
	}
	if !validValue(m.Value) {
		return "", ErrUnavailable
	}
	return m.Value, nil
}

// ValidateDelivery checks a scheduled destination without sending any secret.
// Deliver checks the binding again at execution time.
func ValidateDelivery(workspace, ref string) error {
	_, err := lookup(workspace, ref, delivery)
	return err
}

// Deliver makes one write to a dedicated destination. The scheduler claims
// the job durably before calling this function. An ambiguous outcome does
// not authorize replay or retirement of the previous credential.
func Deliver(ctx context.Context, workspace, ref, token string) error {
	store, err := lookup(workspace, ref, delivery)
	if err != nil || !validValue(token) {
		return ErrDelivery
	}
	if _, err = store.exchange(ctx, token); err != nil {
		return ErrDelivery
	}
	return nil
}
