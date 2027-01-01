// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"bytes"
	"context"
	"debug/pe"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/ownsand/validate"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

func TestCheckWindowsResources(t *testing.T) {
	t.Parallel()
	m := images.Metadata{GuestOS: ownsandv1.GuestOs_GUEST_OS_WINDOWS, MinimumCPUCount: 2, MinimumMemoryMiB: 2048}
	for _, tc := range []struct {
		vcpu int32
		mem  int64
		ok   bool
	}{{2, 2048, true}, {4, 8192, true}, {1, 4096, false}, {2, 2047, false}} {
		err := checkWindowsResources(&ownsandv1.Resources{VcpuCount: tc.vcpu, MemoryMib: tc.mem}, m)
		if (err == nil) != tc.ok || (err != nil && !errors.Is(err, vmruntime.ErrUnsupported)) {
			t.Errorf("%d vCPUs %d MiB: %v", tc.vcpu, tc.mem, err)
		}
	}
}

func TestWindowsOutboundUnsupported(t *testing.T) {
	t.Parallel()
	r := &Runtime{opts: Options{WindowsImage: t.TempDir()}}
	_, err := r.Create(t.Context(), vmruntime.Spec{
		GuestOS: ownsandv1.GuestOs_GUEST_OS_WINDOWS, NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND,
	})
	if !errors.Is(err, vmruntime.ErrUnsupported) || !strings.Contains(err.Error(), "Windows sandboxes run only with network mode NONE in this version") {
		t.Fatalf("outbound create = %v, want unsupported network mode", err)
	}
}

func writeWindowsGeneration(t *testing.T, dir, diskName, marker string, cpu int32, memory int64) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, diskName), []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := images.WriteMetadata(dir, images.Metadata{
		GuestOS: ownsandv1.GuestOs_GUEST_OS_WINDOWS, Source: marker, MinimumCPUCount: cpu, MinimumMemoryMiB: memory,
	}); err != nil {
		t.Fatal(err)
	}
}

func checkWindowsGeneration(t *testing.T, dir, disk, marker string) {
	t.Helper()
	data, err := os.ReadFile(disk)
	if err != nil || string(data) != marker {
		t.Fatalf("disk marker = %q, %v, want %q", data, err, marker)
	}
	meta, err := images.ReadMetadata(dir)
	if err != nil || meta.Source != marker {
		t.Fatalf("metadata marker = %q, %v, want %q", meta.Source, err, marker)
	}
}

func windowsGenerationFixture(t *testing.T) (*Runtime, vmruntime.Spec, vmCreateOps, error) {
	t.Helper()
	dir := t.TempDir()
	r := &Runtime{
		opts:   Options{WindowsImage: filepath.Join(dir, "windows"), VMsDir: dir},
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		vms:    map[string]*vm{},
	}
	failOpenSystem(t, &hcsError{op: "HcsOpenComputeSystem", hr: hrSystemNotFound})
	spec := vmruntime.Spec{
		SandboxID: "sandbox",
		GuestOS:   ownsandv1.GuestOs_GUEST_OS_WINDOWS,
		Dir:       r.vmDir("sandbox"),
		Resources: &ownsandv1.Resources{VcpuCount: 1, MemoryMib: 2048, DiskGib: 32},
	}
	reachedHCS := errors.New("reached compute system creation")
	ops := vmCreateOps{
		copyFile:    copyFile,
		growVHDX:    func(_ string, size int64) (int64, error) { return size, nil },
		vhdxSubtype: func(string) (uint32, error) { return uint32(vhdProviderSubtypeDynamic), nil },
		grantVM: func(id, path string) error {
			if id != systemID(spec.SandboxID) || path != filepath.Join(spec.Dir, windowsDiskFile) {
				t.Fatalf("grantVM(%q, %q): unexpected compute system ID or disk path", id, path)
			}
			return nil
		},
		createSystem: func(string, any) (*system, error) {
			return nil, reachedHCS
		},
	}
	return r, spec, ops, reachedHCS
}

