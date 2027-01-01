// SPDX-License-Identifier: Apache-2.0

// Package keys models logical inference credentials and agent runs. Serialize
// changes with the corresponding ledger operation in the same transaction.
package keys

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

var (
	ErrDenied   = errors.New("inference access denied")
	ErrInvalid  = errors.New("invalid key or run settings")
	ErrConflict = errors.New("operation conflicts with current state")
)

type State struct {
	Keys map[string]*Key
	// The index contains digests of random bearer tokens, never tokens.
	Digests map[string]credential
	Pending map[string]pendingVersion
	Runs    map[string]*Run
	Events  map[string][]Event
	Tools   map[string][]Tool
}

type credential struct {
	KeyID, VersionID string
}

type Caps struct {
	// Zero means no additional limit at this level.
	Requests, Tokens, MicroUSD int64
}

type Policy struct {
	Caps
	// Omitted lists inherit the enclosing scope. Empty lists grant nothing.
	Models, Providers []string
	ExpiresAt         time.Time
}

type Key struct {
	ID, Name, Workspace, Owner string
	ParentID, RunID            string
	Policy
	Versions  []Version
	RevokedAt time.Time
	Rotation  *Schedule
}

type Version struct {
	ID                            string
	IssuedAt, LastUsed, RevokedAt time.Time
	// Holder is the person who received the token of this version.
	Holder string `json:",omitempty"`
}

type Issued struct {
	KeyID, VersionID, Token string
}

type Limit struct {
	Kind, ID string
	Caps
}

type Access struct {
	Workspace, Owner, KeyID, EphemeralID, RunID string
	Models, Providers                           []string
	Limits                                      []Limit
	// Holder is the person who received the presented token. An administrator
	// can issue or rotate a key for another owner.
	Holder string `json:",omitempty"`
}

// Allows applies grants to resolved routes, including fallback candidates.
func (a Access) Allows(model, provider string) bool {
	return a.KeyID != "" && allowed(a.Models, model) && allowed(a.Providers, provider)
}

func allowed(grants []string, value string) bool {
	return grants == nil || slices.Contains(grants, value)
}

func intersect(parent, child []string) []string {
	if parent == nil {
		return slices.Clone(child)
	}
	if child == nil {
		return slices.Clone(parent)
	}
	result := make([]string, 0, len(child))
	for _, item := range child {
		if allowed(parent, item) {
			result = append(result, item)
		}
	}
	return result
}

func (c Caps) validate() error {
	for _, limit := range []struct {
		name  string
		value int64
	}{{"Requests", c.Requests}, {"Tokens", c.Tokens}, {"MicroUSD", c.MicroUSD}} {
		if limit.value < 0 {
			return schema.New(ErrInvalid, schema.Path(limit.name), "A cap must not be negative.", "Use 0 for no cap at this level.")
		}
	}
	return nil
}

func (p Policy) validate(now time.Time) error {
	if err := p.Caps.validate(); err != nil {
		return err
	}
	if !p.ExpiresAt.IsZero() && !p.ExpiresAt.After(now) {
		return schema.New(ErrInvalid, "/ExpiresAt", "The expiry must be in the future.", "")
	}
	if i := slices.Index(p.Models, ""); i >= 0 {
		return schema.New(ErrInvalid, schema.Path("Models", i), "A model must not be empty.", "Omit Models to inherit all models. An empty list grants none.")
	}
	if i := slices.Index(p.Providers, ""); i >= 0 {
		return schema.New(ErrInvalid, schema.Path("Providers", i), "A provider must not be empty.", "Omit Providers to inherit all providers. An empty list grants none.")
	}
	return nil
}

