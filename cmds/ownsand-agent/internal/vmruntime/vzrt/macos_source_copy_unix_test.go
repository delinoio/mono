// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package vzrt

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// maxAllocatedDiskBytes bounds the storage that a disk fixture may allocate.
// The fixtures extend their disks to 1 or 2 GiB, so a copy that writes the
// holes allocates far more.
const maxAllocatedDiskBytes = 16 << 20

// allocatedBytes returns the storage that the file at path occupies, as
// opposed to its logical length.
func allocatedBytes(path string) (int64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("no stat data for %s", path)
	}
	return int64(st.Blocks) * 512, nil
}

// checkBoundedDisk fails the test when the disk at path does not have the
// wanted logical length or occupies more than maxAllocatedDiskBytes.
func checkBoundedDisk(t *testing.T, path string, wantSize int64) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != wantSize {
		t.Fatalf("disk %s = %v, %v, want a regular file of %d bytes", path, info, err, wantSize)
	}
	allocated, err := allocatedBytes(path)
	if err != nil || allocated > maxAllocatedDiskBytes {
		t.Fatalf("disk %s allocates %d bytes, %v, want at most %d", path, allocated, err, maxAllocatedDiskBytes)
	}
}

// recordingCopy is a stand-in for the native copy helper. It copies whole
// files and records the length of every source it receives.
type recordingCopy struct {
	mu      sync.Mutex
	sources map[string]int64
}

func (c *recordingCopy) copy(ctx context.Context, src, dst string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	c.mu.Lock()
	if c.sources == nil {
		c.sources = make(map[string]int64)
	}
	c.sources[src] = info.Size()
	c.mu.Unlock()
	if !info.Mode().IsRegular() || info.Size() > macOSCopyMaxSourceBytes {
		return fmt.Errorf("native copy received %s (%v, %d bytes)", src, info.Mode(), info.Size())
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o600)
}

func TestBoundedMacOSCopyKeepsTheDiskLengthWithoutWritingIt(t *testing.T) {
	for _, diskGiB := range []int64{1, 2} {
		t.Run(fmt.Sprintf("%dGiB", diskGiB), func(t *testing.T) {
			base := filepath.Join(t.TempDir(), images.MacOSDir)
			writeMacOSGeneration(t, base, "A", 1, 2048, diskGiB)
			dst := t.TempDir()
			var native recordingCopy
			copySource := boundedMacOSCopy(t, native.copy)
			for _, name := range []string{images.MacOSDisk, images.MacOSAuxStorage} {
				if err := copySource(t.Context(), filepath.Join(base, name), filepath.Join(dst, name)); err != nil {
					t.Fatal(err)
				}
			}
			if len(native.sources) != 2 {
				t.Fatalf("native copy received %v, want a stand-in disk and the auxiliary storage", native.sources)
			}
			for src, size := range native.sources {
				if size > macOSCopyStandInBytes {
					t.Errorf("native copy received %s with %d bytes", src, size)
				}
			}
			checkBoundedDisk(t, filepath.Join(dst, images.MacOSDisk), diskGiB<<30)
			checkMacOSGeneration(t, vmruntime.Spec{Dir: dst}, []byte("A"), "A")
		})
	}
}

func TestBoundedMacOSCopyRejectsLargeOrIrregularSources(t *testing.T) {
	root := t.TempDir()
	large := filepath.Join(root, images.MacOSAuxStorage)
	if err := os.WriteFile(large, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(large, macOSCopyMaxSourceBytes+1); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(large, link); err != nil {
		t.Skipf("cannot create a symlink on this system: %v", err)
	}
	var native recordingCopy
	copySource := boundedMacOSCopy(t, native.copy)
	for _, src := range []string{large, link} {
		if err := copySource(t.Context(), src, filepath.Join(root, "dst")); err == nil {
			t.Errorf("copy of %s succeeded, want an error", src)
		}
	}
	if len(native.sources) != 0 {
		t.Fatalf("native copy received %v, want no source", native.sources)
	}
}

// checkSmallSources fails the test when the native copy received a source above
// the stand-in bound. Callers run it after the generation and recovery
// fixtures, which copy a 1 or 2 GiB logical disk.
func (c *recordingCopy) checkSmallSources(t *testing.T) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.sources) == 0 {
		t.Fatal("native copy received no source")
	}
	for src, size := range c.sources {
		if size > macOSCopyStandInBytes {
			t.Errorf("native copy received %s with %d bytes", src, size)
		}
	}
}

func TestMacOSBaseImageGenerationWithBoundedCopies(t *testing.T) {
	var native recordingCopy
	testMacOSBaseImageGeneration(t, boundedMacOSCopy(t, native.copy))
	native.checkSmallSources(t)
}

func TestMacOSBaseImageRecoversLinkedStorageWithBoundedCopies(t *testing.T) {
	var native recordingCopy
	testMacOSBaseImageRejectsLinkedStorage(t, boundedMacOSCopy(t, native.copy))
	native.checkSmallSources(t)
}
