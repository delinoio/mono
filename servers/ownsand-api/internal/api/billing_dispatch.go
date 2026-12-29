// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"container/list"
	"context"
	"slices"
	"sync"

	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
)

// billingWork contains the work for one sandbox and captures its lease period.
type billingWork struct {
	org, sandbox string
	selection    billingSelection
	run          func()
}

// billingSelection describes the work a pass saw for a sandbox. A zero
// target means that the pass did not select that action.
type billingSelection struct {
	period        *lease.Period
	pause, resume billingTarget
}

func (s billingSelection) changedFrom(previous billingSelection) bool {
	// The pending resume can write its own marker after selection. The
	// marker's appearance alone must not request another attempt if that
	// resume fails. A marker that was present at selection can still clear
	// while a job is pending, making the sandbox eligible for a new resume.
	// Keep the observed billing phase so a suspension during resume still
	// triggers a recheck even if the marker keeps the sandbox selected.
	if !previous.resume.billingResumePending {
		s.resume.billingResumePending = false
	}
	return s != previous
}

type pendingBillingWork struct {
	selection billingSelection
	reselect  *lease.Period
}

// billingDispatcher is owned by the enforcement loop. Command goroutines only
// send completion notices. The loop keeps admission counts and sandbox IDs
// even when the lease changes, until the started work releases its resources.
type billingDispatcher struct {
	perOrg   int
	orgs     list.List
	queues   map[string][]billingWork
	pending  map[string]pendingBillingWork
	inflight map[string]int
	total    int
	done     chan billingWork
	commands *sync.WaitGroup
}

func newBillingDispatcher(parallel, perOrg int, commands *sync.WaitGroup) *billingDispatcher {
	return &billingDispatcher{
		perOrg:   perOrg,
		queues:   make(map[string][]billingWork),
		pending:  make(map[string]pendingBillingWork),
		inflight: make(map[string]int),
		done:     make(chan billingWork, parallel),
		commands: commands,
	}
}

func (d *billingDispatcher) enqueue(work []billingWork) {
	var added []string
	for _, w := range work {
		if pending, ok := d.pending[w.sandbox]; ok {
			// A changed target needs a fresh selection after the current
			// job returns. The queued or running job can change its state.
			if w.selection.changedFrom(pending.selection) {
				pending.reselect = w.selection.period
				d.pending[w.sandbox] = pending
			}
			continue
		}
		d.pending[w.sandbox] = pendingBillingWork{selection: w.selection}
		if len(d.queues[w.org]) == 0 {
			added = append(added, w.org)
		}
		d.queues[w.org] = append(d.queues[w.org], w)
	}
	slices.Sort(added)
	for _, org := range added {
		d.orgs.PushBack(org)
	}
}

// dispatch admits organizations round-robin, skipping those at their limit.
// Each organization's queue keeps the selection order across passes.
func (d *billingDispatcher) dispatch(ctx context.Context, admit func() error) error {
	for next := d.orgs.Front(); next != nil && d.total < cap(d.done); {
		org := next.Value.(string)
		if d.inflight[org] >= d.perOrg {
			next = next.Next()
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := admit(); err != nil {
			return err
		}
		queue := d.queues[org]
		w := queue[0]
		if len(queue) == 1 {
			delete(d.queues, org)
			d.orgs.Remove(next)
		} else {
			queue[0] = billingWork{}
			d.queues[org] = queue[1:]
			d.orgs.MoveToBack(next)
		}
		d.inflight[org]++
		d.total++
		d.commands.Go(func() {
			w.run()
			// Space is reserved by the global limit, including at shutdown.
			d.done <- w
		})
		next = d.orgs.Front()
	}
	return ctx.Err()
}

func (d *billingDispatcher) complete(w billingWork) *lease.Period {
	reselect := d.pending[w.sandbox].reselect
	delete(d.pending, w.sandbox)
	d.inflight[w.org]--
	if d.inflight[w.org] == 0 {
		delete(d.inflight, w.org)
	}
	d.total--
	return reselect
}

func (d *billingDispatcher) dropQueued() {
	for _, queue := range d.queues {
		for _, w := range queue {
			delete(d.pending, w.sandbox)
		}
	}
	clear(d.queues)
	d.orgs.Init()
}
