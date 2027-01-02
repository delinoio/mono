// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/hcsrt"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// envWindowsImage names a Windows image directory (disk.vhdx and
// image.json, as `ownsand-agent image build --iso` writes to
// images/windows) for the opt-in Windows guest integration test:
//
//	go test -c -o hcsrt.test.exe ./cmds/ownsand-agent/internal/vmruntime/hcsrt
//	$env:OWNSAND_HV_TEST_WINDOWS_IMAGE = "<state>\images\windows"
//	.\hcsrt.test.exe -test.v -test.run TestHyperVWindowsIntegration -test.timeout 60m
//
// OWNSAND_HV_TEST_STATE_DIR is the parent directory of the fixture state and
// the console logs, as for the Linux test.
const envWindowsImage = "OWNSAND_HV_TEST_WINDOWS_IMAGE"

// newWindowsFixture opens the state, scoped runtime and manager of the
// Windows guest fixture. newRuntime replaces hcsrt.New in tests; the fixture
// passes nil.
func newWindowsFixture(t *testing.T, imageDir string, newRuntime func(hcsrt.Options) (vmruntime.Runtime, error)) *fixtureSetup {
	t.Helper()
	return newFixtureSetup(t, fixtureSetupOptions{
		Logger:     fixtureLogger(),
		Runtime:    hcsrt.Options{WindowsImage: imageDir},
		NewRuntime: newRuntime,
	})
}

// windowsCommand builds a create command whose disk request is diskGiB. The
// positive creates use the request that windowsFixtureDiskFor derives from the
// configured image, which is larger than the image so the test sees the disk
// growth.
func windowsCommand(sandboxID, snapshotID string, vcpus int32, memMiB, diskGiB int64, network ownsandv1.NetworkMode) *ownsandv1.CreateSandboxCommand {
	now := time.Now()
	cmd := &ownsandv1.CreateSandboxCommand{
		SandboxId:            sandboxID,
		Source:               &ownsandv1.CreateSandboxCommand_BaseImage{BaseImage: ownsandv1.BaseImage_BASE_IMAGE_WINDOWS},
		Resources:            &ownsandv1.Resources{VcpuCount: vcpus, MemoryMib: memMiB, DiskGib: diskGiB},
		NetworkMode:          network,
		GuestOs:              ownsandv1.GuestOs_GUEST_OS_WINDOWS,
		IdleTtl:              durationpb.New(time.Hour),
		MaxTtl:               durationpb.New(time.Hour),
		CreateTime:           timestamppb.New(now),
		MaxDeadline:          timestamppb.New(now.Add(time.Hour)),
		Limits:               &ownsandv1.DeviceLimits{VcpuCount: 8, MemoryMib: 16384, DiskGib: 200, VcpuOvercommitPercent: 100},
		MemoryRestoreAllowed: true,
	}
	if snapshotID != "" {
		cmd.Source = &ownsandv1.CreateSandboxCommand_SnapshotId{SnapshotId: snapshotID}
	}
	return cmd
}

