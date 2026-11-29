// SPDX-License-Identifier: Apache-2.0

// Package uuidv7 generates and parses UUID version 7 identifiers
// (RFC 9562) in canonical text form. Repository services use them as the
// default identifier of persisted entities. OwnSand also uses them for
// caller-generated exec_id, read_id, write_id, idempotency_key and
// authorization_id values.
//
// Generation uses github.com/google/uuid. Generated values increase strictly
// within a process, sharing the sequence with other google/uuid v7 callers.
// New and NewString use the system clock and crypto/rand.
package uuidv7

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"
)

// UUID is a 16-byte UUID.
type UUID [16]byte

// ErrInvalid reports a value that is not a canonical UUID v7.
var ErrInvalid = errors.New("uuidv7: not a canonical UUID v7")

// Compare the time itself before calling UnixMilli. Far-future times can
// wrap to small values when converted to milliseconds.
var (
	unixEpoch      = time.UnixMilli(0)
	timestampLimit = time.UnixMilli(1 << 48)
)

var errTimestampRange = errors.New("uuidv7: timestamp out of range")

// New returns a new UUID v7.
func New() (UUID, error) {
	return newV7(rand.Reader)
}

func newV7(random io.Reader) (UUID, error) {
	id, err := uuid.NewV7FromReader(random)
	if err != nil {
		return UUID{}, fmt.Errorf("uuidv7: read random bytes: %w", err)
	}
	return UUID(id), nil
}

// NewString returns a new UUID v7 in canonical text form.
func NewString() (string, error) {
	id, err := New()
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

// FromTime returns a UUID v7 with the given timestamp and random bits from
// random (crypto/rand when nil). It does not guarantee ordering; tests use it
// to build IDs with a known timestamp.
func FromTime(t time.Time, random io.Reader) (UUID, error) {
	if random == nil {
		random = rand.Reader
	}
	if t.Before(unixEpoch) || !t.Before(timestampLimit) {
		return UUID{}, errTimestampRange
	}
	// The timestamp replaces the first six bytes. Read the remaining ten
	// separately to preserve the caller's entropy input and read errors.
	var source [16]byte
	if _, err := io.ReadFull(random, source[6:]); err != nil {
		return UUID{}, fmt.Errorf("uuidv7: read random bytes: %w", err)
	}
	id, err := uuid.NewRandomFromReader(bytes.NewReader(source[:]))
	if err != nil {
		return UUID{}, fmt.Errorf("uuidv7: read random bytes: %w", err)
	}
	timestamp := uint64(t.UnixMilli())
	binary.BigEndian.PutUint32(id[:4], uint32(timestamp>>16))
	binary.BigEndian.PutUint16(id[4:6], uint16(timestamp))
	id[6] = 0x70 | id[6]&0x0f
	return UUID(id), nil
}

// Parse parses a canonical UUID v7 text form (8-4-4-4-12 hexadecimal digits,
// either case). It rejects other versions and variants.
func Parse(s string) (UUID, error) {
	if len(s) != 36 {
		return UUID{}, ErrInvalid
	}
	id, err := uuid.Parse(s)
	if err != nil || id.Version() != 7 || id.Variant() != uuid.RFC4122 {
		return UUID{}, ErrInvalid
	}
	return UUID(id), nil
}

// Valid reports whether s is a canonical UUID v7.
func Valid(s string) bool {
	_, err := Parse(s)
	return err == nil
}

// TimeOf parses s and returns its timestamp.
func TimeOf(s string) (time.Time, error) {
	id, err := Parse(s)
	if err != nil {
		return time.Time{}, err
	}
	return id.Time(), nil
}

// Version returns the UUID version number.
func (u UUID) Version() int {
	return int(uuid.UUID(u).Version())
}

// Time returns the millisecond Unix timestamp from the first 48 bits.
func (u UUID) Time() time.Time {
	return time.UnixMilli(int64(binary.BigEndian.Uint64(u[:8]) >> 16))
}

// String returns the canonical lowercase text form.
func (u UUID) String() string {
	return uuid.UUID(u).String()
}
