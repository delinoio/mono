// SPDX-License-Identifier: Apache-2.0

package ledger

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

type QueuePolicy struct {
	Enabled               bool
	Depth, MaxWaitSeconds int
	Priorities            map[string]int
}

func (q QueuePolicy) Validate() error {
	switch {
	case q.Depth < 0 || q.Enabled && q.Depth == 0:
		return schema.New(ErrInvalid, "/Depth", "An enabled queue needs a positive depth.", "")
	case q.MaxWaitSeconds < 0 || int64(q.MaxWaitSeconds) > int64((1<<63-1)/time.Second) || q.Enabled && q.MaxWaitSeconds == 0:
		return schema.New(ErrInvalid, "/MaxWaitSeconds", "An enabled queue needs a positive wait in seconds.", "")
	}
	if _, ok := q.Priorities[""]; ok {
		return schema.New(ErrInvalid, "/Priorities", "A priority name must not be empty.", "")
	}
	return nil
}

type Ticket struct {
	Request Request
	Until   time.Time
}

func (r Request) snapshot() Request {
	r.Candidates = slices.Clone(r.Candidates)
	for i, c := range r.Candidates {
		r.Candidates[i] = c.snapshot()
	}
	r.Queue.Priorities = maps.Clone(r.Queue.Priorities)
	r.Granted = slices.Clone(r.Granted)
	return r
}

func (r Request) priority(policy QueuePolicy) (int, error) {
	if r.Priority == "" {
		return 0, nil
	}
	p, ok := policy.Priorities[r.Priority]
	if !ok || !slices.Contains(r.Granted, r.Priority) {
		return 0, ErrPriority
	}
	return p, nil
}

// ahead assigns *virtual* slots to runnable peers ahead in priority/FIFO
// order. A waiter blocked on another scope cannot stall an independent route.
// No queued work is charged or dispatched using the stored policy snapshot.
func (s *State) ahead(r Request, position, priority int, now time.Time) map[string]int64 {
	type peer struct {
		request Request
		rank    int
	}
	var earlier []peer
	for i, t := range s.Queue {
		other := t.Request
		if other.Workspace != r.Workspace || other.ID == r.ID {
			continue
		}
		p, err := other.priority(r.Queue)
		if err == nil && (p > priority || p == priority && i < position) {
			earlier = append(earlier, peer{other, p})
		}
	}
	slices.SortStableFunc(earlier, func(a, b peer) int { return cmp.Compare(b.rank, a.rank) })
	slots := make(map[string]int64)
	for _, peer := range earlier {
		if i, err := s.choose(peer.request, now, slots); err == nil {
			for _, scope := range peer.request.Candidates[i].Scopes {
				slots[scope.ID]++
			}
		}
	}
	return slots
}

// Admit returns the first runnable candidate index. Commit ErrQueued and
// ErrExpired transitions. Poll with the same ID and newly authenticated,
// authorized routes on each pass. Cancel if the caller loses access or leaves.
func (s *State) Admit(r Request, now time.Time) (int, error) {
	s.expire(now)
	if _, ok := s.Expired[r.ID]; ok {
		return -1, ErrExpired
	}
	if _, ok := s.Completed[r.ID]; ok {
		return -1, ErrDuplicate
	}
	if _, ok := s.Active[r.ID]; ok {
		return -1, ErrDuplicate
	}
	position, depth := len(s.Queue), 0
	for i, t := range s.Queue {
		if t.Request.ID == r.ID {
			if t.Request.Workspace != r.Workspace {
				return -1, ErrDuplicate
			}
			position = i
		}
		if t.Request.Workspace == r.Workspace {
			depth++
		}
	}
	if err := r.validate(); err != nil {
		s.Cancel(r.ID)
		return -1, err
	}
	priority, err := r.priority(r.Queue)
	if err != nil {
		s.Cancel(r.ID)
		return -1, err
	}
	var ahead map[string]int64
	if r.Queue.Enabled && depth > 0 {
		ahead = s.ahead(r, position, priority, now)
	}
	i, err := s.choose(r, now, ahead)
	if err == ErrCapacity && r.Queue.Enabled {
		if position < len(s.Queue) {
			s.Queue[position].Request = r.snapshot()
		} else {
			if depth >= r.Queue.Depth {
				return -1, ErrFull
			}
			s.Queue = append(s.Queue, Ticket{Request: r.snapshot(), Until: now.Add(time.Duration(r.Queue.MaxWaitSeconds) * time.Second)})
		}
		return -1, ErrQueued
	}
	s.Cancel(r.ID)
	if err != nil {
		return -1, err
	}
	s.dispatch(r, i, now)
	return i, nil
}

// Cancel removes only waiting work. In-flight requests must use Settle or
// Uncertain once the stream, cancellation or upstream call terminates.
func (s *State) Cancel(id string) {
	s.Queue = slices.DeleteFunc(s.Queue, func(t Ticket) bool { return t.Request.ID == id })
}

func (s *State) expire(now time.Time) {
	s.Queue = slices.DeleteFunc(s.Queue, func(t Ticket) bool {
		if now.Before(t.Until) {
			return false
		}
		if s.Expired == nil {
			s.Expired = make(map[string]time.Time)
		}
		s.Expired[t.Request.ID] = now
		return true
	})
}

// Prune drops obsolete rate samples, elapsed windows and transient request
// tombstones. Durable client idempotency records are owned by the gateway.
func (s *State) Prune(now time.Time) {
	s.expire(now)
	obsolete := func(_ string, at time.Time) bool { return !at.After(now.Add(-24 * time.Hour)) }
	maps.DeleteFunc(s.Expired, obsolete)
	maps.DeleteFunc(s.Completed, obsolete)
	for _, a := range s.Accounts {
		maps.DeleteFunc(a.Rates, func(_ string, r Sample) bool { return !r.At.After(now.Add(-time.Minute)) })
		maps.DeleteFunc(a.Windows, func(_ string, b Balance) bool { return b.Pending == 0 && !now.Before(b.End) })
	}
}
