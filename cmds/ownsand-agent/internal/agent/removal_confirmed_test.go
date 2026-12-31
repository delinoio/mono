// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/cpclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/internal/fsutil"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// failIdentityDeletion makes the deletion of the identity file fail until the
// returned function runs.
func failIdentityDeletion(t *testing.T, st *store.Store) (restore func()) {
	t.Helper()
	identityPath := st.Path(store.IdentityFile)
	restore = store.SetRemoveAllForTest(func(path string) error {
		if path == identityPath {
			return errors.New("identity is stuck")
		}
		return fsutil.RemoveAll(path)
	})
	t.Cleanup(restore)
	return restore
}

// After the control plane confirmed the removal, a failed final deletion keeps
// the identity and the confirmed record. The next start finishes the deletion
// without contacting the control plane.
func TestConfirmedRemovalRetriesFinalCleanupWithoutControlPlane(t *testing.T) { //nolint:paralleltest // Not parallel: replaces store.removeAll.
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	restore := failIdentityDeletion(t, st)
	h := start(t, cp, st, id)
	h.wait(0, "state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReportPage().GetReport() != nil })
	h.requestDeviceRemoval(false)
	select {
	case err := <-h.errc:
		if err == nil || errors.Is(err, ErrRemoved) {
			t.Fatalf("run returned %v, want the identity deletion error", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("agent did not finish the first removal attempt")
	}
	if cp.Confirms() != 1 {
		t.Fatalf("removal confirmations = %d, want 1", cp.Confirms())
	}
	if _, err := st.LoadIdentity(); err != nil {
		t.Fatalf("identity after the failed final cleanup: %v", err)
	}
	state, err := st.LoadAgent()
	if err != nil || !state.Removal.Confirmed {
		t.Fatalf("removal record after the failed final cleanup: %+v, %v", state, err)
	}

	restore()
	// A restart opens the store again, which re-creates the layout that the
	// failed final cleanup partly deleted.
	st, err = store.Open(st.Dir())
	if err != nil {
		t.Fatal(err)
	}
	h2 := start(t, cp, st, id)
	select {
	case err := <-h2.errc:
		if !errors.Is(err, ErrRemoved) {
			t.Fatalf("retry returned %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("agent did not finish the retried final cleanup")
	}
	if cp.Confirms() != 1 {
		t.Fatalf("removal confirmations after the retry = %d, want 1", cp.Confirms())
	}
	requireEmptyStateDir(t, st)
}

// A state directory left with a confirmed record: enrollment finishes the
// removal under the enrollment lock before it writes the new identity.
func TestEnrollFinishesConfirmedRemovalBeforeWritingIdentity(t *testing.T) {
	t.Parallel()
	cp := testcp.New(t)
	st, old := enrollDevice(t, cp)
	if _, err := st.UpdateAgent(func(a *store.AgentState) error {
		a.Removal = store.RemovalRecord{NoticeReceived: true, CleanupDone: true, Confirmed: true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	client, err := cpclient.New(cp.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := Enroll(context.Background(), st, client, testcp.Token, "host", quietLogger())
	if err != nil {
		t.Fatal(err)
	}
	if id.DeviceID == old.DeviceID {
		t.Fatal("enrollment reused the identity of the removed device")
	}
	if loaded, err := st.LoadIdentity(); err != nil || loaded.DeviceID != id.DeviceID {
		t.Fatalf("identity after enrollment: %+v, %v", loaded, err)
	}
	state, err := st.LoadAgent()
	if err != nil || state.Removal != (store.RemovalRecord{}) {
		t.Fatalf("removal record after enrollment: %+v, %v", state, err)
	}
	// Enrollment restores the state layout that the finished removal deleted.
	for _, sub := range []string{store.SandboxesDir, store.SnapshotsDir, store.VMsDir, store.ImagesDir, store.UpdateDir} {
		info, err := os.Stat(st.Path(sub))
		if err != nil || !info.IsDir() {
			t.Fatalf("%s after enrollment: %v, %v", sub, info, err)
		}
		if mode := info.Mode().Perm(); mode != 0o700 {
			t.Errorf("%s mode = %o, want 700", sub, mode)
		}
	}
	// A later start finds no confirmed removal and keeps the new identity.
	if finished, err := st.FinishConfirmedRemoval(context.Background()); err != nil || finished {
		t.Fatalf("FinishConfirmedRemoval after enrollment = %v, %v", finished, err)
	}
	if _, err := st.LoadIdentity(); err != nil {
		t.Fatalf("new identity deleted: %v", err)
	}
}

// Enrollment refuses to reuse the directory while the confirmed removal cannot
// be finished, and it does not contact the control plane.
func TestEnrollRefusesWhileConfirmedRemovalIsUnfinished(t *testing.T) { //nolint:paralleltest // Not parallel: replaces store.removeAll.
	cp := testcp.New(t)
	st, old := enrollDevice(t, cp)
	if _, err := st.UpdateAgent(func(a *store.AgentState) error {
		a.Removal = store.RemovalRecord{NoticeReceived: true, CleanupDone: true, Confirmed: true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	failIdentityDeletion(t, st)
	client, err := cpclient.New(cp.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	requests := cp.RequestCount()
	if _, err := Enroll(context.Background(), st, client, testcp.Token, "host", quietLogger()); err == nil {
		t.Fatal("Enroll succeeded with an unfinished confirmed removal")
	}
	if got := cp.RequestCount(); got != requests {
		t.Fatalf("Enroll contacted the control plane %d times", got-requests)
	}
	if loaded, err := st.LoadIdentity(); err != nil || loaded.DeviceID != old.DeviceID {
		t.Fatalf("identity after the refused enrollment: %+v, %v", loaded, err)
	}
	if state, err := st.LoadAgent(); err != nil || !state.Removal.Confirmed {
		t.Fatalf("removal record after the refused enrollment: %+v, %v", state, err)
	}
}
