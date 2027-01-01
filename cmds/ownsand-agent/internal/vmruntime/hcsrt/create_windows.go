// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/Microsoft/go-winio/pkg/guid"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmacl"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Create boots a VM for the sandbox.
func (r *Runtime) Create(ctx context.Context, spec vmruntime.Spec) (vmruntime.VM, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch spec.GuestOS {
	case ownsandv1.GuestOs_GUEST_OS_LINUX:
		if !fileExists(r.opts.Kernel) {
			return nil, fmt.Errorf("%w: the Linux kernel is missing", vmruntime.ErrUnsupported)
		}
		if err := checkFixedVHDDiskGiB(spec.Resources.GetDiskGib()); err != nil {
			return nil, fmt.Errorf("%w: %v", vmruntime.ErrUnsupported, err)
		}
		if spec.Snapshot == nil {
			check := vmruntime.CheckLinuxBaseDiskSize
			if r.checkLinuxBaseDiskFn != nil {
				check = r.checkLinuxBaseDiskFn
			}
			if err := check(r.opts.Rootfs, spec.Resources.GetDiskGib()); err != nil {
				return nil, err
			}
		}
	case ownsandv1.GuestOs_GUEST_OS_WINDOWS:
		if err := checkWindowsGuestHost(); err != nil {
			return nil, err
		}
		if err := checkVHDXDiskGiB(spec.Resources.GetDiskGib()); err != nil {
			return nil, fmt.Errorf("%w: %v", vmruntime.ErrUnsupported, err)
		}
		if spec.NetworkMode == ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND {
			return nil, fmt.Errorf("%w: Windows sandboxes run only with network mode NONE in this version", vmruntime.ErrUnsupported)
		}
	default:
		return nil, fmt.Errorf("%w: Hyper-V runs Linux and Windows guests, not %v", vmruntime.ErrUnsupported, spec.GuestOS)
	}
	if err := hcsLoad(); err != nil {
		return nil, fmt.Errorf("%w: the Host Compute Service is not available: %v", vmruntime.ErrUnsupported, err)
	}
	return r.createVM(ctx, spec, vmCreateOps{
		copyFile:     copyFile,
		makeFixedVHD: makeFixedVHD,
		growVHDX:     growVHDX,
		vhdxSubtype:  vhdxProviderSubtype,
		grantVM:      grantVM,
		createSystem: createSystem,
	})
}

// vmCreateOps lets tests control disk preparation and detect attempts to
// create a compute system without booting a VM.
type vmCreateOps struct {
	copyFile     func(context.Context, string, string) error
	makeFixedVHD func(string, int64, bool) (int64, error)
	growVHDX     func(string, int64) (int64, error)
	// vhdxSubtype returns the provider subtype of a virtual disk without
	// opening its parents. Only the Windows path uses it.
	vhdxSubtype  func(string) (uint32, error)
	grantVM      func(string, string) error
	createSystem func(string, any) (*system, error)
	// startFn and propertiesFn replace the native start and the property
	// query of the system in tests, so they need no Hyper-V VM. They are nil
	// in production.
	startFn      func(sys *system, timeout time.Duration) error
	propertiesFn func(*system) (systemProperties, error)
}

func (o vmCreateOps) start(sys *system, timeout time.Duration) error {
	if o.startFn != nil {
		return o.startFn(sys, timeout)
	}
	return sys.start(timeout)
}

func (o vmCreateOps) properties(sys *system) (systemProperties, error) {
	if o.propertiesFn != nil {
		return o.propertiesFn(sys)
	}
	return sys.properties(time.Time{})
}

// newVM returns the VM of spec without a compute system.
func newVM(spec vmruntime.Spec) *vm {
	return &vm{id: spec.SandboxID, dir: spec.Dir, guestOS: spec.GuestOS, network: spec.NetworkMode,
		vcpus:     spec.Resources.GetVcpuCount(),
		memoryMiB: vmruntime.EffectiveMemoryMiB(config.RuntimeKindHyperV, spec.Resources.GetMemoryMib()),
		exited:    make(chan struct{}), stopping: make(chan struct{})}
}

