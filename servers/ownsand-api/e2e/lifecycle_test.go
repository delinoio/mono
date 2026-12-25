// SPDX-License-Identifier: FSL-1.1-ALv2

// Package e2e runs the real OwnSand control plane, the real device agent
// with the process or Virtualization.framework runtime, the Go SDK and the
// CLI binary together. Set OWNSAND_E2E=1 and OWNSAND_TEST_DATABASE_URL
// to enable it. See docs/project-ownsand.md#end-to-end-test.
package e2e

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	ownsand "github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// transports are the forced data path transports of the suite. Auto is not
// listed: on loopback it always succeeds peer-to-peer.
var transports = []ownsand.Transport{ownsand.TransportPeerToPeer, ownsand.TransportRelay}

func wantTransport(tr ownsand.Transport) ownsandv1.DataPathTransport {
	if tr == ownsand.TransportRelay {
		return ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_RELAY
	}
	return ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_PEER_TO_PEER
}

func createParams() ownsand.CreateSandboxParams {
	return ownsand.CreateSandboxParams{
		BaseImage: ownsandv1.BaseImage_BASE_IMAGE_LINUX,
		Resources: ownsand.Resources{VCPUCount: 1, MemoryMiB: 512, DiskGiB: 1},
		IdleTTL:   30 * time.Minute,
		MaxTTL:    2 * time.Hour,
		Network:   ownsandv1.NetworkMode_NETWORK_MODE_NONE,
	}
}

// execCollect runs a command and returns stdout, stderr and the result.
func execCollect(ctx context.Context, t *testing.T, sb *ownsand.Sandbox, cmd ...string) (string, string, *ownsand.ExecResult) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	res, err := sb.Exec(ctx, ownsand.ExecParams{Command: cmd, OnEvent: func(e ownsand.ExecEvent) error {
		switch e.Kind {
		case ownsand.ExecEventStdout:
			stdout.Write(e.Data)
		case ownsand.ExecEventStderr:
			stderr.Write(e.Data)
		}
		return nil
	}})
	if err != nil {
		t.Fatalf("Exec %v: %v", cmd, err)
	}
	return stdout.String(), stderr.String(), res
}

// workDir returns the exec working directory of a sandbox. The process
// runtime gives no isolation: guest paths are host paths, and the sandbox
// root directory is the working directory, so files the suite writes must
// live below it (and the suite must not write to the host's /tmp).
func workDir(ctx context.Context, t *testing.T, sb *ownsand.Sandbox) string {
	t.Helper()
	out, _, res := execCollect(ctx, t, sb, "/bin/pwd")
	dir := strings.TrimSpace(out)
	if exitCode(res) != 0 || !strings.HasPrefix(dir, "/") {
		t.Fatalf("pwd = (%q, %+v)", out, res)
	}
	return strings.TrimSuffix(dir, "/")
}

// exitCode returns the exit code of a command that ended on its own, or -1
// for any other outcome. A command the exec timeout stopped did not exit
// ordinarily, so a timed-out result reports -1 even when the guest shell
// surfaces an exit code, which keeps it from passing an exit-code assertion.
func exitCode(r *ownsand.ExecResult) int64 {
	if r == nil || r.Kind != ownsand.ExecResultExited || r.ExitCode == nil || r.TimedOut {
		return -1
	}
	return *r.ExitCode
}

func randomBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func waitSnapshotReady(ctx context.Context, t *testing.T, c *ownsand.Client, id string) *ownsandv1.Snapshot {
	t.Helper()
	snap, err := waitForSnapshotReady(ctx, id, func(ctx context.Context) (*ownsandv1.Snapshot, error) {
		res, err := c.Snapshots().Get(ctx, &ownsandv1.GetSnapshotRequest{SnapshotId: id})
		return res.GetSnapshot(), err
	})
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

// waitForSnapshotReady polls read until the snapshot is READY. It follows the
// phase deadline rules of pollPhase: a READY read that finishes at or after
// the deadline does not count as success.
func waitForSnapshotReady(ctx context.Context, id string, read func(context.Context) (*ownsandv1.Snapshot, error)) (*ownsandv1.Snapshot, error) {
	var ready *ownsandv1.Snapshot
	err := pollPhase(ctx, 200*time.Millisecond, func(ctx context.Context) (bool, error) {
		snap, err := read(ctx)
		if err != nil {
			return false, fmt.Errorf("GetSnapshot: %w", err)
		}
		switch snap.GetState() {
		case ownsandv1.SnapshotState_SNAPSHOT_STATE_READY:
			ready = snap
			return true, nil
		case ownsandv1.SnapshotState_SNAPSHOT_STATE_FAILED:
			return false, fmt.Errorf("snapshot %s failed", id)
		default:
			return false, nil
		}
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return nil, fmt.Errorf("snapshot %s did not become ready: %w", id, err)
		}
		return nil, err
	}
	return ready, nil
}

func requireSandboxDeleted(ctx context.Context, t *testing.T, c *ownsand.Client, id string) {
	t.Helper()
	req := &ownsandv1.GetSandboxRequest{SandboxId: id}
	err := waitForSandboxDeletion(ctx, func(ctx context.Context) (*ownsandv1.Sandbox, error) {
		res, err := c.Sandboxes().Get(ctx, req)
		return res.GetSandbox(), err
	})
	if err != nil {
		t.Fatalf("sandbox %s after delete: %v", id, err)
	}
	t.Logf("sandbox %s reached DELETED", id)
}

func waitForSandboxDeletion(parent context.Context, read func(context.Context) (*ownsandv1.Sandbox, error)) error {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()

	var lastState ownsandv1.SandboxState
	err := pollPhase(ctx, 200*time.Millisecond, func(ctx context.Context) (bool, error) {
		info, err := read(ctx)
		if err != nil {
			return false, fmt.Errorf("GetSandbox: %w", err)
		}
		if info == nil {
			return false, errors.New("GetSandbox returned no sandbox")
		}
		lastState = info.GetState()
		switch lastState {
		case ownsandv1.SandboxState_SANDBOX_STATE_DELETED:
			return true, nil
		case ownsandv1.SandboxState_SANDBOX_STATE_FAILED:
			return false, fmt.Errorf("sandbox end reason %v", info.GetEndReason())
		default:
			return false, nil
		}
	})
	if err != nil {
		return fmt.Errorf("sandbox did not reach DELETED (last state %v): %w", lastState, err)
	}
	return nil
}

func TestWaitForSandboxDeletion(t *testing.T) {
	t.Parallel()
	pending := &ownsandv1.Sandbox{State: ownsandv1.SandboxState_SANDBOX_STATE_DELETING}
	deleted := &ownsandv1.Sandbox{State: ownsandv1.SandboxState_SANDBOX_STATE_DELETED}
	failed := &ownsandv1.Sandbox{State: ownsandv1.SandboxState_SANDBOX_STATE_FAILED}
	notFound := connect.NewError(connect.CodeNotFound, errors.New("sandbox not found"))
	for _, tc := range []struct {
		name       string
		states     []*ownsandv1.Sandbox
		readErr    error
		wantErr    error
		wantDetail string
	}{
		{name: "pending then deleted", states: []*ownsandv1.Sandbox{pending, deleted}},
		{name: "permanently pending", states: []*ownsandv1.Sandbox{pending}, wantErr: context.DeadlineExceeded, wantDetail: "last state " + pending.GetState().String()},
		{name: "failed", states: []*ownsandv1.Sandbox{pending, failed}, wantDetail: "last state " + failed.GetState().String()},
		{name: "missing record", states: []*ownsandv1.Sandbox{pending, nil}, wantDetail: "GetSandbox returned no sandbox"},
		{name: "not found", states: []*ownsandv1.Sandbox{pending, nil}, readErr: notFound, wantErr: notFound, wantDetail: "last state " + pending.GetState().String()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var reads int
				err := waitForSandboxDeletion(t.Context(), func(context.Context) (*ownsandv1.Sandbox, error) {
					info := tc.states[min(reads, len(tc.states)-1)]
					reads++
					if info == nil {
						return nil, tc.readErr
					}
					return info, nil
				})
				if tc.wantDetail == "" {
					if err != nil || reads != len(tc.states) {
						t.Fatalf("wait = %v after %d reads, want success after %d reads", err, reads, len(tc.states))
					}
					return
				}
				if err == nil || !strings.Contains(err.Error(), tc.wantDetail) || (tc.wantErr != nil && !errors.Is(err, tc.wantErr)) {
					t.Fatalf("wait = %v, want an error containing %q with cause %v", err, tc.wantDetail, tc.wantErr)
				}
			})
		})
	}
}

// requireLocalSnapshot fails unless the agent still holds its local copy of a
// snapshot.
func (s *stack) requireLocalSnapshot(t *testing.T, a agentProc, snapshotID string) {
	t.Helper()
	dir := filepath.Join(a.stateDir, "snapshots", snapshotID)
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("the agent has no local copy of snapshot %s before the delete: %v", snapshotID, err)
	}
}

