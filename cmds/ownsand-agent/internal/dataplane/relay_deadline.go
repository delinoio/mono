// SPDX-License-Identifier: FSL-1.1-ALv2

package dataplane

import (
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// stopper is the part of *time.Timer that the relay uses to disarm a timer.
type stopper interface {
	Stop() bool
}

// relayClock supplies the instant and the timers that the stream deadline
// uses. Tests replace it to control the deadline exactly; production uses the
// system clock, whose readings carry a monotonic component.
type relayClock interface {
	Now() time.Time
	AfterFunc(d time.Duration, f func()) stopper
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

func (systemClock) AfterFunc(d time.Duration, f func()) stopper { return time.AfterFunc(d, f) }

// now returns the current instant of the relay clock.
func (r *relay) now() time.Time {
	if r.clock != nil {
		return r.clock.Now()
	}
	return time.Now()
}

// armDeadlineTimerLocked arms the timer that ends the open streams of g at
// its stream deadline, so the end does not wait for the next housekeeping
// sweep. The caller holds relay.mu and has installed g in r.grants.
// dropGrantLocked stops the timer when the grant leaves r.grants for any
// reason.
func (r *relay) armDeadlineTimerLocked(g *grant) {
	var clock relayClock = systemClock{}
	if r.clock != nil {
		clock = r.clock
	}
	g.deadline = clock.AfterFunc(g.streamDeadline().Sub(clock.Now()), func() { r.expireGrant(g, true) })
}

// dropGrantLocked removes g from r.grants and disarms its deadline timer.
// The caller holds relay.mu.
func (r *relay) dropGrantLocked(g *grant) {
	if r.grants[g.id] == g {
		delete(r.grants, g.id)
	}
	if g.deadline != nil {
		g.deadline.Stop()
		g.deadline = nil
	}
}

// expireGrant ends the grant at its stream deadline: it removes the grant
// and ends every open stream with SESSION_END_REASON_EXPIRED through the
// nonblocking terminal path of endGrantStreams. The deadline timer, the
// housekeeping sweep and the admission check of enqueueStream can all reach
// the deadline; the grant is removed once, and finishStream ends each stream
// once, so the control plane gets a single terminal frame per stream.
// fromTimer limits the call to a grant that is still installed: a grant that
// something else removed already ended its streams.
func (r *relay) expireGrant(g *grant, fromTimer bool) {
	r.mu.Lock()
	installed := r.grants[g.id] == g
	if installed {
		r.dropGrantLocked(g)
	}
	r.mu.Unlock()
	if fromTimer && !installed {
		return
	}
	r.endGrantStreams(g, ownsandv1.SessionEndReason_SESSION_END_REASON_EXPIRED)
	if installed {
		r.d.logger.Info("relay grant reached its stream deadline", "grant_id", g.id)
	}
}
