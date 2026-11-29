// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// MacOSGuestMAC is the MAC address of the network device of every macOS
// guest. macOS names a network interface and binds its network service to
// the interface's MAC address, so every sandbox must present the one that
// the image build configured. Each sandbox has its own network stack and
// link, so the address never meets another guest.
var MacOSGuestMAC = net.HardwareAddr{0x02, 0x6f, 0x73, 0x6e, 0x64, 0x01}

// MacOSHardwareModelSupported reports whether this Mac runs macOS guests of
// the hardware model.
func (r *Runtime) MacOSHardwareModelSupported(model []byte) bool {
	return macOSGuestsSupported && macOSHardwareModelSupported(model)
}

var _ vmruntime.MacOSHardwareModelChecker = (*Runtime)(nil)

// macOSImage returns the built image's hardware model and diagnostic.
// A deferred check leaves the capability report pending.
func (r *Runtime) macOSImage(ctx context.Context) (model []byte, detail string, deferred bool) {
	if !macOSGuestsSupported {
		return nil, "macOS guests need an Apple silicon Mac", false
	}
	dir := r.opts.MacOSImage
	if dir == "" {
		return nil, "no macOS image directory is configured", false
	}
	err := images.ProbeBaseImage(ctx, dir, func() error {
		model, detail = checkMacOSImageFiles(dir)
		return nil
	})
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return nil, "", true
	}
	if err != nil {
		return nil, fmt.Sprintf("cannot check the macOS base image: %v", err), false
	}
	return model, detail, false
}

func checkMacOSImageFiles(dir string) ([]byte, string) {
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return nil, "the macOS base image is not built; run `ownsand-agent image build`"
	}
	m, err := images.ReadMetadata(dir)
	if err != nil || m.GuestOS != ownsandv1.GuestOs_GUEST_OS_MACOS {
		return nil, "the macOS base image has no valid image.json; build it again"
	}
	if _, err := images.MacOSStorage(dir); err != nil {
		return nil, "the macOS base image is incomplete; build it again"
	}
	model, err := os.ReadFile(filepath.Join(dir, images.MacOSHardwareModel))
	if err != nil {
		return nil, "the macOS base image has no hardware model; build it again"
	}
	if !macOSHardwareModelSupported(model) {
		return nil, "this Mac does not support the hardware model of the macOS base image"
	}
	return model, "the macOS base image is present"
}

// reserveMachineID records id as the machine identifier of v unless another
// VM of this runtime uses it. Virtualization.framework must never run two
// VMs with the same macOS machine identifier.
func (r *Runtime) reserveMachineID(v *vm, id []byte) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, other := range r.vms {
		if other != v && other.guestOS == ownsandv1.GuestOs_GUEST_OS_MACOS && bytes.Equal(other.machineID, id) {
			return false
		}
	}
	v.machineID = id
	return true
}

// createMacOS boots a macOS guest from the macOS base image or a macOS
// snapshot. Every cold boot gets a new machine identifier; only a
// memory-state restore uses the snapshot's identifier, and only while no
// other VM uses it.
func (r *Runtime) createMacOS(ctx context.Context, spec vmruntime.Spec, ops vmCreateOps) (vmruntime.VM, error) {
	if !macOSGuestsSupported {
		return nil, fmt.Errorf("%w: macOS guests need an Apple silicon Mac", vmruntime.ErrUnsupported)
	}
	diskBytes := spec.Resources.GetDiskGib() << 30
	start := time.Now()
	model, err := prepareMacOSSource(ctx, spec, r.opts.MacOSImage, macOSHardwareModelSupported, ops.copyFile)
	if err != nil {
		return nil, err
	}
	v := &vm{id: spec.SandboxID, dir: spec.Dir, network: spec.NetworkMode, guestOS: spec.GuestOS,
		hardwareModel: model, vcpu: spec.Resources.GetVcpuCount(), memMiB: spec.Resources.GetMemoryMib()}
	cleanup := func() { r.discard(v) }
	r.mu.Lock()
	r.vms[spec.SandboxID] = v
	r.mu.Unlock()

	memoryRestore := vmruntime.MemoryRestoreEligible(spec, memoryStateSupported)
	if memoryRestore {
		err := r.restoreMacOS(ctx, v, spec)
		if err == nil && ctx.Err() == nil {
			err = syncRestoreClock(ctx, r.logger, v.id, func(ctx context.Context, now time.Time) error {
				return ops.setClock(ctx, v, now)
			})
		}
		if err == nil && ctx.Err() == nil {
			v.restore = ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE
			r.logger.Info("macOS VM restored from memory state", "sandbox_id", v.id, "total_ms", time.Since(start).Milliseconds())
			return v, nil
		}
		if err := finishFailedRestore(ctx, func() error { return ops.stopRestore(v) }, cleanup); err != nil {
			return nil, err
		}
		r.logger.Warn("macOS memory-state restore failed; booting the snapshot disk cold", "sandbox_id", v.id, "error", err)
		r.mu.Lock()
		v.machineID = nil
		r.mu.Unlock()
		if err := copyMacOSSource(ctx, spec.Snapshot.Dir, spec.Dir, ops.copyFile); err != nil {
			cleanup()
			return nil, err
		}
	}
	disk := filepath.Join(spec.Dir, diskFile)
	if err := runCreateStep(ctx, func() error { return ops.growFile(disk, diskBytes) }); err != nil {
		cleanup()
		return nil, fmt.Errorf("vzrt: resize disk: %w", err)
	}
	// Move the backup partition table to the end of the grown disk; the
	// guest helper then grows the system container into the free space.
	if err := runCreateStep(ctx, func() error { return ops.fitGPT(disk) }); err != nil {
		cleanup()
		return nil, fmt.Errorf("vzrt: resize the partition table: %w", err)
	}
	if err := r.coldBootMacOS(ctx, v, spec); err != nil {
		cleanup()
		return nil, err
	}
	if spec.Snapshot != nil {
		v.restore = ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT
	} else {
		v.restore = ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_BASE_IMAGE
	}
	r.logger.Info("macOS VM started", "sandbox_id", v.id, "restore_path", v.restore.String(), "total_ms", time.Since(start).Milliseconds())
	return v, nil
}

