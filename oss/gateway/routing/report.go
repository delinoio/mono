// SPDX-License-Identifier: Apache-2.0

package routing

import "time"

// held is a refusal of the provider beneath the block of a usage report.
type held struct {
	Reason  BlockReason
	At      time.Time
	Until   time.Time
	Strikes int  `json:",omitempty"`
	Guessed bool `json:",omitempty"`
}

// replaceable reports whether a usage report decides about the block. That is
// an exhausted block without a time from the provider's refusal, or a block that
// an earlier report set. A throttle measures the request rate, which a usage
// report does not cover, and a rejected key needs a person.
func (b block) replaceable() bool {
	return b.Reason == BlockExhausted && (b.Guessed || b.Reported)
}

// hold keeps the refusal that ends last.
func (b *block) hold(refusal block, until time.Time) {
	if b.Held == nil || until.After(b.Held.Until) {
		b.Held = &held{Reason: refusal.Reason, At: refusal.At, Until: until, Strikes: refusal.Strikes, Guessed: refusal.Guessed}
	}
}

// ApplyReport uses the vendor's own usage report of a credential. A nonzero
// until means that the vendor refuses every request before that time. A zero
// until means that all windows have allowance. started is when the request for
// the report began: a report from before a refusal says nothing about it.
//
// A refusal that a report cannot end stays in force until its own end, also
// when it is beneath a longer block of a report.
func (s *State) ApplyReport(c Candidate, until, started, now time.Time) {
	key := c.keyID()
	b, known := s.KeyBlocks[key]
	end := s.KeyBlockedUntil[key]
	if known && !started.After(b.At) {
		return
	}
	reported := block{Reason: BlockExhausted, At: now, Reported: true, Held: b.Held}
	if known && now.Before(end) && !b.replaceable() {
		if b.Reason == BlockUnauthorized {
			return
		}
		reported.hold(b, end)
	}
	if h := reported.Held; h != nil && now.Before(h.Until) && !until.After(h.Until) {
		s.setBlock(key, block{Reason: h.Reason, At: h.At, Strikes: h.Strikes, Guessed: h.Guessed}, h.Until)
		return
	}
	if until.After(now) {
		s.setBlock(key, reported, until)
		return
	}
	if b.replaceable() {
		delete(s.KeyBlockedUntil, key)
		delete(s.KeyBlocks, key)
	}
}

func (s *State) setBlock(key string, b block, until time.Time) {
	if s.KeyBlockedUntil == nil {
		s.KeyBlockedUntil = map[string]time.Time{}
	}
	if s.KeyBlocks == nil {
		s.KeyBlocks = map[string]block{}
	}
	s.KeyBlockedUntil[key], s.KeyBlocks[key] = until, b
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
