// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"runtime"
	"sync"

	"github.com/delinoio/mono/oss-servers/gateway/ledger"
)

// admissionGuardWork limits work before the ledger can reserve capacity.
// It bounds both inspection scratch space and request bodies waiting for a
// slot. The absolute limit matters on replicas with many CPUs.
type admissionGuardWork struct {
	once     sync.Once
	admitted chan struct{}
	running  chan struct{}
}

func (g *admissionGuardWork) run(ctx context.Context, prepare func() error, work func()) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	g.once.Do(func() {
		slots := min(4, max(1, runtime.GOMAXPROCS(0)/4))
		g.admitted = make(chan struct{}, 2*slots)
		g.running = make(chan struct{}, slots)
	})
	select {
	case g.admitted <- struct{}{}:
		defer func() { <-g.admitted }()
	default:
		return ledger.ErrCapacity
	}
	if prepare != nil {
		if err := prepare(); err != nil {
			return err
		}
	}
	select {
	case g.running <- struct{}{}:
		defer func() { <-g.running }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	work()
	return ctx.Err()
}
