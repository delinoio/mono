// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo && arm64

package imagebuild

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
)

// TestInstallGuestHelperWritesTheGuestLicense runs the production install step
// against a temporary directory that stands in for the mounted Data volume. It
// replaces the diskutil call. writeGuestFile makes new files and directories
// owned by root, so the test needs root and skips otherwise.
//
//nolint:paralleltest // Not parallel: the test replaces the package-level runTool seam.
func TestInstallGuestHelperWritesTheGuestLicense(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the guest disk install makes root-owned files; run the test as root")
	}
	original := runTool
	t.Cleanup(func() { runTool = original })
	runTool = func(context.Context, string, ...string) ([]byte, error) { return nil, nil }

	mnt := t.TempDir()
	guest := bytes.Repeat([]byte{0xCF}, 321)
	guestPath := filepath.Join(t.TempDir(), "ownsand-guest")
	if err := os.WriteFile(guestPath, guest, 0o600); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := installGuestHelper(context.Background(), mnt, "disk9s9", guestPath, logger); err != nil {
		t.Fatal(err)
	}
	licensePath := filepath.Join(mnt, filepath.FromSlash(macOSGuestLicense))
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
	if err != nil || !bytes.Equal(installed, guest) {
		t.Fatalf("the guest helper was not installed beside the license: %v", err)
	}
}
