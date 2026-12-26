// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"net/http"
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
	archive  *archiveKey
}

// keyDerivation bounds the password key derivations of one process. Sign-in,
// tickets and archives each need one, and it costs a CPU for a long time. Half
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

// prepareArchive derives the archive key of backup.create or backup.restore. It
// first checks the caller, so that only a caller who may run the action costs a
// derivation. It returns nil when the transaction refuses the call.
func (g *gateway) prepareArchive(ctx context.Context, caller *externalCaller, h http.Header, ws, action string, raw json.RawMessage) (*archiveKey, error) {
	// Gateway Cloud manages restores of a connected installation.
	if g.cloud != nil && hybridManaged(action) {
		return nil, nil
	}
	allowed := false
	if err := g.db.View(ctx, func(s *state) error {
		actor, err := managementCaller(s, caller, h, action, time.Now().UTC())
		allowed = err == nil && authorizeManagement(s, actor, ws, action) == nil
		return nil
	}); err != nil {
		return nil, errManagementStore
	}
	if !allowed {
		return nil, nil
	}
	derived := prepareArchiveKey(action, raw)
	if derived == nil {
		return nil, nil
	}
	return derived, g.kdf.do(ctx, derived.derive)
}