func TestWindowsBaseImageGeneration(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openSystemFunc.
	r, spec, ops, reachedHCS := windowsGenerationFixture(t)
	base := r.opts.WindowsImage
	writeWindowsGeneration(t, base, images.WindowsDisk, "A", 1, 2048)
	build, err := images.TryLock(base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := build.Release(); err != nil {
			t.Error(err)
		}
	})

	installMustWait := func() {
		ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
		defer cancel()
		if err := images.Install(ctx, base, ownsandv1.GuestOs_GUEST_OS_WINDOWS); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("install during source copy = %v, want deadline exceeded", err)
		}
	}
	var copies int
	ops.copyFile = func(ctx context.Context, src, dst string) error {
		// These calls happen after validation, first before copying the disk
		// and then after the disk is in place and before copying metadata.
		if copies == 0 {
			writeWindowsGeneration(t, images.BuildDir(base), images.WindowsDisk, "B", 2, 4096)
		}
		installMustWait()
		copies++
		return copyFile(ctx, src, dst)
	}
	ops.growVHDX = func(disk string, size int64) (int64, error) {
		checkWindowsGeneration(t, spec.Dir, disk, "A")
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if err := images.Install(ctx, base, ownsandv1.GuestOs_GUEST_OS_WINDOWS); err != nil {
			t.Fatalf("install during local disk growth = %v", err)
		}
		return size, nil
	}
	if _, err := r.createVM(t.Context(), spec, ops); !errors.Is(err, reachedHCS) || copies != 2 {
		t.Fatalf("first create = %v, copied %d files, want both files and compute system creation", err, copies)
	}

	ops.copyFile = copyFile
	ops.growVHDX = func(disk string, size int64) (int64, error) {
		checkWindowsGeneration(t, spec.Dir, disk, "B")
		return size, nil
	}
	for _, limit := range []struct {
		cpu    int32
		memory int64
		want   string
	}{
		{1, 4096, "at least 2 vCPUs"},
		{2, 2048, "at least 4096 MiB"},
	} {
		spec.Resources.VcpuCount, spec.Resources.MemoryMib = limit.cpu, limit.memory
		if _, err := r.createVM(t.Context(), spec, ops); !errors.Is(err, vmruntime.ErrUnsupported) || !strings.Contains(err.Error(), limit.want) {
			t.Fatalf("create below B's minimum = %v, want %q", err, limit.want)
		}
	}
	spec.Resources.VcpuCount, spec.Resources.MemoryMib = 2, 4096
	if _, err := r.createVM(t.Context(), spec, ops); !errors.Is(err, reachedHCS) {
		t.Fatalf("create with B = %v, want compute system creation", err)
	}
}

func TestWindowsBaseImageGenerationRecoveryAndCopyFailure(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openSystemFunc.
	r, spec, ops, reachedHCS := windowsGenerationFixture(t)
	base := r.opts.WindowsImage
	if _, err := r.createVM(t.Context(), spec, ops); !errors.Is(err, vmruntime.ErrUnsupported) || !strings.Contains(err.Error(), "base image is not built") {
		t.Fatalf("missing image create = %v, want unsupported", err)
	}
	writeWindowsGeneration(t, images.OldDir(base), images.WindowsDisk, "A", 1, 2048)
	ops.growVHDX = func(disk string, size int64) (int64, error) {
		checkWindowsGeneration(t, spec.Dir, disk, "A")
		return size, nil
	}
	if _, err := r.createVM(t.Context(), spec, ops); !errors.Is(err, reachedHCS) {
		t.Fatalf("create with recovered backup = %v, want compute system creation", err)
	}

	copyErr := errors.New("injected disk copy failure")
	ops.copyFile = func(_ context.Context, _, dst string) error {
		if err := os.WriteFile(dst, []byte("partial"), 0o600); err != nil {
			t.Fatal(err)
		}
		return copyErr
	}
	if _, err := r.createVM(t.Context(), spec, ops); !errors.Is(err, copyErr) {
		t.Fatalf("create with a source copy failure = %v", err)
	}
	if _, err := os.Stat(spec.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("VM directory after a failed copy: %v", err)
	}
	build, err := images.TryLock(base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := build.Release(); err != nil {
			t.Error(err)
		}
	})
	writeWindowsGeneration(t, images.BuildDir(base), images.WindowsDisk, "B", 2, 4096)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := images.Install(ctx, base, ownsandv1.GuestOs_GUEST_OS_WINDOWS); err != nil {
		t.Fatalf("install after failed copy = %v", err)
	}
}

func TestWindowsBaseImageGenerationCancellationAndSnapshot(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openSystemFunc.
	r, spec, ops, reachedHCS := windowsGenerationFixture(t)
	base := r.opts.WindowsImage
	writeWindowsGeneration(t, base, images.WindowsDisk, "B", 2, 4096)
	// Hold exclusive access on a separate handle, as a publisher would.
	lock, err := os.OpenFile(base+".publication.lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := windows.LockFileEx(windows.Handle(lock.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, new(windows.Overlapped)); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	if _, err := r.createVM(ctx, spec, ops); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("create waiting on publication = %v, want deadline exceeded", err)
	}
	if _, err := os.Stat(spec.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("VM directory after a canceled wait: %v", err)
	}

	spec.Snapshot = &vmruntime.SnapshotSource{Dir: filepath.Join(r.opts.VMsDir, "snapshot")}
	writeWindowsGeneration(t, spec.Snapshot.Dir, snapWindowsDisk, "A", 1, 2048)
	ops.growVHDX = func(disk string, size int64) (int64, error) {
		checkWindowsGeneration(t, spec.Dir, disk, "A")
		return size, nil
	}
	ctx, cancelRestore := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancelRestore()
	spec.Resources.MemoryMib = 2047
	if _, err := r.createVM(ctx, spec, ops); !errors.Is(err, vmruntime.ErrUnsupported) || !strings.Contains(err.Error(), "at least 2048 MiB") {
		t.Fatalf("restore below the snapshot minimum = %v, want unsupported", err)
	}
	spec.Resources.MemoryMib = 2048
	if _, err := r.createVM(ctx, spec, ops); !errors.Is(err, reachedHCS) {
		t.Fatalf("restore while the base image is locked = %v, want compute system creation", err)
	}
}

