// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// gatedPauseRuntime blocks Pause until release is closed, so that a pause
// command holds the command lock of its sandbox, and counts the captures.
type gatedPauseRuntime struct {
	vmruntime.Runtime
	entered   chan struct{}
	release   chan struct{}
	once      sync.Once
	snapshots atomic.Int32
}

func (r *gatedPauseRuntime) Pause(ctx context.Context, vm vmruntime.VM) error {
	r.once.Do(func() { close(r.entered) })
	select {
	case <-r.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return r.Runtime.Pause(ctx, vm)
}

func (r *gatedPauseRuntime) Snapshot(ctx context.Context, vm vmruntime.VM, dir string) (vmruntime.SnapshotInfo, error) {
	r.snapshots.Add(1)
	return r.Runtime.Snapshot(ctx, vm, dir)
}

func waitForPauseEntry(cp *testcp.Server, entered <-chan struct{}, pauseID string, timeout time.Duration) error {
	// The result waiter can finish after the runtime gate is reached.
	result := make(chan *ownsandv1.AgentCommandResult, 1)
	go func() { result <- cp.CommandResult(timeout, pauseID) }()
	select {
	case <-entered:
		return nil
	case res := <-result:
		if res == nil {
			return fmt.Errorf("pause runtime entry timed out after %v", timeout)
		}
		// A pause can also return after entering the runtime if its context ends.
		select {
		case <-entered:
			return nil
		default:
			return fmt.Errorf("pause command returned before runtime entry: %v", res)
		}
	}
}

type snapshotDeleteLogGate struct {
	slog.Handler
	isDelete bool
	entered  chan struct{}
	release  chan struct{}
}

func (g snapshotDeleteLogGate) WithAttrs(attrs []slog.Attr) slog.Handler {
	g.Handler = g.Handler.WithAttrs(attrs)
	for _, attr := range attrs {
		if attr.Key == "command" {
			g.isDelete = attr.Value.String() == "delete_snapshot"
		}
	}
	return g
}

func (g snapshotDeleteLogGate) Handle(ctx context.Context, record slog.Record) error {
	if g.isDelete && record.Message == "command received" {
		g.entered <- struct{}{}
		<-g.release
	}
	return g.Handler.Handle(ctx, record)
}

func waitForSnapshotGate(t *testing.T, entered <-chan struct{}) {
	t.Helper()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("command did not reach the gate")
	}
}

func TestCreateReceivedAfterDeleteIsNotCanceledOnSameChannel(t *testing.T) {
	for _, afterPublish := range []bool{false, true} {
		name := "before_capture"
		if afterPublish {
			name = "after_publication"
		}
		t.Run(name, func(t *testing.T) {
			cp := testcp.New(t)
			st, id := enrollDevice(t, cp)
			rt := &gatedPauseRuntime{entered: make(chan struct{}), release: make(chan struct{})}
			gate := snapshotDeleteLogGate{entered: make(chan struct{}, 1), release: make(chan struct{})}
			releaseDelete := sync.OnceFunc(func() { close(gate.release) })
			releasePause := sync.OnceFunc(func() { close(rt.release) })
			h := startWith(t, cp, st, id, func(o *Options) {
				rt.Runtime = o.Runtime
				o.Runtime = rt
				gate.Handler = o.Logger.Handler()
				o.Logger = slog.New(gate)
			})
			defer releaseDelete()
			defer releasePause()
			h.wait(0, "state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })
			cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Configuration{Configuration: &ownsandv1.AgentConfiguration{Limits: limits}}})
			sandboxID, _ := uuidv7.NewString()
			if res := h.command(createCommand(sandboxID)); res.GetError() != nil {
				t.Fatalf("create sandbox: %v", res)
			}
			channels := cp.Channels()

			var pauseID string
			if !afterPublish {
				pauseID = h.sendCommand(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_PauseSandbox{PauseSandbox: &ownsandv1.PauseSandboxCommand{SandboxId: sandboxID}}})
				waitForSnapshotGate(t, rt.entered)
			}
			snapID, _ := uuidv7.NewString()
			deleteID := h.sendCommand(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_DeleteSnapshot{DeleteSnapshot: &ownsandv1.DeleteSnapshotCommand{SnapshotId: snapID}}})
			waitForSnapshotGate(t, gate.entered)
			createID := h.sendCommand(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSnapshot{CreateSnapshot: &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sandboxID}}})
			if !afterPublish {
				// The export response confirms receipt of the preceding create
				// while the pause still holds the sandbox lock.
				res := h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_ExportSnapshot{ExportSnapshot: &ownsandv1.ExportSnapshotCommand{SnapshotId: snapID}}})
				if res.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
					t.Fatalf("export before capture: %v, want NOT_FOUND", res)
				}
				releaseDelete()
				if res := h.result(deleteID); res.GetError() != nil {
					t.Fatalf("delete before capture: %v", res)
				}
				releasePause()
				if res := h.result(pauseID); res.GetError() != nil {
					t.Fatalf("pause: %v", res)
				}
			}
			if res := h.result(createID); res.GetCreateSnapshot().GetSnapshot().GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
				t.Fatalf("create received after delete: %v, want READY", res)
			}
			if afterPublish {
				releaseDelete()
				if res := h.result(deleteID); res.GetError() != nil {
					t.Fatalf("delete after publication: %v", res)
				}
			}
			if n := rt.snapshots.Load(); n != 1 {
				t.Errorf("runtime captures = %d, want 1", n)
			}
			report := h.agent.Sandboxes.StateReport(2, nil)
			snapshots := report.GetSnapshots()
			if len(snapshots) != 1 || snapshots[0].GetSnapshotId() != snapID || snapshots[0].GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
				t.Errorf("state report snapshots = %v, want %s READY", snapshots, snapID)
			}
			dir, err := st.SnapshotDir(snapID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, "record.json")); err != nil {
				t.Errorf("published snapshot record: %v", err)
			}
			if got := cp.Channels(); got != channels {
				t.Errorf("channels = %d, want %d: the agent reconnected", got, channels)
			}
		})
	}
}

