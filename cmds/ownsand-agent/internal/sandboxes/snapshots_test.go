// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestPauseResumeAndSnapshot(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	if en, err := e.m.Resume(context.Background(), &ownsandv1.ResumeSandboxCommand{SandboxId: id}); err != nil || en.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("resume running %v %v", en, err)
	}
	if en, err := e.m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil || en.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("pause %v %v", en, err)
	}
	if !e.m.Busy() {
		t.Fatal("paused sandbox not busy")
	}
	snapID, _ := uuidv7.NewString()
	snap, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
	if err != nil || snap.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY || snap.GetResources().GetVcpuCount() != 1 {
		t.Fatalf("snapshot %v %v", snap, err)
	}
	dir, err := e.st.SnapshotDir(snapID)
	if err != nil {
		t.Fatal(err)
	}
	disk, err := os.ReadFile(filepath.Join(dir, contentDir, "disk"))
	if err != nil {
		t.Fatal(err)
	}
	if string(disk) != "disk" || snap.GetSizeBytes() != 4 {
		t.Fatalf("snapshot disk = %q, reported size = %d, want four-byte disk", disk, snap.GetSizeBytes())
	}
	e.clk.Advance(time.Hour)
	en, err := e.m.Resume(context.Background(), &ownsandv1.ResumeSandboxCommand{SandboxId: id})
	if err != nil || en.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING || !en.GetIdleDeadline().AsTime().After(e.clk.Now()) {
		t.Fatalf("resume %v %v", en, err)
	}
	// A sandbox from the snapshot.
	cmd := e.createCmd(1, time.Hour, time.Hour)
	cmd.Source = &ownsandv1.CreateSandboxCommand_SnapshotId{SnapshotId: snapID}
	var spec vmruntime.Spec
	e.rt.onCreate = func(s vmruntime.Spec) { spec = s }
	created, err := e.m.Create(context.Background(), cmd)
	if err != nil || created.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("create from snapshot = %v, %v; want RUNNING", created, err)
	}
	if spec.Snapshot == nil || spec.Snapshot.SnapshotID != snapID || spec.Snapshot.Dir != filepath.Join(dir, contentDir) {
		t.Fatalf("runtime snapshot source = %+v, want snapshot %s with content %s", spec.Snapshot, snapID, filepath.Join(dir, contentDir))
	}
	// Snapshot records survive a restart.
	e.restart()
	if !e.m.HasSnapshot(snapID) {
		t.Fatal("snapshot lost at restart")
	}
	if report := e.m.StateReport(2, nil); len(report.GetSnapshots()) != 1 {
		t.Fatal("snapshot missing from the state report")
	}
}

func TestSnapshotFilesystemErrorNeverYieldsReady(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		blockCapture func(string) error
		logError     string
	}{
		{
			name: "directory creation",
			blockCapture: func(dir string) error {
				return os.WriteFile(dir, []byte("blocks directory creation"), 0o600)
			},
			logError: "create fake snapshot directory: mkdir ",
		},
		{
			name: "disk write",
			blockCapture: func(dir string) error {
				return os.MkdirAll(filepath.Join(dir, "disk"), 0o700)
			},
			logError: "write fake snapshot disk: open ",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := &lockedBuffer{}
			e := newEnvWithLogger(t, slog.New(slog.NewTextHandler(logs, nil)))
			id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			snapID, err := uuidv7.NewString()
			if err != nil {
				t.Fatal(err)
			}
			dir, err := e.st.SnapshotDir(snapID)
			if err != nil {
				t.Fatal(err)
			}
			e.rt.snapStarted = make(chan struct{})
			e.rt.snapBlock = make(chan struct{})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			setupErr := make(chan error, 1)
			go func() {
				defer close(e.rt.snapBlock)
				// The manager prepares its snapshot directory before the fake starts.
				select {
				case <-e.rt.snapStarted:
					setupErr <- tc.blockCapture(filepath.Join(dir, contentDir))
				case <-ctx.Done():
				}
			}()
			entry, err := e.m.CreateSnapshot(ctx, &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
			select {
			case err := <-setupErr:
				if err != nil {
					t.Fatalf("prepare filesystem fixture: %v", err)
				}
			default:
				t.Fatalf("snapshot returned before fixture setup: %v, %v", entry, err)
			}
			requireSnapshotFailedClean(t, e, snapID, entry, err)
			if got := logs.String(); !strings.Contains(got, tc.logError) {
				t.Fatalf("snapshot log does not include the filesystem failure %q: %s", tc.logError, got)
			}
		})
	}
}