// TestWindowsDiskAboveVHDXLimit submits a disk above the VHDX limit for a base
// image and a snapshot. The runtime rejects it as unsupported before it
// creates the VM directory, copies a disk, grows a disk or creates a compute
// system, and a request at exactly the limit still reaches the compute system.
func TestWindowsDiskAboveVHDXLimit(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openSystemFunc.
	for _, source := range []string{"base image", "snapshot"} {
		t.Run(source, func(t *testing.T) {
			r, spec, ops, reachedHCS := windowsGenerationFixture(t)
			if source == "snapshot" {
				spec.Snapshot = &vmruntime.SnapshotSource{Dir: filepath.Join(r.opts.VMsDir, "snapshot")}
				writeWindowsGeneration(t, spec.Snapshot.Dir, snapWindowsDisk, "A", 1, 2048)
			} else {
				writeWindowsGeneration(t, r.opts.WindowsImage, images.WindowsDisk, "A", 1, 2048)
			}
			var copies, grows, systems int
			realCopy, realCreate := ops.copyFile, ops.createSystem
			ops.copyFile = func(ctx context.Context, src, dst string) error {
				copies++
				return realCopy(ctx, src, dst)
			}
			ops.growVHDX = func(_ string, size int64) (int64, error) {
				grows++
				return size, nil
			}
			ops.createSystem = func(id string, cfg any) (*system, error) {
				systems++
				return realCreate(id, cfg)
			}
			for _, gib := range []int64{validate.MaxHyperVWindowsDiskGiB + 1, 70000} {
				spec.Resources.DiskGib = gib
				_, err := r.createVM(t.Context(), spec, ops)
				if !errors.Is(err, vmruntime.ErrUnsupported) || !strings.Contains(err.Error(), "VHDX limit") {
					t.Fatalf("create with %d GiB = %v, want unsupported by the VHDX limit", gib, err)
				}
				if copies != 0 || grows != 0 || systems != 0 {
					t.Fatalf("create with %d GiB: %d copies, %d grows, %d compute systems, want none", gib, copies, grows, systems)
				}
				if _, err := os.Stat(spec.Dir); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("VM directory after the rejected create with %d GiB: %v", gib, err)
				}
			}
			spec.Resources.DiskGib = validate.MaxHyperVWindowsDiskGiB
			if _, err := r.createVM(t.Context(), spec, ops); !errors.Is(err, reachedHCS) || copies == 0 || grows != 1 {
				t.Fatalf("create at the limit = %v, %d copies, %d grows, want compute system creation", err, copies, grows)
			}
		})
	}
}

// TestWindowsSnapshotRejectsDifferencingDisk imports a snapshot whose disk is
// not a fixed or dynamic VHDX. The runtime rejects it as unsupported after the
// copy and before it grows the disk, grants VM access or creates a compute
// system, and removes the VM directory. Fixed and dynamic disks still reach the
// compute system.
func TestWindowsSnapshotRejectsDifferencingDisk(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openSystemFunc.
	for _, source := range []string{"base image", "snapshot"} {
		t.Run(source, func(t *testing.T) {
			r, spec, ops, reachedHCS := windowsGenerationFixture(t)
			var logs bytes.Buffer
			r.logger = slog.New(slog.NewTextHandler(&logs, nil))
			if source == "snapshot" {
				spec.Snapshot = &vmruntime.SnapshotSource{Dir: filepath.Join(r.opts.VMsDir, "snapshot")}
				writeWindowsGeneration(t, spec.Snapshot.Dir, snapWindowsDisk, "A", 1, 2048)
			} else {
				writeWindowsGeneration(t, r.opts.WindowsImage, images.WindowsDisk, "A", 1, 2048)
			}
			var checked, grows, grants, systems int
			ops.vhdxSubtype = func(disk string) (uint32, error) {
				checked++
				checkWindowsGeneration(t, spec.Dir, disk, "A")
				return uint32(vhdProviderSubtypeDifferencing), nil
			}
			ops.growVHDX = func(string, int64) (int64, error) {
				grows++
				return 0, errors.New("growVHDX must not run for a rejected disk")
			}
			ops.grantVM = func(string, string) error {
				grants++
				return nil
			}
			ops.createSystem = func(string, any) (*system, error) {
				systems++
				return nil, reachedHCS
			}
			_, err := r.createVM(t.Context(), spec, ops)
			if !errors.Is(err, vmruntime.ErrUnsupported) || !strings.Contains(err.Error(), "provider subtype 4") {
				t.Fatalf("create from a differencing disk = %v, want unsupported with provider subtype 4", err)
			}
			if checked != 1 || grows != 0 || grants != 0 || systems != 0 {
				t.Fatalf("create from a differencing disk: %d type checks, %d grows, %d grants, %d compute systems, want 1, 0, 0, 0",
					checked, grows, grants, systems)
			}
			if _, err := os.Stat(spec.Dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("VM directory after the rejected create: %v", err)
			}
			for _, want := range []string{"Windows disk type rejected", "sandbox_id=sandbox",
				fmt.Sprintf("from_snapshot=%t", source == "snapshot"), "provider_subtype=4"} {
				if !strings.Contains(logs.String(), want) {
					t.Errorf("log %q lacks %q", logs.String(), want)
				}
			}
			if strings.Contains(logs.String(), spec.Dir) {
				t.Errorf("log %q names the VM directory", logs.String())
			}

			for _, subtype := range []vhdProviderSubtype{vhdProviderSubtypeFixed, vhdProviderSubtypeDynamic} {
				ops.vhdxSubtype = func(string) (uint32, error) { return uint32(subtype), nil }
				ops.growVHDX = func(_ string, size int64) (int64, error) { return size, nil }
				if _, err := r.createVM(t.Context(), spec, ops); !errors.Is(err, reachedHCS) {
					t.Fatalf("create from a disk with provider subtype %d = %v, want compute system creation", subtype, err)
				}
			}
		})
	}
}

