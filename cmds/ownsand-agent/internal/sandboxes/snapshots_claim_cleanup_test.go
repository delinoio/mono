// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// putUnpublishedCleanupEntry registers the entry that a failed capture leaves
// when its cleanup fails, without running a capture.
func putUnpublishedCleanupEntry(e *env, snapID string) {
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	e.m.snapshots[snapID] = &snapshot{
		rec:         SnapshotRecord{SnapshotID: snapID, State: ownsandv1.SnapshotState_SNAPSHOT_STATE_DELETING},
		deleting:    true,
		unpublished: true,
	}
}

// requireCleanupEntryKept checks that the unpublished cleanup entry is still
// reported and that a repeated delete removes it.
func requireCleanupEntryKept(t *testing.T, e *env, snapID string) {
	t.Helper()
	snaps := e.m.StateReport(2, nil).GetSnapshots()
	if len(snaps) != 1 || snaps[0].GetSnapshotId() != snapID || snaps[0].GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_DELETING {
		t.Fatalf("snapshot report = %v, want the DELETING cleanup entry", snaps)
	}
	e.m.SetSnapshotRemovalHookForTest(nil)
	if err := e.m.DeleteSnapshot(&ownsandv1.DeleteSnapshotCommand{SnapshotId: snapID}); err != nil {
		t.Fatalf("delete retry = %v", err)
	}
	requireNoSnapshotTrace(t, e, snapID)
}

// TestCanceledCreateAbortsAtCleanupOfUnpublishedCreate checks that a create
// that a delete canceled returns ABORTED when its lookup meets the cleanup
// entry of an unpublished create, before and after it takes the sandbox lock.
func TestCanceledCreateAbortsAtCleanupOfUnpublishedCreate(t *testing.T) {
	t.Parallel()
	for _, lookup := range []string{"before the lock", "after the lock"} {
		t.Run(lookup, func(t *testing.T) {
			e := newEnv(t)
			sandboxID := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			snapID, _ := uuidv7.NewString()
			cmd := &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sandboxID}
			claim := e.m.ClaimSnapshotCreate(snapID)
			defer claim.Release()
			deleteCmd := &ownsandv1.DeleteSnapshotCommand{SnapshotId: snapID}
			if lookup == "before the lock" {
				if err := e.m.DeleteSnapshot(deleteCmd); err != nil {
					t.Fatalf("delete = %v", err)
				}
				putUnpublishedCleanupEntry(e, snapID)
			} else {
				// The delete and the entry of the other create arrive while this
				// create waits for the sandbox lock, after its first lookup.
				e.m.SetSnapshotLookupHookForTest(func(string) {
					if err := e.m.DeleteSnapshot(deleteCmd); err != nil {
						t.Errorf("delete = %v", err)
					}
					putUnpublishedCleanupEntry(e, snapID)
				})
				defer e.m.SetSnapshotLookupHookForTest(nil)
			}
			entry, err := e.m.CreateClaimedSnapshot(context.Background(), cmd, claim)
			requireErrCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "canceled create at an unpublished cleanup entry")
			if entry != nil {
				t.Errorf("entry = %v, want nil", entry)
			}
			claim.Release()
			requireCleanupEntryKept(t, e, snapID)
		})
	}
}

// TestUncanceledCreateStillConflictsWithUnpublishedCleanup checks that a
// create that no delete canceled keeps the conflict error while the cleanup
// of an unpublished create is pending.
func TestUncanceledCreateStillConflictsWithUnpublishedCleanup(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sandboxID := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	snapID, _ := uuidv7.NewString()
	putUnpublishedCleanupEntry(e, snapID)
	_, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sandboxID})
	requireErrCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "create at an unpublished cleanup entry")
}

// TestCanceledCreateKeepsConflictForPublishedCopyAwaitingDeletion checks that
// a canceled create still gets FAILED_PRECONDITION from a published copy that
// a reader holds while its delete is deferred.
func TestCanceledCreateKeepsConflictForPublishedCopyAwaitingDeletion(t *testing.T) {
	t.Parallel()
	for _, lookup := range []string{"before the lock", "after the lock"} {
		t.Run(lookup, func(t *testing.T) {
			e := newEnv(t)
			sandboxID := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			snapID, _ := uuidv7.NewString()
			cmd := &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sandboxID}
			claim := e.m.ClaimSnapshotCreate(snapID)
			defer claim.Release()
			if _, err := e.m.CreateSnapshot(context.Background(), cmd); err != nil {
				t.Fatalf("publish = %v", err)
			}
			_, release, ok := e.m.AcquireSnapshot(snapID)
			if !ok {
				t.Fatal("published snapshot is not readable")
			}
			defer release()
			// The delete cancels the claim and defers the removal to the reader.
			if err := e.m.DeleteSnapshot(&ownsandv1.DeleteSnapshotCommand{SnapshotId: snapID}); err != nil {
				t.Fatalf("delete = %v", err)
			}
			entry, err := e.m.CreateClaimedSnapshot(context.Background(), cmd, claim)
			requireErrCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "canceled create at a published copy awaiting deletion")
			if entry != nil {
				t.Errorf("entry = %v, want nil", entry)
			}
		})
	}
}

// TestDuplicateCanceledCreateAbortsAfterFailedCleanup checks the sequence of
// the issue: two received creates of one snapshot, a delete that cancels both,
// and a failed local cleanup of the first create's capture. Both creates
// return ABORTED and the cleanup entry stays for a later delete.
func TestDuplicateCanceledCreateAbortsAfterFailedCleanup(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sandboxID := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	snapID, _ := uuidv7.NewString()
	cmd := &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sandboxID}
	e.rt.snapStarted = make(chan struct{})
	e.rt.snapBlock = make(chan struct{})
	e.rt.snapshotErr = errors.New("injected snapshot runtime error")
	e.m.SetSnapshotRemovalHookForTest(func(string) error {
		return errors.New("injected snapshot removal error")
	})
	// Register the join before any worker starts, so that a failed wait below
	// still releases the gate and joins the workers before the store cleanup.
	workers := newSnapshotCreateWorkers(t, e, 2)
	claims := []*SnapshotCreateClaim{workers.claim(snapID), workers.claim(snapID)}

	workers.startClaimed(cmd, claims[0])
	select {
	case <-e.rt.snapStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("first create did not enter the runtime")
	}
	// The second create passes its lookup, then waits for the sandbox lock
	// that the capturing first create holds.
	reachedLock := make(chan struct{}, 1)
	e.m.SetSnapshotLookupHookForTest(func(string) {
		select {
		case reachedLock <- struct{}{}:
		default:
		}
	})
	workers.startClaimed(cmd, claims[1])
	select {
	case <-reachedLock:
	case <-time.After(5 * time.Second):
		t.Fatal("second create did not reach the sandbox lock")
	}
	if err := e.m.DeleteSnapshot(&ownsandv1.DeleteSnapshotCommand{SnapshotId: snapID}); err != nil {
		t.Fatalf("delete = %v", err)
	}
	workers.release()
	for range 2 {
		select {
		case res := <-workers.results:
			requireErrCode(t, res.err, ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "create canceled by a delete")
			if res.entry != nil {
				t.Errorf("entry = %v, want nil", res.entry)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("create did not return")
		}
	}
	claims[0].Release()
	claims[1].Release()
	requireCleanupEntryKept(t, e, snapID)
}