func TestHyperVWindowsIntegration(t *testing.T) {
	t.Parallel()
	imageDir := os.Getenv(envWindowsImage)
	if imageDir == "" {
		t.Skipf("set %s and run the test binary elevated to boot real Windows VMs", envWindowsImage)
	}
	meta, err := images.ReadMetadata(imageDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("image %s, %d bytes, minimum %d vCPUs %d MiB", meta.Source, meta.DiskBytes, meta.MinimumCPUCount, meta.MinimumMemoryMiB)
	// Derive the positive disk request from the configured image before the
	// runtime initializes, so an unusable image size fails the setup with a
	// size-specific diagnostic.
	disk, err := windowsFixtureDiskFor(meta.DiskBytes)
	if err != nil {
		t.Fatalf("image %s: %v", imageDir, err)
	}
	diskGiB := disk.RequestGiB
	t.Logf("positive creates request %d GiB; C: must reach %d GiB", diskGiB, disk.PartitionThresholdGiB)
	setup := newWindowsFixture(t, imageDir, nil)
	logger, st, vmsDir, rt, m := setup.Logger, setup.Store, setup.VMsDir, setup.Runtime, setup.Manager
	imageMetadata, err := os.ReadFile(filepath.Join(imageDir, images.MetadataFile))
	if err != nil {
		t.Fatal(err)
	}
	checkImageMetadata := func(sandboxID string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(vmsDir, sandboxID, images.MetadataFile))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(data, imageMetadata) {
			t.Fatalf("sandbox %s metadata differs from the source image", sandboxID)
		}
	}
	caps := rt.Capabilities(context.Background())
	windowsCheck := false
	for _, c := range caps.Checks {
		t.Logf("check %s passed=%v: %s", c.GetCheckId(), c.GetPassed(), c.GetDetail())
		if c.GetCheckId() == "windows-base-image" && c.GetPassed() {
			windowsCheck = true
		}
	}
	if !windowsCheck || len(caps.BaseImages) != 1 || caps.BaseImages[0] != ownsandv1.BaseImage_BASE_IMAGE_WINDOWS {
		t.Fatalf("capabilities %v %v", caps.BaseImages, caps.Checks)
	}
	d, err := ops.New(m, st, ops.Options{Logger: logger})
	// A persistence failure can return both a dispatcher and an error.
	if d != nil {
		t.Cleanup(d.Close)
	}
	if err != nil {
		t.Fatal(err)
	}
	m.SetExecTracker(d)
	e := &env{t: t, m: m, d: d}
	vcpus, mem := max(meta.MinimumCPUCount, 2), max(meta.MinimumMemoryMiB, 4096)
	create := func(snapshotID string, network ownsandv1.NetworkMode) (*ownsandv1.SandboxStateEntry, error) {
		id, _ := uuidv7.NewString()
		return m.Create(context.Background(), windowsCommand(id, snapshotID, vcpus, mem, diskGiB, network))
	}

	// OUTBOUND Windows sandboxes and resources below the image minimums are
	// rejected before any VM starts.
	outbound := &ownsandv1.Resources{VcpuCount: vcpus, MemoryMib: mem, DiskGib: diskGiB}
	if err := checkOutboundWindowsCreate(context.Background(), rt, vmsDir, outbound); err != nil {
		t.Fatalf("OUTBOUND Windows create: %v", err)
	}
	id, _ := uuidv7.NewString()
	if _, err := m.Create(context.Background(), windowsCommand(id, "", vcpus, meta.MinimumMemoryMiB-2, diskGiB, ownsandv1.NetworkMode_NETWORK_MODE_NONE)); err == nil {
		t.Fatal("a create below the memory minimum succeeded")
	}
	// A disk request below the virtual size of the image fails as a failed
	// precondition before any VM starts, and its VM directory is removed.
	// Only the typed FAILED_PRECONDITION error and the CREATE_FAILED record
	// count: another create failure must not pass for the rejection.
	vmDirsBefore, err := os.ReadDir(vmsDir)
	if err != nil {
		t.Fatalf("list VM directories before the undersized create: %v", err)
	}
	id, _ = uuidv7.NewString()
	small := windowsCommand(id, "", vcpus, mem, diskGiB, ownsandv1.NetworkMode_NETWORK_MODE_NONE)
	small.Resources.DiskGib = 1
	sb, err := m.Create(context.Background(), small)
	if err := checkUndersizedDiskRejection(sb, err, small.Resources.DiskGib, 0); err != nil {
		t.Fatalf("a create below the image disk size: entry %v: %v", sb, err)
	}
	// The directory of the failed sandbox itself must be gone; a count alone
	// could hide a leftover that another entry offsets.
	if err := checkVMDirAbsent(vmsDir, id); err != nil {
		t.Fatalf("the failed create left a VM directory: %v", err)
	}
	vmDirsAfter, err := os.ReadDir(vmsDir)
	if err != nil {
		t.Fatalf("list VM directories after the undersized create: %v", err)
	}
	if len(vmDirsAfter) != len(vmDirsBefore) {
		t.Fatalf("the failed create left a VM directory: %d entries before, %d after", len(vmDirsBefore), len(vmDirsAfter))
	}

	start := time.Now()
	sb, err = create("", ownsandv1.NetworkMode_NETWORK_MODE_NONE)
	if err != nil || sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("create %v %v", sb, err)
	}
	t.Logf("cold boot took %v", time.Since(start))
	if sb.GetRestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_BASE_IMAGE {
		t.Fatalf("sandbox %v", sb)
	}
	checkDiskSize := func(sandboxID string) {
		t.Helper()
		out, ex := e.exec(sandboxID, "powershell.exe", "-NoProfile", "-Command", "(Get-Disk -Number (Get-Partition -DriveLetter C).DiskNumber).Size")
		size, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
		if !execSucceeded(ex) || err != nil || size != diskGiB<<30 {
			t.Fatalf("sandbox %s disk bytes = %q, terminal event %v, want %d", sandboxID, out, ex, diskGiB<<30)
		}
	}
	checkDiskSize(sb.GetSandboxId())
	checkImageMetadata(sb.GetSandboxId())
	worker := checkSandboxDiskACL(t, filepath.Join(vmsDir, sb.GetSandboxId()), images.WindowsDisk)
	for _, path := range []string{imageDir, filepath.Join(imageDir, images.WindowsDisk), filepath.Join(imageDir, images.MetadataFile)} {
		if aces := vmACEs(t, path); len(aces) != 0 {
			t.Fatalf("base image path %s grants Hyper-V workers access: %+v", path, aces)
		}
	}
	out, ex := e.exec(sb.GetSandboxId(), "cmd.exe", "/c", "echo hello")
	if !execSucceeded(ex) || out != "hello\r\n" {
		t.Fatalf("exec output %q exited %q", out, ex)
	}
	if _, ex := e.exec(sb.GetSandboxId(), "cmd.exe", "/c", "exit 7"); ex.GetExitCode() != 7 {
		t.Fatalf("exit code %v", ex)
	}
	out, ex = e.exec(sb.GetSandboxId(), "cmd.exe", "/c", "ver")
	if !execSucceeded(ex) {
		t.Fatalf("guest version probe: output %q, terminal event %v", out, ex)
	}
	t.Logf("guest: %s", strings.TrimSpace(out))
	// The guest has the display language of the source image, so the account
	// name of Local System is localized. Its SID is the same in every language.
	out, ex = e.exec(sb.GetSandboxId(), "powershell.exe", "-NoProfile", "-Command", "[System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value")
	if !execSucceeded(ex) || strings.TrimSpace(out) != "S-1-5-18" {
		t.Fatalf("guest identity probe: SID %q, terminal event %v, want S-1-5-18", out, ex)
	}
	out, ex = e.exec(sb.GetSandboxId(), "hostname.exe")
	if !execSucceeded(ex) || !strings.EqualFold(strings.TrimSpace(out), "sandbox") {
		t.Fatalf("guest hostname probe: output %q, terminal event %v, want sandbox", out, ex)
	}
	// The answer file with the administrator password is gone, and the
	// guest helper runs as the registered auto-start LocalSystem service.
	if out, ex := e.exec(sb.GetSandboxId(), "cmd.exe", "/c", `if exist C:\Windows\Panther\unattend.xml (echo present) else (echo absent)`); !execSucceeded(ex) || out != "absent\r\n" {
		t.Fatalf("answer file check: output %q, terminal event %v", out, ex)
	}
	if out, ex := e.exec(sb.GetSandboxId(), "sc.exe", "qc", "ownsand-guest"); !execSucceeded(ex) || !strings.Contains(out, "AUTO_START") || !strings.Contains(out, "LocalSystem") {
		t.Fatalf("service configuration query: output %q, terminal event %v", out, ex)
	}
	if out, ex := e.exec(sb.GetSandboxId(), "cmd.exe", "/c", `echo state> C:\marker.txt`); !execSucceeded(ex) {
		t.Fatalf("write marker %q exited %q", out, ex)
	}
	if out, ex := e.exec(sb.GetSandboxId(), "cmd.exe", "/c", `type C:\marker.txt`); !execSucceeded(ex) || out != "state\r\n" {
		t.Fatalf("initial marker read: output %q, terminal event %v", out, ex)
	}
	// The guest file RPCs, not a shell, write and read the second marker. Its
	// bytes cover CRLF, NUL, a UTF-8 sequence and every byte value, so a text
	// translation or truncation in either direction changes the comparison.
	const rpcMarkerPath = `C:\rpc-marker.bin`
	rpcMarker := []byte("state\r\nline\n\x00\xc3\xa9\xe2\x82\xac")
	for i := range 256 {
		rpcMarker = append(rpcMarker, byte(i))
	}
	e.writeFile(sb.GetSandboxId(), rpcMarkerPath, rpcMarker)
	checkRPCMarker := func(sandboxID, when string) {
		t.Helper()
		if got := e.readFile(sandboxID, rpcMarkerPath); !bytes.Equal(got, rpcMarker) {
			t.Fatalf("%s: file RPC marker is %d bytes %q, want %d bytes %q", when, len(got), got, len(rpcMarker), rpcMarker)
		}
	}
	checkRPCMarker(sb.GetSandboxId(), "after the write")
	// The guest helper extends C: to the grown disk at start. The poll, each
	// probe command and the acceptance of an answer share one deadline.
	pollCtx, cancelPoll := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancelPoll()
	poll, err := waitForPartitionSize(pollCtx, disk.PartitionThresholdGiB<<30, 5*time.Second, time.Now, func(ctx context.Context) (string, error) {
		out, ex, err := e.tryExec(ctx, sb.GetSandboxId(), "powershell.exe", "-NoProfile", "-Command", "(Get-Partition -DriveLetter C).Size")
		if err == nil && !execSucceeded(ex) {
			err = fmt.Errorf("probe exited %v", ex)
		}
		return out, err
	})
	if err != nil {
		t.Fatalf("C: did not reach %d GiB on the %d GiB disk: %v", disk.PartitionThresholdGiB, diskGiB, err)
	}
	size := poll.Size
	t.Logf("C: is %d bytes after %v", size, time.Since(start))
	// No network adapter in a NONE sandbox.
	if out, ex := e.exec(sb.GetSandboxId(), "powershell.exe", "-NoProfile", "-Command", "@(Get-NetAdapter).Count"); !execSucceeded(ex) || strings.TrimSpace(out) != "0" {
		t.Fatalf("network adapter count of a NONE Windows sandbox: output %q, terminal event %v, want 0", out, ex)
	}

	start = time.Now()
	if _, err := m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: sb.GetSandboxId()}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Resume(context.Background(), &ownsandv1.ResumeSandboxCommand{SandboxId: sb.GetSandboxId()}); err != nil {
		t.Fatal(err)
	}
	t.Logf("pause and resume took %v", time.Since(start))
	if out, ex := e.exec(sb.GetSandboxId(), "cmd.exe", "/c", `type C:\marker.txt`); !execSucceeded(ex) || out != "state\r\n" {
		t.Fatalf("marker read after resume: output %q, terminal event %v", out, ex)
	}
	checkRPCMarker(sb.GetSandboxId(), "after resume")
	checkWrite := hcsrt.InjectBufferedWrite(t, rt, []string{"cmd.exe", "/c", `echo temporary>C:\late.txt`})
	snapID, _ := uuidv7.NewString()
	start = time.Now()
	snap, err := m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sb.GetSandboxId()})
	if err != nil {
		t.Fatalf("snapshot %v %v", snap, err)
	}
	checkWrite()
	t.Logf("snapshot took %v (memory state: %v, %d bytes)", time.Since(start), snap.GetHasMemoryState(), snap.GetSizeBytes())
	if snap.GetHasMemoryState() {
		t.Fatal("Hyper-V snapshots are disk-only in this version")
	}
	if out, ex := e.exec(sb.GetSandboxId(), "cmd.exe", "/c", `type C:\marker.txt`); !execSucceeded(ex) || out != "state\r\n" {
		t.Fatalf("marker read after snapshot: output %q, terminal event %v", out, ex)
	}
	checkRPCMarker(sb.GetSandboxId(), "after snapshot")
	start = time.Now()
	cold, err := create(snapID, ownsandv1.NetworkMode_NETWORK_MODE_NONE)
	if err != nil {
		t.Fatalf("create from snapshot: %v", err)
	}
	t.Logf("create from snapshot took %v (%v)", time.Since(start), cold.GetRestorePath())
	if cold.GetRestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT {
		t.Fatalf("restore path %v", cold.GetRestorePath())
	}
	checkDiskSize(cold.GetSandboxId())
	checkImageMetadata(cold.GetSandboxId())
	if got := checkSandboxDiskACL(t, filepath.Join(vmsDir, cold.GetSandboxId()), images.WindowsDisk); got == worker {
		t.Fatalf("source and restored disk grant the same worker SID %s", got)
	}
	if out, ex := e.exec(cold.GetSandboxId(), "cmd.exe", "/c", `type C:\marker.txt`); !execSucceeded(ex) || out != "state\r\n" {
		t.Fatalf("marker read in the sandbox from the snapshot: output %q, terminal event %v", out, ex)
	}
	checkRPCMarker(cold.GetSandboxId(), "in the sandbox from the snapshot")
	if got := string(e.readFile(cold.GetSandboxId(), `C:\late.txt`)); got != "temporary\r\n" {
		t.Fatalf("temporary pause marker = %q", got)
	}
	e.checkExplicitSnapshot(rt, sb.GetSandboxId(), true, func(snapshotID string) string {
		restored, err := create(snapshotID, ownsandv1.NetworkMode_NETWORK_MODE_NONE)
		if err != nil {
			t.Fatal(err)
		}
		return restored.GetSandboxId()
	})

	for _, id := range []string{sb.GetSandboxId(), cold.GetSandboxId()} {
		if en, err := m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id}); err != nil || en.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
			t.Fatalf("delete %v %v", en, err)
		}
	}
	// The inventory must succeed: a failed enumeration is not proof that no VM runs.
	ids, err := rt.Running(context.Background())
	if err != nil {
		t.Fatalf("list running VMs: %v", err)
	}
	if len(ids) != 0 {
		t.Fatalf("VMs still run: %v", ids)
	}
}