// waitLocalSnapshotGone waits until the agent deleted its local copy of a
// snapshot.
func (s *stack) waitLocalSnapshotGone(t *testing.T, a agentProc, snapshotID string) {
	t.Helper()
	dir := filepath.Join(a.stateDir, "snapshots", snapshotID)
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the agent kept its local copy of snapshot %s", snapshotID)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// TestLifecycleSDK drives the full sandbox lifecycle through the Go SDK on
// each forced transport.
func TestLifecycleSDK(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	wantRestore := defaultSDKRestorePaths(s.processRuntime)
	for _, tr := range transports {
		t.Run(tr.String(), func(t *testing.T) {
			sdkLifecycle(t, s, tr, wantRestore...)
		})
	}
}

func defaultSDKRestorePaths(processRuntime bool) []ownsandv1.SandboxRestorePath {
	coldBoot := ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT
	if processRuntime {
		// The process runtime copies the snapshot files and starts a new process.
		return []ownsandv1.SandboxRestorePath{coldBoot}
	}
	// Virtualization.framework can restore saved memory or boot the snapshot disk.
	return []ownsandv1.SandboxRestorePath{
		ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE,
		coldBoot,
	}
}

func TestDefaultSDKRestorePaths(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		processRuntime bool
		acceptsMemory  bool
	}{
		{name: "process", processRuntime: true},
		{name: "virtualization", acceptsMemory: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			paths := defaultSDKRestorePaths(tc.processRuntime)
			for _, check := range []struct {
				path   ownsandv1.SandboxRestorePath
				accept bool
			}{
				{ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT, true},
				{ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE, tc.acceptsMemory},
				{ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_BASE_IMAGE, false},
				{ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_UNSPECIFIED, false},
			} {
				if got := slices.Contains(paths, check.path); got != check.accept {
					t.Errorf("accepts %v = %v, want %v", check.path, got, check.accept)
				}
			}
		})
	}
}

// sdkLifecycle drives the full sandbox lifecycle through the Go SDK on one
// forced transport. wantRestore lists the restore paths that the sandbox
// created from the snapshot may report; the test fails when the control plane
// reports any other path. A runtime that must restore the memory state passes
// only MEMORY_STATE, so that a cold boot of the snapshot disk, which also
// yields a running sandbox that holds the file, is rejected.
func sdkLifecycle(t *testing.T, s *stack, tr ownsand.Transport, wantRestore ...ownsandv1.SandboxRestorePath) {
	if len(wantRestore) == 0 {
		t.Fatal("sdkLifecycle needs at least one expected restore path")
	}
	ctx := s.ctx(5 * time.Minute)
	c := s.apiKeyClient(tr)
	sb, err := c.CreateSandbox(ctx, createParams())
	if err != nil {
		t.Fatalf("CreateSandbox: %v", err)
	}
	defer sb.Close()
	info, err := sb.WaitStable(ctx)
	if err != nil {
		t.Fatalf("WaitStable: %v", err)
	}
	if info.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("sandbox state %v, want RUNNING", info.GetState())
	}

	stdout, stderr, res := execCollect(ctx, t, sb, "/bin/sh", "-c", "echo out; echo err >&2; exit 7")
	if stdout != "out\n" || stderr != "err\n" || exitCode(res) != 7 {
		t.Fatalf("exec = (%q, %q, %+v), want (out, err, 7)", stdout, stderr, res)
	}
	if res.Transport != wantTransport(tr) {
		t.Errorf("exec transport %v, want %v", res.Transport, wantTransport(tr))
	}

	// Multi-chunk file write and read (the SDK chunks at 1 MiB).
	root := workDir(ctx, t, sb)
	data := randomBytes(t, 3<<20+12345)
	n, err := sb.WriteFile(ctx, root+"/e2e.bin", bytes.NewReader(data), ownsand.WriteOptions{})
	if err != nil || n != int64(len(data)) {
		t.Fatalf("WriteFile = (%d, %v)", n, err)
	}
	got, err := sb.ReadFileBytes(ctx, root+"/e2e.bin")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("ReadFile returned %d bytes (sha %x), want %d bytes (sha %x)", len(got), sha256.Sum256(got), len(data), sha256.Sum256(data))
	}
	out, _, res := execCollect(ctx, t, sb, "/bin/sh", "-c", "wc -c < e2e.bin")
	if strings.TrimSpace(out) != strconv.Itoa(len(data)) || exitCode(res) != 0 {
		t.Fatalf("guest size %q (%+v)", out, res)
	}

	if err := checkExecReattach(ctx, sb.Exec, sb.AttachExec); err != nil {
		t.Fatal(err)
	}

	if p, err := sb.Pause(ctx); err != nil || p.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("Pause = (%v, %v)", p.GetState(), err)
	}
	if r, err := sb.Resume(ctx); err != nil || r.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("Resume = (%v, %v)", r.GetState(), err)
	}
	if out, _, res := execCollect(ctx, t, sb, "/bin/echo", "resumed"); out != "resumed\n" || exitCode(res) != 0 {
		t.Fatalf("exec after resume = (%q, %+v)", out, res)
	}

	snap, err := sb.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	waitSnapshotReady(ctx, t, c, snap.GetSnapshotId())

	// A sandbox from the snapshot holds the written file.
	p := createParams()
	p.BaseImage = ownsandv1.BaseImage_BASE_IMAGE_UNSPECIFIED
	p.SnapshotID = snap.GetSnapshotId()
	restored, err := c.CreateSandbox(ctx, p)
	if err != nil {
		t.Fatalf("CreateSandbox from snapshot: %v", err)
	}
	defer restored.Close()
	restoredInfo, err := restored.WaitStable(ctx)
	if err != nil || restoredInfo.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("restored WaitStable = (%v, %v)", restoredInfo.GetState(), err)
	}
	restorePath := restoredInfo.GetRestorePath()
	if !slices.Contains(wantRestore, restorePath) {
		t.Fatalf("restored sandbox restore path %v, want one of %v", restorePath, wantRestore)
	}
	t.Logf("restored sandbox restore path: %v", restorePath)
	// The restored sandbox has its own root; the file came with the
	// snapshot.
	got, err = restored.ReadFileBytes(ctx, workDir(ctx, t, restored)+"/e2e.bin")
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("restored ReadFile = (%d bytes, %v)", len(got), err)
	}
	if _, err := restored.Delete(ctx); err != nil {
		t.Fatalf("delete restored: %v", err)
	}
	requireSandboxDeleted(ctx, t, c, restored.ID())

	// The local copy must exist right before the delete. Otherwise a copy that
	// vanished earlier would satisfy the absence check below.
	s.requireLocalSnapshot(t, s.agents[0], snap.GetSnapshotId())
	if _, err := c.Snapshots().Delete(ctx, &ownsandv1.DeleteSnapshotRequest{SnapshotId: snap.GetSnapshotId()}); err != nil {
		t.Fatalf("DeleteSnapshot: %v", err)
	}
	s.waitLocalSnapshotGone(t, s.agents[0], snap.GetSnapshotId())
	if _, err := sb.Delete(ctx); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	requireSandboxDeleted(ctx, t, c, sb.ID())
}

