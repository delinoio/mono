// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func checkBaseDiskCapacity(sourceBytes, requestedBytes int64) error {
	if sourceBytes > requestedBytes {
		return fmt.Errorf("%w: the base disk requires %d bytes, but the request allocates %d bytes", vmruntime.ErrUnsupported, sourceBytes, requestedBytes)
	}
	return nil
}

// checkSnapshotDiskImage rejects a request below the logical size of the
// snapshot disk image at path. A missing or irregular image is a damaged
// snapshot and does not report ErrUnsupported.
func checkSnapshotDiskImage(path string, requestedGiB int64) error {
	return vmruntime.CheckSnapshotRawDiskSize(path, requestedGiB)
}

// logSnapshotDiskRejected logs the required and requested capacities of a
// restore that checkSnapshotDiskImage rejected. Other errors are not logged.
func logSnapshotDiskRejected(logger *slog.Logger, spec vmruntime.Spec, err error) {
	sizeErr, ok := errors.AsType[*vmruntime.DiskSizeError](err)
	if !ok || spec.Snapshot == nil {
		return
	}
	logger.Warn("restore rejected: the requested disk is below the snapshot disk capacity",
		"sandbox_id", spec.SandboxID, "snapshot_id", spec.Snapshot.SnapshotID, "guest_os", spec.GuestOS.String(),
		"required_disk_gib", sizeErr.RequiredGiB, "requested_disk_gib", sizeErr.RequestedGiB)
}

func checkMacOSBaseImage(dir string, spec vmruntime.Spec) error {
	meta, err := images.ReadMetadata(dir)
	if err != nil {
		return fmt.Errorf("%w: the macOS base image is not built; run `ownsand-agent image build`: %w", vmruntime.ErrUnsupported, err)
	}
	if spec.Resources.GetVcpuCount() < meta.MinimumCPUCount || spec.Resources.GetMemoryMib() < meta.MinimumMemoryMiB {
		return fmt.Errorf("%w: macOS guests need at least %d vCPUs and %d MiB of memory", vmruntime.ErrUnsupported, meta.MinimumCPUCount, meta.MinimumMemoryMiB)
	}
	disk, err := images.MacOSStorage(dir)
	if err != nil {
		return fmt.Errorf("%w: the macOS base image is incomplete; build it again: %w", vmruntime.ErrUnsupported, err)
	}
	return checkBaseDiskCapacity(disk.Size(), spec.Resources.GetDiskGib()<<30)
}

// prepareMacOSSource validates the source and makes the sandbox's own copies.
// A base image stays locked until the model is in memory and both copies are
// ready. Snapshot preparation reads only the files in the snapshot directory.
func prepareMacOSSource(ctx context.Context, spec vmruntime.Spec, baseDir string, supportsModel func([]byte) bool, copyFile func(context.Context, string, string) error) ([]byte, error) {
	prepare := func(src string) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		model, err := os.ReadFile(filepath.Join(src, images.MacOSHardwareModel))
		if err != nil {
			if spec.Snapshot == nil {
				return nil, fmt.Errorf("%w: the macOS base image has no hardware model; build it again: %w", vmruntime.ErrUnsupported, err)
			}
			return nil, fmt.Errorf("vzrt: read the macOS hardware model: %w", err)
		}
		if !supportsModel(model) {
			return nil, fmt.Errorf("%w: this Mac does not support the hardware model of the macOS guest", vmruntime.ErrUnsupported)
		}
		if spec.Snapshot != nil {
			// A legacy snapshot can hold a disk image that is larger than its
			// recorded disk size. The check precedes the directory reset and
			// the copies, so a rejected request leaves nothing behind.
			if err := checkSnapshotDiskImage(filepath.Join(src, images.MacOSDisk), spec.Resources.GetDiskGib()); err != nil {
				return nil, err
			}
		}
		if err := os.RemoveAll(spec.Dir); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(spec.Dir, 0o700); err != nil {
			return nil, err
		}
		if err := copyMacOSSource(ctx, src, spec.Dir, copyFile); err != nil {
			return nil, errors.Join(err, os.RemoveAll(spec.Dir))
		}
		return model, nil
	}
	if spec.Snapshot != nil {
		return prepare(spec.Snapshot.Dir)
	}
	if baseDir == "" {
		return nil, fmt.Errorf("%w: no macOS image directory is configured", vmruntime.ErrUnsupported)
	}
	var model []byte
	err := images.WithBaseImage(ctx, baseDir, ownsandv1.GuestOs_GUEST_OS_MACOS, func() error {
		if err := checkMacOSBaseImage(baseDir, spec); err != nil {
			return err
		}
		var err error
		model, err = prepare(baseDir)
		return err
	})
	if errors.Is(err, images.ErrIncompleteBaseImage) {
		return nil, fmt.Errorf("%w: the macOS base image is incomplete; build it again: %w", vmruntime.ErrUnsupported, err)
	}
	return model, err
}

