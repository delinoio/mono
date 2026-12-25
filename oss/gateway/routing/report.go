// SPDX-License-Identifier: Apache-2.0

package routing

import "time"

// ApplyReport uses the vendor's own usage report of a credential. A nonzero
// until means that the vendor refuses every request before that time. A zero
// until means that all windows have allowance. started is when the request for
// the report began: a report from before a refusal says nothing about it.
//
// A report ends only an exhausted block without a time from the provider's
// refusal, and a block that an earlier report set. A throttle measures the
// request rate, which a usage report does not cover, and a rejected key needs a
// person.
func (s *State) ApplyReport(c Candidate, until, started, now time.Time) {
	key := c.keyID()
	b, known := s.KeyBlocks[key]
	active := known && now.Before(s.KeyBlockedUntil[key])
	if known && !started.After(b.At) {
		return
	}
	replaceable := b.Reason == BlockExhausted && (b.Guessed || b.Reported)
	if until.After(now) {
		if active && (b.Reason == BlockUnauthorized || !replaceable && !until.After(s.KeyBlockedUntil[key])) {
			return
		}
		if s.KeyBlockedUntil == nil {
			s.KeyBlockedUntil = map[string]time.Time{}
		}
		if s.KeyBlocks == nil {
			s.KeyBlocks = map[string]block{}
		}
		s.KeyBlockedUntil[key] = until
		s.KeyBlocks[key] = block{Reason: BlockExhausted, At: now, Reported: true}
		return
	}
	if replaceable {
		delete(s.KeyBlockedUntil, key)
		delete(s.KeyBlocks, key)
	}
}

// BlockedAt returns the start of the active block, or a zero time.
func (s *State) BlockedAt(c Candidate, now time.Time) time.Time {
	if s.Block(c, now) == nil {
		return time.Time{}
	}
	return s.KeyBlocks[c.keyID()].At
}

// RecoveryKnown reports whether the end of an active block came from the
// provider. Otherwise it is only the next time to try.
func (s *State) RecoveryKnown(c Candidate, now time.Time) bool {
	return s.Block(c, now) != nil && !s.KeyBlocks[c.keyID()].Guessed
}
