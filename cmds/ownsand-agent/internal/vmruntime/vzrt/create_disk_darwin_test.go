// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestVirtualizationRejectsOversizedCopiedBaseDisk(t *testing.T) {
	t.Parallel()
	const requestedBytes = 1 << 30
	const replacementBytes = 2 << 30

	dir := t.TempDir()
	rootfs := filepath.Join(dir, "rootfs.ext4")
	replacement := filepath.Join(dir, "staged-rootfs.ext4")
	for path, size := range map[string]int64{rootfs: requestedBytes, replacement: replacementBytes} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(path, size); err != nil {
			t.Fatal(err)
		}
	}
	before, err := os.Stat(replacement)
	if err != nil {
		t.Fatal(err)
	}

	r, spec := linuxBaseImageCreateFixture(t, dir, rootfs)
	ops := vmCreateOps{
		cloneFile: func(src, dst string, _ int) error {
			if err := os.Rename(replacement, rootfs); err != nil {
				t.Fatal(err)
			}
			// Build the copy without clonefile(2) so the fixture does not depend
			// on TMPDIR living on an APFS volume: a sparse file of the source
			// size is equivalent for the size check under test.
			st, err := os.Stat(src)
			if err != nil {
				t.Fatal(err)
			}
			out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			if err := out.Truncate(st.Size()); err != nil {
				out.Close()
				t.Fatal(err)
			}
			if err := out.Close(); err != nil {
				t.Fatal(err)
			}
			return nil
		},
		growFile: func(string, int64) error {
			t.Fatal("create tried to grow the oversized copy")
			return nil
		},
	}
	got, err := r.createVM(t.Context(), spec, ops)
	want := fmt.Sprintf("requires %d bytes, but the request allocates %d bytes", replacementBytes, requestedBytes)
	if got != nil || !errors.Is(err, vmruntime.ErrUnsupported) || !strings.Contains(err.Error(), want) {
		t.Fatalf("create = %v, %v, want unsupported with %q", got, err, want)
	}
	if _, err := os.Stat(spec.Dir); !errors.Is(err, os.ErrNotExist) || len(r.vms) != 0 {
		t.Fatalf("failed create left a directory or VM: stat error %v, %d VMs", err, len(r.vms))
	}
	after, err := os.Stat(rootfs)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("create changed the replacement rootfs")
	}
}

func TestVirtualizationLinuxBaseImageCopy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		alias    bool
		cloneErr error
	}{
		{name: "native-alias", alias: true},
		{name: "native-direct"},
		{name: "streamed-alias", alias: true, cloneErr: unix.ENOTSUP},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			base := filepath.Join(dir, "rootfs.ext4")
			contents := []byte("disposable Linux root file system")
			if err := os.WriteFile(base, contents, 0o600); err != nil {
				t.Fatal(err)
			}
			before, err := os.Stat(base)
			if err != nil {
				t.Fatal(err)
			}
			rootfs := base
			if tc.alias {
				rootfs = filepath.Join(dir, "rootfs-alias.ext4")
				if err := os.Symlink(base, rootfs); err != nil {
					t.Fatal(err)
				}
			}
			r, spec := linuxBaseImageCreateFixture(t, dir, rootfs)
			stopBeforeBoot := errors.New("stop before boot")
			cloneAttempted, copied := false, false
			ops := vmCreateOps{
				cloneFile: func(src, dst string, flags int) error {
					cloneAttempted = true
					if tc.cloneErr != nil {
						return tc.cloneErr
					}
					if err := unix.Clonefile(src, dst, flags); err != nil {
						t.Fatalf("native clone failed (set TMPDIR to an APFS volume): %v", err)
					}
					return nil
				},
				growFile: func(disk string, size int64) error {
					copied = true
					st, err := os.Lstat(disk)
					if err != nil {
						t.Fatal(err)
					}
					if !st.Mode().IsRegular() || os.SameFile(before, st) {
						t.Fatal("sandbox disk must be a separate regular file")
					}
					if data, err := os.ReadFile(disk); err != nil || !bytes.Equal(data, contents) {
						t.Fatalf("sandbox disk contents = %q, error = %v", data, err)
					}
					if err := vmruntime.GrowDiskImage(disk, size); err != nil {
						t.Fatal(err)
					}
					st, err = os.Lstat(disk)
					if err != nil {
						t.Fatal(err)
					}
					if st.Size() != size {
						t.Fatalf("sandbox disk size = %d, want %d", st.Size(), size)
					}
					return stopBeforeBoot
				},
			}
			got, err := r.createVM(t.Context(), spec, ops)
			if got != nil || !errors.Is(err, stopBeforeBoot) || !cloneAttempted || !copied {
				t.Fatalf("create = %v, %v, want disk preparation followed by %v", got, err, stopBeforeBoot)
			}
			after, err := os.Stat(base)
			if err != nil {
				t.Fatal(err)
			}
			if !os.SameFile(before, after) || before.Size() != after.Size() {
				t.Fatal("create changed the base image identity or size")
			}
			if data, err := os.ReadFile(base); err != nil || !bytes.Equal(data, contents) {
				t.Fatalf("base image contents after sandbox disk growth = %q, error = %v", data, err)
			}
		})
	}
}

func TestVirtualizationLinuxBaseImageRejectsBadCopy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		clone func(string, string, int) error
		want  string
	}{
		{name: "missing copy", clone: func(string, string, int) error { return nil }, want: "stat copied base disk"},
		{name: "symlink copy", clone: func(src, dst string, _ int) error { return os.Symlink(src, dst) }, want: "copied base disk is not a regular file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			base := filepath.Join(dir, "rootfs.ext4")
			if err := os.WriteFile(base, []byte("base image"), 0o600); err != nil {
				t.Fatal(err)
			}
			r, spec := linuxBaseImageCreateFixture(t, dir, base)
			got, err := r.createVM(t.Context(), spec, vmCreateOps{
				cloneFile: tc.clone,
				growFile: func(string, int64) error {
					t.Fatal("create tried to grow an invalid copy")
					return nil
				},
			})
			if got != nil || err == nil || !strings.Contains(err.Error(), "prepare disk: "+tc.want) {
				t.Fatalf("create = %v, %v, want disk preparation error containing %q", got, err, tc.want)
			}
			if _, err := os.Lstat(spec.Dir); !errors.Is(err, os.ErrNotExist) || len(r.vms) != 0 {
				t.Fatalf("failed create left a directory or VM: stat error %v, %d VMs", err, len(r.vms))
			}
		})
	}
}

func linuxBaseImageCreateFixture(t *testing.T, dir, rootfs string) (*Runtime, vmruntime.Spec) {
	t.Helper()
	kernel := filepath.Join(dir, "vmlinux")
	if err := os.WriteFile(kernel, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r := &Runtime{
		opts:   Options{Kernel: kernel, Rootfs: rootfs, VMsDir: dir},
		logger: slog.Default(),
		vms:    make(map[string]*vm),
	}
	return r, vmruntime.Spec{
		SandboxID: "sandbox",
		Dir:       r.vmDir("sandbox"),
		GuestOS:   ownsandv1.GuestOs_GUEST_OS_LINUX,
		Resources: &ownsandv1.Resources{DiskGib: 1},
	}
}
