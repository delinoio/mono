// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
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

// TestCountAuditBounded verifies that an audit count that stalls on a table
// lock returns control within the budget, that a shorter caller deadline stays
// effective, and that a normal count keeps its result.
func TestCountAuditBounded(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	osOrg := api.NewID()
	w.fake.AddOrg(osOrg, ownsandKey('a'))
	if _, err := w.setLink(w.org.Admin, osOrg, ownsandKey('a')); err != nil {
		t.Fatal(err)
	}
	const action = sandrunv1.AuditAction_AUDIT_ACTION_OWNSAND_LINK_SET
	if got := countAudit(t, w.env, w.org.ID, action); got != 1 {
		t.Fatalf("audit count = %d, want 1", got)
	}

	holder := holdTx(t, w.env, "LOCK TABLE audit_events IN ACCESS EXCLUSIVE MODE")
	start := time.Now()
	_, err := countAuditWithin(t.Context(), helperBoundForStall, w.env, w.org.ID, action)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stalled audit count error = %v, want a deadline error", err)
	}
	if took := time.Since(start); took > helperStallGuard {
		t.Fatalf("stalled audit count took %v, want it bounded near %v", took, helperBoundForStall)
	}

	callerCtx, cancel := context.WithTimeout(t.Context(), helperBoundForStall)
	defer cancel()
	start = time.Now()
	if _, err := countAuditWithin(callerCtx, time.Minute, w.env, w.org.ID, action); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("audit count past the caller deadline error = %v, want a deadline error", err)
	}
	if took := time.Since(start); took > helperStallGuard {
		t.Fatalf("audit count took %v, caller deadline of %v was ignored", took, helperBoundForStall)
	}

	// Cleanup can run after a timeout: the next count returns its result.
	holder.release()
	if got, err := countAuditWithin(t.Context(), time.Minute, w.env, w.org.ID, action); err != nil || got != 1 {
		t.Fatalf("audit count after the stall = %d, %v, want 1", got, err)
	}
}