func (r *Runtime) createVM(ctx context.Context, spec vmruntime.Spec, ops vmCreateOps) (vmruntime.VM, error) {
	// Close and Delete cancel ctx and wait for this create to return, so the
	// native handle and the registration of an admitted create never outlive
	// the sweep of Close.
	ctx, release, err := r.creates.Admit(ctx, spec.SandboxID, errRuntimeClosed)
	if err != nil {
		return nil, err
	}
	defer release()
	windowsGuest := spec.GuestOS == ownsandv1.GuestOs_GUEST_OS_WINDOWS
	start := time.Now()
	v := newVM(spec)
	// cleanup releases everything of a failed create. When the stop of the VM
	// is not confirmed, the VM may still run and hold its disk, so cleanup
	// keeps the registration and the VM directory and only logs: Running,
	// Close and the sandbox manager's retry of the failed create stop the VM
	// again through Delete.
	cleanupErr := func() error {
		if err := r.stopVM(v); err != nil {
			r.logger.Error("failed create keeps the VM registration and directory because the stop is not confirmed", "sandbox_id", v.id, "error", err)
			return err
		}
		r.mu.Lock()
		if r.vms[spec.SandboxID] == v {
			delete(r.vms, spec.SandboxID)
		}
		r.mu.Unlock()
		if err := removeVMFiles(spec.Dir); err != nil {
			r.logger.Warn("remove VM directory failed", "sandbox_id", v.id, "error", err)
		}
		return nil
	}
	cleanup := func() { _ = cleanupErr() }
	dirReady := false
	prepareDir := func() error {
		if err := r.resetVMDir(spec.SandboxID, spec.Dir); err != nil {
			return err
		}
		dirReady = true
		return vmacl.RemoveWorkers(spec.Dir)
	}
	var (
		vs   vmSpec
		size int64
	)
	if windowsGuest {
		vs, size, err = r.prepareWindowsDisk(ctx, spec, ops, prepareDir)
	} else if err = r.checkLinuxSnapshotDisk(spec); err == nil {
		// Nothing exists yet for the sandbox when the check rejects the
		// request, so the failed create leaves no directory, VM or disk copy.
		if err = prepareDir(); err == nil {
			vs, size, err = r.prepareLinuxDisk(ctx, spec, ops)
		}
	}
	if err != nil {
		if dirReady {
			cleanup()
		}
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		cleanup()
		return nil, err
	}
	if err := ops.grantVM(systemID(v.id), vs.Disk); err != nil {
		cleanup()
		return nil, err
	}
	vs.VCPUs, vs.MemoryMiB = spec.Resources.GetVcpuCount(), spec.Resources.GetMemoryMib()
	diskReady := time.Now()
	launch := vmLaunch{startTimeout: hcsOperationTimeout, readyTimeout: readyTimeout}
	if windowsGuest {
		// The guest has no time synchronization with the host and its RTC
		// need not hold UTC, so the clock is set at every boot.
		launch.readyTimeout, launch.setClock = windowsReadyTimeout, true
	}
	booted, ready, err := r.launchVM(ctx, v, vs, ops, launch, cleanupErr)
	if err != nil {
		return nil, err
	}
	if spec.Snapshot != nil {
		v.restore = ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT
	} else {
		v.restore = ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_BASE_IMAGE
	}
	r.logger.Info("VM started", "sandbox_id", v.id, "guest_os", v.guestOS.String(), "restore_path", v.restore.String(),
		"runtime_id", v.runtimeID.String(), "disk_bytes", size,
		"disk_ms", diskReady.Sub(start).Milliseconds(), "create_ms", booted.Sub(diskReady).Milliseconds(),
		"guest_ready_ms", ready.Sub(booted).Milliseconds(), "total_ms", time.Since(start).Milliseconds())
	return v, nil
}

// vmLaunch is what differs between the launch of a create and of a restore.
type vmLaunch struct {
	// startTimeout bounds the native start and readyTimeout the wait for the
	// guest helper after it.
	startTimeout, readyTimeout time.Duration
	// setClock sets the guest clock once the guest is ready.
	setClock bool
	// beforeStart runs before the native start and started after it. An error
	// of either fails the launch. Both can be nil.
	beforeStart func() error
	started     func(sys *system) error
}

