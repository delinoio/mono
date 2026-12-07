// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Role suffixes that writeMacOSGeneration appends to the generation marker in
// the disk and auxiliary storage fixtures.
const (
	macOSDiskRole = "d"
	macOSAuxRole  = "a"
)

func writeMacOSGeneration(t *testing.T, dir, marker string, minCPU int32, minMemory, diskGiB int64) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// The disk and auxiliary storage files carry a role suffix after the
	// generation marker so a test notices when the two outputs are swapped.
	for file, content := range map[string]string{
		images.MacOSHardwareModel: marker,
		images.MacOSDisk:          marker + macOSDiskRole,
		images.MacOSAuxStorage:    marker + macOSAuxRole,
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Truncate(filepath.Join(dir, images.MacOSDisk), diskGiB<<30); err != nil {
		t.Fatal(err)
	}
	if err := images.WriteMetadata(dir, images.Metadata{
		GuestOS: ownsandv1.GuestOs_GUEST_OS_MACOS, Source: marker,
		MinimumCPUCount: minCPU, MinimumMemoryMiB: minMemory,
	}); err != nil {
		t.Fatal(err)
	}
}

// Copy the generation marker and the role suffix only. Disk sizes still
// exercise the production capacity check against real sparse files.
func copyMacOSMarker(ctx context.Context, src, dst string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	marker := make([]byte, 2)
	if _, err := io.ReadFull(f, marker); err != nil {
		return err
	}
	return os.WriteFile(dst, marker, 0o600)
}

// Bounds for the source files that a native copy helper receives from
// boundedMacOSCopy. The fixtures extend the disk to 1 or 2 GiB with
// os.Truncate; a helper that streams such a sparse file writes every hole.
const (
	// macOSCopyStandInBytes is the number of leading disk bytes that the
	// stand-in file keeps. It covers the generation marker and its role suffix.
	macOSCopyStandInBytes = 4096
	// macOSCopyMaxSourceBytes is the largest source a native copy helper may
	// receive in these tests.
	macOSCopyMaxSourceBytes = 1 << 20
)

// boundedMacOSCopy returns a copy callback for prepareMacOSSource that gives
// nativeCopy only small regular files, so its clone and stream paths never
// write the sparse extent of a fixture disk (a stream copy would write every
// hole and could exhaust the temporary volume).
//
// For the disk it copies a stand-in that holds the first bytes of the source
// (the marker) through nativeCopy, then extends the destination to the logical
// length of the source with os.Truncate. Other sources, such as the auxiliary
// storage, go to nativeCopy directly. A source that is not a small regular
// file fails the copy without calling nativeCopy.
func boundedMacOSCopy(t *testing.T, nativeCopy func(context.Context, string, string) error) func(context.Context, string, string) error {
	t.Helper()
	return func(ctx context.Context, src, dst string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := os.Lstat(src)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("copy source %s is not a regular file: %v", src, info.Mode())
		}
		if filepath.Base(src) != images.MacOSDisk {
			if info.Size() > macOSCopyMaxSourceBytes {
				return fmt.Errorf("copy source %s has %d bytes, want at most %d", src, info.Size(), macOSCopyMaxSourceBytes)
			}
			return nativeCopy(ctx, src, dst)
		}
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		standIn := filepath.Join(t.TempDir(), images.MacOSDisk)
		head := make([]byte, min(info.Size(), macOSCopyStandInBytes))
		if _, err := io.ReadFull(in, head); err != nil {
			return err
		}
		if err := os.WriteFile(standIn, head, 0o600); err != nil {
			return err
		}
		if err := nativeCopy(ctx, standIn, dst); err != nil {
			return err
		}
		return os.Truncate(dst, info.Size())
	}
}

func checkMacOSGeneration(t *testing.T, spec vmruntime.Spec, model []byte, want string) {
	t.Helper()
	if string(model) != want {
		t.Fatalf("model = %q, want %q", model, want)
	}
	for file, role := range map[string]string{diskFile: macOSDiskRole, auxFile: macOSAuxRole} {
		wantContent := want + role
		f, err := os.Open(filepath.Join(spec.Dir, file))
		if err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(wantContent))
		_, err = io.ReadFull(f, got)
		f.Close()
		if err != nil || string(got) != wantContent {
			t.Fatalf("%s = %q, %v, want %q", file, got, err, wantContent)
		}
	}
}

func TestMacOSBaseImageGeneration(t *testing.T) {
	testMacOSBaseImageGeneration(t, copyMacOSMarker)
}

