// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netpolicy"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/fcrt"
	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// The opt-in tests boot real microVMs. They need /dev/kvm
// access, a Firecracker binary, a guest kernel and separate root file systems
// from cmds/ownsand-agent/images/linux/. The agent must run as root to set up the jail.
const (
	envBinary           = "OWNSAND_FC_TEST_BINARY"
	envKernel           = "OWNSAND_FC_TEST_KERNEL"
	envLifecycleRootfs  = "OWNSAND_FC_TEST_ROOTFS"
	envDiskSizingRootfs = "OWNSAND_FC_TEST_DISK_SIZING_ROOTFS"
)

const orgID = "0192f4b6-7c3a-7def-8abc-0123456789ab"

type sink struct {
	mu     sync.Mutex
	frames []*ownsandv1.DataFrame
}

func (s *sink) Send(_ context.Context, f *ownsandv1.DataFrame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.frames = append(s.frames, proto.Clone(f).(*ownsandv1.DataFrame))
	return nil
}

type env struct {
	t *testing.T
	m *sandboxes.Manager
	d *ops.Dispatcher
}

func (e *env) create(snapshotID string, memMiB int64, memoryRestore bool) *ownsandv1.SandboxStateEntry {
	e.t.Helper()
	return e.createSized(snapshotID, memMiB, 1, memoryRestore)
}

func (e *env) createSized(snapshotID string, memMiB, diskGiB int64, memoryRestore bool) *ownsandv1.SandboxStateEntry {
	e.t.Helper()
	entry, err := e.m.Create(context.Background(), createCommand(snapshotID, memMiB, diskGiB, memoryRestore))
	if err != nil {
		e.t.Fatalf("create: %v", err)
	}
	return entry
}

func createCommand(snapshotID string, memMiB, diskGiB int64, memoryRestore bool) *ownsandv1.CreateSandboxCommand {
	id, _ := uuidv7.NewString()
	now := time.Now()
	cmd := &ownsandv1.CreateSandboxCommand{
		SandboxId:            id,
		Source:               &ownsandv1.CreateSandboxCommand_BaseImage{BaseImage: ownsandv1.BaseImage_BASE_IMAGE_LINUX},
		Resources:            &ownsandv1.Resources{VcpuCount: 1, MemoryMib: memMiB, DiskGib: diskGiB},
		NetworkMode:          ownsandv1.NetworkMode_NETWORK_MODE_NONE,
		GuestOs:              ownsandv1.GuestOs_GUEST_OS_LINUX,
		IdleTtl:              durationpb.New(time.Hour),
		MaxTtl:               durationpb.New(time.Hour),
		CreateTime:           timestamppb.New(now),
		MaxDeadline:          timestamppb.New(now.Add(time.Hour)),
		Limits:               &ownsandv1.DeviceLimits{VcpuCount: 8, MemoryMib: 8192, DiskGib: 8, VcpuOvercommitPercent: 100},
		MemoryRestoreAllowed: memoryRestore,
	}
	if snapshotID != "" {
		cmd.Source = &ownsandv1.CreateSandboxCommand_SnapshotId{SnapshotId: snapshotID}
	}
	return cmd
}

func fieldOr(fields []string, i int) string {
	if i < len(fields) {
		return fields[i]
	}
	return ""
}

