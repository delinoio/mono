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

func TestMacOSStagingProtectsSelectedInputs(t *testing.T) { //nolint:paralleltest // Not parallel: t.Chdir changes the working directory.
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
	t.Parallel()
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
			err := protectWindowsStagingInputs(filepath.Join(dir, images.WindowsDir), staging, iso, "")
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

// Publication removes the installed image, its backup and the recovery
// directory after the exchange, so an explicit --ipsw inside any of them must stop the build before staging
// changes and before the installed image is replaced.
func TestMacOSReplacedImageProtectsIPSW(t *testing.T) { //nolint:paralleltest // Not parallel: t.Chdir changes the working directory.
	const contents = "operator restore image"
	const stale = "stale staging marker"
	for _, tc := range []struct {
		name string
		// path returns the --ipsw path from the installed image directory,
		// its backup directory and a directory outside both. The recovery
		// directory comes from images.InvalidDir(installed).
		path func(t *testing.T, installed, backup, outside string) string
		// firstInstall omits the installed image directory.
		firstInstall bool
		// conflict names the replaced directory that the error must report.
		conflict func(installed, backup string) string
	}{
		{name: "IPSW inside the installed image", path: func(_ *testing.T, installed, _, _ string) string {
			return filepath.Join(installed, "restore.ipsw")
		}, conflict: func(installed, _ string) string { return installed }},
		{name: "IPSW inside the backup image", path: func(_ *testing.T, _, backup, _ string) string {
			return filepath.Join(backup, "restore.ipsw")
		}, conflict: func(_, backup string) string { return backup }},
		{name: "link to the installed IPSW", path: func(t *testing.T, installed, _, outside string) string {
			return stageTestLink(t, filepath.Join(installed, "restore.ipsw"), filepath.Join(outside, "alias.ipsw"))
		}, conflict: func(installed, _ string) string { return installed }},
		{name: "link to the installed directory", path: func(t *testing.T, installed, _, outside string) string {
			return filepath.Join(stageTestLink(t, installed, filepath.Join(outside, "installed-link")), "restore.ipsw")
		}, conflict: func(installed, _ string) string { return installed }},
		{name: "IPSW inside the recovery directory", path: func(_ *testing.T, installed, _, _ string) string {
			return filepath.Join(images.InvalidDir(installed), "restore.ipsw")
		}, conflict: func(installed, _ string) string { return images.InvalidDir(installed) }},
		{name: "link to the recovery IPSW", path: func(t *testing.T, installed, _, outside string) string {
			return stageTestLink(t, filepath.Join(images.InvalidDir(installed), "restore.ipsw"), filepath.Join(outside, "alias.ipsw"))
		}, conflict: func(installed, _ string) string { return images.InvalidDir(installed) }},
		{name: "dot dot through the recovery directory", path: func(t *testing.T, installed, _, outside string) string {
			if runtime.GOOS == "windows" {
				t.Skip("Windows normalizes dot components before traversal")
			}
			sub := filepath.Join(images.InvalidDir(installed), "sub")
			if err := os.Mkdir(sub, 0o700); err != nil {
				t.Fatal(err)
			}
			alias := stageTestLink(t, sub, filepath.Join(outside, "invalid-sub-link"))
			return alias + "//../restore.ipsw"
		}, conflict: func(installed, _ string) string { return images.InvalidDir(installed) }},
		{name: "link chain to the backup IPSW", path: func(t *testing.T, _, backup, outside string) string {
			hop := stageTestLink(t, filepath.Join(backup, "restore.ipsw"), filepath.Join(outside, "hop"))
			return stageTestLink(t, hop, filepath.Join(outside, "alias.ipsw"))
		}, conflict: func(_, backup string) string { return backup }},
		{name: "dot dot through the installed image", path: func(t *testing.T, installed, _, outside string) string {
			if runtime.GOOS == "windows" {
				t.Skip("Windows normalizes dot components before traversal")
			}
			sub := filepath.Join(installed, "sub")
			if err := os.Mkdir(sub, 0o700); err != nil {
				t.Fatal(err)
			}
			alias := stageTestLink(t, sub, filepath.Join(outside, "sub-link"))
			return alias + "//../restore.ipsw"
		}, conflict: func(installed, _ string) string { return installed }},
		{name: "relative path into the installed image", path: func(t *testing.T, installed, _, _ string) string {
			t.Chdir(filepath.Dir(installed))
			return filepath.Join(filepath.Base(installed), "restore.ipsw")
		}, conflict: func(installed, _ string) string { return installed }},
		{name: "IPSW in a separate directory", path: func(_ *testing.T, _, _, outside string) string {
			return filepath.Join(outside, "restore.ipsw")
		}},
		{name: "link to a separate directory", path: func(t *testing.T, _, _, outside string) string {
			return stageTestLink(t, filepath.Join(outside, "restore.ipsw"), filepath.Join(outside, "alias.ipsw"))
		}},
		{name: "downloaded restore image", path: func(*testing.T, string, string, string) string { return "" }},
		{name: "first install", firstInstall: true, path: func(_ *testing.T, installed, _, _ string) string {
			return filepath.Join(installed, "restore.ipsw")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, images.MacOSDir)
			backup := images.OldDir(dir)
			outside := filepath.Join(root, "outside")
			staging := images.BuildDir(dir)
			marker := filepath.Join(staging, "marker")
			files := map[string]string{
				filepath.Join(backup, "restore.ipsw"):                 contents,
				filepath.Join(images.InvalidDir(dir), "restore.ipsw"): contents,
				filepath.Join(outside, "restore.ipsw"):                contents,
				marker:                                                stale,
			}
			if !tc.firstInstall {
				files[filepath.Join(dir, "restore.ipsw")] = contents
				files[filepath.Join(dir, "disk.img")] = "installed disk"
			}
			for file, data := range files {
				if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.firstInstall {
				// The first install has no image to replace, so even a path
				// under the future image directory is left to the loader.
				if err := os.RemoveAll(backup); err != nil {
					t.Fatal(err)
				}
			}
			ipsw := tc.path(t, dir, backup, outside)
			run := func(context.Context, string, ...string) ([]byte, error) {
				return []byte(emptyDiskInventory), nil
			}
			mounts := func() ([]string, error) { return nil, nil }
			called := false
			err := withMacOSBuildDir(t.Context(), dir, Options{IPSW: ipsw}, slog.Default(), run, mounts, func(string) error {
				called = true
				if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("stale marker after cleanup: %v", err)
				}
				return nil
			})
			if tc.conflict == nil {
				if err != nil || !called {
					t.Fatalf("callback called = %t, build error = %v", called, err)
				}
				if got, err := os.ReadFile(filepath.Join(outside, "restore.ipsw")); err != nil || string(got) != contents {
					t.Errorf("external IPSW = %q, %v", got, err)
				}
				return
			}
			want := tc.conflict(dir, backup)
			if called || err == nil || !strings.Contains(err.Error(), "--ipsw") ||
				!strings.Contains(err.Error(), strconv.Quote(ipsw)) ||
				!strings.Contains(err.Error(), strconv.Quote(want)) ||
				!strings.Contains(err.Error(), "move the input outside it, update the path, and retry") {
				t.Fatalf("callback called = %t, build error = %v, want the replaced-path error naming %q", called, err, want)
			}
			// Nothing changed: staging, the installed image, the backup and
			// the IPSW keep their exact bytes.
			for file, expected := range files {
				if got, err := os.ReadFile(file); err != nil || string(got) != expected {
					t.Errorf("read %q = %q, %v", file, got, err)
				}
			}
			if got, err := os.ReadFile(ipsw); err != nil || string(got) != contents {
				t.Errorf("read the selected IPSW %q = %q, %v", ipsw, got, err)
			}
		})
	}
}

