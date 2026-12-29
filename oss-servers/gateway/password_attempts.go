// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"container/list"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/identity"
)

const (
	passwordAttemptLimit  = 10
	passwordAttemptWindow = 15 * time.Minute
	passwordAttemptKeys   = 100_000
)

type passwordAttempts struct {
	mu                         sync.Mutex
	emails, tickets, addresses attemptBuckets
	now                        func() time.Time // Set only by tests, before serving.
}

type attemptBuckets struct {
	fullReported bool
	entries      map[[sha256.Size]byte]*attemptBucket
	idle         list.List // LRU of entries without in-flight reservations.
	expiry       list.List // By most recent failure, oldest first.
}

type attemptBucket struct {
	key          [sha256.Size]byte
	failures     []time.Time
	inFlight     int
	reported     bool
	idle, expiry *list.Element
}

type attemptKey struct {
	buckets *attemptBuckets
	digest  [sha256.Size]byte
}

func passwordClientAddress(peer string, h http.Header, trusted bool) netip.Addr {
	if trusted {
		headers := h.Values("X-Forwarded-For")
		if len(headers) == 0 {
			return netip.Addr{}
		}
		last := headers[len(headers)-1]
		last = last[strings.LastIndexByte(last, ',')+1:]
		ip, err := netip.ParseAddr(strings.TrimSpace(last))
		if err != nil || ip.Zone() != "" {
			return netip.Addr{}
		}
		return ip.Unmap()
	}
	addr, err := netip.ParseAddrPort(peer)
	if err != nil {
		return netip.Addr{}
	}
	ip := addr.Addr().Unmap()
	if ip.IsLoopback() {
		return netip.Addr{}
	}
	return ip.WithZone("")
}

func (a *passwordAttempts) keys(action string, raw json.RawMessage, ip netip.Addr) []attemptKey {
	var in struct{ Email, Token string }
	_ = json.Unmarshal(raw, &in) // Invalid inputs still count for their address.
	target := attemptKey{&a.tickets, sha256.Sum256([]byte(in.Token))}
	if action == "login" {
		target = attemptKey{&a.emails, sha256.Sum256([]byte(identity.NormalizeEmail(in.Email)))}
	}
	keys := []attemptKey{target}
	if ip.IsValid() {
		keys = append(keys, attemptKey{&a.addresses, sha256.Sum256(ip.AsSlice())})
	}
	return keys
}

func (a *passwordAttempts) time() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

func (b *attemptBucket) prune(cutoff time.Time) {
	for len(b.failures) > 0 && !b.failures[0].After(cutoff) {
		b.failures = b.failures[1:]
		b.reported = false
	}
}

func (s *attemptBuckets) forget(b *attemptBucket) {
	delete(s.entries, b.key)
	if b.idle != nil {
		s.idle.Remove(b.idle)
	}
	if b.expiry != nil {
		s.expiry.Remove(b.expiry)
	}
}

func (s *attemptBuckets) expire(cutoff time.Time) {
	for s.expiry.Len() > 0 {
		b := s.expiry.Front().Value.(*attemptBucket)
		if b.failures[len(b.failures)-1].After(cutoff) {
			return
		}
		s.expiry.Remove(b.expiry)
		b.expiry = nil
		b.prune(cutoff)
		if b.inFlight == 0 {
			s.forget(b)
		}
	}
}

// reserve checks all keys before taking any slot. A refusal reports the time
// to the next expiry, or a one-second retry when it only has reservations.
func (a *passwordAttempts) reserve(keys []attemptKey) (finish func(failed bool), retry time.Duration, report bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.time()
	cutoff := now.Add(-passwordAttemptWindow)
	for _, key := range keys {
		s := key.buckets
		s.expire(cutoff)
		if b := s.entries[key.digest]; b != nil {
			b.prune(cutoff)
			if len(b.failures)+b.inFlight < passwordAttemptLimit {
				continue
			}
			wait := time.Second
			if len(b.failures) > 0 {
				wait = b.failures[0].Add(passwordAttemptWindow).Sub(now)
			}
			retry = max(retry, wait)
			report = report || !b.reported
			b.reported = true
		} else if len(s.entries) == passwordAttemptKeys && s.idle.Len() == 0 {
			// Live reservations must remain accounted for even at capacity.
			retry = max(retry, time.Second)
			report = report || !s.fullReported
			s.fullReported = true
		}
	}
	if retry > 0 {
		return nil, retry, report
	}
	for _, key := range keys {
		s := key.buckets
		b := s.entries[key.digest]
		if b == nil {
			if len(s.entries) == passwordAttemptKeys {
				s.forget(s.idle.Front().Value.(*attemptBucket))
			}
			if s.entries == nil {
				s.entries = make(map[[sha256.Size]byte]*attemptBucket)
			}
			b = &attemptBucket{key: key.digest}
			s.entries[key.digest] = b
		}
		if b.idle != nil {
			s.idle.Remove(b.idle)
			b.idle = nil
		}
		b.inFlight++
	}
	return func(failed bool) { a.finish(keys, failed) }, 0, false
}

func (a *passwordAttempts) finish(keys []attemptKey, failed bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.time()
	cutoff := now.Add(-passwordAttemptWindow)
	for _, key := range keys {
		s := key.buckets
		s.expire(cutoff)
		b := s.entries[key.digest]
		b.prune(cutoff)
		b.inFlight--
		if failed {
			b.failures = append(b.failures, now)
			if b.expiry == nil {
				b.expiry = s.expiry.PushBack(b)
			} else {
				s.expiry.MoveToBack(b.expiry)
			}
		}
		if len(b.failures)+b.inFlight < passwordAttemptLimit {
			b.reported = false
		}
		if b.inFlight == 0 {
			s.fullReported = false
			if len(b.failures) == 0 {
				s.forget(b)
			} else {
				b.idle = s.idle.PushBack(b)
			}
		}
	}
}
