// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

const (
	// helperBoundForStall is the short budget that these tests give to a
	// helper whose operation is stalled by a table lock.
	helperBoundForStall = 200 * time.Millisecond
	// helperStallGuard is the longest that a bounded helper may take to report
	// a stall. It stays far below the package test timeout.
	helperStallGuard = 10 * time.Second
)

// TestSetLinkBounded verifies that a link RPC that stalls on a table lock
// returns control within the budget, that a shorter caller deadline stays
// effective, and that the helper works again after the lock is released.
func TestSetLinkBounded(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	osOrg := api.NewID()
	w.fake.AddOrg(osOrg, ownsandKey('a'))
	holder := holdTx(t, w.env, "LOCK TABLE ownsand_links IN ACCESS EXCLUSIVE MODE")

	start := time.Now()
	_, err := w.setLinkWithin(t.Context(), helperBoundForStall, w.org.Admin, osOrg, ownsandKey('a'))
	if err == nil {
		t.Fatal("a stalled link RPC returned no error")
	}
	if took := time.Since(start); took > helperStallGuard {
		t.Fatalf("stalled link RPC took %v, want it bounded near %v", took, helperBoundForStall)
	}
	if got := testenv.Code(err); got != connect.CodeDeadlineExceeded {
		t.Fatalf("stalled link RPC code %v (%v), want %v", got, err, connect.CodeDeadlineExceeded)
	}

	// A caller deadline that is shorter than the budget takes effect.
	callerCtx, cancel := context.WithTimeout(t.Context(), helperBoundForStall)
	defer cancel()
	start = time.Now()
	if _, err := w.setLinkWithin(callerCtx, time.Minute, w.org.Admin, osOrg, ownsandKey('a')); err == nil {
		t.Fatal("a link RPC that outlived the caller deadline returned no error")
	}
	if took := time.Since(start); took > helperStallGuard {
		t.Fatalf("link RPC took %v, caller deadline of %v was ignored", took, helperBoundForStall)
	}

	// Cleanup can run after a timeout: the next call returns its result.
	holder.release()
	link, err := w.setLinkWithin(t.Context(), time.Minute, w.org.Admin, osOrg, ownsandKey('a'))
	if err != nil || link.GetState() != sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE {
		t.Fatalf("link after the stall: %v, %v", link, err)
	}
}
