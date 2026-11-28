// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestCheckWindowsResources(t *testing.T) {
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
		copyFile: copyFile,
		growVHDX: func(_ string, size int64) (int64, error) { return size, nil },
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

func TestWindowsBaseImageGeneration(t *testing.T) {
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

func TestWindowsBaseImageGenerationRecoveryAndCopyFailure(t *testing.T) {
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

func TestWindowsBaseImageGenerationCancellationAndSnapshot(t *testing.T) {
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

func TestWindowsCreateClock(t *testing.T) {
	clockFailure := errors.New("clock RPC failed")
	for _, tc := range []struct {
		name          string
		snapshot      bool
		cancelParent  bool
		parentTimeout time.Duration
		waitForClock  bool
		clockErr      error
		wantErr       error
		wantWarning   bool
		keepVM        bool
	}{
		{name: "cancel during RPC", cancelParent: true, waitForClock: true, wantErr: context.Canceled, wantWarning: true},
		{name: "cancel as RPC succeeds", snapshot: true, cancelParent: true, wantErr: context.Canceled},
		{name: "parent deadline", snapshot: true, parentTimeout: time.Second, waitForClock: true, wantErr: context.DeadlineExceeded, wantWarning: true},
		{name: "unconfirmed stop", cancelParent: true, wantErr: context.Canceled, keepVM: true},
		{name: "RPC deadline", waitForClock: true, wantWarning: true},
		{name: "RPC failure", snapshot: true, clockErr: clockFailure, wantWarning: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, spec, ops, _ := windowsGenerationFixture(t)
				spec.NetworkMode = ownsandv1.NetworkMode_NETWORK_MODE_NONE
				wantPath := ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_BASE_IMAGE
				if tc.snapshot {
					spec.Snapshot = &vmruntime.SnapshotSource{Dir: filepath.Join(r.opts.VMsDir, "snapshot")}
					writeWindowsGeneration(t, spec.Snapshot.Dir, snapWindowsDisk, "source", 1, 2048)
					wantPath = ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT
				} else {
					writeWindowsGeneration(t, r.opts.WindowsImage, images.WindowsDisk, "source", 1, 2048)
				}

				var logs bytes.Buffer
				r.logger = slog.New(slog.NewTextHandler(&logs, nil))
				terminate := exitsOnTerminate
				if tc.keepVM {
					shortStopTimeout(t)
					terminate = neverExits
				}
				sys := fakeSystem(terminate)
				defer sys.close()
				ops.createSystem = func(string, any) (*system, error) { return sys, nil }
				ops.bootGuest = func(context.Context, *vm, *system, time.Duration) (time.Time, time.Time, error) {
					return time.Now(), time.Now(), nil
				}

				parent := t.Context()
				if tc.parentTimeout != 0 {
					var stopTimer context.CancelFunc
					parent, stopTimer = context.WithTimeout(parent, tc.parentTimeout)
					defer stopTimer()
				}
				ctx, cancel := context.WithCancel(parent)
				defer cancel()
				calls := 0
				ops.setClock = func(_ *guestclient.Client, clockCtx context.Context, _ time.Time) error {
					calls++
					if err := ctx.Err(); err != nil {
						t.Fatalf("parent ended before clock RPC: %v", err)
					}
					if tc.cancelParent {
						cancel()
					}
					if tc.waitForClock {
						<-clockCtx.Done()
						return clockCtx.Err()
					}
					return tc.clockErr
				}

				got, err := r.createVM(ctx, spec, ops)
				if calls != 1 || !errors.Is(err, tc.wantErr) || !errors.Is(ctx.Err(), tc.wantErr) {
					t.Fatalf("clock calls = %d, create error = %v, parent error = %v, want one call and errors matching %v", calls, err, ctx.Err(), tc.wantErr)
				}
				if logged := strings.Contains(logs.String(), `level=WARN msg="set the guest clock failed"`); logged != tc.wantWarning {
					t.Fatalf("clock warning = %t, want %t", logged, tc.wantWarning)
				}
				wantStarted := tc.wantErr == nil
				if logged := strings.Contains(logs.String(), `msg="VM started"`); logged != wantStarted {
					t.Fatalf("VM started log = %t, want %t", logged, wantStarted)
				}
				if wantStarted {
					if got == nil || got.RestorePath() != wantPath {
						t.Fatalf("create = %v, want a VM with restore path %v", got, wantPath)
					}
				} else if got != nil {
					t.Fatalf("create = %v, want no VM", got)
				}

				if tc.keepVM {
					if r.vms[spec.SandboxID] == nil {
						t.Fatal("unconfirmed stop dropped the VM registration")
					}
					if _, err := os.Stat(filepath.Join(spec.Dir, windowsDiskFile)); err != nil {
						t.Fatalf("unconfirmed stop did not keep the VM disk: %v", err)
					}
				}
				if wantStarted || tc.keepVM {
					if err := r.Delete(t.Context(), spec.SandboxID); err != nil {
						t.Fatalf("delete the VM: %v", err)
					}
				}
				if _, err := os.Stat(spec.Dir); !errors.Is(err, os.ErrNotExist) || r.vms[spec.SandboxID] != nil {
					t.Fatalf("VM registration or directory remains after confirmed stop: %v", err)
				}
			})
		})
	}
}
