// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"slices"
	"sort"
	"sync"
)

// billingWork belongs to the lease period captured by run.
type billingWork struct {
	org, sandboxID string
	run            func()
}

// billingDispatcher admits work in organization ID order, starting after
// the last admitted organization. Each organization keeps its queue order.
// The worker owns all dispatcher state. Commands only report completion.
type billingDispatcher struct {
	parallel, perOrg int
	queued           map[string][]billingWork
	orgs             []string
	lastOrg          string
	pending          map[string]struct{}
	inFlightByOrg    map[string]int
	inFlight         int
	done             chan billingWork
	commands         sync.WaitGroup
}

func newBillingDispatcher(parallel, perOrg int) *billingDispatcher {
	return &billingDispatcher{
		parallel:      parallel,
		perOrg:        perOrg,
		queued:        make(map[string][]billingWork),
		pending:       make(map[string]struct{}),
		inFlightByOrg: make(map[string]int),
		// Every started command can report completion during shutdown.
		done: make(chan billingWork, parallel),
	}
}

func (d *billingDispatcher) enqueue(work []billingWork) {
	oldLen := len(d.orgs)
	for _, w := range work {
		if _, exists := d.pending[w.sandboxID]; exists {
			continue
		}
		d.pending[w.sandboxID] = struct{}{}
		if len(d.queued[w.org]) == 0 {
			d.orgs = append(d.orgs, w.org)
		}
		d.queued[w.org] = append(d.queued[w.org], w)
	}
	if len(d.orgs) != oldLen {
		slices.Sort(d.orgs)
	}
}

func (d *billingDispatcher) dropQueued() {
	for _, queue := range d.queued {
		for _, w := range queue {
			delete(d.pending, w.sandboxID)
		}
	}
	clear(d.queued)
	d.orgs = nil
	d.lastOrg = ""
}

func (d *billingDispatcher) nextOrg() int {
	start := sort.Search(len(d.orgs), func(i int) bool { return d.orgs[i] > d.lastOrg })
	for i := range d.orgs {
		idx := (start + i) % len(d.orgs)
		if d.inFlightByOrg[d.orgs[idx]] < d.perOrg {
			return idx
		}
	}
	return -1
}

func (d *billingDispatcher) startReady(admit func() error) error {
	for d.inFlight < d.parallel {
		idx := d.nextOrg()
		if idx < 0 {
			break
		}
		if err := admit(); err != nil {
			return err
		}
		org := d.orgs[idx]
		queue := d.queued[org]
		w := queue[0]
		queue[0] = billingWork{}
		if len(queue) == 1 {
			delete(d.queued, org)
			d.orgs = slices.Delete(d.orgs, idx, idx+1)
		} else {
			d.queued[org] = queue[1:]
		}
		d.lastOrg = org
		d.inFlightByOrg[org]++
		d.inFlight++
		d.commands.Go(func() {
			w.run()
			d.done <- w
		})
	}
	return nil
}

func (d *billingDispatcher) complete(work billingWork) {
	delete(d.pending, work.sandboxID)
	d.inFlight--
	if d.inFlightByOrg[work.org]--; d.inFlightByOrg[work.org] == 0 {
		delete(d.inFlightByOrg, work.org)
	}
}