// TestWindowsDiskTypeCheckError reports a failed type query without growing
// the disk and removes the VM directory.
func TestWindowsDiskTypeCheckError(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openSystemFunc.
	r, spec, ops, _ := windowsGenerationFixture(t)
	spec.Snapshot = &vmruntime.SnapshotSource{Dir: filepath.Join(r.opts.VMsDir, "snapshot")}
	writeWindowsGeneration(t, spec.Snapshot.Dir, snapWindowsDisk, "A", 1, 2048)
	queryErr := errors.New("query failed")
	ops.vhdxSubtype = func(string) (uint32, error) { return 0, queryErr }
	ops.growVHDX = func(string, int64) (int64, error) {
		t.Fatal("growVHDX must not run when the disk type check fails")
		return 0, nil
	}
	_, err := r.createVM(t.Context(), spec, ops)
	if !errors.Is(err, queryErr) || errors.Is(err, vmruntime.ErrUnsupported) || !strings.Contains(err.Error(), "check the Windows disk type") {
		t.Fatalf("create with a failed disk type check = %v, want the query error that names the check", err)
	}
	if _, err := os.Stat(spec.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("VM directory after the failed check: %v", err)
	}
}

func TestSyncGuestClock(t *testing.T) {
	t.Parallel()
	noop := func(context.Context, *vm) {}
	newVM := func() *vm { return &vm{exited: make(chan struct{})} }

	t.Run("live guest keeps the VM", func(t *testing.T) {
		if err := syncGuestClock(t.Context(), newVM(), noop); err != nil {
			t.Fatalf("syncGuestClock = %v, want nil", err)
		}
	})
	t.Run("cancellation during the clock call fails the create", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		err := syncGuestClock(ctx, newVM(), func(context.Context, *vm) { cancel() })
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("syncGuestClock = %v, want context.Canceled", err)
		}
	})
	t.Run("guest exit during the clock call fails the create", func(t *testing.T) {
		v := newVM()
		if err := syncGuestClock(t.Context(), v, func(_ context.Context, v *vm) { v.markExited() }); err == nil {
			t.Fatal("syncGuestClock = nil, want an error after the guest exit")
		}
	})
	t.Run("native exit during the clock call fails the create while the forwarded exit is open", func(t *testing.T) {
		sys := &system{systemExit: newSystemExit("vm-id", nil)}
		v := &vm{exited: make(chan struct{}), sys: sys}
		err := syncGuestClock(t.Context(), v, func(context.Context, *vm) { sys.markExited() })
		if err == nil {
			t.Fatal("syncGuestClock = nil, want an error after the native exit")
		}
		select {
		case <-v.exited:
			t.Fatal("the forwarded exit channel closed; the case must keep it open")
		default:
		}
	})
}

// holdBuildLock simulates an `ownsand-agent image build` whose install is in
// progress: the build lock stays held, so a probe cannot recover the backup.
func holdBuildLock(t *testing.T, dir string) (release func()) {
	t.Helper()
	build, err := images.TryLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	release = func() {
		once.Do(func() {
			if err := build.Release(); err != nil {
				t.Error(err)
			}
		})
	}
	t.Cleanup(release)
	return release
}