// checkExecReattach detaches after the first stdout marker and resumes at the
// byte offset immediately after it.
func checkExecReattach(
	ctx context.Context,
	exec func(context.Context, ownsand.ExecParams) (*ownsand.ExecResult, error),
	attach func(context.Context, string, ownsand.AttachParams) (*ownsand.ExecResult, error),
) error {
	const firstMarker = "one\n"
	errDetach := errors.New("detach")
	var first []byte
	var execID string
	_, err := exec(ctx, ownsand.ExecParams{
		Command: []string{"/bin/sh", "-c", "echo one; sleep 2; echo two; exit 3"},
		OnEvent: func(e ownsand.ExecEvent) error {
			if e.Kind == ownsand.ExecEventStarted {
				execID = e.ExecID
			}
			if e.Kind != ownsand.ExecEventStdout {
				return nil
			}
			if e.Offset != int64(len(first)) {
				return fmt.Errorf("stdout offset %d before detach, want %d", e.Offset, len(first))
			}
			// Bytes after the marker must come from the reattached stream.
			first = append(first, e.Data[:min(len(e.Data), len(firstMarker)-len(first))]...)
			if !strings.HasPrefix(firstMarker, string(first)) {
				return fmt.Errorf("unexpected stdout prefix %q, want %q", first, firstMarker)
			}
			if len(first) == len(firstMarker) {
				return errDetach
			}
			return nil
		},
	})
	if err == nil {
		return fmt.Errorf("incomplete stdout prefix %q, want %q", first, firstMarker)
	}
	if !errors.Is(err, errDetach) {
		return fmt.Errorf("Exec before detach: %w", err)
	}
	if execID == "" {
		return errors.New("missing exec ID after detach")
	}

	// The reattached stream must be lossless: contiguous offsets starting at
	// the requested offset, with no truncation event and no incomplete result.
	var rest bytes.Buffer
	nextOffset := int64(len(firstMarker))
	res, err := attach(ctx, execID, ownsand.AttachParams{StdoutOffset: nextOffset, OnEvent: func(e ownsand.ExecEvent) error {
		switch e.Kind {
		case ownsand.ExecEventOutputTruncated:
			return errors.New("output truncated during reattach")
		case ownsand.ExecEventStdout:
			if e.Offset != nextOffset {
				return fmt.Errorf("stdout offset %d after reattach, want %d", e.Offset, nextOffset)
			}
			nextOffset += int64(len(e.Data))
			rest.Write(e.Data)
		}
		return nil
	}})
	if err != nil {
		return fmt.Errorf("AttachExec: %w", err)
	}
	if res != nil && res.Incomplete {
		return errors.New("AttachExec result is incomplete")
	}
	if rest.String() != "two\n" || exitCode(res) != 3 {
		return fmt.Errorf("AttachExec = (%q, %+v), want (%q, exit status 3)", rest.String(), res, "two\n")
	}
	return nil
}

