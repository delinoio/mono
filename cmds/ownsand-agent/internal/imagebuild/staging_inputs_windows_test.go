// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build windows

package imagebuild

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
)

// makeTestJunction creates a directory junction with cmd's mklink /J, which
// needs no elevation. Go reports the result as ModeIrregular.
func makeTestJunction(t *testing.T, target, junction string) string {
	t.Helper()
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junction, target).CombinedOutput(); err != nil {
		t.Skipf("cannot create directory junction: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = os.Remove(junction) })
	return junction
}

// A directory junction is a mount-point reparse point, not a symbolic link.
// The build clears staging before it reads the ISO, so a --iso path that
// reaches staging through a junction must stop the build with the ISO, the
// junction and their targets intact.
func TestWindowsStagingProtectsISOThroughJunction(t *testing.T) {
	const contents = "windows iso"
	const stale = "stale staging marker"
	for _, tc := range []struct {
		name string
		// path returns the --iso path from the staging directory, the
		// sibling backup directory (the directory that holds the seeded backup ISO)
		// and a directory outside both.
		path     func(t *testing.T, staging, backupDir, outside string) string
		rejected bool
	}{
		{"junction outside staging to staging", func(t *testing.T, staging, _, outside string) string {
			return filepath.Join(makeTestJunction(t, staging, filepath.Join(outside, "staging-junction")), "windows.iso")
		}, true},
		{"junction chain through a symbolic link to staging", func(t *testing.T, staging, _, outside string) string {
			link := stageTestLink(t, staging, filepath.Join(outside, "staging-link"))
			return filepath.Join(makeTestJunction(t, link, filepath.Join(outside, "chain-junction")), "windows.iso")
		}, true},
		{"junction inside staging to a sibling directory", func(t *testing.T, staging, backupDir, _ string) string {
			return filepath.Join(makeTestJunction(t, backupDir, filepath.Join(staging, "backup-junction")), "windows.iso")
		}, true},
		{"junction to an external directory", func(t *testing.T, _, _, outside string) string {
			external := filepath.Join(outside, "external")
			if err := os.MkdirAll(external, 0o700); err != nil {
				t.Fatal(err)
			}
			iso := filepath.Join(external, "windows.iso")
			if err := os.WriteFile(iso, []byte(contents), 0o600); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(makeTestJunction(t, external, filepath.Join(outside, "external-junction")), "windows.iso")
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			staging := filepath.Join(dir, "windows.build")
			inside := filepath.Join(staging, "windows.iso")
			backup := filepath.Join(dir, "windows.build-backup", "windows.iso")
			marker := filepath.Join(staging, "marker")
			outside := filepath.Join(dir, "outside")
			for file, data := range map[string]string{inside: contents, backup: contents, marker: stale} {
				if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.MkdirAll(outside, 0o700); err != nil {
				t.Fatal(err)
			}
			iso := tc.path(t, staging, filepath.Dir(backup), outside)
			// The selected input must resolve to the seeded ISO before the call, so
			// a wrong fixture path cannot pass by naming a missing file.
			checkSelectedISO := func(stage string) {
				t.Helper()
				if got, err := os.ReadFile(iso); err != nil || string(got) != contents {
					t.Fatalf("selected --iso %q %s = %q, %v, want %q", iso, stage, got, err, contents)
				}
			}
			checkSelectedISO("before the call")
			err := protectWindowsStagingInputs(filepath.Join(dir, images.WindowsDir), staging, iso, "")
			if !tc.rejected {
				if err != nil {
					t.Fatalf("protectWindowsStagingInputs(%q) = %v, want nil", iso, err)
				}
				checkSelectedISO("after the call")
				return
			}
			if err == nil || !strings.Contains(err.Error(), "--iso path") || !strings.Contains(err.Error(), "uses staging") ||
				!strings.Contains(err.Error(), strconv.Quote(iso)) {
				t.Fatalf("protectWindowsStagingInputs(%q) = %v, want the --iso uses-staging error", iso, err)
			}
			for file, expected := range map[string]string{inside: contents, backup: contents, marker: stale} {
				if got, err := os.ReadFile(file); err != nil || string(got) != expected {
					t.Errorf("read %q = %q, %v", file, got, err)
				}
			}
			// Reading through the selected path also proves the junction survived.
			checkSelectedISO("after the rejection")
		})
	}
}
