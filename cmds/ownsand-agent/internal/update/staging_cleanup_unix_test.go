// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package update

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
)

const (
	stagingExeName      = "ownsand-agent"
	stagingStagedName   = "ownsand-agent.new"
	stagingFragmentName = ".ownsand-agent.new.tmp-123456"
)

// stagingFixture creates an executable directory with the running executable
// and returns it with a separate, opened state store.
func stagingFixture(t *testing.T) (exe string, st *store.Store) {
	t.Helper()
	dir := t.TempDir()
	exe = filepath.Join(dir, stagingExeName)
	if err := os.WriteFile(exe, []byte("running executable"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(exe, 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return exe, st
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	slices.Sort(names)
	return names
}

func TestNewRemovesAbandonedExecutableStaging(t *testing.T) {
	t.Parallel()
	exe, st := stagingFixture(t)
	dir := filepath.Dir(exe)
	staged := filepath.Join(dir, stagingStagedName)
	fragment := filepath.Join(dir, stagingFragmentName)
	if err := os.WriteFile(staged, []byte("complete staged executable"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fragment, []byte("fragment"), 0o600); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	opts := Options{
		Store:     st,
		Installer: ExecutableInstaller{Path: exe},
		Logger:    slog.New(slog.NewJSONHandler(&logs, nil)),
	}
	// The second start finds nothing to remove and must not fail.
	for start := 1; start <= 2; start++ {
		if _, err := New(opts); err != nil {
			t.Fatalf("start %d: %v", start, err)
		}
		if got := dirNames(t, dir); !slices.Equal(got, []string{stagingExeName}) {
			t.Fatalf("start %d: executable directory = %v", start, got)
		}
		if got := readString(t, exe); got != "running executable" {
			t.Fatalf("start %d: executable bytes = %q", start, got)
		}
		info, err := os.Stat(exe)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o755 {
			t.Fatalf("start %d: executable mode = %v", start, info.Mode())
		}
	}
	out := logs.String()
	if strings.Count(out, "abandoned update staging file removed") != 2 {
		t.Fatalf("logs do not record both removals exactly once:\n%s", out)
	}
	if strings.Contains(out, `"level":"WARN"`) || strings.Contains(out, `"level":"ERROR"`) {
		t.Fatalf("a clean cleanup logged a warning:\n%s", out)
	}
}

func TestNewKeepsUnrelatedExecutableDirectoryEntries(t *testing.T) {
	t.Parallel()
	exe, st := stagingFixture(t)
	dir := filepath.Dir(exe)
	files := map[string]string{
		"ownsand-agent.new.backup":       "backup",
		".ownsand-agent.new.tmp-note":    "note",
		".ownsand-agent.new.tmp-":        "no digits",
		".other-agent.new.tmp-123456":    "other executable",
		"other.ownsand-agent.new":        "other name",
		".ownsand-agent.tmp-123456":      "not a staging fragment",
		"ownsand-agent.old":              "old",
		"x.ownsand-agent.new.tmp-123456": "prefixed",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Directories and symbolic links with staging names are not abandoned files.
	if err := os.Mkdir(filepath.Join(dir, stagingStagedName), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, stagingStagedName, "inner"), []byte("inner"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "link-target")
	if err := os.WriteFile(target, []byte("target bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, stagingFragmentName)
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	want := dirNames(t, dir)

	if _, err := New(Options{Store: st, Installer: ExecutableInstaller{Path: exe}}); err != nil {
		t.Fatal(err)
	}
	if got := dirNames(t, dir); !slices.Equal(got, want) {
		t.Fatalf("executable directory = %v, want %v", got, want)
	}
	for name, content := range files {
		if got := readString(t, filepath.Join(dir, name)); got != content {
			t.Fatalf("%s = %q, want %q", name, got, content)
		}
	}
	if got := readString(t, filepath.Join(dir, stagingStagedName, "inner")); got != "inner" {
		t.Fatalf("directory content = %q", got)
	}
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Fatalf("symlink target = %q, %v, want %q", got, err, target)
	}
	if got := readString(t, target); got != "target bytes" {
		t.Fatalf("symlink target bytes = %q", got)
	}
	if got := readString(t, exe); got != "running executable" {
		t.Fatalf("executable bytes = %q", got)
	}
}

func TestNewKeepsStagingWhileInstallationGuardIsHeld(t *testing.T) {
	t.Parallel()
	exe, st := stagingFixture(t)
	dir := filepath.Dir(exe)
	staged := filepath.Join(dir, stagingStagedName)
	if err := os.WriteFile(staged, []byte("active staging"), 0o755); err != nil {
		t.Fatal(err)
	}
	// An installation in this process holds the guard of the same path, also
	// when the path is spelled differently.
	guard := installGuard(filepath.Join(dir, ".", stagingExeName))
	guard.Lock()
	var logs bytes.Buffer
	opts := Options{
		Store:     st,
		Installer: ExecutableInstaller{Path: exe},
		Logger:    slog.New(slog.NewJSONHandler(&logs, nil)),
	}
	_, err := New(opts)
	guard.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got := readString(t, staged); got != "active staging" {
		t.Fatalf("staging while the guard was held = %q", got)
	}
	if !strings.Contains(logs.String(), "update staging cleanup skipped") {
		t.Fatalf("the skipped cleanup was not logged:\n%s", logs.String())
	}
	// Once the installation ended, the next start removes the leftover.
	if _, err := New(opts); err != nil {
		t.Fatal(err)
	}
	if got := dirNames(t, dir); !slices.Equal(got, []string{stagingExeName}) {
		t.Fatalf("executable directory = %v", got)
	}
}

func TestInstallHoldsGuardAndNewDoesNotRemoveItsStaging(t *testing.T) {
	t.Parallel()
	exe, st := stagingFixture(t)
	dir := filepath.Dir(exe)
	artifact := filepath.Join(t.TempDir(), "artifact")
	if err := os.WriteFile(artifact, []byte("new executable"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The rename seam runs inside Install, after the staging write and under
	// the guard. A starting updater must leave the staging file in place.
	var startupErr error
	var stagedDuringInstall []byte
	installer := ExecutableInstaller{
		Path: exe,
		rename: func(oldPath, newPath string) error {
			_, startupErr = New(Options{Store: st, Installer: ExecutableInstaller{Path: exe}})
			stagedDuringInstall, _ = os.ReadFile(oldPath)
			return os.Rename(oldPath, newPath)
		},
	}
	if err := installer.Install(artifact); err != nil {
		t.Fatal(err)
	}
	if startupErr != nil {
		t.Fatal(startupErr)
	}
	if string(stagedDuringInstall) != "new executable" {
		t.Fatalf("staging during the install = %q", stagedDuringInstall)
	}
	if got := readString(t, exe); got != "new executable" {
		t.Fatalf("executable bytes = %q", got)
	}
	if got := dirNames(t, dir); !slices.Equal(got, []string{stagingExeName}) {
		t.Fatalf("executable directory = %v", got)
	}
	// The guard is free again.
	if !installGuard(exe).TryLock() {
		t.Fatal("Install left the guard locked")
	}
	installGuard(exe).Unlock()
}

func TestStagingCleanupErrorsAreLoggedAndStartupContinues(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		installer func(dir string) ExecutableInstaller
		op        string
	}{
		{
			name: "listing",
			installer: func(string) ExecutableInstaller {
				return ExecutableInstaller{readDir: func(string) ([]os.DirEntry, error) { return nil, errors.New("listing denied") }}
			},
			op: "list",
		},
		{
			name: "removal",
			installer: func(string) ExecutableInstaller {
				return ExecutableInstaller{removeFile: func(string) error { return errors.New("removal denied") }}
			},
			op: "remove",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exe, st := stagingFixture(t)
			dir := filepath.Dir(exe)
			staged := filepath.Join(dir, stagingStagedName)
			if err := os.WriteFile(staged, []byte("staged"), 0o755); err != nil {
				t.Fatal(err)
			}
			installer := tc.installer(dir)
			installer.Path = exe
			var logs bytes.Buffer
			u, err := New(Options{Store: st, Installer: installer, Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
			if err != nil || u == nil {
				t.Fatalf("New = %v, %v", u, err)
			}
			if got := readString(t, staged); got != "staged" {
				t.Fatalf("staging = %q", got)
			}
			out := logs.String()
			if !strings.Contains(out, `"level":"WARN"`) || !strings.Contains(out, `"operation":"`+tc.op+`"`) ||
				!strings.Contains(out, "denied") {
				t.Fatalf("the failure was not logged with its operation:\n%s", out)
			}
			if tc.op == "remove" && !strings.Contains(out, staged) {
				t.Fatalf("the removal failure does not name the path:\n%s", out)
			}
		})
	}
}

func TestStagingCleanupIgnoresMissingDirectoryAndEmptyPath(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	ExecutableInstaller{Path: filepath.Join(t.TempDir(), "missing", stagingExeName)}.CleanupStaging(logger)
	ExecutableInstaller{}.CleanupStaging(logger)
	if logs.Len() != 0 {
		t.Fatalf("unexpected logs:\n%s", logs.String())
	}
}

func TestStagingCleanupSkipsWindows(t *testing.T) {
	t.Parallel()
	exe, _ := stagingFixture(t)
	staged := filepath.Join(filepath.Dir(exe), stagingStagedName)
	if err := os.WriteFile(staged, []byte("staged"), 0o755); err != nil {
		t.Fatal(err)
	}
	ExecutableInstaller{Path: exe, goos: "windows"}.CleanupStaging(nil)
	if got := readString(t, staged); got != "staged" {
		t.Fatalf("staging = %q", got)
	}
}

// TestStagingCleanupLeavesEntryThatChangedAfterListing covers the window between the
// listing and the removal: an entry that is no longer a regular file stays.
func TestStagingCleanupLeavesEntryThatChangedAfterListing(t *testing.T) {
	t.Parallel()
	exe, _ := stagingFixture(t)
	dir := filepath.Dir(exe)
	staged := filepath.Join(dir, stagingStagedName)
	if err := os.WriteFile(staged, []byte("staged"), 0o755); err != nil {
		t.Fatal(err)
	}
	installer := ExecutableInstaller{
		Path: exe,
		readDir: func(d string) ([]os.DirEntry, error) {
			entries, err := os.ReadDir(d)
			if err != nil {
				return nil, err
			}
			// Replace the file with a directory after the listing.
			if err := os.Remove(staged); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(staged, 0o700); err != nil {
				t.Fatal(err)
			}
			return entries, nil
		},
	}
	installer.CleanupStaging(nil)
	info, err := os.Lstat(staged)
	if err != nil || !info.IsDir() {
		t.Fatalf("directory removed or replaced: %v, %v", info, err)
	}
}
