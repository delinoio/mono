// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// holdingTransport blocks every upload request until release closes, and it
// ignores the cancellation of the request context. It stands in for a
// transfer that keeps the temporary export archive open after the removal
// canceled the export.
type holdingTransport struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (h *holdingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	h.once.Do(func() { close(h.entered) })
	<-h.release
	return nil, errors.New("held upload ended")
}

// waitForExportDrain blocks until the removal entered the export drain and
// waits for a running export: the tracker refuses new exports and holds the
// channel that the last export closes. It fails the test after a timeout.
func waitForExportDrain(t *testing.T, exports *exportTracker) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		exports.mu.Lock()
		draining := exports.closed && exports.drained != nil
		exports.mu.Unlock()
		if draining {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the removal to enter the export drain")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestRemovalWaitsForSnapshotExportToReleaseItsArchive checks that the device
// removal cancels a running export and neither wipes the local data nor
// confirms the removal until the export released its temporary archive.
func TestRemovalWaitsForSnapshotExportToReleaseItsArchive(t *testing.T) {
	t.Parallel()
	cp := testcp.New(t)
	b := bucketWithHook(t, nil)
	cp.SetSignedURLBase(b.URL)
	st, id := enrollDevice(t, cp)
	a := newAgent(t, cp, st, id, nil)
	hold := &holdingTransport{entered: make(chan struct{}), release: make(chan struct{})}
	a.transfer.HTTP = &http.Client{Transport: hold}
	release := sync.OnceFunc(func() { close(hold.release) })
	t.Cleanup(release)
	h := startAgent(t, cp, st, id, a)
	h.wait(0, "state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReportPage().GetReport() != nil })

	sandboxID, _ := uuidv7.NewString()
	if res := h.command(createCommand(sandboxID)); res.GetError() != nil {
		t.Fatal(res.GetError())
	}
	snapID, _ := uuidv7.NewString()
	res := h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSnapshot{CreateSnapshot: &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sandboxID}}})
	if res.GetError() != nil {
		t.Fatal(res.GetError())
	}
	h.sendCommand(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_ExportSnapshot{ExportSnapshot: &ownsandv1.ExportSnapshotCommand{SnapshotId: snapID, PartSizeBytes: 512}}})
	waitClosed(t, hold.entered, "the snapshot upload")
	archives := func() []string {
		matches, err := matchDirEntries(st.Path(store.SnapshotsDir), ".export-*.tar")
		if err != nil {
			t.Fatal(err)
		}
		return matches
	}
	if got := archives(); len(got) != 1 {
		t.Fatalf("export archives while the upload is held = %v, want one", got)
	}

	h.requestDeviceRemoval(false)
	// Wait until the removal entered the export drain, so the assertions below
	// observe the removal waiting for the held archive and not a removal that
	// has not started yet.
	waitForExportDrain(t, &a.exports)
	// The removal cancels the export, but the held transfer keeps the archive
	// open: the removal must not wipe or confirm yet. The window only gives a
	// premature wipe or confirmation time to show; the assertions hold without
	// it, so it never makes the test flaky.
	select {
	case err := <-h.errc:
		t.Fatalf("Run returned %v while the export held its archive", err)
	case <-time.After(200 * time.Millisecond):
	}
	if got := archives(); len(got) != 1 {
		t.Fatalf("export archives while the removal waits = %v, want the held one", got)
	}
	if n := cp.Confirms(); n != 0 {
		t.Fatalf("removal confirmations while the export held its archive = %d, want 0", n)
	}

	release()
	h.requireRunResult(ErrRemoved)
	if n := cp.Confirms(); n != 1 {
		t.Fatalf("removal confirmations after the export ended = %d, want 1", n)
	}
	requireEmptyStateDir(t, st)
}

// TestExportRefusedAfterRemovalDrain checks that an export that starts after
// the removal drained the exports is refused and creates no archive.
func TestExportRefusedAfterRemovalDrain(t *testing.T) {
	t.Parallel()
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	a := newAgent(t, cp, st, id, nil)
	t.Cleanup(a.shutdown)

	if err := a.exports.drain(context.Background(), a.logger); err != nil {
		t.Fatalf("drain without exports = %v", err)
	}
	_, err := a.exportSnapshot(context.Background(), &ownsandv1.ExportSnapshotCommand{SnapshotId: "0192f4b6-7c3a-7def-8abc-0123456789ab", PartSizeBytes: 512})
	var refusal *sandboxes.CommandError
	if !errors.As(err, &refusal) || refusal.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("export after the drain = %v, want FAILED_PRECONDITION", err)
	}
	got, err := matchDirEntries(st.Path(store.SnapshotsDir), ".export-*.tar")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("refused export left archives %v", got)
	}
}

// TestDrainExportsHonorsContext checks that the wait for a running export
// ends with the removal context and leaves the exports refused.
func TestDrainExportsHonorsContext(t *testing.T) {
	t.Parallel()
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	a := newAgent(t, cp, st, id, nil)
	t.Cleanup(a.shutdown)

	exportCtx, end, err := a.exports.begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := a.exports.drain(ctx, a.logger); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("drain with a running export = %v, want DeadlineExceeded", err)
	}
	if exportCtx.Err() == nil {
		t.Error("drain did not cancel the running export")
	}
	end()
	if err := a.exports.drain(context.Background(), a.logger); err != nil {
		t.Fatalf("drain after the export ended = %v", err)
	}
}