// TestSnapshotErrorNeverYieldsReady checks that an error from the runtime
// snapshot, for example a resume that failed after a completed capture, fails
// the command with INTERNAL and leaves no snapshot record, no snapshot
// content and no READY entry in the state report, and that a retry works.
func TestSnapshotErrorNeverYieldsReady(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	snapID, _ := uuidv7.NewString()
	e.rt.mu.Lock()
	e.rt.snapshotErr = errors.New("resume after snapshot: hcs: resume rejected")
	e.rt.mu.Unlock()
	entry, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
	var ce *CommandError
	if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL || entry != nil {
		t.Fatalf("snapshot %v %v, want an INTERNAL error and no entry", entry, err)
	}
	if e.m.HasSnapshot(snapID) {
		t.Fatal("failed snapshot is known to the manager")
	}
	for _, s := range e.m.StateReport(2, nil).GetSnapshots() {
		t.Fatalf("state report holds the snapshot %v after a failed capture", s)
	}
	if dir, err := e.st.SnapshotDir(snapID); err != nil {
		t.Fatal(err)
	} else {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("snapshot directory %s remains: %v", dir, err)
		}
	}
	// The error leaves the capture unregistered, so a retry can succeed.
	e.rt.mu.Lock()
	e.rt.snapshotErr = nil
	e.rt.mu.Unlock()
	if en, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id}); err != nil || en.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("retry %v %v", en, err)
	}
}

func TestSnapshotWithoutDurablePauseNeverYieldsReady(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	snapID, _ := uuidv7.NewString()
	e.rt.mu.Lock()
	e.rt.snapshotErr = vmruntime.ErrSnapshotBoundary
	e.rt.mu.Unlock()
	entry, err := e.m.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
	var ce *CommandError
	if entry != nil || !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION ||
		!strings.Contains(err.Error(), vmruntime.ErrSnapshotBoundary.Error()) {
		t.Fatalf("snapshot without a durable pause = %v, %v", entry, err)
	}
	if e.m.HasSnapshot(snapID) || len(e.m.StateReport(2, nil).GetSnapshots()) != 0 {
		t.Fatal("unconfirmed snapshot reached the manager or the state report")
	}
}

func TestUnpublishedSnapshotCleanup(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"capture", "publication", "cancellation"} {
		t.Run(failure, func(t *testing.T) {
			for _, cleanupFails := range []bool{false, true} {
				t.Run(fmt.Sprintf("cleanupFails=%t", cleanupFails), func(t *testing.T) {
					e := newEnv(t)
					sandboxID := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
					snapID, err := uuidv7.NewString()
					if err != nil {
						t.Fatal(err)
					}
					dir, err := e.st.SnapshotDir(snapID)
					if err != nil {
						t.Fatal(err)
					}
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					wantCode := ownsandv1.ErrorCode_ERROR_CODE_INTERNAL
					switch failure {
					case "capture":
						e.rt.snapshotErr = errors.New("injected capture failure")
					case "publication":
						e.m.SetSnapshotPublishHookForTest(func(string) {
							// Publication cannot rename a staged record that is gone.
							if err := os.Remove(filepath.Join(dir, ".record.pending")); err != nil {
								t.Fatal(err)
							}
						})
					case "cancellation":
						wantCode = ownsandv1.ErrorCode_ERROR_CODE_ABORTED
						e.m.SetSnapshotPublishHookForTest(func(string) { cancel() })
					}
					if cleanupFails {
						e.m.SetSnapshotRemovalHookForTest(func(string) error {
							return errors.New("injected removal failure")
						})
					}
					create := &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sandboxID}
					entry, err := e.m.CreateSnapshot(ctx, create)
					var commandErr *CommandError
					if entry != nil || !errors.As(err, &commandErr) || commandErr.Code != wantCode {
						t.Fatalf("create = %v, %v, want no entry and %s", entry, err, wantCode)
					}
					if _, err := os.Stat(filepath.Join(dir, "record.json")); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("published record after failed create: %v, want absent", err)
					}

					if cleanupFails {
						snapshots := e.m.StateReport(1, nil).GetSnapshots()
						if len(snapshots) != 1 || snapshots[0].GetSnapshotId() != snapID || snapshots[0].GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_FAILED {
							t.Fatalf("state report = %v, want %s FAILED", snapshots, snapID)
						}
						if _, release, ok := e.m.AcquireSnapshot(snapID); ok {
							release()
							t.Fatal("failed capture is acquirable")
						}
						if entry, err := e.m.CreateSnapshot(t.Context(), create); entry != nil || !errors.As(err, &commandErr) || commandErr.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
							t.Fatalf("duplicate create = %v, %v, want FAILED_PRECONDITION", entry, err)
						}
						deleteCmd := &ownsandv1.DeleteSnapshotCommand{SnapshotId: snapID}
						if err := e.m.DeleteSnapshot(deleteCmd); !errors.As(err, &commandErr) || commandErr.Code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
							t.Fatalf("delete with a removal fault = %v, want INTERNAL", err)
						}
						if data, err := os.ReadFile(filepath.Join(dir, contentDir, "disk")); err != nil || string(data) != "disk" {
							t.Fatalf("partial content after failed removal = %q, %v", data, err)
						}
						e.m.SetSnapshotRemovalHookForTest(nil)
						if err := e.m.DeleteSnapshot(deleteCmd); err != nil {
							t.Fatalf("retry delete after clearing the fault: %v", err)
						}
					}
					if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("capture directory after successful cleanup: %v, want absent", err)
					}
					if e.m.HasSnapshot(snapID) || len(e.m.StateReport(2, nil).GetSnapshots()) != 0 {
						t.Fatal("snapshot still present after successful cleanup")
					}
				})
			}
		})
	}
}