func TestWindowsImageCheckDefersWhileInstallHoldsLocks(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "windows")
	r := &Runtime{opts: Options{WindowsImage: dir}}
	// Between the two renames of an install: no canonical directory and the
	// previous complete image in the backup.
	writeWindowsGeneration(t, images.OldDir(dir), images.WindowsDisk, "generation-1", 1, 2048)
	release := holdBuildLock(t, dir)

	got := r.windowsImageCheck(t.Context())
	if got.state != images.ProbeDeferred || !errors.Is(got.cause, images.ErrLocked) {
		t.Fatalf("check during the install = %v, %v; want deferred with ErrLocked", got.state, got.cause)
	}
	if strings.Contains(got.detail, "not built") {
		t.Errorf("a deferred check reports the image as missing: %q", got.detail)
	}
	release()
	got = r.windowsImageCheck(t.Context())
	if got.state != images.ProbePresent || !strings.Contains(got.detail, "generation-1") {
		t.Fatalf("check after the install = %v, %q; want the restored generation", got.state, got.detail)
	}
}

func TestWindowsImageCheckConfirmedFailuresKeepTheirDetail(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, dir string)
		want  string
	}{
		{"missing image", func(*testing.T, string) {}, "is not built"},
		{"missing disk", func(t *testing.T, dir string) {
			writeWindowsGeneration(t, dir, images.WindowsDisk, "x", 1, 2048)
			if err := os.Remove(filepath.Join(dir, images.WindowsDisk)); err != nil {
				t.Fatal(err)
			}
		}, "is not built"},
		{"invalid metadata", func(t *testing.T, dir string) {
			writeWindowsGeneration(t, dir, images.WindowsDisk, "x", 1, 2048)
			if err := os.WriteFile(filepath.Join(dir, images.MetadataFile), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "has no valid " + images.MetadataFile},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "windows")
			tc.setup(t, dir)
			got := (&Runtime{opts: Options{WindowsImage: dir}}).windowsImageCheck(t.Context())
			if got.state != images.ProbeAbsent || !strings.Contains(got.detail, tc.want) {
				t.Errorf("check = %v, %q; want absent with %q", got.state, got.detail, tc.want)
			}
		})
	}
	got := (&Runtime{}).windowsImageCheck(t.Context())
	if got.state != images.ProbeAbsent || !strings.Contains(got.detail, "no Windows image directory is configured") {
		t.Errorf("unconfigured check = %v, %q", got.state, got.detail)
	}
}

func TestWindowsImageCheckCancellationNeverReportsMissingImage(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "windows")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	got := (&Runtime{opts: Options{WindowsImage: dir}}).windowsImageCheck(ctx)
	if got.state != images.ProbeDeferred || !errors.Is(got.cause, context.Canceled) {
		t.Errorf("canceled check = %v, %v; want deferred with context.Canceled", got.state, got.cause)
	}
}

func TestCapabilitiesDefersWindowsImageWithoutDroppingGuestOS(t *testing.T) { //nolint:paralleltest // Not parallel: replaces processElevated.
	stubInventory(t, nil, nil, nil)
	origElevated := processElevated
	processElevated = func() bool { return true }
	t.Cleanup(func() { processElevated = origElevated })
	dir := filepath.Join(t.TempDir(), "windows")
	writeWindowsGeneration(t, images.OldDir(dir), images.WindowsDisk, "generation-1", 1, 2048)
	r := &Runtime{opts: Options{WindowsImage: dir}}
	release := holdBuildLock(t, dir)

	caps := r.Capabilities(t.Context())
	if !slices.Contains(caps.GuestOSes, ownsandv1.GuestOs_GUEST_OS_WINDOWS) {
		t.Errorf("GuestOSes = %v, want Windows", caps.GuestOSes)
	}
	if slices.Contains(caps.BaseImages, ownsandv1.BaseImage_BASE_IMAGE_WINDOWS) {
		t.Errorf("a deferred probe listed BASE_IMAGE_WINDOWS: %v", caps.BaseImages)
	}
	if len(caps.Deferred) != 1 || caps.Deferred[0].BaseImage != ownsandv1.BaseImage_BASE_IMAGE_WINDOWS ||
		caps.Deferred[0].CheckID != checkWindowsImage || !errors.Is(caps.Deferred[0].Cause, images.ErrLocked) {
		t.Errorf("Deferred = %+v, want the Windows image with the lock cause", caps.Deferred)
	}
	release()
	caps = r.Capabilities(t.Context())
	if !slices.Contains(caps.BaseImages, ownsandv1.BaseImage_BASE_IMAGE_WINDOWS) || len(caps.Deferred) != 0 {
		t.Errorf("after the install: BaseImages = %v, Deferred = %+v", caps.BaseImages, caps.Deferred)
	}
}