func newID(now time.Time) string {
	var b [16]byte
	rand.Read(b[:])
	var stamp [8]byte
	binary.BigEndian.PutUint64(stamp[:], uint64(now.UnixMilli()))
	copy(b[:6], stamp[2:])
	b[6] = b[6]&0x0f | 0x70
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func digest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func newVersion(k *Key, now time.Time) Issued {
	var secret [32]byte
	rand.Read(secret[:])
	prefix := "dgv_"
	if k.ParentID != "" {
		prefix = "dge_"
	}
	return Issued{k.ID, newID(now), prefix + base64.RawURLEncoding.EncodeToString(secret[:])}
}

func (s *State) activate(k *Key, versionID, hash string, overlap time.Duration, now time.Time) {
	if s.Digests == nil {
		s.Digests = make(map[string]credential)
	}
	if len(k.Versions) > 0 {
		// A subsequent rotation cannot extend an earlier grace period.
		deadline := now.Add(overlap)
		for i := range k.Versions {
			old := &k.Versions[i]
			if old.RevokedAt.IsZero() || deadline.Before(old.RevokedAt) {
				old.RevokedAt = deadline
			}
		}
	}
	k.Versions = append(k.Versions, Version{ID: versionID, IssuedAt: now})
	s.Digests[hash] = credential{k.ID, versionID}
}

func (s *State) issue(k *Key, now time.Time) Issued {
	if s.Keys == nil {
		s.Keys = make(map[string]*Key)
	}
	s.Keys[k.ID] = k
	value := newVersion(k, now)
	s.activate(k, value.VersionID, digest(value.Token), 0, now)
	return value
}

func (s *State) key(workspace, id string) (*Key, error) {
	k := s.Keys[id]
	if k == nil || workspace == "" || k.Workspace != workspace {
		return nil, ErrDenied
	}
	return k, nil
}

func (k *Key) active(now time.Time) bool {
	return k != nil && k.RevokedAt.IsZero() && (k.ExpiresAt.IsZero() || now.Before(k.ExpiresAt)) &&
		slices.ContainsFunc(k.Versions, func(v Version) bool { return v.active(now) })
}

func (v Version) active(now time.Time) bool {
	return v.RevokedAt.IsZero() || now.Before(v.RevokedAt)
}

func (s *State) Authenticate(token, runID string, now time.Time) (Access, error) {
	return s.authenticate(token, runID, now, true)
}

// CheckToken authenticates a token without recording key use.
func (s *State) CheckToken(token, runID string, now time.Time) (Access, error) {
	return s.authenticate(token, runID, now, false)
}

func (s *State) authenticate(token, runID string, now time.Time, recordUse bool) (Access, error) {
	if len(token) != 47 || (!strings.HasPrefix(token, "dgv_") && !strings.HasPrefix(token, "dge_")) {
		return Access{}, ErrDenied
	}
	ref, ok := s.Digests[digest(token)]
	if !ok {
		return Access{}, ErrDenied
	}
	k := s.Keys[ref.KeyID]
	if k == nil {
		return Access{}, ErrDenied
	}
	for i := range k.Versions {
		v := &k.Versions[i]
		if v.ID == ref.VersionID && v.active(now) {
			a, err := s.Inspect(k.Workspace, k.ID, runID, now)
			if err == nil {
				a.Holder = v.Holder
			}
			if err == nil && recordUse && now.After(v.LastUsed) {
				v.LastUsed = now
			}
			return a, err
		}
	}
	return Access{}, ErrDenied
}

// Inspect resolves live parent grants rather than trusting a snapshot at
// derivation. The caller must reserve against all Limits plus the workspace.
func (s *State) Inspect(workspace, keyID, runID string, now time.Time) (Access, error) {
	k, err := s.key(workspace, keyID)
	if err != nil || !k.active(now) || (k.RunID != "" && k.RunID != runID) {
		return Access{}, ErrDenied
	}
	a := Access{Workspace: workspace, KeyID: k.ID, Owner: k.Owner, RunID: runID, Models: slices.Clone(k.Models), Providers: slices.Clone(k.Providers)}
	for _, v := range k.Versions {
		if v.active(now) {
			a.Holder = v.Holder // The newest version comes last.
		}
	}
	if k.ParentID != "" {
		parent, err := s.key(workspace, k.ParentID)
		if err != nil || !parent.active(now) || parent.ParentID != "" || parent.Owner != k.Owner {
			return Access{}, ErrDenied
		}
		a.KeyID = parent.ID
		a.EphemeralID = k.ID
		a.Models = intersect(parent.Models, k.Models)
		a.Providers = intersect(parent.Providers, k.Providers)
		a.Limits = append(a.Limits, Limit{"ephemeral", k.ID, k.Caps})
		k = parent
	}
	a.Limits = append(a.Limits, Limit{"key", k.ID, k.Caps})
	for id := runID; id != ""; {
		r := s.Runs[id]
		if r == nil || r.Workspace != workspace || r.KeyID != a.KeyID || !r.StoppedAt.IsZero() || len(a.Limits) > len(s.Runs)+2 {
			return Access{}, ErrDenied
		}
		a.Limits = append(a.Limits, Limit{"run", r.ID, r.Caps})
		id = r.ParentID
	}
	return a, nil
}