// launchVM registers v, creates and starts its compute system and returns when
// the guest helper answers and, for an OUTBOUND sandbox, the network tunnel is
// connected. booted and ready are the times of the native start and of the
// first answer. After a failure it runs cleanupErr before it returns.
func (r *Runtime) launchVM(ctx context.Context, v *vm, vs vmSpec, ops vmCreateOps, launch vmLaunch, cleanupErr func() error) (booted, ready time.Time, err error) {
	fail := func(err error) (time.Time, time.Time, error) {
		_ = cleanupErr()
		return time.Time{}, time.Time{}, err
	}
	vs.Owner = r.owner()
	vs.ConsolePipe = consolePipe(v.id)
	r.mu.Lock()
	if err := ctx.Err(); err != nil {
		r.mu.Unlock()
		return fail(err)
	}
	r.vms[v.id] = v
	r.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	sys, err := ops.createSystem(systemID(v.id), newComputeSystemDoc(vs))
	if err != nil {
		if sys != nil {
			// The compute system may exist although its create did not
			// finish: the exit callback failed or the result of a submitted
			// create is unconfirmed. Track it, so that the cleanup stops it
			// and confirms the stop before it unregisters the VM and removes
			// the disk.
			v.attachSystem(sys)
			if cleanupError := cleanupErr(); cleanupError != nil {
				err = errors.Join(err, fmt.Errorf("hcsrt: cleanup of the failed create: %w", cleanupError))
			}
			return time.Time{}, time.Time{}, err
		}
		return fail(err)
	}
	v.attachSystem(sys)
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	props, err := ops.properties(sys)
	if err == nil {
		v.runtimeID, err = guid.FromString(props.RuntimeID)
	}
	if err != nil {
		return fail(fmt.Errorf("hcsrt: read the VM runtime ID: %w", err))
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	if launch.beforeStart != nil {
		if err := launch.beforeStart(); err != nil {
			return fail(err)
		}
	}
	if err := ops.start(sys, launch.startTimeout); err != nil {
		return fail(err)
	}
	// A create canceled while the native start ran must not launch a console
	// worker for a VM that the cleanup stops next.
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	if !r.startConsole(v) {
		return fail(errors.New("hcsrt: the VM was stopped before its console started"))
	}
	if launch.started != nil {
		if err := launch.started(sys); err != nil {
			return fail(err)
		}
	}
	booted = time.Now()
	if err := r.waitGuestReady(ctx, v, launch.readyTimeout); err != nil {
		return fail(err)
	}
	ready = time.Now()
	if launch.setClock {
		setClock := r.setGuestClock
		if r.setGuestClockFn != nil {
			setClock = r.setGuestClockFn
		}
		if err := syncGuestClock(ctx, v, setClock); err != nil {
			return fail(err)
		}
	}
	if v.network == ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND {
		if err := r.attachNetwork(ctx, v); err != nil {
			return fail(err)
		}
	}
	return booted, ready, nil
}

// checkLinuxSnapshotDisk rejects a restore of a Linux snapshot whose fixed VHD
// has a larger virtual capacity than the requested disk. An older agent saved
// the request of a sandbox that started from a larger base disk as the
// snapshot's disk size, so the recorded size cannot vouch for the image. The
// check runs before the runtime creates the VM directory, copies the disk or
// registers the VM. A base-image create has no snapshot and needs no check
// here.
func (r *Runtime) checkLinuxSnapshotDisk(spec vmruntime.Spec) error {
	if spec.Snapshot == nil {
		return nil
	}
	err := checkSnapshotVHDCapacity(filepath.Join(spec.Snapshot.Dir, snapDisk), spec.Resources.GetDiskGib())
	if sizeErr, ok := errors.AsType[*vmruntime.DiskSizeError](err); ok {
		r.logger.Warn("restore rejected: the requested disk is below the snapshot disk capacity",
			"sandbox_id", spec.SandboxID, "snapshot_id", spec.Snapshot.SnapshotID,
			"required_disk_gib", sizeErr.RequiredGiB, "requested_disk_gib", sizeErr.RequestedGiB)
	}
	return err
}

// prepareLinuxDisk makes the fixed VHD of a Linux guest from the root file
// system or a snapshot disk.
func (r *Runtime) prepareLinuxDisk(ctx context.Context, spec vmruntime.Spec, ops vmCreateOps) (vmSpec, int64, error) {
	if err := grantKernelRead(r.opts.Kernel); err != nil {
		return vmSpec{}, 0, err
	}
	// Defense in depth: Create already checks, but nothing may be copied for an
	// oversized disk.
	if err := checkFixedVHDDiskGiB(spec.Resources.GetDiskGib()); err != nil {
		return vmSpec{}, 0, err
	}
	src, hasFooter := r.opts.Rootfs, false
	if spec.Snapshot != nil {
		src, hasFooter = filepath.Join(spec.Snapshot.Dir, snapDisk), true
	}
	disk := filepath.Join(spec.Dir, diskFile)
	if err := ops.copyFile(ctx, src, disk); err != nil {
		return vmSpec{}, 0, fmt.Errorf("hcsrt: prepare disk: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return vmSpec{}, 0, err
	}
	diskGiB := spec.Resources.GetDiskGib()
	// The local image builder can replace the source between the check and the copy.
	if !hasFooter {
		if err := vmruntime.CheckLinuxBaseDiskSize(disk, diskGiB); err != nil {
			return vmSpec{}, 0, fmt.Errorf("hcsrt: check copied disk: %w", err)
		}
	}
	size, err := ops.makeFixedVHD(disk, diskGiB<<30, hasFooter)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return vmSpec{}, 0, ctxErr
	}
	if err != nil {
		return vmSpec{}, 0, fmt.Errorf("hcsrt: prepare disk: %w", err)
	}
	vs := vmSpec{Kernel: r.opts.Kernel, Disk: disk}
	if spec.NetworkMode == ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND {
		vs.Tunnel = &guestLink
	}
	return vs, size, nil
}

// waitGuestReady waits until the guest helper of v answers CheckReady, at most
// timeout, and fails when the VM exits before readiness is accepted.
func (r *Runtime) waitGuestReady(ctx context.Context, v *vm, timeout time.Duration) error {
	if r.waitGuestFn != nil {
		return r.waitGuestFn(ctx, v, timeout)
	}
	return guestclient.WaitBoot(ctx, v.Dial, v.exited, timeout, guestclient.BootErrors{
		NotReady: "hcsrt: guest helper not ready",
		Exited:   errors.New("hcsrt: the VM stopped during boot"),
	})
}
