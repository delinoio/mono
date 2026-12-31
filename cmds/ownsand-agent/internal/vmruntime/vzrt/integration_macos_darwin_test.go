// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo && arm64

package vzrt_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/pprof"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/vzrt"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// envMacOSImage names a macOS base image directory (images/macos of a state
// directory after `ownsand-agent image build`) for the opt-in macOS guest
// integration test. Sign the test binary as for TestVirtualizationIntegration.
// OWNSAND_VZ_TEST_OUTBOUND=1 also runs the OUTBOUND checks.
const envMacOSImage = "OWNSAND_VZ_TEST_MACOS_IMAGE"
const envMacOSFixtureCloseObserver = "OWNSAND_VZ_TEST_FIXTURE_CLOSE_OBSERVER"

type closeObservedRuntime struct {
	vmruntime.Runtime
	path  string
	count int
}

func (r *closeObservedRuntime) Close() error {
	r.count++
	err := r.Runtime.Close()
	var goroutines bytes.Buffer
	if profileErr := pprof.Lookup("goroutine").WriteTo(&goroutines, 2); profileErr != nil {
		err = errors.Join(err, profileErr)
	}
	refreshStopped := !strings.Contains(goroutines.String(), "internal/netpolicy.(*Filter).Run")
	result := strconv.Itoa(r.count) + ":" + strconv.FormatBool(refreshStopped)
	if writeErr := os.WriteFile(r.path, []byte(result), 0o600); writeErr != nil {
		return errors.Join(err, writeErr)
	}
	return err
}

// TestMacOSEnvCapabilityFailureCleanup runs the failure path in a helper
// process because testing.T.Fatal ends the fixture's setup goroutine.
func TestMacOSEnvCapabilityFailureCleanup(t *testing.T) {
	t.Parallel()
	if observer := os.Getenv(envMacOSFixtureCloseObserver); observer != "" {
		newMacOSEnvWithRuntime(t, filepath.Join(t.TempDir(), "missing-image"), func(opts vzrt.Options) (vmruntime.Runtime, error) {
			r, err := vzrt.New(opts)
			if err != nil {
				return nil, err
			}
			return &closeObservedRuntime{Runtime: r, path: observer}, nil
		})
		t.Fatal("newMacOSEnv unexpectedly passed capability validation")
	}

	observer := filepath.Join(t.TempDir(), "runtime-close-count")
	cmd := exec.Command(os.Args[0], "-test.run=^TestMacOSEnvCapabilityFailureCleanup$")
	cmd.Env = append(os.Environ(), envMacOSFixtureCloseObserver+"="+observer)
	output, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(output), "capabilities") {
		t.Fatalf("helper process error = %v, output = %q; want capability validation failure", err, output)
	}
	count, err := os.ReadFile(observer)
	if err != nil {
		t.Fatalf("read runtime close observer: %v (helper output: %q)", err, output)
	}
	if string(count) != "1:true" {
		t.Fatalf("runtime close observer = %q, want one close and a stopped refresh loop", count)
	}
}

func (e *env) createMacOS(snapshotID string, network ownsandv1.NetworkMode, memoryRestore bool) (*ownsandv1.SandboxStateEntry, error) {
	e.t.Helper()
	id, _ := uuidv7.NewString()
	now := time.Now()
	cmd := &ownsandv1.CreateSandboxCommand{
		SandboxId:            id,
		Source:               &ownsandv1.CreateSandboxCommand_BaseImage{BaseImage: ownsandv1.BaseImage_BASE_IMAGE_MACOS},
		Resources:            &ownsandv1.Resources{VcpuCount: e.macOSSizing.vcpus, MemoryMib: e.macOSSizing.memoryMiB, DiskGib: e.macOSSizing.diskGiB},
		NetworkMode:          network,
		GuestOs:              ownsandv1.GuestOs_GUEST_OS_MACOS,
		IdleTtl:              durationpb.New(time.Hour),
		MaxTtl:               durationpb.New(time.Hour),
		CreateTime:           timestamppb.New(now),
		MaxDeadline:          timestamppb.New(now.Add(time.Hour)),
		Limits:               &ownsandv1.DeviceLimits{VcpuCount: macOSFixtureVCPULimit, MemoryMib: macOSFixtureMemoryMiBLimit, DiskGib: macOSFixtureDiskGiBLimit, VcpuOvercommitPercent: 100},
		MemoryRestoreAllowed: memoryRestore,
	}
	if snapshotID != "" {
		cmd.Source = &ownsandv1.CreateSandboxCommand_SnapshotId{SnapshotId: snapshotID}
	}
	return e.m.Create(context.Background(), cmd)
}

