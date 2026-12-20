// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"slices"
	"testing"

	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// detachedCopyFixture is an exported snapshot whose original device was
// removed, so that the record has no device, and that another device (devB)
// holds as a registered imported copy.
type detachedCopyFixture struct {
	env    *testenv.Env
	org    *testenv.Org
	snapID string
	devB   *testenv.Device
	agentB *testenv.FakeAgent
}

func newDetachedCopyFixture(t *testing.T, failExport bool) *detachedCopyFixture {
	t.Helper()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	snapID, devB, agentB := importFixture(t, env, org)
	devA := snapshotOwnerDevice(t, env, snapID)
	if devA == "" {
		t.Fatal("the snapshot has no owner device")
	}
	// The startup report of the new device must be applied before the copy
	// row exists: it omits the snapshot and would remove the row.
	waitForStartupReportLog(t, env, devB.ID)
	registerCopyRow(t, env, snapID, devB.ID)
	addTemplateRow(t, env, org.ID, snapID)
	removeDeviceRPCForCopyTest(t, org, devA)
	if owner := snapshotOwnerDevice(t, env, snapID); owner != "" || snapshotRowCount(t, env, snapID) != 1 {
		t.Fatalf("exported snapshot after the owner removal: owner %q, rows %d", owner, snapshotRowCount(t, env, snapID))
	}
	if failExport {
		failSnapshotExport(t, env, snapID)
	}
	return &detachedCopyFixture{env: env, org: org, snapID: snapID, devB: devB, agentB: agentB}
}

// TestStateReportOmittedLastCopyDeletesDetachedSnapshot checks that a report
// that omits the last copy of a detached snapshot without a verified export
// deletes the record and its templates, as the removal of that holder does,
// and writes the snapshot-deleted event for the reporting device.
func TestStateReportOmittedLastCopyDeletesDetachedSnapshot(t *testing.T) {
	t.Parallel()
	f := newDetachedCopyFixture(t, true)
	reportAndWait(t, f.env, f.agentB)

	if n := snapshotRowCount(t, f.env, f.snapID); n != 0 {
		t.Fatalf("snapshot rows = %d, want 0: no export and no copy is left", n)
	}
	if n := templateRowCount(t, f.env, f.snapID); n != 0 {
		t.Fatalf("template rows = %d, want 0", n)
	}
	if got := copyDevices(t, f.env, f.snapID); len(got) != 0 {
		t.Fatalf("copy rows = %v, want none", got)
	}
	if n := snapshotDeletedEventCount(t, f.env, f.snapID, f.devB.ID); n != 1 {
		t.Fatalf("snapshot-deleted events for the reporting device = %d, want 1", n)
	}
	// A repeated report changes nothing and writes no second event.
	reportAndWait(t, f.env, f.agentB)
	if n := snapshotDeletedEventCount(t, f.env, f.snapID, f.devB.ID); n != 1 {
		t.Fatalf("snapshot-deleted events after a repeated report = %d, want 1", n)
	}
}

// TestStateReportOmittedCopyKeepsVerifiedExport checks that an omitted copy
// of a detached snapshot with a verified export loses its row only.
func TestStateReportOmittedCopyKeepsVerifiedExport(t *testing.T) {
	t.Parallel()
	f := newDetachedCopyFixture(t, false)
	reportAndWait(t, f.env, f.agentB)

	if n := snapshotRowCount(t, f.env, f.snapID); n != 1 {
		t.Fatalf("snapshot rows = %d, want 1: the export is verified", n)
	}
	if n := templateRowCount(t, f.env, f.snapID); n != 1 {
		t.Fatalf("template rows = %d, want 1", n)
	}
	if got := copyDevices(t, f.env, f.snapID); len(got) != 0 {
		t.Fatalf("copy rows = %v, want none: the omitted copy loses its row", got)
	}
	if n := snapshotDeletedEventCount(t, f.env, f.snapID, f.devB.ID); n != 0 {
		t.Fatalf("snapshot-deleted events = %d, want 0", n)
	}
}

// TestStateReportOmittedCopyKeepsSnapshotWithSecondHolder checks that a
// detached snapshot without a verified export stays while another device
// holds a registered copy, and that the second holder's omission then
// deletes it.
func TestStateReportOmittedCopyKeepsSnapshotWithSecondHolder(t *testing.T) {
	t.Parallel()
	f := newDetachedCopyFixture(t, true)
	devC, agentC := setupAgent(t, f.env, f.org, nil)
	waitForStartupReportLog(t, f.env, devC.ID)
	registerCopyRow(t, f.env, f.snapID, devC.ID)

	reportAndWait(t, f.env, f.agentB)
	if n := snapshotRowCount(t, f.env, f.snapID); n != 1 {
		t.Fatalf("snapshot rows = %d, want 1: another device holds a copy", n)
	}
	if n := templateRowCount(t, f.env, f.snapID); n != 1 {
		t.Fatalf("template rows = %d, want 1", n)
	}
	if got := copyDevices(t, f.env, f.snapID); !slices.Equal(got, []string{devC.ID}) {
		t.Fatalf("copy rows = %v, want [%s]", got, devC.ID)
	}
	if n := snapshotDeletedEventCount(t, f.env, f.snapID, f.devB.ID); n != 0 {
		t.Fatalf("snapshot-deleted events for the first reporter = %d, want 0", n)
	}

	reportAndWait(t, f.env, agentC)
	if n := snapshotRowCount(t, f.env, f.snapID); n != 0 {
		t.Fatalf("snapshot rows after the last holder omitted it = %d, want 0", n)
	}
	if n := templateRowCount(t, f.env, f.snapID); n != 0 {
		t.Fatalf("template rows after the last holder omitted it = %d, want 0", n)
	}
	if n := snapshotDeletedEventCount(t, f.env, f.snapID, devC.ID); n != 1 {
		t.Fatalf("snapshot-deleted events for the last holder = %d, want 1", n)
	}
}

// TestStateReportOmittedCopyKeepsSnapshotWithOriginalDevice checks that an
// omitted imported copy of a snapshot that still has its original device
// (not detached) loses its row only.
func TestStateReportOmittedCopyKeepsSnapshotWithOriginalDevice(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	snapID, devB, agentB := importFixture(t, env, org)
	waitForStartupReportLog(t, env, devB.ID)
	registerCopyRow(t, env, snapID, devB.ID)
	addTemplateRow(t, env, org.ID, snapID)
	failSnapshotExport(t, env, snapID)
	if snapshotOwnerDevice(t, env, snapID) == "" {
		t.Fatal("the snapshot has no owner device")
	}

	reportAndWait(t, env, agentB)
	if n := snapshotRowCount(t, env, snapID); n != 1 {
		t.Fatalf("snapshot rows = %d, want 1: the original device holds it", n)
	}
	if n := templateRowCount(t, env, snapID); n != 1 {
		t.Fatalf("template rows = %d, want 1", n)
	}
	if got := copyDevices(t, env, snapID); len(got) != 0 {
		t.Fatalf("copy rows = %v, want none", got)
	}
}
