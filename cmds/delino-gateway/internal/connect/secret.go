// SPDX-License-Identifier: Apache-2.0

// Package connect lets a person add their own AI subscription to a gateway. It
// takes the provider key from the person and sends it to the gateway in one
// account.connect call. The key never reaches a log, an argument or a file.
package connect

import (
	"errors"
	"log/slog"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Secret holds a provider key. Every common way to print it shows a mask, so
// that a later change cannot disclose it by accident.
type Secret struct{ value string }

const mask = "********"

func (Secret) String() string               { return mask }
func (Secret) GoString() string             { return mask }
func (Secret) MarshalText() ([]byte, error) { return []byte(mask), nil }
func (Secret) LogValue() slog.Value         { return slog.StringValue(mask) }

// Empty reports whether there is no key.
func (s Secret) Empty() bool { return s.value == "" }

const maxKey = 65536

// ErrKey describes the only accepted form of a key, without any part of it.
var ErrKey = errors.New("supply one provider key without spaces or line breaks")

// NewSecret removes the surrounding space of a pasted key and checks the rest.
// A vendor key has no spaces, so a pasted sentence or two keys are a mistake.
func NewSecret(raw string) (Secret, error) {
	value := strings.TrimSpace(raw)
	if value == "" || len(value) > maxKey || !utf8.ValidString(value) ||
		strings.ContainsFunc(value, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return Secret{}, ErrKey
	}
	// A gateway credential is not a provider key. Do not send it to a vendor.
	for _, prefix := range []string{"dgv_", "dge_", "dgs_", "dgsa_", "dgh_", "dgi_", "dgr_"} {
		if strings.HasPrefix(value, prefix) {
			return Secret{}, errors.New("this is a Delino Gateway credential, not a provider key")
		}
	}
	return Secret{value}, nil
}