// collectExec joins the output of an exec stream and returns its ExecExited
// event. A stream that has no exited event (it ended on a failure, on the end
// of the sandbox, on a pause or without any terminal event) and a stream with
// an error frame are errors: a nil *ExecExited would read as exit code 0. A
// second exited event and output after the exited event are errors too: they
// would replace the exit status or supply output that a check expects.
func collectExec(frames []*ownsandv1.DataFrame) (string, *ownsandv1.ExecExited, error) {
	var out strings.Builder
	var exited *ownsandv1.ExecExited
	for _, f := range frames {
		if f.GetError() != nil {
			return out.String(), nil, fmt.Errorf("exec error frame: %v", f.GetError())
		}
		ev := f.GetExecEvent()
		if exited != nil {
			if ev.GetExited() != nil {
				return out.String(), nil, fmt.Errorf("second exited event in the exec stream: %v after %v", ev.GetExited(), exited)
			}
			if ev.GetStdout() != nil || ev.GetStderr() != nil {
				return out.String(), nil, fmt.Errorf("exec output after the exited event: %v", ev)
			}
		}
		out.Write(ev.GetStdout().GetData())
		out.Write(ev.GetStderr().GetData())
		if failed := ev.GetFailed(); failed != nil {
			return out.String(), nil, fmt.Errorf("exec failed: %v", failed)
		}
		if ended := ev.GetSandboxEnded(); ended != nil {
			return out.String(), nil, fmt.Errorf("sandbox ended during the exec: %v", ended)
		}
		if ex := ev.GetExited(); ex != nil {
			exited = ex
		}
	}
	if exited == nil {
		return out.String(), nil, fmt.Errorf("exec stream of %d frames ended without an exited event", len(frames))
	}
	return out.String(), exited, nil
}

// execSucceeded requires an explicit zero exit code on an exec that did not
// time out: a timed-out exec can still report exit code 0, and that is not a
// success.
func execSucceeded(exited *ownsandv1.ExecExited) bool {
	code, ok := exited.GetStatus().(*ownsandv1.ExecExited_ExitCode)
	return ok && code != nil && code.ExitCode == 0 && !exited.GetTimedOut()
}

func hasRestoredMarker(out string, exited *ownsandv1.ExecExited) bool {
	return execSucceeded(exited) && out == "state\n"
}

func hasLargerRootFilesystem(out string, exited *ownsandv1.ExecExited) bool {
	// df reports 1 KiB blocks in the second field.
	blocks, err := strconv.ParseInt(fieldOr(strings.Fields(out), 1), 10, 64)
	return execSucceeded(exited) && err == nil && blocks >= 3<<19
}

// exec runs cmd in the sandbox and returns its output and its exited event,
// which is never nil: a stream without a terminal exited event fails the test.
func (e *env) exec(sandboxID string, cmd ...string) (string, *ownsandv1.ExecExited) {
	e.t.Helper()
	id, _ := uuidv7.NewString()
	salt := make([]byte, 32)
	rand.Read(salt)
	s := &sink{}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	e.d.Handle(ctx, ops.Request{Frame: datapath.MustNewFrame(1, sandboxID, &ownsandv1.ExecRequest{
		OrganizationId: orgID, SandboxId: sandboxID, ExecId: id, Command: cmd, BindingSalt: salt,
	}), SandboxID: sandboxID}, s)
	s.mu.Lock()
	defer s.mu.Unlock()
	out, exited, err := collectExec(s.frames)
	if err != nil {
		e.t.Fatalf("exec %v: %v (output %q)", cmd, err, out)
	}
	return out, exited
}

func TestFirecrackerIntegration(t *testing.T) {
	t.Parallel()
	testFirecrackerIntegration(t, envLifecycleRootfs, false)
}