func TestExecReattachStdoutChunks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		chunks       []string
		wantConsumed int
		wantError    string
		// attachEvents replaces the default single reattached stdout event
		// ("two\n" at offset 4).
		attachEvents     []ownsand.ExecEvent
		attachIncomplete bool
		// wantAttached is true when the expected error comes from the
		// reattached stream, so AttachExec runs once; a prefix failure before
		// detach never reaches it.
		wantAttached bool
	}{
		{name: "separate", chunks: []string{"one\n", "two\n"}, wantConsumed: 1},
		{name: "coalesced", chunks: []string{"one\ntwo\n"}, wantConsumed: 1},
		{name: "split", chunks: []string{"o", "ne\ntwo\n"}, wantConsumed: 2},
		{name: "incomplete", chunks: []string{"on"}, wantConsumed: 1, wantError: "incomplete stdout prefix"},
		{name: "incorrect", chunks: []string{"zero\n"}, wantConsumed: 1, wantError: "unexpected stdout prefix"},
		{
			name: "split reattach", chunks: []string{"one\n", "two\n"}, wantConsumed: 1,
			attachEvents: []ownsand.ExecEvent{
				{Kind: ownsand.ExecEventStdout, Offset: 4, Data: []byte("tw")},
				{Kind: ownsand.ExecEventStdout, Offset: 6, Data: []byte("o\n")},
			},
		},
		{
			name: "reattach gap", chunks: []string{"one\n", "two\n"}, wantConsumed: 1, wantAttached: true,
			wantError: "stdout offset 7 after reattach, want 6",
			attachEvents: []ownsand.ExecEvent{
				{Kind: ownsand.ExecEventStdout, Offset: 4, Data: []byte("tw")},
				{Kind: ownsand.ExecEventStdout, Offset: 7, Data: []byte("o\n")},
			},
		},
		{
			name: "reattach overlap", chunks: []string{"one\n", "two\n"}, wantConsumed: 1, wantAttached: true,
			wantError: "stdout offset 5 after reattach, want 6",
			attachEvents: []ownsand.ExecEvent{
				{Kind: ownsand.ExecEventStdout, Offset: 4, Data: []byte("tw")},
				{Kind: ownsand.ExecEventStdout, Offset: 5, Data: []byte("wo\n")},
			},
		},
		{
			name: "reattach wrong first offset", chunks: []string{"one\n", "two\n"}, wantConsumed: 1, wantAttached: true,
			wantError: "stdout offset 5 after reattach, want 4",
			attachEvents: []ownsand.ExecEvent{
				{Kind: ownsand.ExecEventStdout, Offset: 5, Data: []byte("two\n")},
			},
		},
		{
			name: "reattach truncation", chunks: []string{"one\n", "two\n"}, wantConsumed: 1, wantAttached: true,
			wantError: "output truncated during reattach",
			attachEvents: []ownsand.ExecEvent{
				{Kind: ownsand.ExecEventOutputTruncated},
				{Kind: ownsand.ExecEventStdout, Offset: 4, Data: []byte("two\n")},
			},
		},
		{
			name: "reattach incomplete", chunks: []string{"one\n", "two\n"}, wantConsumed: 1, wantAttached: true,
			wantError: "AttachExec result is incomplete", attachIncomplete: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const execID = "fixture-exec"
			var consumed, attachCalls int
			exec := func(_ context.Context, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
				if err := p.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStarted, ExecID: execID}); err != nil {
					return nil, err
				}
				var offset int64
				for _, chunk := range tc.chunks {
					consumed++
					if err := p.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStdout, Offset: offset, Data: []byte(chunk)}); err != nil {
						return nil, err
					}
					offset += int64(len(chunk))
				}
				return nil, nil
			}
			attach := func(_ context.Context, id string, p ownsand.AttachParams) (*ownsand.ExecResult, error) {
				attachCalls++
				if id != execID || p.StdoutOffset != 4 {
					t.Errorf("AttachExec ID and stdout offset = (%q, %d), want (%q, 4)", id, p.StdoutOffset, execID)
				}
				events := tc.attachEvents
				if events == nil {
					events = []ownsand.ExecEvent{{Kind: ownsand.ExecEventStdout, Offset: 4, Data: []byte("two\n")}}
				}
				for _, e := range events {
					if err := p.OnEvent(e); err != nil {
						return nil, err
					}
				}
				code := int64(3)
				return &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: &code, Incomplete: tc.attachIncomplete}, nil
			}

			err := checkExecReattach(t.Context(), exec, attach)
			if consumed != tc.wantConsumed {
				t.Errorf("consumed %d stdout chunks, want %d", consumed, tc.wantConsumed)
			}
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Errorf("checkExecReattach error = %v, want %q", err, tc.wantError)
				}
				wantCalls := 0
				if tc.wantAttached {
					wantCalls = 1
				}
				if attachCalls != wantCalls {
					t.Errorf("called AttachExec %d times, want %d", attachCalls, wantCalls)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if attachCalls != 1 {
				t.Errorf("called AttachExec %d times, want 1", attachCalls)
			}
		})
	}
}

