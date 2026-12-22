// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"debug/pe"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestsync"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Timeouts of the Windows guest helper calls of the runtime.
const (
	flushTimeout = 30 * time.Second
	clockTimeout = 10 * time.Second
)

// flushVolumesCommand flushes the file system caches of a Windows guest
// (see cmds/ownsand-guest/service_windows.go); Windows has no `sync`.
var flushVolumesCommand = []string{WindowsGuestBinary, "flush-volumes"}

// readWindowsImage reads and checks the image.json of a Windows image or
// snapshot directory.
func readWindowsImage(dir string) (images.Metadata, error) {
	m, err := images.ReadMetadata(dir)
	if err != nil {
		return m, err
	}
	if m.GuestOS != ownsandv1.GuestOs_GUEST_OS_WINDOWS {
		return m, fmt.Errorf("%s describes a %v image", images.MetadataFile, m.GuestOS)
	}
	return m, nil
}

// windowsHostMachine reports the native machine type of the host. Tests replace
// it to exercise other hosts.
var windowsHostMachine = NativeMachine

// checkWindowsGuestHost rejects a Windows guest on a host that cannot run it.
// The Windows guest implementation boots only x64 images (the image build
// rejects any other architecture), so an Arm64 host cannot run it, even for an
// x64 agent under emulation and even when the HCS is reachable and an image
// directory exists. A failed probe also rejects the guest; it is an ordinary
// error, not vmruntime.ErrUnsupported, because the host is unknown. Create
// calls this before any disk preparation.
func checkWindowsGuestHost() error {
	machine, err := windowsHostMachine()
	if err != nil {
		return fmt.Errorf("hcsrt: detect the native architecture of the Windows host: %w", err)
	}
	var host string
	switch machine {
	case pe.IMAGE_FILE_MACHINE_AMD64:
		return nil
	case pe.IMAGE_FILE_MACHINE_ARM64:
		host = "arm64"
	default:
		host = fmt.Sprintf("machine type %#04x", machine)
	}
	return fmt.Errorf("%w: Windows guests need an x64 (amd64) host in this version; this Windows host is %s", vmruntime.ErrUnsupported, host)
}

// windowsImageState is the result of one probe of the Windows base image.
type windowsImageState struct {
	state images.ProbeState
	// detail is the text of the hypervisor check.
	detail string
	// cause is the lock, recovery or cancellation error of a deferred probe.
	cause error
}

