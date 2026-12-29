// SPDX-License-Identifier: Apache-2.0

// Package privacy tracks request ownership and optional encrypted results.
// Run each transition inside the gateway's shared database transaction.
// Authorization and content checks apply before using any replay or hit.
package privacy

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash"
	"time"
)

type Status string

const (
	New              Status = "new"
	Pending          Status = "pending"
	Uncertain        Status = "uncertain"
	Unavailable      Status = "unavailable"
	Replay           Status = "replay"
	DefaultRetention        = 24 * time.Hour
)

var (
	ErrConflict = errors.New("idempotency key already claimed for a different request")
	ErrInvalid  = errors.New("invalid request identity or retention")
)

// Request is transient. Key identifies the logical virtual key across rotations.
// Partition binds effective grants, customer, run and policy revision. Include all
// representation-affecting headers in Variant, excluding bearer credentials.
// Method, Path, Query and Body describe the original request before rewriting.
type Request struct {
	Workspace, Key, ID                     string
	Idempotency, Query, Variant, Partition string `json:"-"`
	WorkspaceEpoch                         uint64 `json:"-"`
	Method, Path, Provider, Model, Version string
	Body, Secret                           []byte `json:"-"`
	AllowStore                             bool
	CacheTTL, Retention                    time.Duration
}

type Result struct {
	Status    Status
	ID, JobID string
	Body      []byte
}

// Only State is durable. The caller supplies the installation key on every
// transition. The indexes never contain raw idempotency keys, grants or inputs.
type State struct {
	Claims  map[string]claim
	Cache   map[string]string
	Results map[string]entry
}

type claim struct {
	Workspace, ID, Fingerprint, Partition string
	Status                                Status
	Expires                               time.Time
	Job                                   []byte
	ResultID                              string
}

type entry struct {
	Workspace, Index string
	Created, Expires time.Time
	Data             []byte
}

// Length prefixes distinguish tuples even if client-controlled bytes contain
// the same separators used by a native protocol.
func tuple(h hash.Hash, fields ...string) string {
	for _, field := range fields {
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(field))))
		h.Write([]byte(field))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (r Request) digest(fields ...string) string {
	return tuple(hmac.New(sha256.New, r.Secret), fields...)
}

func (r Request) index() string {
	// Keep the claim reachable if a replica has the wrong installation key.
	// A mismatch must cause a conflict rather than a second dispatch.
	return tuple(sha256.New(), r.Workspace, r.Key, r.Idempotency)
}

func (r Request) fingerprint() string {
	body := sha256.Sum256(r.Body)
	return r.digest("request", r.Workspace, r.Key, r.Method, r.Path, r.Query, r.Variant, string(body[:]))
}

func (r Request) cacheIndex() string {
	return r.digest("cache", r.Partition, r.fingerprint(), r.Provider, r.Model, r.Version)
}

func (r Request) valid() bool {
	return r.Workspace != "" && r.Key != "" && r.ID != "" && r.Method != "" && r.Path != "" &&
		len(r.Secret) == 32 && r.Retention >= 0 && r.CacheTTL >= 0
}

func (r Request) cacheable() bool {
	return r.AllowStore && r.CacheTTL > 0 && r.Partition != "" && r.Provider != "" &&
		r.Model != "" && r.Version != "" && r.valid()
}