// TestCapabilitiesDefersWindowsImageWhenHCSCheckFails checks that a failed HCS
// check keeps the deferral marker: without it the agent reads the unsampled
// image as a missing one.
func TestCapabilitiesDefersWindowsImageWhenHCSCheckFails(t *testing.T) { //nolint:paralleltest // Not parallel: replaces processElevated.
	for _, tc := range []struct {
		name     string
		elevated bool
		enumErr  error
	}{
		{name: "not elevated"},
		{name: "enumeration fails", elevated: true, enumErr: errors.New("enumeration broke")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubInventory(t, nil, nil, tc.enumErr)
			withWindowsHostMachine(t, pe.IMAGE_FILE_MACHINE_AMD64, nil)
			origElevated := processElevated
			processElevated = func() bool { return tc.elevated }
			t.Cleanup(func() { processElevated = origElevated })
			dir := filepath.Join(t.TempDir(), "windows")
			writeWindowsGeneration(t, images.OldDir(dir), images.WindowsDisk, "generation-1", 1, 2048)
			r := &Runtime{opts: Options{WindowsImage: dir}}
			holdBuildLock(t, dir)

			caps := r.Capabilities(t.Context())
			if c := capabilityCheck(caps, checkHyperV); c == nil || c.GetPassed() {
				t.Errorf("HCS check = %v, want a failing check", c)
			}
			if len(caps.GuestOSes) != 0 || len(caps.BaseImages) != 0 {
				t.Errorf("GuestOSes %v, BaseImages %v, want none without the HCS", caps.GuestOSes, caps.BaseImages)
			}
			if len(caps.Deferred) != 1 || caps.Deferred[0].BaseImage != ownsandv1.BaseImage_BASE_IMAGE_WINDOWS ||
				caps.Deferred[0].CheckID != checkWindowsImage || !errors.Is(caps.Deferred[0].Cause, images.ErrLocked) {
				t.Errorf("Deferred = %+v, want the Windows image with the lock cause", caps.Deferred)
			}
		})
	}
}

// withWindowsHostMachine replaces the native machine probe that Windows guest
// support is gated on, so a test covers x64 and Arm64 hosts on any host. The
// test process stays amd64, so an Arm64 machine stands for an x64 agent under
// emulation.
func withWindowsHostMachine(t *testing.T, machine uint16, probeErr error) {
	t.Helper()
	orig := windowsHostMachine
	windowsHostMachine = func() (uint16, error) { return machine, probeErr }
	t.Cleanup(func() { windowsHostMachine = orig })
}

// capabilityChecks returns the hypervisor check with id.
func capabilityCheck(caps vmruntime.Capabilities, id string) *ownsandv1.HypervisorCheck {
	for _, c := range caps.Checks {
		if c.GetCheckId() == id {
			return c
		}
	}
	return nil
}

func TestCapabilitiesWindowsGuestDependsOnHostArchitecture(t *testing.T) { //nolint:paralleltest // Not parallel: replaces processElevated.
	stubInventory(t, nil, nil, nil)
	origElevated := processElevated
	processElevated = func() bool { return true }
	t.Cleanup(func() { processElevated = origElevated })
	dir := filepath.Join(t.TempDir(), "windows")
	writeWindowsGeneration(t, dir, images.WindowsDisk, "x64-image", 2, 2048)
	r := &Runtime{opts: Options{WindowsImage: dir}}

	t.Run("amd64 host advertises the Windows guest and image", func(t *testing.T) {
		withWindowsHostMachine(t, pe.IMAGE_FILE_MACHINE_AMD64, nil)
		caps := r.Capabilities(t.Context())
		if !slices.Contains(caps.GuestOSes, ownsandv1.GuestOs_GUEST_OS_WINDOWS) || !slices.Contains(caps.BaseImages, ownsandv1.BaseImage_BASE_IMAGE_WINDOWS) {
			t.Errorf("GuestOSes %v, BaseImages %v, want Windows in both", caps.GuestOSes, caps.BaseImages)
		}
		if c := capabilityCheck(caps, checkWindowsImage); c == nil || !c.GetPassed() {
			t.Errorf("Windows image check = %v, want a passing check", c)
		}
	})
	for _, tc := range []struct {
		name     string
		machine  uint16
		probeErr error
		detail   string
	}{
		{name: "Arm64 host", machine: pe.IMAGE_FILE_MACHINE_ARM64, detail: "arm64"},
		{name: "failed probe", probeErr: errors.New("probe broke"), detail: "probe broke"},
	} {
		t.Run(tc.name+" advertises neither and names the cause", func(t *testing.T) {
			withWindowsHostMachine(t, tc.machine, tc.probeErr)
			caps := r.Capabilities(t.Context())
			if slices.Contains(caps.GuestOSes, ownsandv1.GuestOs_GUEST_OS_WINDOWS) || slices.Contains(caps.BaseImages, ownsandv1.BaseImage_BASE_IMAGE_WINDOWS) {
				t.Errorf("GuestOSes %v, BaseImages %v, want no Windows guest or image", caps.GuestOSes, caps.BaseImages)
			}
			if !slices.Contains(caps.GuestOSes, ownsandv1.GuestOs_GUEST_OS_LINUX) {
				t.Errorf("GuestOSes = %v, want the Linux guest kept", caps.GuestOSes)
			}
			c := capabilityCheck(caps, checkWindowsImage)
			if c == nil || c.GetPassed() || !strings.Contains(c.GetDetail(), tc.detail) {
				t.Errorf("Windows image check = %v, want a failing check that contains %q", c, tc.detail)
			}
			if len(caps.Deferred) != 0 {
				t.Errorf("Deferred = %+v, want none", caps.Deferred)
			}
		})
	}
}

