// SPDX-License-Identifier: FSL-1.1-ALv2

package linux

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// guestLicenseInImage is the path of the guest helper license in the image.
const guestLicenseInImage = "usr/share/licenses/ownsand-guest/LICENSE"

// guestLicenseSource is the license file of the guest helper in the checkout.
const guestLicenseSource = "../../../ownsand-guest/LICENSE"

// stubMkfsRecordsTree stands in for mkfs.ext4. It records the license file
// below the -d tree and its permission bits, so a test can inspect what would
// enter the image without e2fsprogs.
const stubMkfsRecordsTree = `#!/usr/bin/env bash
set -eu
tree=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = -d ]; then tree="$2"; fi
  shift
done
license="$tree/` + guestLicenseInImage + `"
if [ -f "$license" ]; then
  cp -- "$license" "$STUB_MKFS_LICENSE"
  # GNU stat takes -c; BSD stat (macOS) takes -f and has no -c.
  { stat -c %a -- "$license" 2>/dev/null || stat -f %Lp -- "$license"; } > "$STUB_MKFS_LICENSE.mode"
fi
`

// withStubMkfs puts a recording mkfs.ext4 first on PATH and returns the file
// that receives the license copy.
func (b *rootfsBuild) withStubMkfs() string {
	b.t.Helper()
	if err := writeFixtureScript(filepath.Join(b.dir, "bin", "mkfs.ext4"), []byte(stubMkfsRecordsTree), 0o755); err != nil {
		b.t.Fatal(err)
	}
	if _, err := exec.LookPath("stat"); err != nil {
		b.t.Skipf("stat is not available: %v", err)
	}
	record := filepath.Join(b.dir, "license.recorded")
	b.env = append(b.env, "STUB_MKFS_LICENSE="+record)
	return record
}

func requireFileEquals(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s differs from the expected license (%d bytes, want %d)", path, len(got), len(want))
	}
}

func TestRootfsInstallsTheGuestLicenseFromTheCheckout(t *testing.T) {
	t.Parallel()
	b := newRootfsBuild(t)
	record := b.withStubMkfs()
	want, err := os.ReadFile(guestLicenseSource)
	if err != nil {
		t.Fatal(err)
	}
	out, err := b.run(stubApplets)
	if err != nil {
		t.Fatalf("the build failed: %v\n%s", err, out)
	}
	requireFileEquals(t, record, want)
	mode, err := os.ReadFile(record + ".mode")
	if err != nil || string(bytes.TrimSpace(mode)) != "644" {
		t.Fatalf("license mode = %q, %v; want 644", mode, err)
	}
}

func TestRootfsInstallsTheGuestLicenseNamedByTheEnvironment(t *testing.T) {
	t.Parallel()
	b := newRootfsBuild(t)
	record := b.withStubMkfs()
	// The container of build-image.sh has no checkout, so it names the license.
	named := filepath.Join(b.dir, "staged-license")
	want := []byte("staged license text\n")
	if err := os.WriteFile(named, want, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := b.run(stubApplets, "GUEST_LICENSE="+named)
	if err != nil {
		t.Fatalf("the build failed: %v\n%s", err, out)
	}
	requireFileEquals(t, record, want)
}

func TestRootfsInstallsTheGuestLicenseWhenItBuildsTheHelper(t *testing.T) {
	t.Parallel()
	b := newRootfsBuild(t)
	record := b.withStubMkfs()
	want, err := os.ReadFile(guestLicenseSource)
	if err != nil {
		t.Fatal(err)
	}
	// An empty GUEST_BINARY makes the script compile the helper.
	out, _, err := b.runRelative()
	if err != nil {
		t.Fatalf("the build failed: %v\n%s", err, out)
	}
	requireFileEquals(t, record, want)
}

func TestRootfsRejectsAMissingGuestLicenseAndKeepsTheOutput(t *testing.T) {
	t.Parallel()
	b := newRootfsBuild(t)
	b.withStubMkfs()
	if err := os.WriteFile(b.out, []byte("previous image"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := b.run(stubApplets, "GUEST_LICENSE="+filepath.Join(b.dir, "missing"))
	requireFailure(t, out, err)
	got, readErr := os.ReadFile(b.out)
	if readErr != nil || string(got) != "previous image" {
		t.Fatalf("output after a failed build = %q, %v; want the previous image", got, readErr)
	}
	b.requireNoScratch()
}

// TestRootfsImageContainsTheGuestLicense formats a real image and reads the
// license back from the file system.
func TestRootfsImageContainsTheGuestLicense(t *testing.T) {
	t.Parallel()
	requireMkfs(t)
	debugfs, err := exec.LookPath("debugfs")
	if err != nil {
		if _, statErr := os.Stat("/usr/sbin/debugfs"); statErr != nil {
			t.Skip("debugfs is not available")
		}
		debugfs = "/usr/sbin/debugfs"
	}
	b := newRootfsBuild(t)
	want, err := os.ReadFile(guestLicenseSource)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := b.run(stubApplets); err != nil {
		t.Fatalf("the build failed: %v\n%s", err, out)
	}
	got, err := exec.Command(debugfs, "-R", "cat /"+guestLicenseInImage, b.out).Output()
	if err != nil {
		t.Fatalf("debugfs could not read the license: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("the license in the image differs from %s (%d bytes, want %d)", guestLicenseSource, len(got), len(want))
	}
}