func (e *env) mustCreateMacOS(snapshotID string, network ownsandv1.NetworkMode, memoryRestore bool) *ownsandv1.SandboxStateEntry {
	e.t.Helper()
	start := time.Now()
	entry, err := e.createMacOS(snapshotID, network, memoryRestore)
	if err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		e.t.Fatalf("create macOS sandbox: %v %v", entry, err)
	}
	e.t.Logf("macOS sandbox %s ready in %v (%v)", entry.GetSandboxId(), time.Since(start), entry.GetRestorePath())
	return entry
}

func (e *env) waitOutput(sandboxID, want string, timeout time.Duration, cmd ...string) error {
	return waitForOutput(want, timeout, func(ctx context.Context) (string, error) {
		out, _, err := e.execContext(ctx, sandboxID, cmd...)
		return out, err
	})
}

// newMacOSEnv starts a runtime, a sandbox manager and an operation
// dispatcher on the macOS image directory.
func newMacOSEnv(t *testing.T, image string) (*env, vmruntime.Runtime) {
	t.Helper()
	meta, err := images.ReadMetadata(image)
	if err != nil {
		t.Fatalf("read macOS base image metadata: %v", err)
	}
	disk, err := images.MacOSStorage(image)
	if err != nil {
		t.Fatalf("inspect macOS base image storage: %v", err)
	}
	sizing, err := sizeMacOSFixture(disk.Size(), meta.MinimumCPUCount, meta.MinimumMemoryMiB)
	if err != nil {
		t.Fatalf("size macOS lifecycle fixture: %v", err)
	}
	e, r := newMacOSEnvWithRuntime(t, image, vzrt.New)
	e.macOSSizing = sizing
	return e, r
}