func TestCreateWindowsOnUnsupportedHostStopsBeforeDiskPreparation(t *testing.T) { //nolint:paralleltest // Not parallel: replaces windowsHostMachine.
	probeErr := errors.New("probe broke")
	for _, tc := range []struct {
		name        string
		machine     uint16
		probeErr    error
		rejected    bool
		unsupported bool
	}{
		{name: "Arm64 host", machine: pe.IMAGE_FILE_MACHINE_ARM64, rejected: true, unsupported: true},
		{name: "x86 host", machine: pe.IMAGE_FILE_MACHINE_I386, rejected: true, unsupported: true},
		// A failed probe leaves the host unknown, so it is not ErrUnsupported.
		{name: "failed probe", probeErr: probeErr, rejected: true},
		{name: "amd64 host", machine: pe.IMAGE_FILE_MACHINE_AMD64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withWindowsHostMachine(t, tc.machine, tc.probeErr)
			dir := t.TempDir()
			// No Windows image exists: an x64 host fails later, in disk
			// preparation, with a different error; other hosts stop first.
			r := &Runtime{opts: Options{WindowsImage: filepath.Join(dir, "windows"), VMsDir: filepath.Join(dir, "vms")}}
			_, err := r.Create(t.Context(), vmruntime.Spec{
				SandboxID: "sb", Dir: filepath.Join(dir, "vms", "sb"), GuestOS: ownsandv1.GuestOs_GUEST_OS_WINDOWS,
				NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_NONE,
			})
			if err == nil {
				t.Fatal("Create succeeded without a Windows image")
			}
			rejected := strings.Contains(err.Error(), "x64 (amd64) host") || errors.Is(err, probeErr)
			if rejected != tc.rejected {
				t.Fatalf("Create = %v, want a host rejection: %v", err, tc.rejected)
			}
			if tc.rejected && errors.Is(err, vmruntime.ErrUnsupported) != tc.unsupported {
				t.Errorf("errors.Is(%v, ErrUnsupported) = %v, want %v", err, !tc.unsupported, tc.unsupported)
			}
			if _, statErr := os.Stat(filepath.Join(dir, "vms", "sb")); tc.rejected && !os.IsNotExist(statErr) {
				t.Errorf("the VM directory exists after the rejected create: %v", statErr)
			}
		})
	}
}

func TestHyperVCheckCanceledStartsNoEnumeration(t *testing.T) { //nolint:paralleltest // Not parallel: replaces hcsLoadFunc.
	origLoad, origEnum := hcsLoadFunc, enumerateSystemsFunc
	enumerated := 0
	hcsLoadFunc = func() error { return nil }
	enumerateSystemsFunc = func(context.Context, string) ([]systemProperties, error) {
		enumerated++
		return nil, nil
	}
	t.Cleanup(func() { hcsLoadFunc, enumerateSystemsFunc = origLoad, origEnum })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	passed, detail := hyperVCheck(ctx, func() bool { return true }, Owner)
	if passed || enumerated != 0 || !strings.Contains(detail, "canceled") {
		t.Fatalf("hyperVCheck = %t, %q after %d enumerations, want a canceled failure and none", passed, detail, enumerated)
	}
}

func TestHyperVCheckPassesTheProbeContextToTheEnumeration(t *testing.T) { //nolint:paralleltest // Not parallel: replaces hcsLoadFunc.
	origLoad, origEnum := hcsLoadFunc, enumerateSystemsFunc
	hcsLoadFunc = func() error { return nil }
	t.Cleanup(func() { hcsLoadFunc, enumerateSystemsFunc = origLoad, origEnum })
	type key struct{}
	ctx := context.WithValue(t.Context(), key{}, "probe")
	var got any
	enumerateSystemsFunc = func(ctx context.Context, _ string) ([]systemProperties, error) {
		got = ctx.Value(key{})
		return []systemProperties{}, nil
	}
	if passed, detail := hyperVCheck(ctx, func() bool { return true }, Owner); !passed || got != "probe" {
		t.Fatalf("hyperVCheck = %t, %q, context value %v, want success with the probe context", passed, detail, got)
	}
}