func TestDeleteSnapshotDuringCreate(t *testing.T) {
	t.Parallel()
	const waitTimeout = 5 * time.Second

	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	snapID, err := uuidv7.NewString()
	if err != nil {
		t.Fatalf("generate snapshot ID: %v", err)
	}
	e.rt.snapStarted = make(chan struct{})
	e.rt.snapBlock = make(chan struct{})
	type result struct {
		entry *ownsandv1.SnapshotStateEntry
		err   error
	}
	results := make(chan result, 1)
	workerDone := make(chan struct{})
	release := sync.OnceFunc(func() { close(e.rt.snapBlock) })
	t.Cleanup(func() {
		release()
		select {
		case <-workerDone:
		case <-time.After(waitTimeout):
			t.Errorf("snapshot create worker did not exit during cleanup within %s", waitTimeout)
		}
	})
	go func() {
		defer close(workerDone)
		entry, err := e.m.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
		results <- result{entry, err}
	}()
	var ce *CommandError
	select {
	case <-e.rt.snapStarted:
	case res := <-results:
		if errors.As(res.err, &ce) {
			t.Fatalf("snapshot create returned before capture started with %s: %v (entry=%v)", ce.Code, res.err, res.entry)
		}
		t.Fatalf("snapshot create returned before capture started: entry=%v, error=%v", res.entry, res.err)
	case <-time.After(waitTimeout):
		t.Fatalf("snapshot capture did not start within %s", waitTimeout)
	}
	// While the capture runs, the snapshot is not recorded and not reported.
	if e.m.HasSnapshot(snapID) {
		t.Fatal("capturing snapshot is recorded")
	}
	if report := e.m.StateReport(2, nil); len(report.GetSnapshots()) != 0 {
		t.Fatal("capturing snapshot is in the state report")
	}
	// A second create for the same snapshot does not touch the capture.
	other := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	if _, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: other}); !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("duplicate create during capture = %v", err)
	}
	if err := e.m.DeleteSnapshot(&ownsandv1.DeleteSnapshotCommand{SnapshotId: snapID}); err != nil {
		t.Fatalf("delete during capture = %v", err)
	}
	release()
	var res result
	select {
	case res = <-results:
	case <-time.After(waitTimeout):
		t.Fatalf("snapshot create did not finish after releasing capture within %s", waitTimeout)
	}
	if !errors.As(res.err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
		t.Fatalf("create after a delete = %v, %v", res.entry, res.err)
	}
	if e.m.HasSnapshot(snapID) {
		t.Fatal("snapshot published after its delete")
	}
	if report := e.m.StateReport(3, nil); len(report.GetSnapshots()) != 0 {
		t.Fatal("deleted snapshot in the state report")
	}
	if dir, err := e.m.ImportDir(snapID); err != nil {
		t.Fatal(err)
	} else if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("snapshot directory after the aborted create: %v", err)
	}
	// The aborted create leaves no trace: a new create of the same ID works
	// and a repeated create returns the same snapshot.
	e.rt.snapStarted = nil
	if _, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id}); err != nil {
		t.Fatalf("create after the aborted create = %v", err)
	}
	if _, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id}); err != nil {
		t.Fatalf("duplicate create = %v", err)
	}
	if !e.m.HasSnapshot(snapID) {
		t.Fatal("snapshot missing after a normal create")
	}
	e.restart()
	if !e.m.HasSnapshot(snapID) {
		t.Fatal("snapshot missing after restart")
	}
}