func newMacOSEnvWithRuntime(t *testing.T, image string, newRuntime func(vzrt.Options) (vmruntime.Runtime, error)) (*env, vmruntime.Runtime) {
	t.Helper()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	if os.Getenv("OWNSAND_TEST_VERBOSE") != "" {
		logger = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r, err := newRuntime(vzrt.Options{MacOSImage: image, VMsDir: st.Path(store.VMsDir), Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	caps := r.Capabilities(context.Background())
	hasImage := false
	for _, b := range caps.BaseImages {
		hasImage = hasImage || b == ownsandv1.BaseImage_BASE_IMAGE_MACOS
	}
	if !caps.MacOSGuestsSupported || !hasImage || len(caps.MacOSHardwareModels) != 1 {
		t.Fatalf("capabilities %+v %+v", caps, caps.Checks)
	}
	m, err := sandboxes.New(context.Background(), sandboxes.Options{
		Store: st, Runtime: snapshotCheckpointRuntime{Runtime: r}, Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	d, err := ops.New(m, st, ops.Options{Logger: logger})
	if d != nil {
		t.Cleanup(d.Close)
	}
	if err != nil {
		t.Fatal(err)
	}
	m.SetExecTracker(d)
	e := &env{t: t, m: m, d: d, st: st}
	return e, r
}

func cloneMacOSImageFile(src, dst string) error {
	return unix.Clonefile(src, dst, 0)
}

func TestCloneMacOSImageWithAPFS(t *testing.T) {
	t.Parallel()
	var fs unix.Statfs_t
	if err := unix.Statfs(os.TempDir(), &fs); err != nil {
		t.Fatal(err)
	}
	if fsType := unix.ByteSliceToString(fs.Fstypename[:]); fsType != "apfs" {
		t.Skipf("set TMPDIR to an APFS volume (current filesystem: %s)", fsType)
	}
	testCloneMacOSImageKeepsOneGeneration(t, cloneMacOSImageFile)
}

func TestVirtualizationMacOSIntegration(t *testing.T) { //nolint:paralleltest // Not parallel: the source and its cold clone use both macOS guest slots on the host.
	image := os.Getenv(envMacOSImage)
	if image == "" {
		t.Skipf("set %s to a built macOS image directory and sign the test binary", envMacOSImage)
	}
	image, original := cloneMacOSImageWith(t, image, cloneMacOSImageFile)
	e, r := newMacOSEnv(t, image)
	m := e.m
	deleteSandbox := func(id string) {
		t.Helper()
		if en, err := m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id}); err != nil || en.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
			t.Fatalf("delete %v %v", en, err)
		}
	}

	sb := e.mustCreateMacOS("", ownsandv1.NetworkMode_NETWORK_MODE_NONE, false)
	if sb.GetRestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_BASE_IMAGE {
		t.Fatalf("sandbox %v", sb)
	}
	out, ex := e.exec(sb.GetSandboxId(), "/bin/sh", "-c", "sw_vers -productName; uname -sm; id -u; echo state > /var/root/marker")
	if !execSucceeded(ex) || !strings.Contains(out, "macOS\nDarwin arm64\n0\n") {
		t.Fatalf("exec output %q exited %q", out, ex)
	}
	// The guest helper must grow the APFS container beyond the source disk.
	if err := e.waitOutput(sb.GetSandboxId(), "grown", 3*time.Minute, "/bin/sh", "-c",
		"s=$(diskutil info -plist / | plutil -extract APFSContainerSize raw -); [ \"$s\" -gt "+strconv.FormatInt(e.macOSSizing.originalDiskBytes, 10)+" ] && echo grown $s || echo small $s"); err != nil {
		t.Fatalf("APFS container did not grow: %v", err)
	}
	// A NONE sandbox has no virtio network device.
	out, ex = e.exec(sb.GetSandboxId(), "/sbin/ifconfig", "-a")
	if err := checkMacOSNoneInterfaces(out, ex); err != nil {
		t.Fatal(err)
	}
	if err := checkPauseResumeLifecycle(
		func() (*ownsandv1.SandboxStateEntry, error) {
			return m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: sb.GetSandboxId()})
		},
		func() (*ownsandv1.SandboxStateEntry, error) {
			return m.Resume(context.Background(), &ownsandv1.ResumeSandboxCommand{SandboxId: sb.GetSandboxId()})
		},
		func() error {
			out, ex = e.exec(sb.GetSandboxId(), "/bin/cat", "/var/root/marker")
			return checkMacOSMarker("after resume", out, ex)
		},
	); err != nil {
		t.Fatal(err)
	}
	memoryUnavailable := snapshotMemoryUnavailable(t)
	snapID, _ := uuidv7.NewString()
	start := time.Now()
	snap, err := m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sb.GetSandboxId()})
	if err != nil {
		t.Fatalf("snapshot %v %v", snap, err)
	}
	eligiblePath, err := snapshotRestorePath(snap, memoryUnavailable)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("snapshot took %v, memory state %v", time.Since(start), snap.GetHasMemoryState())
	if len(snap.GetMacosHardwareModel()) == 0 {
		t.Fatal("macOS snapshot has no hardware model")
	}
	if memoryUnavailable == "" {
		e.requireCanceledSnapshot(sb.GetSandboxId(), "vm.state", images.MacOSDisk)
	} else {
		t.Logf("skipping memory capture cancellation and corrupt-state fallback: %s", memoryUnavailable)
	}
	e.requireCanceledSnapshot(sb.GetSandboxId(), images.MacOSDisk, images.MacOSAuxStorage)
	if out, ex := e.exec(sb.GetSandboxId(), "/bin/cat", "/var/root/marker"); out != "state\n" || !execSucceeded(ex) {
		t.Fatalf("source did not resume after cancellation: %q %v", out, ex)
	}

	// The source still runs with the snapshot's machine identifier, so a
	// create from the snapshot boots its disk cold with a new identifier.
	cold := e.mustCreateMacOS(snapID, ownsandv1.NetworkMode_NETWORK_MODE_NONE, true)
	if cold.GetRestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT {
		t.Fatalf("restore path while the source runs %v", cold.GetRestorePath())
	}
	out, ex = e.exec(cold.GetSandboxId(), "/bin/cat", "/var/root/marker")
	if err := checkMacOSMarker("after cold boot", out, ex); err != nil {
		t.Fatal(err)
	}
	// Two macOS guests run now; the manager rejects a third.
	if entry, err := e.createMacOS("", ownsandv1.NetworkMode_NETWORK_MODE_NONE, false); !isMacOSGuestLimitError(entry, err) {
		t.Fatalf("third macOS guest create = entry %v, error %v; want RESOURCE_EXHAUSTED %q", entry, err, macOSGuestLimitMessage)
	}
	for _, id := range []string{sb.GetSandboxId(), cold.GetSandboxId()} {
		deleteSandbox(id)
	}
	e.checkSnapshotMemoryRestore(snapID, ownsandv1.GuestOs_GUEST_OS_MACOS, memoryUnavailable)
	// With the source gone, the memory state restores with the snapshot's
	// identifier.
	coldPath := ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT
	checkRestore := func(memoryRestore bool, want ownsandv1.SandboxRestorePath) {
		t.Helper()
		restored := e.mustCreateMacOS(snapID, ownsandv1.NetworkMode_NETWORK_MODE_NONE, memoryRestore)
		if got := restored.GetRestorePath(); got != want {
			t.Fatalf("restore path %v, want %v", got, want)
		}
		if out, ex := e.exec(restored.GetSandboxId(), "/bin/cat", "/var/root/marker"); out != "state\n" || !execSucceeded(ex) {
			t.Fatalf("restored sandbox output %q, exit %v", out, ex)
		}
		deleteSandbox(restored.GetSandboxId())
	}
	t.Log("restore with original base image metadata")
	checkRestore(false, coldPath)
	checkRestore(true, eligiblePath)

	id, _ := uuidv7.NewString()
	spec := vmruntime.Spec{
		SandboxID:   id,
		Dir:         filepath.Join(t.TempDir(), id),
		Resources:   &ownsandv1.Resources{VcpuCount: e.macOSSizing.vcpus, MemoryMib: e.macOSSizing.memoryMiB, DiskGib: e.macOSSizing.diskGiB},
		NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_NONE,
		GuestOS:     ownsandv1.GuestOs_GUEST_OS_MACOS,
		BaseImage:   ownsandv1.BaseImage_BASE_IMAGE_MACOS,
	}
	for _, tc := range []struct {
		name   string
		cpu    int32
		memory int64
	}{
		{name: "CPU", cpu: e.macOSSizing.vcpus + 1, memory: e.macOSSizing.memoryMiB},
		{name: "memory", cpu: e.macOSSizing.vcpus, memory: e.macOSSizing.memoryMiB + 1},
	} {
		meta := original
		meta.MinimumCPUCount, meta.MinimumMemoryMiB = tc.cpu, tc.memory
		if err := images.WriteMetadata(image, meta); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Create(context.Background(), spec); !errors.Is(err, vmruntime.ErrUnsupported) || !strings.Contains(err.Error(), "macOS guests need at least") {
			t.Fatalf("base image create below %s minimum: %v", tc.name, err)
		}
	}
	t.Log("base image create rejected below each recorded minimum")

	replacement := original
	replacement.MinimumCPUCount, replacement.MinimumMemoryMiB = e.macOSSizing.vcpus+1, e.macOSSizing.memoryMiB+1
	if err := images.WriteMetadata(image, replacement); err != nil {
		t.Fatal(err)
	}
	t.Log("restore with higher base image minimums")
	checkRestore(false, coldPath)
	checkRestore(true, eligiblePath)

	if err := os.Remove(filepath.Join(image, images.MetadataFile)); err != nil {
		t.Fatal(err)
	}
	t.Log("restore without base image metadata")
	checkRestore(false, coldPath)
	checkRestore(true, eligiblePath)

	invalidSnapshot := t.TempDir()
	if err := os.WriteFile(filepath.Join(invalidSnapshot, images.MacOSHardwareModel), []byte("invalid model"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec.BaseImage = ownsandv1.BaseImage_BASE_IMAGE_UNSPECIFIED
	spec.Snapshot = &vmruntime.SnapshotSource{Dir: invalidSnapshot}
	if _, err := r.Create(context.Background(), spec); !errors.Is(err, vmruntime.ErrUnsupported) || !strings.Contains(err.Error(), "does not support the hardware model") {
		t.Fatalf("snapshot create with unsupported hardware model: %v", err)
	}
	if _, err := os.Stat(spec.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unsupported hardware model reached disk preparation: %v", err)
	}
	t.Log("snapshot hardware model rejected before disk preparation")

	snapshotDir, _, ok := m.SnapshotContent(snapID)
	if !ok {
		t.Fatal("snapshot content missing")
	}
	spec.Snapshot.Dir = snapshotDir
	spec.Resources.VcpuCount = math.MaxInt32
	if _, err := r.Create(context.Background(), spec); err == nil || !strings.Contains(err.Error(), "invalid macOS VM configuration") {
		t.Fatalf("snapshot create with invalid native configuration: %v", err)
	}
	t.Log("invalid snapshot VM configuration rejected by Virtualization.framework")

	if memoryUnavailable == "" {
		t.Log("restore after invalidating memory state")
		e.invalidateMemoryState(snapID)
		checkRestore(true, coldPath)
	}

	if ids, _ := r.Running(context.Background()); len(ids) != 0 {
		t.Fatalf("VMs still run: %v", ids)
	}
}

// TestVirtualizationMacOSOutbound checks that an OUTBOUND macOS guest
// reaches the internet through the agent's network stack and cannot reach
// the host LAN, the link-local range or a private network.
func TestVirtualizationMacOSOutbound(t *testing.T) {
	t.Parallel()
	image := os.Getenv(envMacOSImage)
	if image == "" || !outboundEnabled() {
		t.Skipf("set %s and %s=1 and sign the test binary", envMacOSImage, envOutbound)
	}
	e, _ := newMacOSEnv(t, image)
	ob := e.mustCreateMacOS("", ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND, false)
	// The guest configures its interface with DHCP from the agent's stack.
	if err := e.waitOutput(ob.GetSandboxId(), "INTERNET_OK", 2*time.Minute, "/bin/sh", "-c",
		"/usr/bin/curl -s -m 10 -o /dev/null http://example.com/ && echo INTERNET_OK"); err != nil {
		t.Errorf("OUTBOUND macOS sandbox cannot reach the internet: %v", err)
		diag, _ := e.exec(ob.GetSandboxId(), "/bin/sh", "-c",
			"/sbin/ifconfig -a; /usr/sbin/networksetup -listallhardwareports; /usr/sbin/ipconfig getpacket en0; /usr/sbin/scutil --dns | head -20; /usr/bin/curl -sS -m 10 -o /dev/null http://example.com/ 2>&1; /usr/bin/curl -sS -m 10 -o /dev/null http://93.184.215.14/ 2>&1")
		t.Fatalf("OUTBOUND macOS network diagnostics:\n%s", diag)
	}
	lan := hostLANAddress()
	port := startHostServer(t, lan, "127.0.0.1")
	for _, target := range []string{lan, "169.254.169.254", "10.0.0.1"} {
		if target == "" {
			continue
		}
		out, _ := e.exec(ob.GetSandboxId(), "/bin/sh", "-c", "/usr/bin/curl -s -m 3 -o /dev/null http://"+target+"/ && echo REACHED || echo BLOCKED")
		if !strings.Contains(out, "BLOCKED") {
			t.Fatalf("OUTBOUND macOS sandbox reached %s: %q", target, out)
		}
	}
	// The host server answers on the host's own addresses: the guest must
	// not reach it there (127.0.0.1 in the guest is the guest itself).
	if lan != "" {
		out, _ := e.exec(ob.GetSandboxId(), "/bin/sh", "-c", "/usr/bin/curl -s -m 3 http://"+lan+":"+port+"/")
		if strings.Contains(out, hostServerMarker) {
			t.Fatalf("OUTBOUND macOS sandbox reached the host server at %s:%s: %q", lan, port, out)
		}
	}
	if en, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: ob.GetSandboxId()}); err != nil || en.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		t.Fatalf("delete %v %v", en, err)
	}
}