// clockGuestFixture is an in-process HTTP/2 guest that holds its SetClock
// reply. It listens on an in-memory listener, so the test depends on no
// loopback interface, address family or firewall rule.
type clockGuestFixture struct {
	// received gets one value per SetClock request that reached the handler.
	// It is buffered, so the handler never drops the signal when the test is
	// not receiving at that moment.
	received chan struct{}
	// closed gets one value per connection that the server saw close.
	closed chan struct{}
	dial   func(context.Context) (net.Conn, error)
}

// pipeListener hands the server end of each dialed net.Pipe to Accept.
type pipeListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

func newClockGuestFixture(t *testing.T) *clockGuestFixture {
	t.Helper()
	f := &clockGuestFixture{received: make(chan struct{}, 8), closed: make(chan struct{}, 8)}
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	listener := &pipeListener{conns: make(chan net.Conn), done: make(chan struct{})}
	_, handler := ownsandv1connect.NewGuestServiceHandler(holdingClockService{received: f.received, release: release})
	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	server := &http.Server{
		Protocols: &protocols,
		Handler:   handler,
		ConnState: func(_ net.Conn, state http.ConnState) {
			if state == http.StateClosed {
				f.closed <- struct{}{}
			}
		},
	}
	t.Cleanup(func() { _ = server.Close() })
	go func() { _ = server.Serve(listener) }()
	f.dial = func(ctx context.Context) (net.Conn, error) {
		client, peer := net.Pipe()
		select {
		case listener.conns <- peer:
			return client, nil
		case <-ctx.Done():
			_ = client.Close()
			_ = peer.Close()
			return nil, ctx.Err()
		}
	}
	return f
}

func (f *clockGuestFixture) waitReceived(t *testing.T) {
	t.Helper()
	select {
	case <-f.received:
	case <-time.After(10 * time.Second):
		t.Fatal("the guest never received the clock request")
	}
}

func (f *clockGuestFixture) waitClosed(t *testing.T) {
	t.Helper()
	select {
	case <-f.closed:
	case <-time.After(10 * time.Second):
		t.Fatal("the guest did not observe the clock socket close after the call returned")
	}
}

// TestSetGuestClockClosesTheSocketAfterATimeout runs the clock call against an
// in-process HTTP/2 guest that holds its reply, and checks that the dedicated
// socket is closed when the call returns, that the clock-only timeout logs the
// existing warning and lets a live create go on, and that an ended create
// context is reported by syncGuestClock.
func TestSetGuestClockClosesTheSocketAfterATimeout(t *testing.T) {
	t.Parallel()
	t.Run("clock-only timeout keeps the create going", func(t *testing.T) {
		f := newClockGuestFixture(t)
		var logs strings.Builder
		r := &Runtime{logger: slog.New(slog.NewTextHandler(&logs, nil))}
		v := &vm{id: "sb", exited: make(chan struct{})}
		// The parent context is live; only the clock call deadline expires.
		if err := syncGuestClock(t.Context(), v, func(ctx context.Context, v *vm) {
			r.setGuestClockWithin(ctx, v.id, f.dial, time.Second)
		}); err != nil {
			t.Fatalf("syncGuestClock after a clock-only timeout = %v, want nil", err)
		}
		f.waitReceived(t)
		f.waitClosed(t)
		if !strings.Contains(logs.String(), "set the guest clock failed") {
			t.Errorf("log = %q, want the existing clock warning", logs.String())
		}
	})
	t.Run("ended create context", func(t *testing.T) {
		f := newClockGuestFixture(t)
		r := &Runtime{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
		v := &vm{id: "sb", exited: make(chan struct{})}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			done <- syncGuestClock(ctx, v, func(ctx context.Context, v *vm) {
				r.setGuestClockWithin(ctx, v.id, f.dial, clockTimeout)
			})
		}()
		// Cancel only after the request reached the guest, so the socket
		// still carries the in-flight stream when the call ends.
		f.waitReceived(t)
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("syncGuestClock = %v, want context.Canceled", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("syncGuestClock did not return after the create context ended")
		}
		f.waitClosed(t)
	})
}

type holdingClockService struct {
	ownsandv1connect.UnimplementedGuestServiceHandler
	received chan struct{}
	release  chan struct{}
}

// SetClock never answers by itself. It holds the request until the test
// releases it (at cleanup) or the request context ends, and then fails: a
// success reply could race the client deadline, because the server context
// ends at the same moment as the client's own timeout, and a success that wins
// would make the clock call succeed and log no warning.
func (s holdingClockService) SetClock(ctx context.Context, _ *connect.Request[ownsandv1.SetClockRequest]) (*connect.Response[ownsandv1.SetClockResponse], error) {
	// received is buffered: the signal must never be dropped.
	s.received <- struct{}{}
	select {
	case <-s.release:
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("the held clock request was released"))
	case <-ctx.Done():
		return nil, connect.NewError(connect.CodeCanceled, ctx.Err())
	}
}