func (r Request) aead() (cipher.AEAD, error) {
	mac := hmac.New(sha256.New, r.Secret)
	mac.Write([]byte("delino-gateway/privacy/v1/result-encryption"))
	block, err := aes.NewCipher(mac.Sum(nil))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// Claim must commit before queueing or dispatch. Only New allows execution.
// Pending and uncertain claims survive restarts and have no time-based expiry.
func (s *State) Claim(r Request, now time.Time) (Result, error) {
	if r.Idempotency == "" {
		return Result{Status: New, ID: r.ID}, nil
	}
	if !r.valid() {
		return Result{}, ErrInvalid
	}
	key := r.index()
	fingerprint := r.fingerprint()
	partition := r.digest("partition", r.Partition)
	old, ok := s.Claims[key]
	if !ok || (!old.Expires.IsZero() && !now.Before(old.Expires)) {
		if s.Claims == nil {
			s.Claims = make(map[string]claim)
		}
		s.Claims[key] = claim{Workspace: r.Workspace, ID: r.ID, Fingerprint: fingerprint, Partition: partition, Status: Pending}
		return Result{Status: New, ID: r.ID}, nil
	}
	if old.Fingerprint != fingerprint {
		return Result{}, ErrConflict
	}
	if old.Partition != partition {
		return Result{Status: Unavailable}, nil
	}
	result := Result{Status: old.Status, ID: old.ID}
	if len(old.Job) > 0 && r.Partition != "" {
		aead, err := r.aead()
		if err != nil {
			return Result{}, err
		}
		job, err := aead.Open(nil, nil, old.Job, []byte(r.digest("job", key, old.ID, partition)))
		if err != nil {
			return Result{}, ErrInvalid
		}
		result.JobID = string(job)
		result.Status = Replay
	} else if old.ResultID != "" && r.cacheable() {
		if body, ok := s.open(r, r.cacheIndex(), old.ResultID, now); ok {
			result.Status = Replay
			result.Body = body
		}
	}
	return result, nil
}

// Lookup runs after route selection. A cache hit cannot extend the original
// retention deadline. A shorter current policy takes effect immediately.
func (s *State) Lookup(r Request, now time.Time) ([]byte, bool) {
	if !r.cacheable() {
		return nil, false
	}
	index := r.cacheIndex()
	return s.open(r, index, s.Cache[index], now)
}

func (s *State) open(r Request, index, id string, now time.Time) ([]byte, bool) {
	row, ok := s.Results[id]
	if !ok || row.Workspace != r.Workspace || row.Index != index ||
		!now.Before(row.Expires) || !now.Before(row.Created.Add(r.CacheTTL)) {
		return nil, false
	}
	aead, err := r.aead()
	if err != nil {
		return nil, false
	}
	body, err := aead.Open(nil, nil, row.Data, []byte(r.digest("body", index, id)))
	return body, err == nil
}

// Complete runs in the settlement transaction. Supply a filtered successful
// body, a proxy job ID, or neither for non-retained results such as streams.
// A reconciler may resolve an uncertain outcome using the original claim.
// A stale worker cannot complete a newer claim after the old one expired.
func (s *State) Complete(r Request, body []byte, jobID string, uncertain bool, now time.Time) error {
	keyed := r.Idempotency != ""
	if !keyed && (!r.cacheable() || uncertain || len(body) == 0 || jobID != "") {
		return nil
	}
	if !r.valid() {
		return ErrInvalid
	}
	key := r.index()
	c := s.Claims[key]
	if keyed {
		if c.ID != r.ID || c.Fingerprint != r.fingerprint() || c.Partition != r.digest("partition", r.Partition) {
			return ErrConflict
		}
		if c.Status == Unavailable {
			return nil
		}
		c.finish(!uncertain, r.Retention, now)
		if uncertain {
			s.Claims[key] = c
			return nil
		}
	}
	if jobID != "" && r.Partition != "" {
		aead, err := r.aead()
		if err != nil {
			return err
		}
		c.Job = aead.Seal(nil, nil, []byte(jobID), []byte(r.digest("job", key, c.ID, c.Partition)))
	} else if r.cacheable() && len(body) > 0 && jobID == "" {
		id, err := s.store(r, body, now)
		if err != nil {
			return err
		}
		c.ResultID = id
	}
	if keyed {
		s.Claims[key] = c
	}
	return nil
}

func (s *State) store(r Request, body []byte, now time.Time) (string, error) {
	index := r.cacheIndex()
	if id, ok := s.Cache[index]; ok {
		if old, found := s.open(r, index, id, now); found && bytes.Equal(old, body) {
			return id, nil
		}
	}
	if _, exists := s.Results[r.ID]; exists {
		return "", ErrConflict
	}
	aead, err := r.aead()
	if err != nil {
		return "", err
	}
	sealed := aead.Seal(nil, nil, body, []byte(r.digest("body", index, r.ID)))
	if s.Results == nil {
		s.Results = make(map[string]entry)
	}
	if s.Cache == nil {
		s.Cache = make(map[string]string)
	}
	s.Results[r.ID] = entry{Workspace: r.Workspace, Index: index, Created: now, Expires: now.Add(r.CacheTTL), Data: sealed}
	s.Cache[index] = r.ID
	return r.ID, nil
}

func (s *State) remove(id string, row entry) {
	delete(s.Results, id)
	if s.Cache[row.Index] == id {
		delete(s.Cache, row.Index)
	}
}

// Invalidate erases retained content without permitting repeat inference.
func (s *State) Invalidate(workspace string) {
	for id, row := range s.Results {
		if row.Workspace == workspace {
			s.remove(id, row)
		}
	}
}

func (s *State) Purge(now time.Time) {
	for key, c := range s.Claims {
		if !c.Expires.IsZero() && !now.Before(c.Expires) {
			delete(s.Claims, key)
		}
	}
	for id, row := range s.Results {
		if !now.Before(row.Expires) {
			s.remove(id, row)
		}
	}
}

func (c *claim) finish(settled bool, ttl time.Duration, now time.Time) {
	if !settled {
		c.Status = Uncertain
		return
	}
	if ttl == 0 {
		ttl = DefaultRetention
	}
	c.Expires = now.Add(ttl)
	c.Status = Unavailable
}

// Recover transitions a lost worker's claim without reconstructing client
// inputs. Set settled only after the corresponding ledger entry is reconciled.
// Requests without an idempotency key do not have a claim to recover.
func (s *State) Recover(workspace, id string, settled bool, retention time.Duration, now time.Time) error {
	if workspace == "" || id == "" || retention < 0 {
		return ErrInvalid
	}
	for key, c := range s.Claims {
		if c.Workspace == workspace && c.ID == id && (c.Status == Pending || c.Status == Uncertain) {
			c.finish(settled, retention, now)
			s.Claims[key] = c
			break
		}
	}
	return nil
}