// Publication removes the installed Windows image and its backup, so an
// explicit --iso inside either one must stop the build before staging changes.
func TestWindowsReplacedImageProtectsISO(t *testing.T) {
	t.Parallel()
	const contents = "operator ISO"
	const stale = "stale staging marker"
	for _, tc := range []struct {
		name string
		// path returns the --iso path from the installed image directory,
		// its backup directory and a directory outside both.
		path func(t *testing.T, installed, backup, outside string) string
		// conflict names the replaced directory that the error must report;
		// nil means that the ISO stays usable.
		conflict func(installed, backup string) string
	}{
		{name: "ISO inside the installed image", path: func(_ *testing.T, installed, _, _ string) string {
			return filepath.Join(installed, "windows.iso")
		}, conflict: func(installed, _ string) string { return installed }},
		{name: "ISO inside the backup image", path: func(_ *testing.T, _, backup, _ string) string {
			return filepath.Join(backup, "windows.iso")
		}, conflict: func(_, backup string) string { return backup }},
		{name: "ISO inside the recovery directory", path: func(_ *testing.T, installed, _, _ string) string {
			return filepath.Join(images.InvalidDir(installed), "media", "setup.iso")
		}, conflict: func(installed, _ string) string { return images.InvalidDir(installed) }},
		{name: "link to the recovery directory ISO", path: func(t *testing.T, installed, _, outside string) string {
			return stageTestLink(t, filepath.Join(images.InvalidDir(installed), "media", "setup.iso"), filepath.Join(outside, "alias.iso"))
		}, conflict: func(installed, _ string) string { return images.InvalidDir(installed) }},
		{name: "ISO in a sibling of the recovery directory", path: func(_ *testing.T, installed, _, _ string) string {
			return filepath.Join(images.InvalidDir(installed)+"-backup", "setup.iso")
		}},
		{name: "link to the installed ISO", path: func(t *testing.T, installed, _, outside string) string {
			return stageTestLink(t, filepath.Join(installed, "windows.iso"), filepath.Join(outside, "alias.iso"))
		}, conflict: func(installed, _ string) string { return installed }},
		{name: "link to the backup ISO", path: func(t *testing.T, _, backup, outside string) string {
			return stageTestLink(t, filepath.Join(backup, "windows.iso"), filepath.Join(outside, "alias.iso"))
		}, conflict: func(_, backup string) string { return backup }},
		{name: "ISO in a separate directory", path: func(_ *testing.T, _, _, outside string) string {
			return filepath.Join(outside, "windows.iso")
		}},
		{name: "link to a separate directory", path: func(t *testing.T, _, _, outside string) string {
			return stageTestLink(t, filepath.Join(outside, "windows.iso"), filepath.Join(outside, "alias.iso"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, images.WindowsDir)
			backup := images.OldDir(dir)
			outside := filepath.Join(root, "outside")
			staging := images.BuildDir(dir)
			files := map[string]string{
				filepath.Join(dir, "windows.iso"):                            contents,
				filepath.Join(dir, "disk.vhdx"):                              "installed disk",
				filepath.Join(backup, "windows.iso"):                         contents,
				filepath.Join(outside, "windows.iso"):                        contents,
				filepath.Join(staging, "marker"):                             stale,
				filepath.Join(images.InvalidDir(dir), "media", "setup.iso"):  contents,
				filepath.Join(images.InvalidDir(dir)+"-backup", "setup.iso"): contents,
			}
			for file, data := range files {
				if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			iso := tc.path(t, dir, backup, outside)
			err := protectWindowsStagingInputs(dir, staging, iso, "")
			if tc.conflict == nil {
				if err != nil {
					t.Fatalf("protectWindowsStagingInputs(%q) = %v, want nil", iso, err)
				}
				return
			}
			want := tc.conflict(dir, backup)
			if err == nil || !strings.Contains(err.Error(), "--iso") ||
				!strings.Contains(err.Error(), strconv.Quote(iso)) ||
				!strings.Contains(err.Error(), strconv.Quote(want)) ||
				!strings.Contains(err.Error(), "move the input outside it, update the path, and retry") {
				t.Fatalf("protectWindowsStagingInputs(%q) = %v, want the replaced-path error naming %q", iso, err, want)
			}
			for file, expected := range files {
				if got, err := os.ReadFile(file); err != nil || string(got) != expected {
					t.Errorf("read %q = %q, %v", file, got, err)
				}
			}
		})
	}
}

// Only Windows treats an irregular entry as a possible directory junction.
func TestWindowsJunctionCandidate(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	info, err := os.Lstat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if windowsJunctionCandidate(info) {
		t.Errorf("regular directory %q is a junction candidate", dir)
	}
	if got := windowsJunctionCandidate(irregularInfo{info}); got != (runtime.GOOS == "windows") {
		t.Errorf("irregular entry candidate = %t on %s", got, runtime.GOOS)
	}
}

type irregularInfo struct{ os.FileInfo }

func (irregularInfo) Mode() os.FileMode { return os.ModeIrregular }