// TestSnapshotCanceledDuringCreateNeverYieldsReady checks that a runtime that
// returns success after the capture context ended (a copy that ignores its
// cancellation) leaves no snapshot record, no snapshot content, no READY
// entry and no pending capture, and that a retry on a live context publishes
// the snapshot.
func TestSnapshotCanceledDuringCreateNeverYieldsReady(t *testing.T) {
	t.Parallel()
	const waitTimeout = 5 * time.Second

	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	snapID, _ := uuidv7.NewString()
	e.rt.snapStarted = make(chan struct{})
	e.rt.snapBlock = make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type result struct {
		entry *ownsandv1.SnapshotStateEntry
		err   error
	}
	results := make(chan result, 1)
	workerDone := make(chan struct{})
	release := sync.OnceFunc(func() { close(e.rt.snapBlock) })
	t.Cleanup(func() {
		release()
		select {
		case <-workerDone:
		case <-time.After(waitTimeout):
			t.Errorf("snapshot create worker did not exit during cleanup within %s", waitTimeout)
		}
	})
	go func() {
		defer close(workerDone)
		entry, err := e.m.CreateSnapshot(ctx, &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
		results <- result{entry, err}
	}()
	var ce *CommandError
	select {
	case <-e.rt.snapStarted:
	case res := <-results:
		if errors.As(res.err, &ce) {
			t.Fatalf("snapshot create returned before capture started with %s: %v (entry=%v)", ce.Code, res.err, res.entry)
		}
		t.Fatalf("snapshot create returned before capture started: entry=%v, error=%v", res.entry, res.err)
	case <-time.After(waitTimeout):
		t.Fatalf("snapshot capture did not start within %s", waitTimeout)
	}
	// Cancel while capture runs. The fake runtime still succeeds.
	cancel()
	release()
	var res result
	select {
	case res = <-results:
	case <-time.After(waitTimeout):
		t.Fatalf("snapshot create did not finish after canceling and releasing capture within %s", waitTimeout)
	}
	if res.entry != nil || !errors.As(res.err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
		t.Fatalf("create after cancel = %v, %v; want ABORTED and no entry", res.entry, res.err)
	}
	if e.m.HasSnapshot(snapID) {
		t.Fatal("canceled snapshot is known to the manager")
	}
	for _, s := range e.m.StateReport(2, nil).GetSnapshots() {
		t.Fatalf("state report holds the snapshot %v after a canceled capture", s)
	}
	dir, err := e.st.SnapshotDir(snapID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("snapshot directory after the canceled create: %v", err)
	}
	// The sandbox and its VM are untouched, and the pending entry is
	// released: a retry on a live context publishes READY.
	e.rt.snapStarted = nil
	entry, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
	if err != nil || entry.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("retry after cancel = %v, %v", entry, err)
	}
	// A later create with a canceled context returns the published snapshot
	// and does not remove it.
	canceled, cancel2 := context.WithCancel(context.Background())
	cancel2()
	if again, err := e.m.CreateSnapshot(canceled, &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id}); err != nil || again.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("create of a published snapshot on a canceled context = %v, %v", again, err)
	}
	if !e.m.HasSnapshot(snapID) {
		t.Fatal("published snapshot lost after a canceled duplicate create")
	}
}