func testMacOSBaseImageGeneration(t *testing.T, copySource func(context.Context, string, string) error) {
	t.Helper()
	root := t.TempDir()
	base := filepath.Join(root, "images", images.MacOSDir)
	spec := vmruntime.Spec{
		Dir:       filepath.Join(root, "sandbox"),
		Resources: &ownsandv1.Resources{VcpuCount: 1, MemoryMib: 2048, DiskGib: 1},
	}
	writeMacOSGeneration(t, base, "A", 1, 2048, 1)
	supportsModel := func(model []byte) bool { return string(model) == "A" || string(model) == "B" }
	var build *images.Lock
	model, err := prepareMacOSSource(t.Context(), spec, base, supportsModel, func(ctx context.Context, src, dst string) error {
		if err := copySource(ctx, src, dst); err != nil {
			return err
		}
		if filepath.Base(src) == images.MacOSDisk {
			var err error
			build, err = images.TryLock(base)
			if err != nil {
				return err
			}
			t.Cleanup(func() {
				if err := build.Release(); err != nil {
					t.Error(err)
				}
			})
			writeMacOSGeneration(t, images.BuildDir(base), "B", 2, 4096, 2)
			installCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
			defer cancel()
			if err := images.Install(installCtx, base, ownsandv1.GuestOs_GUEST_OS_MACOS); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("install during source copy = %v, want deadline exceeded", err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	checkMacOSGeneration(t, spec, model, "A")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := images.Install(ctx, base, ownsandv1.GuestOs_GUEST_OS_MACOS); err != nil {
		t.Fatal(err)
	}
	_, err = prepareMacOSSource(t.Context(), spec, base, supportsModel, copySource)
	if !errors.Is(err, vmruntime.ErrUnsupported) || !strings.Contains(err.Error(), "2 vCPUs and 4096 MiB") {
		t.Fatalf("create with A's resource minimums after publication = %v", err)
	}
	spec.Resources.VcpuCount = 2
	spec.Resources.MemoryMib = 4096
	_, err = prepareMacOSSource(t.Context(), spec, base, supportsModel, copySource)
	if !errors.Is(err, vmruntime.ErrUnsupported) || !strings.Contains(err.Error(), "2147483648 bytes") {
		t.Fatalf("create with A's disk capacity after publication = %v", err)
	}
	spec.Resources.DiskGib = 2
	model, err = prepareMacOSSource(t.Context(), spec, base, supportsModel, copySource)
	if err != nil {
		t.Fatal(err)
	}
	checkMacOSGeneration(t, spec, model, "B")
}

func TestMacOSBaseImageGenerationRecoveryAndFailedCopy(t *testing.T) {
	for _, tc := range []string{"failed", "canceled"} {
		t.Run(tc, func(t *testing.T) {
			root := t.TempDir()
			base := filepath.Join(root, images.MacOSDir)
			writeMacOSGeneration(t, images.OldDir(base), "A", 1, 2048, 1)
			spec := vmruntime.Spec{
				Dir:       filepath.Join(root, "sandbox"),
				Resources: &ownsandv1.Resources{VcpuCount: 1, MemoryMib: 2048, DiskGib: 1},
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			copyErr := errors.New("failed to copy source")
			if tc == "canceled" {
				copyErr = context.Canceled
			}
			_, err := prepareMacOSSource(ctx, spec, base, func(model []byte) bool { return string(model) == "A" },
				func(ctx context.Context, src, dst string) error {
					if filepath.Base(src) == images.MacOSAuxStorage {
						if tc == "canceled" {
							cancel()
							return copyMacOSMarker(ctx, src, dst)
						}
						return copyErr
					}
					return copyMacOSMarker(ctx, src, dst)
				})
			if !errors.Is(err, copyErr) {
				t.Fatalf("prepare = %v, want %v", err, copyErr)
			}
			if _, err := os.Stat(spec.Dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("sandbox directory after failed copy: %v", err)
			}
			meta, err := images.ReadMetadata(base)
			if err != nil || meta.Source != "A" {
				t.Fatalf("recovered metadata = %v, %v", meta, err)
			}
			build, err := images.TryLock(base)
			if err != nil {
				t.Fatal(err)
			}
			defer build.Release()
			writeMacOSGeneration(t, images.BuildDir(base), "B", 2, 4096, 2)
			installCtx, stop := context.WithTimeout(t.Context(), 5*time.Second)
			defer stop()
			if err := images.Install(installCtx, base, ownsandv1.GuestOs_GUEST_OS_MACOS); err != nil {
				t.Fatalf("install after failed copy: %v", err)
			}
		})
	}
}

// linkMacOSStorage moves a storage file outside the image and links to it.
func linkMacOSStorage(t *testing.T, dir, name string) {
	t.Helper()
	path := filepath.Join(dir, name)
	target := filepath.Join(filepath.Dir(dir), "target")
	if err := os.Rename(path, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("cannot create a symlink on this system: %v", err)
	}
}

func TestMacOSBaseImageRejectsLinkedStorage(t *testing.T) {
	testMacOSBaseImageRejectsLinkedStorage(t, copyMacOSMarker)
}

func testMacOSBaseImageRejectsLinkedStorage(t *testing.T, copySource func(context.Context, string, string) error) {
	t.Helper()
	for _, name := range []string{images.MacOSDisk, images.MacOSAuxStorage} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			base := filepath.Join(root, images.MacOSDir)
			writeMacOSGeneration(t, base, "A", 1, 2048, 1)
			linkMacOSStorage(t, base, name)
			spec := vmruntime.Spec{
				Dir:       filepath.Join(root, "sandbox"),
				Resources: &ownsandv1.Resources{VcpuCount: 1, MemoryMib: 2048, DiskGib: 1},
			}
			supportsModel := func([]byte) bool { return true }
			_, err := prepareMacOSSource(t.Context(), spec, base, supportsModel, func(context.Context, string, string) error {
				t.Fatal("prepare attempted to copy from an incomplete base image")
				return nil
			})
			if !errors.Is(err, vmruntime.ErrUnsupported) || !strings.Contains(err.Error(), "the macOS base image is incomplete; build it again") {
				t.Fatalf("prepare with no backup = %v, want incomplete image precondition", err)
			}
			if _, err := os.Lstat(spec.Dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("sandbox directory after rejected create: %v", err)
			}

			writeMacOSGeneration(t, images.OldDir(base), "B", 1, 2048, 1)
			model, err := prepareMacOSSource(t.Context(), spec, base, supportsModel, copySource)
			if err != nil {
				t.Fatalf("prepare with backup: %v", err)
			}
			checkMacOSGeneration(t, spec, model, "B")
			for _, file := range []string{diskFile, auxFile} {
				src, err := os.Lstat(filepath.Join(base, file))
				if err != nil || !src.Mode().IsRegular() {
					t.Fatalf("recovered %s is not a regular file: %v, %v", file, src, err)
				}
				dst, err := os.Lstat(filepath.Join(spec.Dir, file))
				if err != nil || !dst.Mode().IsRegular() || os.SameFile(src, dst) {
					t.Fatalf("sandbox %s is not a private regular file: %v, %v", file, dst, err)
				}
			}
			srcDisk, err := os.Lstat(filepath.Join(base, images.MacOSDisk))
			if err != nil || srcDisk.Size() != 1<<30 {
				t.Fatalf("recovered base disk changed: %v, %v", srcDisk, err)
			}
		})
	}
}

func TestMacOSDiskPreparationUsesOnlySnapshotInputs(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, images.MacOSDir)
	snapshot := filepath.Join(root, "snapshot")
	writeMacOSGeneration(t, base, "B", 2, 4096, 2)
	writeMacOSGeneration(t, snapshot, "A", 1, 2048, 1)
	if err := os.Remove(filepath.Join(snapshot, images.MetadataFile)); err != nil {
		t.Fatal(err)
	}
	spec := vmruntime.Spec{
		Dir:       filepath.Join(root, "sandbox"),
		Resources: &ownsandv1.Resources{VcpuCount: 1, MemoryMib: 2048, DiskGib: 1},
		Snapshot:  &vmruntime.SnapshotSource{Dir: snapshot},
	}
	model, err := prepareMacOSSource(t.Context(), spec, base, func(model []byte) bool { return string(model) == "A" },
		func(ctx context.Context, src, dst string) error {
			if filepath.Dir(src) != snapshot {
				t.Fatalf("copy source %q is outside snapshot %q", src, snapshot)
			}
			return copyMacOSMarker(ctx, src, dst)
		})
	if err != nil {
		t.Fatal(err)
	}
	checkMacOSGeneration(t, spec, model, "A")
}

func supportAnyMacOSModel([]byte) bool { return true }

func TestProbeMacOSImageReportsInstalledGenerationAndModel(t *testing.T) {
	t.Parallel()
	base := filepath.Join(t.TempDir(), images.MacOSDir)
	writeMacOSGeneration(t, base, "A", 1, 2048, 1)
	got := probeMacOSImage(t.Context(), base, supportAnyMacOSModel)
	if got.state != images.ProbePresent || string(got.model) != "A" {
		t.Fatalf("probe = %+v, want present with model A", got)
	}
	writeMacOSGeneration(t, images.BuildDir(base), "B", 1, 2048, 1)
	if err := images.Install(t.Context(), base, ownsandv1.GuestOs_GUEST_OS_MACOS); err != nil {
		t.Fatal(err)
	}
	got = probeMacOSImage(t.Context(), base, supportAnyMacOSModel)
	if got.state != images.ProbePresent || string(got.model) != "B" {
		t.Fatalf("probe after the replacement = %+v, want present with model B", got)
	}
}

func TestProbeMacOSImageDefersWhileRecoveryIsBlocked(t *testing.T) {
	t.Parallel()
	base := filepath.Join(t.TempDir(), images.MacOSDir)
	// An install that ended between its renames: only the backup is complete.
	writeMacOSGeneration(t, images.OldDir(base), "A", 1, 2048, 1)
	build, err := images.TryLock(base)
	if err != nil {
		t.Fatal(err)
	}
	got := probeMacOSImage(t.Context(), base, supportAnyMacOSModel)
	if got.state != images.ProbeDeferred || !errors.Is(got.cause, images.ErrLocked) || got.model != nil {
		t.Fatalf("probe while a builder holds the build lock = %+v, want deferred with ErrLocked and no model", got)
	}
	if !strings.Contains(got.detail, "not sampled") {
		t.Errorf("detail = %q, want the not-sampled text", got.detail)
	}
	if err := build.Release(); err != nil {
		t.Fatal(err)
	}
	got = probeMacOSImage(t.Context(), base, supportAnyMacOSModel)
	if got.state != images.ProbePresent || string(got.model) != "A" {
		t.Fatalf("probe after the lock is released = %+v, want the restored backup", got)
	}
}

func TestProbeMacOSImageReportsConfirmedFailures(t *testing.T) {
	t.Parallel()
	const (
		incomplete  = "the macOS base image is incomplete; build it again"
		noModel     = "the macOS base image has no hardware model; build it again"
		unsupported = "this Mac does not support the hardware model of the macOS base image"
	)
	tests := []struct {
		name      string
		setup     func(t *testing.T, base string)
		supported func([]byte) bool
		want      string
	}{
		{name: "missing", setup: func(*testing.T, string) {}, want: macOSNotBuiltDetail},
		{name: "incomplete storage", setup: func(t *testing.T, base string) {
			writeMacOSGeneration(t, base, "A", 1, 2048, 1)
			if err := os.Remove(filepath.Join(base, images.MacOSAuxStorage)); err != nil {
				t.Fatal(err)
			}
		}, want: incomplete},
		{name: "missing hardware model", setup: func(t *testing.T, base string) {
			writeMacOSGeneration(t, base, "A", 1, 2048, 1)
			if err := os.Remove(filepath.Join(base, images.MacOSHardwareModel)); err != nil {
				t.Fatal(err)
			}
		}, want: noModel},
		{name: "unsupported hardware model", setup: func(t *testing.T, base string) {
			writeMacOSGeneration(t, base, "A", 1, 2048, 1)
		}, supported: func([]byte) bool { return false }, want: unsupported},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := filepath.Join(t.TempDir(), images.MacOSDir)
			tc.setup(t, base)
			supported := supportAnyMacOSModel
			if tc.supported != nil {
				supported = tc.supported
			}
			got := probeMacOSImage(t.Context(), base, supported)
			if got.state != images.ProbeAbsent || got.model != nil || got.detail != tc.want {
				t.Fatalf("probe = %+v, want absent with %q", got, tc.want)
			}
		})
	}
}

func TestProbeMacOSImageCancellationNeverReportsMissingImage(t *testing.T) {
	t.Parallel()
	base := filepath.Join(t.TempDir(), images.MacOSDir)
	writeMacOSGeneration(t, base, "A", 1, 2048, 1)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	got := probeMacOSImage(ctx, base, supportAnyMacOSModel)
	if got.state != images.ProbeDeferred || !errors.Is(got.cause, context.Canceled) {
		t.Fatalf("probe with a canceled context = %+v, want deferred with context.Canceled", got)
	}
}