// configureMacOS builds the configuration of the macOS guest v with the
// machine identifier id (nil for a new one) and reserves the identifier.
func (r *Runtime) configureMacOS(v *vm, spec vmruntime.Spec, id []byte) error {
	m := MacOSMachine{
		Disk:          filepath.Join(v.dir, diskFile),
		AuxStorage:    filepath.Join(v.dir, auxFile),
		HardwareModel: v.hardwareModel,
		MachineID:     id,
		CPUs:          spec.Resources.GetVcpuCount(),
		MemoryMiB:     spec.Resources.GetMemoryMib(),
	}
	if spec.NetworkMode == ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND {
		dev, err := r.attachNetwork(v, MacOSGuestMAC)
		if err != nil {
			return err
		}
		m.Network = dev
	}
	cfg, used, err := NewMacOSConfiguration(m)
	if err != nil {
		return err
	}
	if !r.reserveMachineID(v, used) {
		return fmt.Errorf("vzrt: another VM uses the machine identifier of sandbox %s", v.id)
	}
	return r.newMachine(v, cfg)
}

func (r *Runtime) coldBootMacOS(ctx context.Context, v *vm, spec vmruntime.Spec) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := r.configureMacOS(v, spec, nil); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := v.machine.Start(); err != nil {
		return fmt.Errorf("vzrt: start macOS VM: %w", err)
	}
	return r.waitGuest(ctx, v)
}

// restoreMacOS restores the saved state of a macOS snapshot with the
// snapshot's machine identifier, which no other VM may use at that time.
func (r *Runtime) restoreMacOS(ctx context.Context, v *vm, spec vmruntime.Spec) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id, err := os.ReadFile(filepath.Join(spec.Snapshot.Dir, images.MacOSMachineID))
	if err != nil {
		return err
	}
	if !r.reserveMachineID(v, id) {
		return fmt.Errorf("vzrt: a running VM uses the machine identifier of snapshot %s", spec.Snapshot.SnapshotID)
	}
	if err := r.configureMacOS(v, spec, id); err != nil {
		return err
	}
	statePath := filepath.Join(spec.Snapshot.Dir, snapState)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := restoreMemory(v.machine, statePath); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := v.machine.Resume(); err != nil {
		return fmt.Errorf("vzrt: resume restored macOS VM: %w", err)
	}
	return r.waitGuest(ctx, v)
}

// snapshotMacOS writes the snapshot of a paused macOS guest: APFS clones of
// the disk and the auxiliary storage, the hardware model and, for NONE
// sandboxes, the machine state with the machine identifier.
func (r *Runtime) snapshotMacOS(ctx context.Context, v *vm, dir string) (vmruntime.SnapshotInfo, error) {
	info := vmruntime.SnapshotInfo{MacOSHardwareModel: v.hardwareModel}
	if memoryStateSupported && v.network == ownsandv1.NetworkMode_NETWORK_MODE_NONE {
		saved, err := r.saveSnapshotMemory(ctx, v, filepath.Join(dir, snapState))
		if err != nil {
			return vmruntime.SnapshotInfo{}, err
		}
		info.HasMemoryState = saved
	}
	// The machine identifier is kept with every macOS snapshot; a cold boot
	// does not use it.
	if err := os.WriteFile(filepath.Join(dir, images.MacOSMachineID), v.machineID, 0o600); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	if err := os.WriteFile(filepath.Join(dir, images.MacOSHardwareModel), v.hardwareModel, 0o600); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	if err := copyFile(ctx, filepath.Join(v.dir, diskFile), filepath.Join(dir, images.MacOSDisk)); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	if err := copyFile(ctx, filepath.Join(v.dir, auxFile), filepath.Join(dir, images.MacOSAuxStorage)); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	for _, name := range []string{snapState, images.MacOSDisk, images.MacOSAuxStorage, images.MacOSHardwareModel, images.MacOSMachineID} {
		if st, err := os.Stat(filepath.Join(dir, name)); err == nil {
			info.SizeBytes += st.Size()
		}
	}
	return info, ctx.Err()
}