func TestDeleteSnapshotReceiptKeepsChannelResponsiveDuringCleanup(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	gate := snapshotDeleteLogGate{entered: make(chan struct{}, 1), release: make(chan struct{})}
	releaseDelete := sync.OnceFunc(func() { close(gate.release) })
	h := startWith(t, cp, st, id, func(o *Options) {
		gate.Handler = o.Logger.Handler()
		o.Logger = slog.New(gate)
	})
	defer releaseDelete()
	h.wait(0, "state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })
	cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Configuration{Configuration: &ownsandv1.AgentConfiguration{Limits: limits}}})
	sandboxID, _ := uuidv7.NewString()
	if res := h.command(createCommand(sandboxID)); res.GetError() != nil {
		t.Fatalf("create sandbox: %v", res)
	}
	snapID, _ := uuidv7.NewString()
	if res := h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSnapshot{CreateSnapshot: &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sandboxID}}}); res.GetError() != nil {
		t.Fatalf("create snapshot: %v", res)
	}

	removing := make(chan struct{})
	removed := make(chan struct{})
	releaseCleanup := sync.OnceFunc(func() { close(removed) })
	defer releaseCleanup()
	h.agent.Sandboxes.SetSnapshotRemovalHookForTest(func(string) error {
		close(removing)
		<-removed
		return nil
	})
	channels := cp.Channels()
	deleteID := h.sendCommand(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_DeleteSnapshot{DeleteSnapshot: &ownsandv1.DeleteSnapshotCommand{SnapshotId: snapID}}})
	waitForSnapshotGate(t, gate.entered)
	if _, release, ok := h.agent.Sandboxes.AcquireSnapshot(snapID); ok {
		release()
		t.Error("snapshot still accepts readers after delete receipt")
	}
	releaseDelete()
	waitForSnapshotGate(t, removing)
	res := h.command(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_ExportSnapshot{ExportSnapshot: &ownsandv1.ExportSnapshotCommand{SnapshotId: snapID}}})
	if res.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("export during cleanup: %v, want NOT_FOUND", res)
	}
	releaseCleanup()
	if res := h.result(deleteID); res.GetError() != nil {
		t.Fatalf("delete: %v", res)
	}
	if h.agent.Sandboxes.HasSnapshot(snapID) {
		t.Error("snapshot is known to the manager after cleanup")
	}
	if got := cp.Channels(); got != channels {
		t.Errorf("channels = %d, want %d: the agent reconnected", got, channels)
	}
}

