// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/vzrt"
)

const macOSDataVolume = "/System/Volumes/Data"

func cleanupFailedMacOSBuild(run hostRunner, mountPoints func() ([]string, error), build string, logger *slog.Logger, buildErr error) error {
	switch {
	case buildErr == nil:
		return nil
	case errors.Is(buildErr, vzrt.ErrVMMayRun):
		logger.Error("keeping the macOS build directory because the build VM may still run", "build_dir", build)
		return buildErr
	case errors.Is(buildErr, errDiskDetachUnconfirmed):
		return fmt.Errorf("imagebuild: keeping the macOS build directory %q: %w", build, buildErr)
	}
	// The build context may already be canceled. Cleanup still needs a fresh
	// attachment inventory before removing staging.
	if err := removeMacOSBuild(context.Background(), run, mountPoints, build, logger); err != nil {
		return errors.Join(buildErr, err)
	}
	return buildErr
}

// The caller holds the image build lock through both the checks and removal.
func removeMacOSBuild(ctx context.Context, run hostRunner, mountPoints func() ([]string, error), build string, logger *slog.Logger) error {
	info, err := os.Lstat(build)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = checkMacOSBuildUnused(ctx, run, mountPoints, build, info, logger)
	}
	if err != nil {
		return fmt.Errorf("imagebuild: keeping the macOS build directory %q: %w", build, err)
	}
	return os.RemoveAll(build)
}

func checkMacOSBuildUnused(ctx context.Context, run hostRunner, mountPoints func() ([]string, error), build string, buildInfo os.FileInfo, logger *slog.Logger) error {
	if !buildInfo.IsDir() {
		return errors.New("staging path is not a directory")
	}
	absBuild, err := filepath.Abs(build)
	if err != nil {
		return fmt.Errorf("resolve the staging path: %w", err)
	}
	resolvedBuild, err := filepath.EvalSymlinks(absBuild)
	if err != nil {
		return fmt.Errorf("resolve the staging path: %w", err)
	}
	dataAlias := macOSDataVolume + resolvedBuild
	if path, ok := strings.CutPrefix(resolvedBuild, macOSDataVolume+"/"); ok {
		dataAlias = "/" + path
	}
	stagingPaths := []string{absBuild, resolvedBuild, dataAlias}

	mounts, err := mountPoints()
	if err != nil {
		return fmt.Errorf("read the host mount table: %w", err)
	}
	for _, mount := range mounts {
		if err := checkMacOSBuildMount(ctx, mount, buildInfo, stagingPaths, logger); err != nil {
			return err
		}
	}

	disk := filepath.Join(absBuild, images.MacOSDisk)
	diskInfo, err := os.Stat(disk)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect the staged disk: %w", err)
	}
	resolvedDisk := filepath.Join(resolvedBuild, images.MacOSDisk)

	images, err := readAttachedDiskInventory(ctx, run)
	if err != nil {
		return err
	}
	for _, image := range images {
		path := image.dict.text("image-path")
		if !filepath.IsAbs(path) {
			return fmt.Errorf("attached disk inventory has an invalid image path %q", path)
		}
		path = filepath.Clean(path)
		attached := path == disk || path == resolvedDisk
		if !attached {
			// Keep case-equivalent paths when either file identity is unknown.
			attached = strings.EqualFold(path, disk) || strings.EqualFold(path, resolvedDisk)
			if diskInfo != nil {
				info, err := os.Stat(path)
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					return fmt.Errorf("verify attached disk path %q: %w", path, err)
				}
				if err == nil {
					attached = os.SameFile(info, diskInfo)
				}
			}
		}
		if attached {
			return fmt.Errorf("staged disk %q is still attached; detach it before retrying", path)
		}
	}
	return nil
}

func checkMacOSBuildMount(ctx context.Context, mount string, buildInfo os.FileInfo, stagingPaths []string, logger *slog.Logger) error {
	if !filepath.IsAbs(mount) {
		return fmt.Errorf("invalid host mount point %q", mount)
	}

	path := filepath.Clean(mount)
	var statErr error
	var readableParent string
	// Compare identities to recognize symlinks and alternate paths to the
	// same directory on the macOS Data volume. Continue past a stat error
	// because a readable parent can still identify staging.
	for dir := path; ; dir = filepath.Dir(dir) {
		info, err := os.Stat(dir)
		switch {
		case err != nil:
			if statErr == nil {
				statErr = err
				if macOSMountWithinStaging(path, stagingPaths) {
					return fmt.Errorf("verify host mount point %q: %w", mount, statErr)
				}
			}
		case os.SameFile(info, buildInfo):
			if statErr != nil {
				return fmt.Errorf("verify host mount point %q: %w", mount, statErr)
			}
			return fmt.Errorf("host mount %q is still active; unmount it before retrying", mount)
		case statErr != nil && readableParent == "":
			readableParent = dir
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}

	if statErr == nil {
		// Every parent of the reported path is readable and none is staging.
		// A symlink in the path can still lead below the staging root, where
		// the parent chain never reaches staging, so resolve the path before
		// accepting it as unrelated. Fail closed when it cannot be resolved.
		resolvedMount, err := filepath.EvalSymlinks(path)
		if err != nil {
			return fmt.Errorf("verify host mount point %q: %w", mount, err)
		}
		within, err := macOSResolvedMountWithinStaging(resolvedMount, buildInfo, stagingPaths)
		if err != nil {
			return fmt.Errorf("verify host mount point %q: %w", mount, err)
		}
		if within {
			return fmt.Errorf("host mount %q is still active; unmount it before retrying", mount)
		}
		return nil
	}
	if readableParent == "" {
		return fmt.Errorf("verify host mount point %q: %w", mount, statErr)
	}
	// A symlink in the readable prefix can lead into staging below its
	// root. Check the remaining path from the symlink's target.
	resolvedParent, err := filepath.EvalSymlinks(readableParent)
	if err != nil {
		return fmt.Errorf("verify host mount point %q: %w", mount, errors.Join(statErr, err))
	}
	resolvedMount := filepath.Join(resolvedParent, path[len(readableParent):])
	if macOSMountWithinStaging(resolvedMount, stagingPaths) {
		return fmt.Errorf("verify host mount point %q: %w", mount, statErr)
	}
	logger.DebugContext(ctx, "skipped unverifiable host mount point", "mount_point", mount, "error", statErr)
	return nil
}

// macOSResolvedMountWithinStaging reports whether staging is path or one of
// its parents. path must be free of symbolic links and readable, so file
// identity decides: on a case-sensitive volume, a directory whose name differs
// from staging only in letter case is a separate directory.
func macOSResolvedMountWithinStaging(path string, buildInfo os.FileInfo, stagingPaths []string) (bool, error) {
	for dir := path; ; dir = filepath.Dir(dir) {
		if slices.Contains(stagingPaths, dir) {
			return true, nil
		}
		info, err := os.Stat(dir)
		if err != nil {
			return false, err
		}
		if os.SameFile(info, buildInfo) {
			return true, nil
		}
		if filepath.Dir(dir) == dir {
			return false, nil
		}
	}
}

// macOSMountWithinStaging compares paths without regard to letter case. Use it
// only for a path whose file identity is unknown.
func macOSMountWithinStaging(path string, stagingPaths []string) bool {
	for dir := path; ; dir = filepath.Dir(dir) {
		for _, staging := range stagingPaths {
			if strings.EqualFold(dir, staging) {
				return true
			}
		}
		if filepath.Dir(dir) == dir {
			return false
		}
	}
}
