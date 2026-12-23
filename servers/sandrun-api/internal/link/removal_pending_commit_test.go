// SPDX-License-Identifier: FSL-1.1-ALv2

package link_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

const unlinkCommitGate = "hashtext('ownsand-unlink-commit-gate')"

// heldUnlink is an unlink whose final COMMIT PostgreSQL is still running after
// the caller lost the reply.
type heldUnlink struct {
	*uncertainRemovalFixture
	release func()
	done    chan error
}

// startHeldUnlink holds the unlink COMMIT in a deferred trigger, so the delete
// stays pending until release. With rollback the trigger then fails the
// COMMIT.
func startHeldUnlink(f *uncertainRemovalFixture, rollback bool) *heldUnlink {
	f.t.Helper()
	outcome := ""
	if rollback {
		outcome = " RAISE EXCEPTION 'the unlink rolls back';"
	}
	for _, stmt := range []string{
		`CREATE FUNCTION hold_link_delete() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_advisory_xact_lock(` + unlinkCommitGate + `);` + outcome + ` RETURN NULL; END $$`,
		`CREATE CONSTRAINT TRIGGER hold_link_delete AFTER DELETE ON ownsand_links DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION hold_link_delete()`,
	} {
		if _, err := f.env.DB.Pool.Exec(f.ctx, stmt); err != nil {
			f.t.Fatal(err)
		}
	}
	holder, err := f.env.DB.Pool.Acquire(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(holder.Release)
	if _, err := holder.Exec(f.ctx, "SELECT pg_advisory_lock("+unlinkCommitGate+")"); err != nil {
		f.t.Fatal(err)
	}
	h := &heldUnlink{uncertainRemovalFixture: f, done: make(chan error, 1)}
	released := false
	h.release = func() {
		if released {
			return
		}
		released = true
		if _, err := holder.Exec(context.WithoutCancel(f.ctx), "SELECT pg_advisory_unlock_all()"); err != nil {
			f.t.Error(err)
		}
	}
	// Cleanups run in reverse order: unlock before the connection returns.
	f.t.Cleanup(h.release)

	f.fault.Arm(dbtest.CommitFaultDropAfterSend)
	go func() { h.done <- f.unlink() }()
	return h
}

// waitForBlockedLinkStatement returns when a statement on the link table waits
// for the pending delete.
func (h *heldUnlink) waitForBlockedLinkStatement() {
	h.t.Helper()
	h.waitFor("a statement that waits for the pending delete", func() bool {
		var n int
		if err := h.env.DB.Pool.QueryRow(h.ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND query ILIKE '%ownsand_links%'`).Scan(&n); err != nil {
			h.t.Fatal(err)
		}
		return n > 0
	})
}

func (h *heldUnlink) waitFor(what string, ok func() bool) {
	h.t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for !ok() {
		select {
		case <-h.ctx.Done():
			h.t.Fatal("timed out waiting for " + what)
		case <-ticker.C:
		}
	}
}

// finish waits for the unlink RPC, which fails because its reply was lost.
func (h *heldUnlink) finish(wantRows int) {
	h.t.Helper()
	select {
	case err := <-h.done:
		if err == nil {
			h.t.Fatal("unlink with a lost COMMIT reply succeeded, want an error")
		}
	case <-h.ctx.Done():
		h.t.Fatal("the unlink RPC did not return")
	}
	if got := h.fault.Fired(); got != 1 {
		h.t.Fatalf("COMMIT faults fired = %d, want 1", got)
	}
	if n := h.linkRows(); n != wantRows {
		h.t.Fatalf("link rows after the unlink = %d, want %d", n, wantRows)
	}
}

func newPendingRemovalFixture(t *testing.T) *uncertainRemovalFixture {
	t.Helper()
	f := newUncertainRemovalFixture(t)
	// A background lookup could change the cache that the unlink left.
	f.env.StopBackground()
	return f
}

// The delete is still pending when the reconciliation starts. It must wait for
// the outcome, because a plain read still sees the link row.
func TestUnlinkEvictsOwnSandClientWhileCommitIsPending(t *testing.T) {
	h := startHeldUnlink(newPendingRemovalFixture(t), false)
	h.waitForBlockedLinkStatement()
	h.release()
	h.finish(0)
	if revision, ok := h.wired.Links.CachedRevisionForTest(h.org.ID); ok {
		t.Fatalf("the client of revision %q is still cached after the unlink committed", revision)
	}
}

// A lookup during the pending delete still reads the link row and caches its
// client. The reconciliation must evict that client too.
func TestUnlinkEvictsOwnSandClientCachedWhileCommitIsPending(t *testing.T) {
	f := newPendingRemovalFixture(t)
	revision, _ := f.wired.Links.CachedRevisionForTest(f.org.ID)
	f.wired.Links.EvictObservedForTest(f.org.ID, revision)
	h := startHeldUnlink(f, false)
	h.waitForBlockedLinkStatement()
	if _, _, err := h.wired.Links.Client(h.ctx, h.org.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.wired.Links.CachedRevisionForTest(h.org.ID); !ok {
		t.Fatal("the lookup during the pending delete did not cache the client")
	}
	h.release()
	h.finish(0)
	if got, ok := h.wired.Links.CachedRevisionForTest(h.org.ID); ok {
		t.Fatalf("the client of revision %q is still cached after the unlink committed", got)
	}
}

// Control: the pending delete rolls back, so the link keeps its cached client.
func TestUnlinkKeepsOwnSandClientWhenPendingCommitRollsBack(t *testing.T) {
	f := newPendingRemovalFixture(t)
	before := f.wired.Links.CachedClientForTest(f.org.ID)
	h := startHeldUnlink(f, true)
	h.waitForBlockedLinkStatement()
	h.release()
	h.finish(1)
	if got := h.wired.Links.CachedClientForTest(h.org.ID); got != before {
		t.Fatal("the rolled-back unlink dropped the cached client")
	}
}

// The delete stays pending past the reconciliation budget. The unlink can
// still commit, so the instance cannot keep the client.
func TestUnlinkEvictsOwnSandClientWhenCommitStaysPending(t *testing.T) {
	h := startHeldUnlink(newPendingRemovalFixture(t), false)
	h.waitFor("the eviction while the delete is pending", func() bool {
		_, ok := h.wired.Links.CachedRevisionForTest(h.org.ID)
		return !ok
	})
	h.waitFor("the reconciliation failure log", func() bool {
		return strings.Contains(h.env.Logs.String(), "ownsand_link_removal_reconcile_failed")
	})
	h.release()
	h.finish(0)
}

// Control: a link that replaced the removed one keeps its cached client.
func TestUnlinkReconciliationKeepsOwnSandClientOfReplacementLink(t *testing.T) {
	f := newPendingRemovalFixture(t)
	removed, _ := f.wired.Links.CachedRevisionForTest(f.org.ID)
	if _, err := f.env.DB.Pool.Exec(f.ctx, "DELETE FROM ownsand_links WHERE organization_id = $1", f.org.ID); err != nil {
		t.Fatal(err)
	}
	f.link()
	replacement := f.wired.Links.CachedClientForTest(f.org.ID)
	if revision, _ := f.wired.Links.CachedRevisionForTest(f.org.ID); revision == removed {
		t.Fatalf("replacement revision = %q, want a new one", revision)
	}
	f.wired.Links.ReconcileUncertainRemovalForTest(f.ctx, f.org.ID)
	if got := f.wired.Links.CachedClientForTest(f.org.ID); got != replacement {
		t.Fatal("the reconciliation dropped the client of the replacement link")
	}
}
