// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo && arm64

package imagebuild

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestInstallGuestHelperWritesTheGuestLicense runs the production install step
// against a temporary directory that stands in for the mounted Data volume.
//
//nolint:paralleltest // Not parallel: installTestGuestHelper replaces package-level seams.
func TestInstallGuestHelperWritesTheGuestLicense(t *testing.T) {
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
	installed, err := os.ReadFile(filepath.Join(mnt, filepath.FromSlash(macOSGuestBinary)))
	if err != nil || !bytes.Equal(installed, testGuestHelper) {
		t.Fatalf("the guest helper was not installed: %v", err)
	}
}
