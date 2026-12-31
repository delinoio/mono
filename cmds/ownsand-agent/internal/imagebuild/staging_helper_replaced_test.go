// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// helperBuildRunner runs the preflight of one guest OS for a --guest-binary
// path and reports whether the build went past it.
type helperBuildRunner struct {
	name  string
	dir   string // image directory name below the image root
	build func(t *testing.T, dir, helper string) (proceeded bool, err error)
}

func helperBuildRunners() []helperBuildRunner {
	return []helperBuildRunner{
		{name: "macOS", dir: images.MacOSDir, build: func(t *testing.T, dir, helper string) (bool, error) {
			run := func(context.Context, string, ...string) ([]byte, error) {
				return []byte(emptyDiskInventory), nil
			}
			mounts := func() ([]string, error) { return nil, nil }
			called := false
			err := withMacOSBuildDir(t.Context(), dir, Options{GuestBinary: helper}, slog.Default(), run, mounts, func(string) error {
				called = true
				return nil
			})
			return called, err
		}},
		{name: "Windows", dir: images.WindowsDir, build: func(_ *testing.T, dir, helper string) (bool, error) {
			err := protectWindowsStagingInputs(dir, images.BuildDir(dir), "", helper)
			return err == nil, err
		}},
	}
}

// Publication removes the installed image, its backup and the invalid
// directory that recovery leaves behind, so a --guest-binary helper inside any
// of them must stop both builds before staging changes. A helper in a sibling
// directory stays usable.
func TestReplacedImageProtectsGuestBinary(t *testing.T) { //nolint:paralleltest // Not parallel: t.Chdir changes the working directory.
	const contents = "operator guest helper"
	const stale = "stale staging marker"
	for _, runner := range helperBuildRunners() {
		for _, tc := range []struct {
			name string
			// path returns the --guest-binary path from the installed image
			// directory, its backup directory, the invalid directory and a
			// directory outside all of them.
			path func(t *testing.T, installed, backup, invalid, outside string) string
			// conflict names the replaced directory that the error must
			// report; nil means that the helper stays usable.
			conflict func(installed, backup, invalid string) string
		}{
			{name: "helper inside the installed image", path: func(_ *testing.T, installed, _, _, _ string) string {
				return filepath.Join(installed, "ownsand-guest")
			}, conflict: func(installed, _, _ string) string { return installed }},
			{name: "helper inside the backup image", path: func(_ *testing.T, _, backup, _, _ string) string {
				return filepath.Join(backup, "ownsand-guest")
			}, conflict: func(_, backup, _ string) string { return backup }},
			{name: "helper inside the invalid directory", path: func(_ *testing.T, _, _, invalid, _ string) string {
				return filepath.Join(invalid, "ownsand-guest")
			}, conflict: func(_, _, invalid string) string { return invalid }},
			{name: "link to the installed helper", path: func(t *testing.T, installed, _, _, outside string) string {
				return stageTestLink(t, filepath.Join(installed, "ownsand-guest"), filepath.Join(outside, "alias-installed"))
			}, conflict: func(installed, _, _ string) string { return installed }},
			{name: "link to the backup helper", path: func(t *testing.T, _, backup, _, outside string) string {
				return stageTestLink(t, filepath.Join(backup, "ownsand-guest"), filepath.Join(outside, "alias-backup"))
			}, conflict: func(_, backup, _ string) string { return backup }},
			{name: "link to the invalid helper", path: func(t *testing.T, _, _, invalid, outside string) string {
				return stageTestLink(t, filepath.Join(invalid, "ownsand-guest"), filepath.Join(outside, "alias-invalid"))
			}, conflict: func(_, _, invalid string) string { return invalid }},
			{name: "link to the invalid directory", path: func(t *testing.T, _, _, invalid, outside string) string {
				return filepath.Join(stageTestLink(t, invalid, filepath.Join(outside, "invalid-link")), "ownsand-guest")
			}, conflict: func(_, _, invalid string) string { return invalid }},
			{name: "relative path into the invalid directory", path: func(t *testing.T, installed, _, invalid, _ string) string {
				t.Chdir(filepath.Dir(installed))
				return filepath.Join(filepath.Base(invalid), "ownsand-guest")
			}, conflict: func(_, _, invalid string) string { return invalid }},
			{name: "helper in a sibling directory", path: func(_ *testing.T, _, _, _, outside string) string {
				return filepath.Join(outside, "ownsand-guest")
			}},
			{name: "link to a sibling directory", path: func(t *testing.T, _, _, _, outside string) string {
				return stageTestLink(t, filepath.Join(outside, "ownsand-guest"), filepath.Join(outside, "alias"))
			}},
		} {
			t.Run(runner.name+"/"+tc.name, func(t *testing.T) {
				root := t.TempDir()
				dir := filepath.Join(root, runner.dir)
				backup := images.OldDir(dir)
				invalid := images.InvalidDir(dir)
				outside := filepath.Join(root, "outside")
				marker := filepath.Join(images.BuildDir(dir), "marker")
				files := map[string]string{
					filepath.Join(dir, "ownsand-guest"):     contents,
					filepath.Join(dir, "disk.img"):          "installed disk",
					filepath.Join(backup, "ownsand-guest"):  contents,
					filepath.Join(invalid, "ownsand-guest"): contents,
					filepath.Join(outside, "ownsand-guest"): contents,
					marker:                                  stale,
				}
				for file, data := range files {
					if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				helper := tc.path(t, dir, backup, invalid, outside)
				proceeded, err := runner.build(t, dir, helper)
				if tc.conflict == nil {
					if err != nil || !proceeded {
						t.Fatalf("build proceeded = %t, error = %v, want the helper accepted", proceeded, err)
					}
					if got, err := os.ReadFile(helper); err != nil || string(got) != contents {
						t.Errorf("read the selected helper %q = %q, %v", helper, got, err)
					}
					return
				}
				want := tc.conflict(dir, backup, invalid)
				if proceeded || err == nil || !strings.Contains(err.Error(), "--guest-binary") ||
					!strings.Contains(err.Error(), strconv.Quote(helper)) ||
					!strings.Contains(err.Error(), strconv.Quote(want)) ||
					!strings.Contains(err.Error(), "move the input outside it, update the path, and retry") {
					t.Fatalf("build proceeded = %t, error = %v, want the replaced-path error naming %q", proceeded, err, want)
				}
				// A rejected build changes nothing: the helper, the image
				// directories and the staging marker keep their exact bytes.
				for file, expected := range files {
					if got, err := os.ReadFile(file); err != nil || string(got) != expected {
						t.Errorf("read %q = %q, %v", file, got, err)
					}
				}
				if got, err := os.ReadFile(helper); err != nil || string(got) != contents {
					t.Errorf("read the selected helper %q = %q, %v", helper, got, err)
				}
			})
		}
	}
}

// A helper that the preflight accepts must still exist after a build
// publishes a staged image over an installed image, its backup and a
// recovery directory.
func TestPublicationKeepsSiblingGuestBinary(t *testing.T) {
	t.Parallel()
	const contents = "operator guest helper"
	root := t.TempDir()
	dir := filepath.Join(root, images.WindowsDir)
	outside := filepath.Join(root, "outside")
	helper := filepath.Join(outside, "ownsand-guest")
	for _, file := range []string{
		helper,
		filepath.Join(dir, "disk.vhdx"),
		filepath.Join(images.OldDir(dir), "disk.vhdx"),
		filepath.Join(images.InvalidDir(dir), "disk.vhdx"),
	} {
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Publish over a complete installed image, so Install does not restore
	// the backup.
	build := images.BuildDir(dir)
	if err := os.MkdirAll(build, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(build, images.WindowsDisk), []byte("staged disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := images.WriteMetadata(build, images.Metadata{GuestOS: ownsandv1.GuestOs_GUEST_OS_WINDOWS, BuiltAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if err := protectWindowsStagingInputs(dir, build, "", helper); err != nil {
		t.Fatalf("protectWindowsStagingInputs(%q) = %v, want nil", helper, err)
	}
	if err := images.Install(t.Context(), dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(helper); err != nil || string(got) != contents {
		t.Errorf("read the helper %q after publication = %q, %v", helper, got, err)
	}
	for _, removed := range []string{images.OldDir(dir), images.InvalidDir(dir)} {
		if _, err := os.Stat(removed); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stat %q after publication = %v, want not exist", removed, err)
		}
	}
}