// windowsImageCheck samples the Windows base image without waiting. It checks
// the disk and reads the metadata under one shared publication access and
// restores the previous image when an `ownsand-agent image build` ended
// between the two renames of its install (see images.ProbeBaseImage). While
// an install or recovery holds an image lock, or when ctx ends, the state is
// ProbeDeferred: the image is unsampled, not missing, so the caller must not
// report it as absent.
func (r *Runtime) windowsImageCheck(ctx context.Context) windowsImageState {
	if r.opts.WindowsImage == "" {
		return windowsImageState{state: images.ProbeAbsent, detail: "no Windows image directory is configured"}
	}
	res := images.ProbeBaseImage(ctx, r.opts.WindowsImage, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	switch res.State {
	case images.ProbePresent:
		return windowsImageState{state: images.ProbePresent, detail: fmt.Sprintf("the Windows base image (%s) is present", res.Metadata.Source)}
	case images.ProbeDeferred:
		slog.Debug("Windows base image probe deferred", "image_dir", r.opts.WindowsImage, "error", res.Err)
		return windowsImageState{state: images.ProbeDeferred, cause: res.Err,
			detail: fmt.Sprintf("the Windows base image was not sampled because an image build or recovery is in progress or the probe was canceled; the previous result stays until the next probe: %v", res.Err)}
	}
	return windowsImageState{state: images.ProbeAbsent, detail: windowsImageAbsentDetail(r.opts.WindowsImage, res.Err)}
}

// windowsImageAbsentDetail describes a confirmed failure of the Windows base
// image probe.
func windowsImageAbsentDetail(dir string, err error) string {
	if !errors.Is(err, images.ErrIncompleteBaseImage) {
		// A failed lock open or recovery, not a missing image: keep the cause.
		slog.Warn("check the Windows base image failed", "image_dir", dir, "error", err)
		return fmt.Sprintf("checking or recovering the Windows base image failed: %v", err)
	}
	var pathErr *fs.PathError
	if (errors.As(err, &pathErr) && filepath.Base(pathErr.Path) == images.WindowsDisk) || !fileExists(filepath.Join(dir, images.WindowsDisk)) {
		return "the Windows base image is not built; run `ownsand-agent image build --iso <Windows ISO>`"
	}
	return fmt.Sprintf("the Windows base image has no valid %s: %v", images.MetadataFile, err)
}

// checkWindowsResources rejects resources below the minimums of the image.
func checkWindowsResources(res *ownsandv1.Resources, m images.Metadata) error {
	if res.GetVcpuCount() < m.MinimumCPUCount {
		return fmt.Errorf("%w: the Windows image needs at least %d vCPUs, not %d", vmruntime.ErrUnsupported, m.MinimumCPUCount, res.GetVcpuCount())
	}
	if res.GetMemoryMib() < m.MinimumMemoryMiB {
		return fmt.Errorf("%w: the Windows image needs at least %d MiB of memory, not %d", vmruntime.ErrUnsupported, m.MinimumMemoryMiB, res.GetMemoryMib())
	}
	return nil
}

// prepareWindowsDisk validates and copies the selected source before growing
// the local disk. The copy is a full VHDX, so the sandbox and its snapshots
// can keep using it after a rebuild. The guest helper extends C: at boot.
func (r *Runtime) prepareWindowsDisk(ctx context.Context, spec vmruntime.Spec, ops vmCreateOps, prepareDir func() error) (vmSpec, int64, error) {
	// Defense in depth: Create already checks, but nothing may be copied or
	// grown for an oversized disk, whatever the source is.
	if err := checkVHDXDiskGiB(spec.Resources.GetDiskGib()); err != nil {
		return vmSpec{}, 0, fmt.Errorf("%w: %v", vmruntime.ErrUnsupported, err)
	}
	disk := filepath.Join(spec.Dir, windowsDiskFile)
	var copyStarted time.Time
	copySource := func(srcDir, diskName string) error {
		src := filepath.Join(srcDir, diskName)
		st, err := os.Stat(src)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("hcsrt: check the Windows source disk: %w", err)
		}
		if err != nil || !st.Mode().IsRegular() {
			if spec.Snapshot != nil {
				return fmt.Errorf("%w: the snapshot has no Windows disk", vmruntime.ErrUnsupported)
			}
			return fmt.Errorf("%w: the Windows base image is not built", vmruntime.ErrUnsupported)
		}
		m, err := readWindowsImage(srcDir)
		if err != nil {
			return fmt.Errorf("%w: the Windows image metadata is unreadable: %w", vmruntime.ErrUnsupported, err)
		}
		if err := checkWindowsResources(spec.Resources, m); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if spec.Snapshot == nil {
			if err := images.RemoveWindowsVMAccess(srcDir); err != nil {
				return err
			}
		}
		if err := prepareDir(); err != nil {
			return err
		}
		copyStarted = time.Now()
		if err := ops.copyFile(ctx, src, disk); err != nil {
			return fmt.Errorf("hcsrt: prepare disk: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := ops.copyFile(ctx, filepath.Join(srcDir, images.MetadataFile), filepath.Join(spec.Dir, images.MetadataFile)); err != nil {
			return fmt.Errorf("hcsrt: copy the image metadata: %w", err)
		}
		return ctx.Err()
	}

	var err error
	if spec.Snapshot != nil {
		err = copySource(spec.Snapshot.Dir, snapWindowsDisk)
	} else {
		baseDir := r.opts.WindowsImage
		if baseDir == "" {
			return vmSpec{}, 0, fmt.Errorf("%w: the Windows base image is not built", vmruntime.ErrUnsupported)
		}
		err = images.WithBaseImage(ctx, baseDir, ownsandv1.GuestOs_GUEST_OS_WINDOWS, func() error {
			return copySource(baseDir, images.WindowsDisk)
		})
		if errors.Is(err, images.ErrIncompleteBaseImage) {
			return vmSpec{}, 0, fmt.Errorf("%w: the Windows base image is not built or is incomplete: %w", vmruntime.ErrUnsupported, err)
		}
	}
	if err != nil {
		return vmSpec{}, 0, err
	}
	copied := time.Now()
	if err := ctx.Err(); err != nil {
		return vmSpec{}, 0, err
	}
	// An imported snapshot supplies disk.vhdx. A differencing disk names its
	// parent in the file, and opening it without NO_PARENTS would make the
	// agent open that path (for example a UNC path) with its own account.
	// Check the type, without opening parents, before anything else opens the
	// copy.
	subtype, err := ops.vhdxSubtype(disk)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return vmSpec{}, 0, ctxErr
	}
	if err != nil {
		return vmSpec{}, 0, fmt.Errorf("hcsrt: check the Windows disk type: %w", err)
	}
	if st := vhdProviderSubtype(subtype); st != vhdProviderSubtypeFixed && st != vhdProviderSubtypeDynamic {
		r.logger.Warn("Windows disk type rejected", "sandbox_id", spec.SandboxID, "from_snapshot", spec.Snapshot != nil,
			"provider_subtype", subtype)
		return vmSpec{}, 0, fmt.Errorf("%w: the Windows disk must be a fixed or dynamic VHDX, not provider subtype %d",
			vmruntime.ErrUnsupported, subtype)
	}
	size, err := ops.growVHDX(disk, spec.Resources.GetDiskGib()<<30)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return vmSpec{}, 0, ctxErr
	}
	if err != nil {
		return vmSpec{}, 0, fmt.Errorf("hcsrt: prepare disk: %w", err)
	}
	var fileBytes int64
	if st, err := os.Stat(disk); err == nil {
		fileBytes = st.Size()
	}
	r.logger.Info("Windows disk prepared", "sandbox_id", spec.SandboxID, "virtual_bytes", size, "file_bytes", fileBytes,
		"copy_ms", copied.Sub(copyStarted).Milliseconds(), "resize_ms", time.Since(copied).Milliseconds())
	return vmSpec{Windows: true, AllowReset: true, Disk: disk}, size, nil
}