// checkCLIExecJSON checks the guest outcome because JSON mode exits zero
// for any complete result, including a nonzero guest exit code.
func checkCLIExecJSON(output []byte, tr ownsand.Transport, wantStdout string) error {
	type event struct {
		Kind      string  `json:"event"`
		Data      *string `json:"data"`
		ExitCode  *int64  `json:"exit_code"`
		Signal    *int64  `json:"signal"`
		Transport string  `json:"transport"`
		TimedOut  *bool   `json:"timed_out"`
	}
	var stdout strings.Builder
	var result *event
	started := false
	lines := bufio.NewScanner(bytes.NewReader(output))
	for line := 1; lines.Scan(); line++ {
		var record event
		if err := json.Unmarshal(lines.Bytes(), &record); err != nil {
			return fmt.Errorf("decode exec event on line %d: %w", line, err)
		}
		if result != nil {
			return fmt.Errorf("exec event %q on line %d follows the terminal result", record.Kind, line)
		}
		// The CLI prints exactly one started event before any output or
		// result, so a stream without it or with it out of order is a defect.
		if record.Kind == ownsand.ExecEventStarted.String() {
			if started {
				return fmt.Errorf("duplicate started event on line %d", line)
			}
			started = true
			continue
		}
		if !started {
			return fmt.Errorf("exec event %q on line %d precedes the started event", record.Kind, line)
		}
		switch record.Kind {
		case ownsand.ExecEventStderr.String():
		case ownsand.ExecEventStdout.String():
			if record.Data == nil {
				return fmt.Errorf("stdout event on line %d has no data", line)
			}
			stdout.WriteString(*record.Data)
		case ownsand.ExecResultExited.String():
			result = &record
		default:
			return fmt.Errorf("unexpected exec event %q on line %d", record.Kind, line)
		}
	}
	if err := lines.Err(); err != nil {
		return fmt.Errorf("read exec events: %w", err)
	}
	if !started {
		return errors.New("missing started event")
	}
	if result == nil {
		return errors.New("missing terminal exited event")
	}
	if result.ExitCode != nil && result.Signal != nil {
		return fmt.Errorf("terminal exited event has both exit code %d and signal %d, want exactly one outcome", *result.ExitCode, *result.Signal)
	}
	if result.TimedOut != nil && *result.TimedOut {
		return errors.New("terminal exited event is timed out, want an ordinary exit")
	}
	if result.ExitCode == nil {
		return errors.New("terminal exited event has no exit code")
	}
	if *result.ExitCode != 0 {
		return fmt.Errorf("guest exit code = %d, want 0", *result.ExitCode)
	}
	if result.Transport != tr.String() {
		return fmt.Errorf("exec transport = %q, want %q", result.Transport, tr)
	}
	if stdout.String() != wantStdout {
		return fmt.Errorf("exec stdout = %q, want %q", stdout.String(), wantStdout)
	}
	return nil
}

// checkCLISandboxState checks the sandbox state in the JSON the CLI prints for
// a sandbox command, because the command exits zero whatever state the sandbox
// reached.
func checkCLISandboxState(output []byte, want ownsandv1.SandboxState) error {
	var sb struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(output, &sb); err != nil {
		return fmt.Errorf("decode sandbox output %q: %w", output, err)
	}
	if sb.State != want.String() {
		return fmt.Errorf("sandbox state = %q, want %q", sb.State, want)
	}
	return nil
}