func TestFirecrackerOutboundDiskSnapshot(t *testing.T) { //nolint:paralleltest // The OUTBOUND runtime owns the test network namespace's tap devices and nftables table.
	if os.Getenv("OWNSAND_FC_TEST_OUTBOUND") != "1" {
		t.Skip("set OWNSAND_FC_TEST_OUTBOUND=1 to test OUTBOUND pauses and cold restores")
	}
	binary, kernel, rootfs := os.Getenv(envBinary), os.Getenv(envKernel), os.Getenv(envLifecycleRootfs)
	if binary == "" || kernel == "" || rootfs == "" {
		t.Skipf("set %s, %s and %s to boot real microVMs", envBinary, envKernel, envLifecycleRootfs)
	}
	ctx := t.Context()
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt, err := fcrt.New(fcrt.Options{Binary: binary, Kernel: kernel, Rootfs: rootfs, VMsDir: st.Path(store.VMsDir),
		Logger: logger, Network: netpolicy.NewManager(logger)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeRuntime(t, rt) })
	m, err := sandboxes.New(ctx, sandboxes.Options{Store: st, Runtime: rt, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	d, err := ops.New(m, st, ops.Options{Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	m.SetExecTracker(d)

	create := func(t *testing.T, snapshotID string) *ownsandv1.SandboxStateEntry {
		t.Helper()
		cmd := createCommand(snapshotID, 256, 1, true)
		cmd.NetworkMode = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
		entry, err := m.Create(t.Context(), cmd)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: entry.GetSandboxId()}); err != nil {
				t.Error(err)
			}
		})
		return entry
	}

	for _, mode := range []string{"explicit pause", "temporary pause"} {
		t.Run(mode, func(t *testing.T) {
			e := &env{t: t, m: m, d: d}
			source := create(t, "").GetSandboxId()
			if _, exited := e.exec(source, "/bin/sh", "-c", "printf before > /root/marker"); !execSucceeded(exited) {
				t.Fatalf("pre-pause write: %v", exited)
			}
			if mode == "explicit pause" {
				if _, err := m.Pause(t.Context(), &ownsandv1.PauseSandboxCommand{SandboxId: source}); err != nil {
					t.Fatal(err)
				}
			}
			snapID, _ := uuidv7.NewString()
			snap, err := m.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SandboxId: source, SnapshotId: snapID})
			if err != nil || snap.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY || snap.GetHasMemoryState() {
				t.Fatalf("disk-only snapshot: %v, %v", snap, err)
			}
			if mode == "explicit pause" {
				if _, err := m.Resume(t.Context(), &ownsandv1.ResumeSandboxCommand{SandboxId: source}); err != nil {
					t.Fatal(err)
				}
			}
			if out, exited := e.exec(source, "/bin/sh", "-c", "printf after > /root/marker && cat /root/marker"); !execSucceeded(exited) || out != "after" {
				t.Fatalf("source write after resume: %q, %v", out, exited)
			}
			restored := create(t, snapID)
			if restored.GetRestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT {
				t.Fatalf("restore path %v", restored.GetRestorePath())
			}
			if out, exited := e.exec(restored.GetSandboxId(), "/bin/cat", "/root/marker"); !execSucceeded(exited) || out != "before" {
				t.Fatalf("cold-restored file: %q, %v", out, exited)
			}
		})
	}
}

func TestFirecrackerLinuxBaseDiskSizing(t *testing.T) {
	t.Parallel()
	testFirecrackerIntegration(t, envDiskSizingRootfs, true)
}

