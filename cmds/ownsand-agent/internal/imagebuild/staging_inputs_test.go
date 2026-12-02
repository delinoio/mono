// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
)

func TestMacOSStagingProtectsSelectedInputs(t *testing.T) {
	const contents = "selected input"
	const stale = "stale staging marker"
	for _, tc := range []struct {
		name string
		path func(t *testing.T, staging, outside, inside string) string
		flag string
	}{
		{"absolute IPSW", func(_ *testing.T, _, _, inside string) string { return inside }, "--ipsw"},
		{"absolute helper", func(_ *testing.T, _, _, inside string) string { return inside }, "--guest-binary"},
		{"relative IPSW", func(t *testing.T, staging, _, inside string) string {
			t.Chdir(filepath.Dir(staging))
			return filepath.Join(filepath.Base(staging), filepath.Base(inside))
		}, "--ipsw"},
		{"relative helper", func(t *testing.T, staging, _, inside string) string {
			t.Chdir(staging)
			return filepath.Base(inside)
		}, "--guest-binary"},
		{"link to staging input", func(t *testing.T, staging, _, inside string) string {
			return stageTestLink(t, inside, filepath.Join(filepath.Dir(staging), "input-link"))
		}, "--ipsw"},
		{"link through staging to outside", func(t *testing.T, staging, outside, _ string) string {
			insideLink := stageTestLink(t, outside, filepath.Join(staging, "inside-link"))
			return stageTestLink(t, insideLink, filepath.Join(filepath.Dir(staging), "outside-link"))
		}, "--ipsw"},
		{"parent link through staging to outside", func(t *testing.T, staging, outside, _ string) string {
			link := stageTestLink(t, filepath.Dir(outside), filepath.Join(staging, "out"))
			alias := stageTestLink(t, staging, filepath.Join(filepath.Dir(staging), "staging-link"))
			return filepath.Join(alias, filepath.Base(link), filepath.Base(outside))
		}, "--guest-binary"},
		{"parent link followed by dot dot", func(t *testing.T, staging, _, inside string) string {
			if runtime.GOOS == "windows" {
				t.Skip("Windows normalizes dot components before traversal")
			}
			subdir := filepath.Join(staging, "subdir")
			if err := os.Mkdir(subdir, 0o700); err != nil {
				t.Fatal(err)
			}
			alias := stageTestLink(t, subdir, filepath.Join(filepath.Dir(staging), "subdir-link"))
			return alias + "//../" + filepath.Base(inside)
		}, "--ipsw"},
		{"case alias", func(t *testing.T, staging, _, inside string) string {
			alias := filepath.Join(filepath.Dir(staging), strings.ToUpper(filepath.Base(staging)), filepath.Base(inside))
			if _, err := os.Stat(alias); errors.Is(err, os.ErrNotExist) {
				t.Skip("case-sensitive staging volume")
			} else if err != nil {
				t.Fatal(err)
			}
			return alias
		}, "--guest-binary"},
		{"Windows device path", func(t *testing.T, _, _, inside string) string {
			if runtime.GOOS != "windows" || len(filepath.VolumeName(inside)) != 2 {
				t.Skip("requires a Windows drive letter")
			}
			return `\\?\` + inside
		}, "--guest-binary"},
		{"sibling IPSW and external helper", func(_ *testing.T, _, outside, _ string) string { return outside }, ""},
		{"omitted IPSW", func(_ *testing.T, _, _, _ string) string { return "" }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), images.MacOSDir)
			staging := images.BuildDir(dir)
			inside := filepath.Join(staging, "input")
			outside := filepath.Join(staging+"-backup", "input")
			marker := filepath.Join(staging, "marker")
			for file, data := range map[string]string{inside: contents, outside: contents, marker: stale} {
				if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			input := tc.path(t, staging, outside, inside)
			opts := Options{IPSW: input, GuestBinary: outside}
			if tc.flag == "--guest-binary" {
				opts = Options{IPSW: outside, GuestBinary: input}
			}
			run := func(context.Context, string, ...string) ([]byte, error) {
				return []byte(emptyDiskInventory), nil
			}
			mounts := func() ([]string, error) { return nil, nil }
			called := false
			err := withMacOSBuildDir(t.Context(), dir, opts, slog.Default(), run, mounts, func(build string) error {
				called = true
				if _, err := os.Stat(build); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("stale marker after cleanup: %v", err)
				}
				return nil
			})
			if tc.flag == "" {
				if err != nil || !called {
					t.Fatalf("callback called = %t, build error = %v", called, err)
				}
				if got, err := os.ReadFile(outside); err != nil || string(got) != contents {
					t.Errorf("external input = %q, %v", got, err)
				}
				return
			}
			if called || err == nil || !strings.Contains(err.Error(), tc.flag) ||
				!strings.Contains(err.Error(), "move the input outside staging, update the path, and retry") {
				t.Fatalf("callback called = %t, build error = %v", called, err)
			}
			for file, expected := range map[string]string{inside: contents, input: contents, marker: stale} {
				if got, err := os.ReadFile(file); err != nil || string(got) != expected {
					t.Errorf("read %q = %q, %v", file, got, err)
				}
			}
		})
	}
}

func stageTestLink(t *testing.T, target, link string) string {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("cannot create symbolic link: %v", err)
		}
		t.Fatal(err)
	}
	return link
}

// The Windows build clears staging before it reads the ISO, so a --iso path
// that uses staging must stop the build with the ISO, links and targets intact.
func TestWindowsStagingProtectsISO(t *testing.T) {
	const contents = "windows iso"
	const stale = "stale staging marker"
	for _, tc := range []struct {
		name string
		// path returns the --iso path from the staging directory, a file in
		// staging, and a file in the sibling windows.build-backup directory.
		path func(t *testing.T, staging, inside, backup string) string
		// rejected is false for a path that must stay usable.
		rejected bool
	}{
		{"ISO inside staging", func(_ *testing.T, _, inside, _ string) string { return inside }, true},
		{"link inside staging to a sibling directory file", func(t *testing.T, staging, _, backup string) string {
			return stageTestLink(t, backup, filepath.Join(staging, "iso-link"))
		}, true},
		{"link outside staging to a staging file", func(t *testing.T, staging, inside, _ string) string {
			return stageTestLink(t, inside, filepath.Join(filepath.Dir(staging), "iso-link"))
		}, true},
		{"link chain through staging to a sibling directory file", func(t *testing.T, staging, _, backup string) string {
			hop := stageTestLink(t, backup, filepath.Join(staging, "hop"))
			return stageTestLink(t, hop, filepath.Join(filepath.Dir(staging), "iso-link"))
		}, true},
		{"ISO in a sibling directory", func(_ *testing.T, _, _, backup string) string { return backup }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			staging := filepath.Join(dir, "windows.build")
			inside := filepath.Join(staging, "windows.iso")
			backup := filepath.Join(dir, "windows.build-backup", "windows.iso")
			marker := filepath.Join(staging, "marker")
			for file, data := range map[string]string{inside: contents, backup: contents, marker: stale} {
				if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			iso := tc.path(t, staging, inside, backup)
			err := protectWindowsStagingInputs(staging, iso, "")
			if !tc.rejected {
				if err != nil {
					t.Fatalf("protectWindowsStagingInputs(%q) = %v, want nil", iso, err)
				}
				// The build clears staging next: only the old staging contents go.
				if err := os.RemoveAll(staging); err != nil {
					t.Fatal(err)
				}
				if got, err := os.ReadFile(iso); err != nil || string(got) != contents {
					t.Errorf("ISO after cleanup = %q, %v", got, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "--iso path") || !strings.Contains(err.Error(), "uses staging") ||
				!strings.Contains(err.Error(), strconv.Quote(iso)) {
				t.Fatalf("protectWindowsStagingInputs(%q) = %v, want the --iso uses-staging error", iso, err)
			}
			for file, expected := range map[string]string{inside: contents, backup: contents, iso: contents, marker: stale} {
				if got, err := os.ReadFile(file); err != nil || string(got) != expected {
					t.Errorf("read %q = %q, %v", file, got, err)
				}
			}
		})
	}
}