func TestCLISandboxStateJSON(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		output  string
		want    ownsandv1.SandboxState
		wantErr string
	}{
		{name: "paused", output: `{"state":"SANDBOX_STATE_PAUSED"}`, want: ownsandv1.SandboxState_SANDBOX_STATE_PAUSED},
		{name: "running", output: `{"state":"SANDBOX_STATE_RUNNING"}`, want: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING},
		{name: "running after pause", output: `{"state":"SANDBOX_STATE_RUNNING"}`, want: ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, wantErr: `sandbox state = "SANDBOX_STATE_RUNNING"`},
		{name: "paused after resume", output: `{"state":"SANDBOX_STATE_PAUSED"}`, want: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, wantErr: `sandbox state = "SANDBOX_STATE_PAUSED"`},
		{name: "missing state", output: `{"sandbox_id":"x"}`, want: ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, wantErr: `sandbox state = ""`},
		{name: "malformed", output: `state: paused`, want: ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, wantErr: "decode sandbox output"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkCLISandboxState([]byte(tc.output), tc.want)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("checkCLISandboxState error = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

// TestExitCode checks that only an ordinary exit reports its exit code.
func TestExitCode(t *testing.T) {
	t.Parallel()
	ptr := func(v int64) *int64 { return &v }
	signal := int32(9)
	for _, tc := range []struct {
		name string
		res  *ownsand.ExecResult
		want int64
	}{
		{name: "ordinary zero exit", res: &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: ptr(0)}, want: 0},
		{name: "ordinary exit 7", res: &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: ptr(7)}, want: 7},
		{name: "ordinary exit 3", res: &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: ptr(3)}, want: 3},
		{name: "timed out with exit code 0", res: &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: ptr(0), TimedOut: true}, want: -1},
		{name: "timed out with exit code 7", res: &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: ptr(7), TimedOut: true}, want: -1},
		{name: "killed by a signal", res: &ownsand.ExecResult{Kind: ownsand.ExecResultExited, Signal: &signal}, want: -1},
		{name: "nil result", res: nil, want: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := exitCode(tc.res); got != tc.want {
				t.Fatalf("exitCode = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestCLIExecJSON(t *testing.T) {
	t.Parallel()
	const (
		output = `{"event":"started"}
{"event":"stdout","data":"js"}
{"event":"stderr","data":"ignored"}
{"event":"stdout","data":"on\n"}
`
		exited = `{"event":"exited","exit_code":0,"transport":"relay"}` + "\n"
	)
	for _, tc := range []struct {
		name string
		// transport defaults to the relay.
		transport   ownsand.Transport
		output      string
		emptyStdout bool // want no stdout instead of "json\n"
		wantErr     string
	}{
		{name: "success", output: output + exited},
		{name: "success on the peer-to-peer transport", transport: ownsand.TransportPeerToPeer, output: output + `{"event":"exited","exit_code":0,"transport":"peer-to-peer"}`},
		{name: "started and exited without output", output: `{"event":"started"}` + "\n" + exited, emptyStdout: true},
		{name: "empty output", output: "", wantErr: "missing started event"},
		{name: "missing started", output: strings.TrimPrefix(output, `{"event":"started"}`+"\n") + exited, wantErr: `exec event "stdout" on line 1 precedes the started event`},
		{name: "exited without started", output: exited, wantErr: `exec event "exited" on line 1 precedes the started event`},
		{name: "duplicate started", output: `{"event":"started"}` + "\n" + output + exited, wantErr: "duplicate started event on line 2"},
		{name: "started after stdout", output: `{"event":"stdout","data":"json\n"}` + "\n" + `{"event":"started"}` + "\n" + exited, wantErr: `exec event "stdout" on line 1 precedes the started event`},
		{name: "stderr before started", output: `{"event":"stderr","data":"ignored"}` + "\n" + output + exited, wantErr: `exec event "stderr" on line 1 precedes the started event`},
		{name: "malformed NDJSON", output: output + "{broken}\n" + exited, wantErr: "decode exec event on line 5"},
		{name: "guest exits 7", output: output + `{"event":"exited","exit_code":7,"transport":"relay"}`, wantErr: "guest exit code = 7"},
		{name: "missing terminal result", output: output, wantErr: "missing terminal exited event"},
		{name: "duplicate terminal result", output: output + exited + exited, wantErr: "follows the terminal result"},
		{name: "missing exit code", output: output + `{"event":"exited","transport":"relay"}`, wantErr: "has no exit code"},
		{name: "zero exit code only", output: output + `{"event":"exited","exit_code":0,"transport":"relay"}`},
		{name: "exit code and signal", output: output + `{"event":"exited","exit_code":0,"signal":9,"transport":"relay"}`, wantErr: "both exit code 0 and signal 9"},
		{name: "timed out with exit code 0", output: output + `{"event":"exited","exit_code":0,"timed_out":true,"transport":"relay"}`, wantErr: "timed out"},
		{name: "timed out with a signal", output: output + `{"event":"exited","signal":9,"timed_out":true,"transport":"relay"}`, wantErr: "timed out"},
		{name: "timed out false", output: output + `{"event":"exited","exit_code":0,"timed_out":false,"transport":"relay"}`},
		{name: "wrong result kind", output: output + `{"event":"failed","exit_code":0,"transport":"relay"}`, wantErr: `unexpected exec event "failed"`},
		{name: "wrong transport", output: output + `{"event":"exited","exit_code":0,"transport":"peer-to-peer"}`, wantErr: "exec transport"},
		{name: "missing stdout data", output: `{"event":"started"}` + "\n" + `{"event":"stdout"}` + "\n" + exited, wantErr: "stdout event on line 2 has no data"},
		{name: "wrong stdout", output: `{"event":"started"}` + "\n" + exited, wantErr: "exec stdout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := tc.transport
			if tr == ownsand.TransportAuto {
				tr = ownsand.TransportRelay
			}
			wantStdout := "json\n"
			if tc.emptyStdout {
				wantStdout = ""
			}
			err := checkCLIExecJSON([]byte(tc.output), tr, wantStdout)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("checkCLIExecJSON error = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

// TestLifecycleCLI drives the lifecycle through the CLI binary on each
// forced transport.
func TestLifecycleCLI(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	for _, tr := range transports {
		t.Run(tr.String(), func(t *testing.T) { cliLifecycle(t, s, tr) })
	}
}

// cliLifecycle drives the sandbox lifecycle through the CLI binary on one
// forced transport.
func cliLifecycle(t *testing.T, s *stack, tr ownsand.Transport) {
	args := []string{"sandbox", "create", "--image", "linux", "--idle-ttl", "30m",
		"--vcpu", "1", "--memory", "512", "--disk", "1", "--network", "none", "--format", "json"}
	// The relay run has no maximum lifetime, so that the whole lifecycle also
	// covers a sandbox without max_ttl.
	hasMax := tr != ownsand.TransportRelay
	if hasMax {
		args = append(args, "--max-ttl", "2h")
	}
	r := s.cli(t, tr, nil, args...)
	if r.code != 0 {
		t.Fatalf("sandbox create exit %d: %s", r.code, r.stderr)
	}
	var created struct {
		SandboxID string `json:"sandbox_id"`
		State     string `json:"state"`
		MaxTTL    string `json:"max_ttl"`
		Deadline  string `json:"max_deadline"`
	}
	if err := json.Unmarshal(r.stdout, &created); err != nil {
		t.Fatalf("sandbox create output %q: %v", r.stdout, err)
	}
	if created.State != "SANDBOX_STATE_RUNNING" {
		t.Fatalf("created state %q", created.State)
	}
	if (created.MaxTTL != "") != hasMax || (created.Deadline != "") != hasMax {
		t.Fatalf("created max_ttl %q and max_deadline %q, want present = %v", created.MaxTTL, created.Deadline, hasMax)
	}
	id := created.SandboxID
	r = s.cli(t, tr, nil, "sandbox", "exec", id, "--", "/bin/pwd")
	// Check the absolute path before the trailing slash is trimmed: the
	// working directory of a VM sandbox is "/", which trims to "".
	root := strings.TrimSpace(string(r.stdout))
	if r.code != 0 || !strings.HasPrefix(root, "/") {
		t.Fatalf("pwd = (%d, %q, %q)", r.code, r.stdout, r.stderr)
	}
	root = strings.TrimSuffix(root, "/")

	r = s.cli(t, tr, nil, "sandbox", "exec", id, "--", "/bin/sh", "-c", "echo hi; echo oops >&2; exit 5")
	if r.code != 5 || string(r.stdout) != "hi\n" || !strings.Contains(r.stderr, "oops\n") {
		t.Fatalf("sandbox exec = (%d, %q, %q)", r.code, r.stdout, r.stderr)
	}
	r = s.cli(t, tr, nil, "sandbox", "exec", "--format", "json", id, "--", "/bin/echo", "json")
	if r.code != 0 {
		t.Fatalf("sandbox exec json exit %d: %s", r.code, r.stderr)
	}
	if err := checkCLIExecJSON(r.stdout, tr, "json\n"); err != nil {
		t.Fatalf("sandbox exec json: %v", err)
	}

	data := randomBytes(t, 2<<20+777)
	local := filepath.Join(t.TempDir(), "local.bin")
	if err := os.WriteFile(local, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if r = s.cli(t, tr, nil, "file", "write", id, root+"/cli.bin", "--from", local); r.code != 0 {
		t.Fatalf("file write = (%d, %q)", r.code, r.stderr)
	}
	r = s.cli(t, tr, nil, "file", "read", id, root+"/cli.bin")
	if r.code != 0 || !bytes.Equal(r.stdout, data) {
		t.Fatalf("file read = (%d, %d bytes, %q)", r.code, len(r.stdout), r.stderr)
	}
	if r = s.cli(t, tr, strings.NewReader("stdin-data"), "file", "write", id, root+"/stdin.txt"); r.code != 0 {
		t.Fatalf("file write stdin = (%d, %q)", r.code, r.stderr)
	}
	if r = s.cli(t, tr, nil, "file", "read", id, root+"/stdin.txt"); r.code != 0 || string(r.stdout) != "stdin-data" {
		t.Fatalf("file read stdin = (%d, %q, %q)", r.code, r.stdout, r.stderr)
	}

	for _, step := range []struct {
		cmd  string
		want ownsandv1.SandboxState
	}{
		{"pause", ownsandv1.SandboxState_SANDBOX_STATE_PAUSED},
		{"resume", ownsandv1.SandboxState_SANDBOX_STATE_RUNNING},
	} {
		if r = s.cli(t, tr, nil, "sandbox", step.cmd, id, "--format", "json"); r.code != 0 {
			t.Fatalf("sandbox %s = (%d, %q)", step.cmd, r.code, r.stderr)
		}
		if err := checkCLISandboxState(r.stdout, step.want); err != nil {
			t.Fatalf("sandbox %s: %v", step.cmd, err)
		}
	}
	r = s.cli(t, tr, nil, "snapshot", "create", id, "--format", "json")
	if r.code != 0 {
		t.Fatalf("snapshot create = (%d, %q)", r.code, r.stderr)
	}
	var snap struct {
		SnapshotID string `json:"snapshot_id"`
	}
	if err := json.Unmarshal(r.stdout, &snap); err != nil || snap.SnapshotID == "" {
		t.Fatalf("snapshot create output %q: %v", r.stdout, err)
	}
	ctx := s.ctx(2 * time.Minute)
	c := s.apiKeyClient(tr)
	waitSnapshotReady(ctx, t, c, snap.SnapshotID)
	// The local copy must exist right before the delete. Otherwise a copy that
	// vanished earlier would satisfy the absence check below.
	s.requireLocalSnapshot(t, s.agents[0], snap.SnapshotID)
	if r = s.cli(t, tr, nil, "snapshot", "delete", snap.SnapshotID); r.code != 0 {
		t.Fatalf("snapshot delete = (%d, %q)", r.code, r.stderr)
	}
	s.waitLocalSnapshotGone(t, s.agents[0], snap.SnapshotID)
	if r = s.cli(t, tr, nil, "sandbox", "delete", id); r.code != 0 {
		t.Fatalf("sandbox delete = (%d, %q)", r.code, r.stderr)
	}
	requireSandboxDeleted(ctx, t, c, id)
}