func TestDeleteSnapshot(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	snapID, _ := uuidv7.NewString()
	if _, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id}); err != nil {
		t.Fatal(err)
	}
	// A delete of a snapshot in use by two readers succeeds at once and
	// takes effect when the last reader ends; the snapshot takes no new
	// readers meanwhile.
	_, release, ok := e.m.AcquireSnapshot(snapID)
	if !ok {
		t.Fatal("AcquireSnapshot failed")
	}
	_, release2, ok := e.m.AcquireSnapshot(snapID)
	if !ok {
		t.Fatal("second AcquireSnapshot failed")
	}
	if err := e.m.DeleteSnapshot(&ownsandv1.DeleteSnapshotCommand{SnapshotId: snapID}); err != nil {
		t.Fatalf("delete in use = %v", err)
	}
	if !e.m.HasSnapshot(snapID) {
		t.Fatal("snapshot in use deleted before its readers ended")
	}
	if _, _, ok := e.m.AcquireSnapshot(snapID); ok {
		t.Fatal("AcquireSnapshot of a snapshot being deleted succeeded")
	}
	if _, _, ok := e.m.SnapshotContent(snapID); ok {
		t.Fatal("SnapshotContent of a snapshot being deleted succeeded")
	}
	var ce *CommandError
	fromSnap := e.createCmd(1, 10*time.Minute, 2*time.Hour)
	fromSnap.Source = &ownsandv1.CreateSandboxCommand_SnapshotId{SnapshotId: snapID}
	if _, err := e.m.Create(context.Background(), fromSnap); !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("create from a snapshot being deleted = %v", err)
	}
	release()
	release() // A second call is a no-op.
	if !e.m.HasSnapshot(snapID) {
		t.Fatal("snapshot deleted while a reader remains")
	}
	release2()
	if e.m.HasSnapshot(snapID) {
		t.Fatal("snapshot still recorded after its last reader ended")
	}
	if dir, err := e.m.ImportDir(snapID); err != nil {
		t.Fatal(err)
	} else if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("snapshot directory after the deferred delete: %v", err)
	}
	// Deleting an unknown snapshot succeeds.
	if err := e.m.DeleteSnapshot(&ownsandv1.DeleteSnapshotCommand{SnapshotId: snapID}); err != nil {
		t.Fatalf("delete again = %v", err)
	}
	if err := e.m.DeleteSnapshot(&ownsandv1.DeleteSnapshotCommand{SnapshotId: "nope"}); !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT {
		t.Fatalf("delete invalid = %v", err)
	}
	// The deletion survives a restart.
	e.restart()
	if e.m.HasSnapshot(snapID) {
		t.Fatal("snapshot back after restart")
	}
	if report := e.m.StateReport(2, nil); len(report.GetSnapshots()) != 0 {
		t.Fatal("deleted snapshot in the state report")
	}
}

func TestMacOSSnapshotHardwareModels(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	add := func(guest ownsandv1.GuestOs, model string) string {
		id, _ := uuidv7.NewString()
		dir, err := e.m.ImportDir(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, contentDir), 0o700); err != nil {
			t.Fatal(err)
		}
		entry, err := e.m.AddImportedSnapshot(context.Background(), &ownsandv1.SnapshotStateEntry{
			SnapshotId: id, GuestOs: guest, Resources: &ownsandv1.Resources{VcpuCount: 2, MemoryMib: 4096, DiskGib: 64},
			MacosHardwareModel: []byte(model),
		})
		if err != nil || string(entry.GetMacosHardwareModel()) != model {
			t.Fatalf("import %v %v", entry, err)
		}
		return id
	}
	add(ownsandv1.GuestOs_GUEST_OS_MACOS, "model-a")
	add(ownsandv1.GuestOs_GUEST_OS_MACOS, "model-a")
	b := add(ownsandv1.GuestOs_GUEST_OS_MACOS, "model-b")
	// A Linux snapshot never reports a macOS hardware model.
	add(ownsandv1.GuestOs_GUEST_OS_LINUX, "model-c")
	assertModels := func(stage string) {
		t.Helper()
		models := e.m.MacOSHardwareModels()
		got := make([]string, 0, len(models))
		for _, model := range models {
			got = append(got, string(model))
		}
		slices.Sort(got)
		want := []string{"model-a", "model-b"}
		if !slices.Equal(got, want) {
			t.Fatalf("models %s = %q, want %q", stage, got, want)
		}
	}
	assertModels("before restart")
	// The record keeps the model across an agent restart.
	e.restart()
	assertModels("after restart")
	if err := e.m.DeleteSnapshot(&ownsandv1.DeleteSnapshotCommand{SnapshotId: b}); err != nil {
		t.Fatal(err)
	}
	if got := e.m.MacOSHardwareModels(); len(got) != 1 || string(got[0]) != "model-a" {
		t.Fatalf("models after delete %q", got)
	}
}