// TestDeleteSnapshotReceivedAfterCreateCancelsCreateOnSameChannel checks that
// a delete_snapshot command that the control plane sends right after a
// create_snapshot command, while the create waits for the command lock of its
// sandbox, leaves no snapshot on the same channel: the agent sends its
// snapshot inventory only when a channel opens, so a copy that survived the
// delete would stay until a reconnect.
func TestDeleteSnapshotReceivedAfterCreateCancelsCreateOnSameChannel(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	rt := &gatedPauseRuntime{entered: make(chan struct{}), release: make(chan struct{})}
	releasePause := sync.OnceFunc(func() { close(rt.release) })
	defer releasePause()
	h := startWith(t, cp, st, id, func(o *Options) {
		rt.Runtime = o.Runtime
		o.Runtime = rt
	})
	h.wait(0, "state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })
	cp.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Configuration{Configuration: &ownsandv1.AgentConfiguration{Limits: limits}}})
	sandboxID, _ := uuidv7.NewString()
	if res := h.command(createCommand(sandboxID)); res.GetError() != nil {
		t.Fatalf("create sandbox = %v", res)
	}
	channels := cp.Channels()

	// The pause holds the sandbox command lock, so the snapshot create that
	// follows waits for it.
	pauseID := h.sendCommand(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_PauseSandbox{PauseSandbox: &ownsandv1.PauseSandboxCommand{SandboxId: sandboxID}}})
	if err := waitForPauseEntry(cp, rt.entered, pauseID, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	snapID, _ := uuidv7.NewString()
	createID := h.sendCommand(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSnapshot{CreateSnapshot: &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sandboxID}}})
	deleteID := h.sendCommand(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_DeleteSnapshot{DeleteSnapshot: &ownsandv1.DeleteSnapshotCommand{SnapshotId: snapID}}})
	if res := h.result(deleteID); res.GetError() != nil {
		t.Fatalf("delete = %v", res)
	}
	releasePause()
	if res := h.result(pauseID); res.GetError() != nil {
		t.Fatalf("pause = %v", res)
	}
	res := h.result(createID)
	if res.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_ABORTED || res.GetCreateSnapshot() != nil {
		t.Fatalf("create after the delete = %v, want ABORTED and no snapshot", res)
	}

	if n := rt.snapshots.Load(); n != 0 {
		t.Errorf("runtime captures = %d, want 0", n)
	}
	if h.agent.Sandboxes.HasSnapshot(snapID) {
		t.Error("snapshot is known to the manager")
	}
	if report := h.agent.Sandboxes.StateReport(2, nil); len(report.GetSnapshots()) != 0 {
		t.Errorf("state report holds %v", report.GetSnapshots())
	}
	dir, err := h.st.SnapshotDir(snapID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("snapshot directory after the canceled create: %v", err)
	}
	if got := cp.Channels(); got != channels {
		t.Errorf("channels = %d, want %d: the agent reconnected", got, channels)
	}
}

func TestWaitForPauseEntryReportsResultAndTimeout(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	rt := &gatedPauseRuntime{entered: make(chan struct{}), release: make(chan struct{})}
	defer close(rt.release)
	h := startWith(t, cp, st, id, func(o *Options) {
		rt.Runtime = o.Runtime
		o.Runtime = rt
	})
	h.wait(0, "state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })
	unknownID, _ := uuidv7.NewString()
	pauseID := h.sendCommand(&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_PauseSandbox{PauseSandbox: &ownsandv1.PauseSandboxCommand{SandboxId: unknownID}}})
	err := waitForPauseEntry(cp, rt.entered, pauseID, 10*time.Second)
	if err == nil || !strings.Contains(err.Error(), "pause command returned before runtime entry:") || !strings.Contains(err.Error(), ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND.String()) {
		t.Fatalf("pause of unknown sandbox = %v, want early NOT_FOUND result", err)
	}
	t.Log(err)

	// The retained result for the first pause must not match the unsent command.
	unsentID, _ := uuidv7.NewString()
	err = waitForPauseEntry(cp, rt.entered, unsentID, 20*time.Millisecond)
	if err == nil || err.Error() != "pause runtime entry timed out after 20ms" {
		t.Fatalf("missing pause entry and result = %v, want pause-entry timeout", err)
	}
	t.Log(err)
}