func testFirecrackerIntegration(t *testing.T, rootfsEnv string, diskSizing bool) {
	binary, kernel, rootfs := os.Getenv(envBinary), os.Getenv(envKernel), os.Getenv(rootfsEnv)
	if binary == "" || kernel == "" || rootfs == "" {
		t.Skipf("set %s, %s and %s to boot real microVMs", envBinary, envKernel, rootfsEnv)
	}
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	if os.Getenv("OWNSAND_TEST_VERBOSE") != "" {
		logger = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt, err := fcrt.New(fcrt.Options{Binary: binary, Kernel: kernel, Rootfs: rootfs, VMsDir: st.Path(store.VMsDir), Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	caps := rt.Capabilities(context.Background())
	if len(caps.BaseImages) != 1 {
		t.Fatalf("capabilities %+v", caps.Checks)
	}
	m, err := sandboxes.New(context.Background(), sandboxes.Options{Store: st, Runtime: rt, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	d, err := ops.New(m, st, ops.Options{Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	m.SetExecTracker(d)
	t.Cleanup(func() {
		d.Close()
		m.Close()
		closeRuntime(t, rt)
	})
	e := &env{t: t, m: m, d: d}
	if diskSizing {
		e.checkBaseDiskSizing(rt, rootfs, st.Path(store.VMsDir))
		return
	}

	start := time.Now()
	sb := e.create("", 256, false)
	t.Logf("cold boot took %v", time.Since(start))
	if sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING || sb.GetRestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_BASE_IMAGE {
		t.Fatalf("sandbox %v", sb)
	}
	out, ex := e.exec(sb.GetSandboxId(), "/bin/sh", "-c", "echo hello; uname -s; echo state > /root/marker; df -k / | tail -1")
	if !execSucceeded(ex) || !strings.Contains(out, "hello\nLinux\n") {
		t.Fatalf("exec output %q exited %q", out, ex)
	}
	t.Logf("guest df: %s", strings.TrimSpace(out))
	if _, err := m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: sb.GetSandboxId()}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Resume(context.Background(), &ownsandv1.ResumeSandboxCommand{SandboxId: sb.GetSandboxId()}); err != nil {
		t.Fatal(err)
	}
	if out, ex := e.exec(sb.GetSandboxId(), "/bin/cat", "/root/marker"); !hasRestoredMarker(out, ex) {
		t.Fatalf("after resume %q exited %q", out, ex)
	}
	snapID, _ := uuidv7.NewString()
	snap, err := m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sb.GetSandboxId()})
	if err != nil || !snap.GetHasMemoryState() {
		t.Fatalf("snapshot %v %v", snap, err)
	}
	start = time.Now()
	restored := e.create(snapID, 256, true)
	t.Logf("memory restore took %v", time.Since(start))
	if restored.GetRestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE {
		t.Fatalf("restore path %v", restored.GetRestorePath())
	}
	if out, ex := e.exec(restored.GetSandboxId(), "/bin/cat", "/root/marker"); !hasRestoredMarker(out, ex) {
		t.Fatalf("restored sandbox %q exited %q", out, ex)
	}
	cold := e.create(snapID, 512, true)
	if cold.GetRestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT {
		t.Fatalf("cold restore path %v", cold.GetRestorePath())
	}
	if out, ex := e.exec(cold.GetSandboxId(), "/bin/cat", "/root/marker"); !hasRestoredMarker(out, ex) {
		t.Fatalf("cold-booted sandbox %q exited %q", out, ex)
	}
	// A larger disk never restores the memory state: the sandbox boots the
	// snapshot disk cold and the guest sees the requested capacity.
	grown := e.createSized(snapID, 256, 2, true)
	if grown.GetRestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT {
		t.Fatalf("larger-disk restore path %v", grown.GetRestorePath())
	}
	if out, ex := e.exec(grown.GetSandboxId(), "/bin/cat", "/root/marker"); !hasRestoredMarker(out, ex) {
		t.Fatalf("larger-disk sandbox %q exited %q", out, ex)
	}
	// The root file system of the 2 GiB disk is larger than the 1 GiB snapshot
	// disk could hold.
	if out, ex := e.exec(grown.GetSandboxId(), "/bin/sh", "-c", "df -k / | tail -1"); !hasLargerRootFilesystem(out, ex) {
		t.Fatalf("larger-disk root file system %q exited %q", out, ex)
	}
	// A base-image create with a larger disk grows the image file on the host
	// only; the guest helper grows the root file system online at boot.
	baseGrown := e.createSized("", 256, 2, false)
	if baseGrown.GetRestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_BASE_IMAGE {
		t.Fatalf("larger-disk base-image restore path %v", baseGrown.GetRestorePath())
	}
	if out, ex := e.exec(baseGrown.GetSandboxId(), "/bin/sh", "-c", "df -k / | tail -1"); !hasLargerRootFilesystem(out, ex) {
		t.Fatalf("larger-disk base-image root file system %q exited %q", out, ex)
	}
	for _, id := range []string{sb.GetSandboxId(), restored.GetSandboxId(), cold.GetSandboxId(), grown.GetSandboxId(), baseGrown.GetSandboxId()} {
		if en, err := m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id}); err != nil || en.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
			t.Fatalf("delete %v %v", en, err)
		}
	}
	ids, err := rt.Running(context.Background())
	if err != nil {
		t.Fatalf("Running: %v (ids %v)", err, ids)
	}
	if len(ids) != 0 {
		t.Fatalf("microVMs still run: %v", ids)
	}
}

func (e *env) checkBaseDiskSizing(rt vmruntime.Runtime, rootfs, vmsDir string) {
	e.t.Helper()
	digest := func() [sha256.Size]byte {
		file, err := os.Open(rootfs)
		if err != nil {
			e.t.Fatal(err)
		}
		defer file.Close()
		hash := sha256.New()
		n, err := io.Copy(hash, file)
		if err != nil || n != 2<<30 {
			e.t.Fatalf("read base image: %d bytes, want 2 GiB, error %v", n, err)
		}
		return [sha256.Size]byte(hash.Sum(nil))
	}
	original := digest()
	ctx := e.t.Context()
	cmd := createCommand("", 256, 1, false)
	cmd.Limits.DiskGib = 1
	entry, err := e.m.Create(ctx, cmd)
	var commandErr *sandboxes.CommandError
	if !errors.As(err, &commandErr) || commandErr.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION ||
		entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_FAILED ||
		entry.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		e.t.Fatalf("undersized create: entry %v, error %v", entry, err)
	}
	// The generic create failure has the same code and record, so only the
	// message shows that the agent reports both disk sizes.
	const wantMessage = "the sandbox disk needs at least 2 GiB, not the requested 1 GiB"
	if commandErr.Message != wantMessage {
		e.t.Fatalf("undersized create: message %q, want %q", commandErr.Message, wantMessage)
	}
	if ids, err := rt.Running(ctx); err != nil || len(ids) != 0 {
		e.t.Fatalf("running VMs after undersized create: %v, error %v", ids, err)
	}
	if _, err := os.Stat(filepath.Join(vmsDir, cmd.GetSandboxId())); !errors.Is(err, os.ErrNotExist) {
		e.t.Fatalf("undersized create left a VM directory: %v", err)
	}
	// Tick starts cleanup in the background. Busy reports the pending cleanup
	// until it finishes.
	e.m.Tick(ctx, false)
	cleanupDeadline := time.Now().Add(5 * time.Second)
	for e.m.Busy() && time.Now().Before(cleanupDeadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if e.m.Busy() {
		e.t.Fatal("undersized create left an active sandbox")
	}
	for _, diskGiB := range []int64{2, 3} {
		cmd := createCommand("", 256, diskGiB, false)
		cmd.Limits.DiskGib = diskGiB
		entry, err := e.m.Create(ctx, cmd)
		if err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			e.t.Fatalf("create with %d GiB: entry %v, error %v", diskGiB, entry, err)
		}
		id := cmd.GetSandboxId()
		info, err := os.Stat(filepath.Join(vmsDir, id, "rootfs.ext4"))
		if err != nil || info.Size() != diskGiB<<30 {
			e.t.Fatalf("disk file for %d GiB request: %v, error %v", diskGiB, info, err)
		}
		out, ex := e.exec(id, "/bin/cat", "/sys/block/vda/size")
		want := strconv.FormatInt((diskGiB<<30)/512, 10)
		if !execSucceeded(ex) || strings.TrimSpace(out) != want {
			e.t.Fatalf("guest disk sectors = %q, want %s, exit %v", out, want, ex)
		}
		if entry, err := e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: id}); err != nil ||
			entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
			e.t.Fatalf("delete: entry %v, error %v", entry, err)
		}
	}
	if digest() != original {
		e.t.Fatal("the base image changed")
	}
}