func TestLockSnapshotImportSerializesOneIDOnly(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		idA, _ := uuidv7.NewString()
		idB, _ := uuidv7.NewString()
		unlockA, err := e.m.LockSnapshotImport(context.Background(), idA)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(unlockA)

		// Another ID takes its own lock at once.
		const lockBTimeout = time.Second
		ctxB, cancelB := context.WithTimeout(t.Context(), lockBTimeout)
		unlockB, err := e.m.LockSnapshotImport(ctxB, idB)
		cancelB()
		if err != nil {
			t.Fatalf("snapshot B (%s) could not acquire its import lock within %s while snapshot A (%s) was held: %v", idB, lockBTimeout, idA, err)
		}
		unlockB()

		ctxA, cancelA := context.WithCancel(t.Context())
		defer cancelA()
		acquired := make(chan error, 1)
		go func() {
			unlock, err := e.m.LockSnapshotImport(ctxA, idA)
			if err == nil {
				defer unlock()
			}
			acquired <- err
			<-ctxA.Done()
		}()

		// Let the contender run while A is still held.
		synctest.Wait()
		select {
		case err := <-acquired:
			t.Fatalf("second import of the same ID returned before release: %v", err)
		default:
		}

		unlockA()
		unlockA() // A second release is a no-op.
		select {
		case err := <-acquired:
			if err != nil {
				t.Fatalf("waiting import failed to acquire the released lock: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("waiting import did not acquire the released lock")
		}
		cancelA()
		synctest.Wait()

		e.m.mu.Lock()
		left := len(e.m.importLocks)
		e.m.mu.Unlock()
		if left != 0 {
			t.Fatalf("%d import locks remain after every release", left)
		}
	})
}

func TestLockSnapshotImportWaitEndsWithItsContext(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		id, _ := uuidv7.NewString()
		unlock, err := e.m.LockSnapshotImport(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(unlock)

		e.m.mu.Lock()
		holder := e.m.importLocks[id]
		e.m.mu.Unlock()

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, err = e.m.LockSnapshotImport(ctx, id)
		var ce *CommandError
		if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
			t.Fatalf("timed-out wait = %v, want ABORTED", err)
		}
		if ctx.Err() != context.DeadlineExceeded {
			t.Fatal("wait returned before its deadline")
		}

		e.m.mu.Lock()
		current := e.m.importLocks[id]
		e.m.mu.Unlock()
		if holder == nil || current != holder {
			t.Fatal("timed-out waiter removed or replaced the holder's import lock entry")
		}

		nextCtx, cancelNext := context.WithTimeout(t.Context(), time.Second)
		defer cancelNext()
		acquired := make(chan error, 1)
		go func() {
			release, err := e.m.LockSnapshotImport(nextCtx, id)
			if err == nil {
				release()
			}
			acquired <- err
		}()

		synctest.Wait()
		select {
		case err := <-acquired:
			t.Fatalf("third import returned before the holder released the lock: %v", err)
		default:
		}

		unlock()
		if err := <-acquired; err != nil {
			t.Fatalf("third import could not acquire the released lock: %v", err)
		}

		e.m.mu.Lock()
		left := len(e.m.importLocks)
		e.m.mu.Unlock()
		if left != 0 {
			t.Fatalf("%d import locks remain after every release", left)
		}
	})
}

func TestLockSnapshotImportCanceledContextAbortsWithFreeLock(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id, _ := uuidv7.NewString()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// With a free lock and a canceled context both select cases are ready, so
	// repeat to make a random pick of the lock case practically certain.
	for i := 0; i < 200; i++ {
		unlock, err := e.m.LockSnapshotImport(ctx, id)
		var ce *CommandError
		if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
			if unlock != nil {
				unlock()
			}
			t.Fatalf("iteration %d: pre-canceled import with a free lock = %v, want ABORTED", i, err)
		}
		if unlock != nil {
			t.Fatalf("iteration %d: aborted import returned an unlock function", i)
		}
		e.m.mu.Lock()
		left := len(e.m.importLocks)
		e.m.mu.Unlock()
		if left != 0 {
			t.Fatalf("iteration %d: %d import locks remain after the aborted import", i, left)
		}
	}
	// The aborted imports left no token behind: a live context takes the lock.
	again, err := e.m.LockSnapshotImport(context.Background(), id)
	if err != nil {
		t.Fatalf("lock after aborted imports = %v", err)
	}
	again()
	e.m.mu.Lock()
	left := len(e.m.importLocks)
	e.m.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d import locks remain after every release", left)
	}
}
