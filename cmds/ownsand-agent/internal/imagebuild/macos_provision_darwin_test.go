// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo && arm64

package imagebuild

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
)

// TestInstallGuestHelperWritesTheGuestLicense runs the production install step
// against a temporary directory that stands in for the mounted Data volume.
//
//nolint:paralleltest // Not parallel: installTestGuestHelper replaces package-level seams.
func TestInstallGuestHelperWritesTheGuestLicense(t *testing.T) { //nolint:paralleltest // Not parallel: replaces runTool.
	mnt := t.TempDir()
	if err := installTestGuestHelper(t, mnt, os.Getgid()); err != nil {
		t.Fatal(err)
	}
	// Keep the documented destination independent of the installer's constant.
	licensePath := filepath.Join(mnt, "usr/local/share/licenses/ownsand-guest/LICENSE")
	got, err := os.ReadFile(licensePath)
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(guestLicenseSource)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, source) {
		t.Fatalf("the installed license differs from %s", guestLicenseSource)
	}
	info, err := os.Stat(licensePath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("license mode = %v, want 0644", info.Mode().Perm())
	}
	for path, mode := range map[string]os.FileMode{
		filepath.Join(mnt, filepath.FromSlash(macOSGuestBinary)): 0o755,
		licensePath: 0o644,
		filepath.Join(mnt, filepath.FromSlash(macOSGuestPlist)): 0o644,
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != mode {
			t.Errorf("%s mode = %04o, want %04o", path, info.Mode().Perm(), mode)
		}
	}
	installed, err := os.ReadFile(filepath.Join(mnt, filepath.FromSlash(macOSGuestBinary)))
	if err != nil || !bytes.Equal(installed, testGuestHelper) {
		t.Fatalf("the guest helper content is incorrect: %v", err)
	}
}

func TestWriteGuestFileCreatesDirectoriesWithExpectedMode(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process umask.
	if os.Geteuid() != 0 {
		t.Skip("writeGuestFile creates root-owned directories")
	}
	for _, umask := range []int{0o022, 0o077} {
		t.Run("umask_"+strconv.FormatInt(int64(umask), 8), func(t *testing.T) {
			mnt := t.TempDir()
			volume, err := os.OpenRoot(mnt)
			if err != nil {
				t.Fatal(err)
			}
			defer volume.Close()

			previousUmask := syscall.Umask(umask)
			defer syscall.Umask(previousUmask)
			if err := writeGuestFile(volume, "/usr/local/share/licenses/ownsand-guest/LICENSE", []byte("license"), 0o644); err != nil {
				t.Fatal(err)
			}

			for _, dir := range []string{
				"usr",
				"usr/local",
				"usr/local/share",
				"usr/local/share/licenses",
				"usr/local/share/licenses/ownsand-guest",
			} {
				info, err := os.Stat(filepath.Join(mnt, dir))
				if err != nil {
					t.Fatal(err)
				}
				if info.Mode().Perm() != 0o755 {
					t.Errorf("%s mode = %04o, want 0755 under umask %04o", dir, info.Mode().Perm(), umask)
				}
				if stat := info.Sys().(*syscall.Stat_t); stat.Uid != 0 || stat.Gid != 0 {
					t.Errorf("%s owner = %d:%d, want 0:0", dir, stat.Uid, stat.Gid)
				}
			}

			info, err := os.Stat(filepath.Join(mnt, "usr/local/share/licenses/ownsand-guest/LICENSE"))
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o644 {
				t.Errorf("license mode = %04o, want 0644", info.Mode().Perm())
			}
			if stat := info.Sys().(*syscall.Stat_t); stat.Uid != 0 || stat.Gid != 0 {
				t.Errorf("license owner = %d:%d, want 0:0", stat.Uid, stat.Gid)
			}
		})
	}
}

func TestWriteGuestFileAppliesDirectoryModeBeforeOwnershipFailure(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process umask.
	if os.Geteuid() == 0 {
		t.Skip("ownership changes succeed when writeGuestFile runs as root")
	}
	mnt := t.TempDir()
	volume, err := os.OpenRoot(mnt)
	if err != nil {
		t.Fatal(err)
	}
	defer volume.Close()

	previousUmask := syscall.Umask(0o077)
	defer syscall.Umask(previousUmask)
	if err := writeGuestFile(volume, "/usr/LICENSE", []byte("license"), 0o644); err == nil {
		t.Fatal("writeGuestFile succeeded without permission to set root ownership")
	}
	info, err := os.Stat(filepath.Join(mnt, "usr"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("directory mode after ownership failure = %04o, want 0755", info.Mode().Perm())
	}
}

func TestWriteGuestFileLeavesExistingDirectoryUnchanged(t *testing.T) {
	t.Parallel()
	if os.Geteuid() != 0 {
		t.Skip("writeGuestFile creates root-owned directories")
	}
	mnt := t.TempDir()
	existing := filepath.Join(mnt, "usr/local")
	if err := os.MkdirAll(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(existing, 0o711); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(existing, 12345, 12345); err != nil {
		t.Fatal(err)
	}

	volume, err := os.OpenRoot(mnt)
	if err != nil {
		t.Fatal(err)
	}
	defer volume.Close()
	if err := writeGuestFile(volume, "/usr/local/new/LICENSE", []byte("license"), 0o644); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(existing)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o711 {
		t.Errorf("existing directory mode = %04o, want 0711", info.Mode().Perm())
	}
	if stat := info.Sys().(*syscall.Stat_t); stat.Uid != 12345 || stat.Gid != 12345 {
		t.Errorf("existing directory owner = %d:%d, want 12345:12345", stat.Uid, stat.Gid)
	}
	created, err := os.Stat(filepath.Join(mnt, "usr/local/new"))
	if err != nil {
		t.Fatal(err)
	}
	if created.Mode().Perm() != 0o755 {
		t.Errorf("created directory mode = %04o, want 0755", created.Mode().Perm())
	}
	if stat := created.Sys().(*syscall.Stat_t); stat.Uid != 0 || stat.Gid != 0 {
		t.Errorf("created directory owner = %d:%d, want 0:0", stat.Uid, stat.Gid)
	}
}