func TestUnpublishedSnapshotAfterStagingWithFailedCleanup(t *testing.T) {
	for _, scenario := range []string{"delete and retry", "delete and restart", "cancel and retry"} {
		t.Run(scenario, func(t *testing.T) {
			cp := testcp.New(t)
			st, id := enrollDevice(t, cp)
			h := start(t, cp, st, id)
			isReport := func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil }
			h.wait(0, "initial state report", isReport)
			sandboxID, _ := uuidv7.NewString()
			snapID, _ := uuidv7.NewString()
			readyID, _ := uuidv7.NewString()
			create := func(id, source string) *ownsandv1.AgentCommand {
				return &ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSnapshot{
					CreateSnapshot: &ownsandv1.CreateSnapshotCommand{SnapshotId: id, SandboxId: source},
				}}
			}
			deleteCmd := &ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_DeleteSnapshot{
				DeleteSnapshot: &ownsandv1.DeleteSnapshotCommand{SnapshotId: snapID},
			}}
			if res := h.command(createCommand(sandboxID)); res.GetError() != nil {
				t.Fatalf("create sandbox: %v", res)
			}
			if res := h.command(create(readyID, sandboxID)); res.GetCreateSnapshot().GetSnapshot().GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
				t.Fatalf("create ordinary snapshot: %v", res)
			}

			staged, resume := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			defer release()
			h.agent.Sandboxes.SetSnapshotPublishHookForTest(func(id string) {
				if id == snapID {
					close(staged)
					<-resume
				}
			})
			canceled := scenario == "cancel and retry"
			failedAttempts := int32(1)
			if canceled {
				failedAttempts = 2
			}
			var removals atomic.Int32
			h.agent.Sandboxes.SetSnapshotRemovalHookForTest(func(id string) error {
				if id == snapID && removals.Add(1) <= failedAttempts {
					return errors.New("injected snapshot removal failure")
				}
				return nil
			})
			createID := h.sendCommand(create(snapID, sandboxID))
			select {
			case <-staged:
			case <-time.After(10 * time.Second):
				t.Fatal("capture did not stage its record")
			}
			wantState := ownsandv1.SnapshotState_SNAPSHOT_STATE_DELETING
			if canceled {
				wantState = ownsandv1.SnapshotState_SNAPSHOT_STATE_FAILED
				from := cp.Received()
				cp.Current().Close()
				// Reconnection confirms the old context ended and gives the
				// canceled create a channel for its result once staging resumes.
				h.wait(from, "state report after channel cancellation", isReport)
			} else if res := h.command(deleteCmd); res.GetError() != nil {
				t.Fatalf("delete during staging: %v", res)
			}
			release()
			res := h.result(createID)
			if res.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_ABORTED || res.GetCreateSnapshot() != nil {
				t.Fatalf("interrupted create: %v, want ABORTED and no snapshot", res)
			}
			if removals.Load() != 1 {
				t.Fatalf("cleanup attempts = %d, want 1", removals.Load())
			}
			dir, err := st.SnapshotDir(snapID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, "content", "disk")); err != nil {
				t.Fatalf("expected surviving capture content: %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, ".record.pending")); err != nil {
				t.Fatalf("expected surviving staged record: %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, "record.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("published record after aborted create: %v, want absent", err)
			}
			checkUnavailable := func() {
				t.Helper()
				if _, release, ok := h.agent.Sandboxes.AcquireSnapshot(snapID); ok {
					release()
					t.Fatal("abandoned snapshot was acquirable")
				}
			}
			checkUnavailable()
			reported := func(report *ownsandv1.StateReport, id string) ownsandv1.SnapshotState {
				for _, snap := range report.GetSnapshots() {
					if snap.GetSnapshotId() == id {
						return snap.GetState()
					}
				}
				return ownsandv1.SnapshotState_SNAPSHOT_STATE_UNSPECIFIED
			}
			report := h.agent.Sandboxes.StateReport(2, nil)
			if canceled {
				from := cp.Received()
				cp.Current().Close()
				env, _ := h.wait(from, "state report with failed capture", isReport)
				report = env.GetStateReport()
			}
			if state := reported(report, snapID); state != wantState {
				t.Fatalf("cleanup state = %v, want %v", state, wantState)
			}
			if scenario == "delete and restart" {
				h.stop()
				select {
				case err := <-h.errc:
					if err != nil && !errors.Is(err, context.Canceled) {
						t.Fatalf("agent stopped with an error: %v", err)
					}
				case <-time.After(15 * time.Second):
					t.Fatal("agent did not stop")
				}
				from := cp.Received()
				h = start(t, cp, st, id)
				env, _ := h.wait(from, "state report after restart", isReport)
				if snapshots := env.GetStateReport().GetSnapshots(); len(snapshots) != 1 || reported(env.GetStateReport(), readyID) != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
					t.Fatalf("snapshots after restart = %v, want only the ordinary READY snapshot", snapshots)
				}
				checkUnavailable()
				sandboxID, _ = uuidv7.NewString()
				if res := h.command(createCommand(sandboxID)); res.GetError() != nil {
					t.Fatalf("create sandbox after restart: %v", res)
				}
			} else {
				if canceled {
					if res := h.command(deleteCmd); res.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
						t.Fatalf("delete with failed removal: %v, want INTERNAL", res)
					}
				}
				if res := h.command(deleteCmd); res.GetError() != nil || removals.Load() != failedAttempts+1 {
					t.Fatalf("retried delete: %v, cleanup attempts = %d", res, removals.Load())
				}
			}
			if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("capture directory after cleanup: %v, want absent", err)
			}
			h.agent.Sandboxes.SetSnapshotPublishHookForTest(nil)
			if res := h.command(create(snapID, sandboxID)); res.GetCreateSnapshot().GetSnapshot().GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
				t.Fatalf("fresh create for the same ID: %v", res)
			}
		})
	}
}
