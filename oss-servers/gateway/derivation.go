// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"runtime"
	"sync"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/identity"
)

// preparation holds what a management action computes before its transaction,
// because that work is too slow to run under the installation lock. The
// transaction checks the current state again before it uses a result.
type preparation struct {
	verified identity.Verified
	password *identity.PasswordWork
}

// keyDerivation bounds the password key derivations of one process. Anyone who
// can reach the server can start one, and each costs a CPU for a long time. Half
// of the CPUs remain free for inference and other management calls. The zero
// value is ready.
type keyDerivation struct {
	once  sync.Once
	slots chan struct{}
	// run executes one derivation. Tests replace it to pause inside one.
	run func(work func())
}

// do waits for a free slot and runs work in it. It returns the error of ctx
// without a call of work when ctx ends first.
func (k *keyDerivation) do(ctx context.Context, work func()) error {
	k.once.Do(func() { k.slots = make(chan struct{}, max(1, runtime.GOMAXPROCS(0)/2)) })
	select {
	case k.slots <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-k.slots }()
	if k.run != nil {
		k.run(work)
	} else {
		work()
	}
	return nil
}

// preparePassword derives the password of login, accept or reset from a
// snapshot of the state. It returns nil when there is nothing to derive.
func (g *gateway) preparePassword(ctx context.Context, action string, raw json.RawMessage) (*identity.PasswordWork, error) {
	var work *identity.PasswordWork
	if err := g.db.View(ctx, func(s *state) error {
		work = s.Identity.PreparePassword(action, raw, time.Now().UTC())
		return nil
	}); err != nil {
		return nil, errManagementStore
	}
	if work == nil {
		return nil, nil
	}
	return work, g.kdf.do(ctx, work.Derive)
}