// flushGuest flushes the guest file system caches before a pause.
func (r *Runtime) flushGuest(ctx context.Context, v *vm) error {
	if v.guestOS != ownsandv1.GuestOs_GUEST_OS_WINDOWS {
		return guestsync.Sync(ctx, v.id, v.Dial)
	}
	ctx, cancel := context.WithTimeout(ctx, flushTimeout)
	defer cancel()
	code, err := guestsync.Run(ctx, v.id, v.Dial, flushVolumesCommand)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("flush-volumes exited with %d", code)
	}
	return nil
}

// syncGuestClock runs setClock and then rechecks the VM. The clock call takes
// up to clockTimeout after the guest is ready, so the create context may end
// or the guest may exit meanwhile; either is a create failure and must not be
// published as a started VM. A clock-only failure is not: setClock only logs
// it.
func syncGuestClock(ctx context.Context, v *vm, setClock func(context.Context, *vm)) error {
	setClock(ctx, v)
	if err := ctx.Err(); err != nil {
		return err
	}
	// exitConfirmed also sees a native HCS exit that the runtime watcher has
	// not yet forwarded to v.exited.
	if v.exitConfirmed() {
		return errors.New("hcsrt: the VM stopped while the guest clock was set")
	}
	return nil
}

// setGuestClock sets the guest clock from the host clock; a failure only
// logs.
func (r *Runtime) setGuestClock(ctx context.Context, v *vm) {
	r.setGuestClockWithin(ctx, v.id, v.Dial, clockTimeout)
}

// setGuestClockWithin is setGuestClock with the guest dialer and the call
// deadline as parameters, so tests need no Hyper-V VM.
func (r *Runtime) setGuestClockWithin(ctx context.Context, sandboxID string, dial guestclient.Dialer, timeout time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// SetClockOnce closes every socket it opened when the call returns. A
	// plain Client.Close only closes idle connections and would leave a socket
	// that still carries a canceled clock stream open until the transport's
	// idle timeout.
	if err := guestclient.SetClockOnce(ctx, dial, time.Now()); err != nil {
		r.logger.Warn("set the guest clock failed", "sandbox_id", sandboxID, "error", err)
	}
}