func copyMacOSSource(ctx context.Context, src, dst string, copyFile func(context.Context, string, string) error) error {
	if err := copyFile(ctx, filepath.Join(src, images.MacOSDisk), filepath.Join(dst, diskFile)); err != nil {
		return fmt.Errorf("vzrt: prepare disk: %w", err)
	}
	if err := copyFile(ctx, filepath.Join(src, images.MacOSAuxStorage), filepath.Join(dst, auxFile)); err != nil {
		return fmt.Errorf("vzrt: prepare auxiliary storage: %w", err)
	}
	return nil
}

const macOSNotBuiltDetail = "the macOS base image is not built; run `ownsand-agent image build`"

// macOSImageState is the result of one probe of the macOS base image.
type macOSImageState struct {
	state images.ProbeState
	// model is the hardware model of the installed image. It is set only when
	// state is ProbePresent.
	model []byte
	// detail is the text of the hypervisor check.
	detail string
	// cause is the lock, recovery or cancellation error of a deferred probe.
	cause error
}

// probeMacOSImage samples the macOS base image in dir without waiting. It
// checks the disk and auxiliary storage, reads the metadata and reads the
// hardware model under one shared publication access, so all three come from
// the same installed generation, and it restores the previous image when an
// `ownsand-agent image build` ended between the two renames of its install
// (see images.ProbeBaseImageRead).
//
// While an install or recovery holds an image lock, or when ctx ends, the
// state is ProbeDeferred: the image is unsampled, not missing, so the caller
// must keep its previous answer and probe again later. Only a confirmed
// failure (no complete image, an unsupported hardware model) is ProbeAbsent.
func probeMacOSImage(ctx context.Context, dir string, modelSupported func([]byte) bool) macOSImageState {
	var model []byte
	res := images.ProbeBaseImageRead(ctx, dir, ownsandv1.GuestOs_GUEST_OS_MACOS, func(images.Metadata) error {
		var err error
		model, err = os.ReadFile(filepath.Join(dir, images.MacOSHardwareModel))
		return err
	})
	switch res.State {
	case images.ProbePresent:
		if !modelSupported(model) {
			return macOSImageState{state: images.ProbeAbsent, detail: "this Mac does not support the hardware model of the macOS base image"}
		}
		return macOSImageState{state: images.ProbePresent, model: model, detail: "the macOS base image is present"}
	case images.ProbeDeferred:
		slog.Debug("macOS base image probe deferred", "image_dir", dir, "error", res.Err)
		return macOSImageState{state: images.ProbeDeferred, cause: res.Err,
			detail: fmt.Sprintf("the macOS base image was not sampled because an image build or recovery is in progress or the probe was canceled; the previous result stays until the next probe: %v", res.Err)}
	}
	if errors.Is(res.Err, images.ErrIncompleteBaseImage) {
		return macOSImageState{state: images.ProbeAbsent, detail: macOSIncompleteDetail(dir)}
	}
	// A failed lock open, recovery or hardware-model read, not a missing
	// image: keep the cause.
	slog.Warn("check the macOS base image failed", "image_dir", dir, "error", res.Err)
	return macOSImageState{state: images.ProbeAbsent, detail: fmt.Sprintf("checking or recovering the macOS base image failed: %v", res.Err)}
}

// macOSIncompleteDetail explains why the published directory dir holds no
// complete macOS image. The probe already confirmed that the image is
// unusable, so a change between the probe and this diagnosis only affects the
// text. The diagnosis reads the directory without publication access and
// never recovers a backup.
func macOSIncompleteDetail(dir string) string {
	if _, err := images.ReadMetadata(dir); err != nil {
		return macOSNotBuiltDetail
	}
	if _, err := images.MacOSStorage(dir); err != nil {
		return "the macOS base image is incomplete; build it again"
	}
	if _, err := os.Stat(filepath.Join(dir, images.MacOSHardwareModel)); err != nil {
		return "the macOS base image has no hardware model; build it again"
	}
	return "the macOS base image is incomplete; build it again"
}
