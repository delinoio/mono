// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo && arm64

package imagebuild

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
)

var testGuestHelper = []byte("guest helper")

// installTestGuestHelper runs the production install step on mnt. It replaces
// the diskutil call and gives the installed entries to the current user and
// gid, so that it needs no root.
func installTestGuestHelper(t *testing.T, mnt string, gid int) error {
	t.Helper()
	originalTool, originalUID, originalGID := runTool, guestOwnerUID, guestOwnerGID
	t.Cleanup(func() { runTool, guestOwnerUID, guestOwnerGID = originalTool, originalUID, originalGID })
	runTool = func(context.Context, string, ...string) ([]byte, error) { return nil, nil }
	guestOwnerUID, guestOwnerGID = os.Getuid(), gid

	helper := filepath.Join(t.TempDir(), "ownsand-guest")
	if err := os.WriteFile(helper, testGuestHelper, 0o600); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return installGuestHelper(context.Background(), mnt, "disk9s9", helper, logger)
}

// snapshotTree records the content and metadata of every entry below dir. The
// change time covers a mode or ownership change that keeps the same values.
func snapshotTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		var content []byte
		if info.Mode().IsRegular() {
			if content, err = os.ReadFile(p); err != nil {
				return err
			}
		}
		stat := info.Sys().(*syscall.Stat_t)
		entries[p] = strings.Join([]string{
			info.Mode().String(), string(content),
			info.ModTime().String(), fmt.Sprint(stat.Ctimespec),
		}, "|")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

//nolint:paralleltest // Not parallel: the test replaces package-level seams.
func TestInstallGuestHelperRefusesDestinationsOutsideTheVolume(t *testing.T) { //nolint:paralleltest // Not parallel: replaces runTool.
	// Each destination, and each directory above it, is a place where the
	// volume can hold a symbolic link.
	links := map[string]string{}
	for _, destination := range []string{"/private/var/db/.AppleSetupDone", macOSGuestBinary, macOSGuestLicense, macOSGuestPlist} {
		name := strings.TrimPrefix(destination, "/")
		for p := name; p != "."; p = filepath.Dir(p) {
			links[p] = name
		}
	}
	for link, name := range links {
		for _, kind := range []string{"absolute", "relative"} {
			t.Run(kind+" link at "+link, func(t *testing.T) {
				base := t.TempDir()
				mnt, outside := filepath.Join(base, "mnt"), filepath.Join(base, "outside")
				victim := filepath.Join(outside, name)
				linkPath := filepath.Join(mnt, link)
				for _, dir := range []string{filepath.Dir(victim), filepath.Dir(linkPath)} {
					if err := os.MkdirAll(dir, 0o700); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(victim, []byte("host file"), 0o600); err != nil {
					t.Fatal(err)
				}
				target := filepath.Join(outside, link)
				if kind == "relative" {
					var err error
					if target, err = filepath.Rel(filepath.Dir(linkPath), target); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.Symlink(target, linkPath); err != nil {
					t.Fatal(err)
				}
				before := snapshotTree(t, outside)

				err := installTestGuestHelper(t, mnt, os.Getgid())
				if err == nil || !strings.Contains(err.Error(), "path escapes from parent") {
					t.Fatalf("install error = %v, want a path that escapes the volume", err)
				}
				if after := snapshotTree(t, outside); !reflect.DeepEqual(before, after) {
					t.Fatalf("the install changed files outside the volume:\nbefore %v\nafter  %v", before, after)
				}
			})
		}
	}
}

// TestInstallGuestHelperInstallsEveryGuestFile checks an ordinary volume. It
// prefers a group that differs from the one new entries inherit, so that a
// missing ownership change shows.
//
//nolint:paralleltest // Not parallel: the test replaces package-level seams.
func TestInstallGuestHelperInstallsEveryGuestFile(t *testing.T) { //nolint:paralleltest // Not parallel: replaces runTool.
	mnt := t.TempDir()
	info, err := os.Stat(mnt)
	if err != nil {
		t.Fatal(err)
	}
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	gid := os.Getgid()
	if i := slices.IndexFunc(groups, func(g int) bool { return g != int(info.Sys().(*syscall.Stat_t).Gid) }); i >= 0 {
		gid = groups[i]
	}
	// A link that stays inside the volume still resolves.
	if err := os.MkdirAll(filepath.Join(mnt, "usr", "local", "helpers"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("helpers", filepath.Join(mnt, "usr", "local", "libexec")); err != nil {
		t.Fatal(err)
	}

	if err := installTestGuestHelper(t, mnt, gid); err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct {
		path    string
		content []byte
		mode    os.FileMode
	}{
		{"/private/var/db/.AppleSetupDone", nil, 0o644},
		{macOSGuestBinary, testGuestHelper, 0o755},
		{macOSGuestLicense, guestLicense, 0o644},
		{macOSGuestPlist, []byte(macOSGuestDaemon), 0o644},
	} {
		p := filepath.Join(mnt, filepath.FromSlash(want.path))
		content, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(content, want.content) {
			t.Errorf("%s content = %q, want %q", want.path, content, want.content)
		}
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode() != want.mode {
			t.Errorf("%s mode = %v, want %v", want.path, info.Mode(), want.mode)
		}
		if got := int(info.Sys().(*syscall.Stat_t).Gid); got != gid {
			t.Errorf("%s group = %d, want %d", want.path, got, gid)
		}
	}
	// The install creates this directory, so it owns it too.
	created, err := os.Stat(filepath.Join(mnt, "usr", "local", "share", "licenses"))
	if err != nil {
		t.Fatal(err)
	}
	if got := int(created.Sys().(*syscall.Stat_t).Gid); got != gid {
		t.Errorf("created directory group = %d, want %d", got, gid)
	}
}
