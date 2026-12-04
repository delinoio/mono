// SPDX-License-Identifier: FSL-1.1-ALv2

package linux

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// requireStageOwner checks that the wrapper told the container which uid and
// gid own the private stages, so a stage that a killed container leaves behind
// stays removable by the caller under rootful Docker.
func requireStageOwner(t *testing.T, logs string) {
	t.Helper()
	want := fmt.Sprintf("%d:%d\n", os.Getuid(), os.Getgid())
	if got := readLogFile(t, filepath.Join(logs, "stage-owner")); got != want {
		t.Fatalf("stage owner passed to the container: got %q, want %q", got, want)
	}
}

// makeRemovable lets t.TempDir remove a stage that a test made unremovable.
func makeRemovable(t *testing.T, dir string) {
	t.Helper()
	t.Cleanup(func() {
		_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if d != nil && d.IsDir() {
				_ = os.Chmod(path, 0o700)
			}
			return nil
		})
	})
}

func requireNotRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root traverses and removes any directory, so the stuck stage cannot be modeled")
	}
}

func TestBuildKernelTerminateRemovesLeftoverDownloadStageOfItsOwnBuild(t *testing.T) {
	t.Parallel()
	b := newKernelBuild(t)
	cache := filepath.Join(b.work, "cache")
	cmd := b.command(t.Context(), "./vmlinux", &cache, "STUB_HOLD_DOCKER=kernel", "STUB_LEAVE_STAGE=removable")
	terminateHeldBuild(t, cmd, b.logs)
	requireStageOwner(t, b.logs)
	if left := pathsWithPrefix(t, cache, "linux-1.2.3.tar.xz.download.ownsand-kernel-stage."); len(left) != 0 {
		t.Fatalf("want this build's download stage removed, got %v", left)
	}
	// Another build's stage and the published archive stay.
	if _, err := os.Stat(filepath.Join(cache, "linux-1.2.3.tar.xz.download.other-build.leftover", "partial")); err != nil {
		t.Fatalf("another build's download stage was touched: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cache, "linux-1.2.3.tar.xz")); err != nil {
		t.Fatalf("the cached archive was touched: %v", err)
	}
	b.requireNoStage()
}

func TestBuildKernelTerminateReportsRetainedDownloadStage(t *testing.T) {
	t.Parallel()
	requireNotRoot(t)
	b := newKernelBuild(t)
	cache := filepath.Join(b.work, "cache")
	makeRemovable(t, cache)
	cmd := b.command(t.Context(), "./vmlinux", &cache, "STUB_HOLD_DOCKER=kernel", "STUB_LEAVE_STAGE=stuck")
	terminateHeldBuild(t, cmd, b.logs)
	left := pathsWithPrefix(t, cache, "linux-1.2.3.tar.xz.download.ownsand-kernel-stage.")
	if len(left) != 1 {
		t.Fatalf("want the stuck download stage retained, got %v", left)
	}
	requireOutputContains(t, filepath.Join(b.logs, "termination.log"),
		"could not remove the kernel download stage; retaining "+physicalPath(t, left[0]))
}

func TestBuildImageTerminateReportsRetainedRootfsStage(t *testing.T) {
	t.Parallel()
	requireNotRoot(t)
	b := newImageBuild(t)
	b.seedImage("amd64")
	b.installKernelBuilder()
	makeRemovable(t, b.out)
	cmd := b.command("arm64", "STUB_HOLD_DOCKER=rootfs", "STUB_LEAVE_STAGE=stuck", "OWNSAND_KERNEL_CACHE="+filepath.Join(b.tmp, "cache"))
	terminateHeldBuild(t, cmd, b.logs)
	requireStageOwner(t, b.logs)
	stages := pathsWithPrefix(t, b.out, ".ownsand-image-stage.")
	if len(stages) != 1 {
		t.Fatalf("want the image stage retained, got %v", stages)
	}
	requireOutputContains(t, filepath.Join(b.logs, "termination.log"),
		"could not remove the image staging directory; retaining "+physicalPath(t, stages[0]))
	b.requireImage("amd64")
}

func TestBuildImageTerminateRemovesRemovableRootfsStage(t *testing.T) {
	t.Parallel()
	b := newImageBuild(t)
	b.seedImage("amd64")
	b.installKernelBuilder()
	cmd := b.command("arm64", "STUB_HOLD_DOCKER=rootfs", "STUB_LEAVE_STAGE=removable", "OWNSAND_KERNEL_CACHE="+filepath.Join(b.tmp, "cache"))
	terminateHeldBuild(t, cmd, b.logs)
	if stages := pathsWithPrefix(t, b.out, ".ownsand-"); len(stages) != 0 {
		t.Fatalf("want no staging directories, got %v", stages)
	}
	if strings.TrimSpace(b.readLog("stage-owner")) == "" {
		t.Fatal("the container got no stage owner")
	}
	b.requireImage("amd64")
}

// physicalPath resolves symlinks in path. The build scripts report physical
// paths (`pwd -P`), while t.TempDir on macOS lives under the /var symlink to
// /private/var, so a diagnostic comparison needs the resolved form.
func physicalPath(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("resolve %s: %v", path, err)
	}
	return resolved
}
