// SPDX-License-Identifier: FSL-1.1-ALv2

package packaging

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func decodeScratchLogs(t *testing.T, logs string) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logs), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decode log line %q: %v", line, err)
		}
		records = append(records, record)
	}
	return records
}

func scratchDirNames(t *testing.T, dir string) []string {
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

func TestRemoveSetupScratchDirectoriesRemovesOnlyScratchDirectories(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	scratch := filepath.Join(dir, "setup-123")
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scratch, "ownsand-agent.exe"), []byte("helper"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "setup-notes"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "setup-9"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"setup-", "setup-12a", "setup-+4", "other-12"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	var logs bytes.Buffer
	leftovers := RemoveSetupScratchDirectories(dir, 0, nil, slog.New(slog.NewJSONHandler(&logs, nil)))
	if len(leftovers) != 0 {
		t.Fatalf("leftovers = %v, want none", leftovers)
	}
	want := []string{"other-12", "setup-", "setup-+4", "setup-12a", "setup-9", "setup-notes"}
	if got := scratchDirNames(t, dir); !slices.Equal(got, want) {
		t.Fatalf("entries after cleanup = %v, want %v", got, want)
	}
	records := decodeScratchLogs(t, logs.String())
	if len(records) != 1 || records[0]["msg"] != "abandoned setup scratch directory removed" || records[0]["path"] != scratch {
		t.Fatalf("cleanup did not log exactly the removed directory:\n%s", logs.String())
	}
}

func TestRemoveSetupScratchDirectoriesKeepsSymbolicLinkAndTarget(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	target := t.TempDir()
	keep := filepath.Join(target, "keep")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "setup-5")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if leftovers := RemoveSetupScratchDirectories(dir, 0, nil, slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil))); len(leftovers) != 0 {
		t.Fatalf("leftovers = %v, want none", leftovers)
	}
	info, err := os.Lstat(link)
	if err != nil || info.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("symbolic link after cleanup: %v, %v", info, err)
	}
	if contents, err := os.ReadFile(keep); err != nil || string(contents) != "keep" {
		t.Fatalf("link target after cleanup: got %q, %v", contents, err)
	}
}

func TestRemoveSetupScratchDirectoriesLogsFailureAndContinues(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var logs bytes.Buffer
	removed := filepath.Join(dir, "setup-1")
	failed := filepath.Join(dir, "setup-2")
	removeErr := errors.New("removal denied")
	cleaner := setupScratchCleaner{
		retryWait: 10 * time.Second,
		retryable: func(error) bool { return false },
		logger:    slog.New(slog.NewJSONHandler(&logs, nil)),
		readDir:   os.ReadDir,
		lstat:     os.Lstat,
		remove: func(path string) error {
			if path == failed {
				return removeErr
			}
			return os.RemoveAll(path)
		},
		sleep: func(time.Duration) { t.Fatal("retried a non-retryable failure") },
		now:   time.Now,
	}
	for _, name := range []string{"setup-1", "setup-2"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	leftovers := cleaner.removeDirectories(dir)
	if !slices.Equal(leftovers, []string{failed}) {
		t.Fatalf("leftovers = %v, want [%s]", leftovers, failed)
	}
	if _, err := os.Stat(removed); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("removable directory after cleanup: %v", err)
	}
	found := false
	for _, record := range decodeScratchLogs(t, logs.String()) {
		if record["level"] == "WARN" && record["operation"] == "remove" && record["path"] == failed &&
			strings.Contains(record["error"].(string), "removal denied") {
			found = true
		}
	}
	if !found {
		t.Fatalf("failed removal was not logged with its path and error:\n%s", logs.String())
	}
}

func TestRemoveSetupScratchDirectoriesRetriesUntilSuccess(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	scratch := filepath.Join(dir, "setup-7")
	if err := os.Mkdir(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(0, 0)
	var sleeps []time.Duration
	attempts := 0
	sharing := errors.New("sharing violation")
	cleaner := setupScratchCleaner{
		retryWait: 10 * time.Second,
		retryable: func(err error) bool { return errors.Is(err, sharing) },
		logger:    slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)),
		readDir:   os.ReadDir,
		lstat:     os.Lstat,
		remove: func(path string) error {
			attempts++
			if attempts < 3 {
				return &fs.PathError{Op: "remove", Path: path, Err: sharing}
			}
			return os.RemoveAll(path)
		},
		sleep: func(d time.Duration) { sleeps = append(sleeps, d); now = now.Add(d) },
		now:   func() time.Time { return now },
	}
	if leftovers := cleaner.removeDirectories(dir); len(leftovers) != 0 {
		t.Fatalf("leftovers = %v, want none", leftovers)
	}
	if attempts != 3 {
		t.Fatalf("removal attempts = %d, want 3", attempts)
	}
	if want := []time.Duration{setupScratchRetryInterval, setupScratchRetryInterval}; !slices.Equal(sleeps, want) {
		t.Fatalf("sleeps = %v, want %v", sleeps, want)
	}
	if _, err := os.Stat(scratch); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("scratch directory after retry: %v", err)
	}
}

func TestRemoveSetupScratchDirectoriesStopsRetryAfterWait(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	scratch := filepath.Join(dir, "setup-8")
	if err := os.Mkdir(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(0, 0)
	var logs bytes.Buffer
	var sleeps []time.Duration
	sharing := errors.New("sharing violation")
	cleaner := setupScratchCleaner{
		retryWait: 250 * time.Millisecond,
		retryable: func(err error) bool { return errors.Is(err, sharing) },
		logger:    slog.New(slog.NewJSONHandler(&logs, nil)),
		readDir:   os.ReadDir,
		lstat:     os.Lstat,
		remove: func(path string) error {
			return &fs.PathError{Op: "remove", Path: path, Err: sharing}
		},
		sleep: func(d time.Duration) { sleeps = append(sleeps, d); now = now.Add(d) },
		now:   func() time.Time { return now },
	}
	leftovers := cleaner.removeDirectories(dir)
	if !slices.Equal(leftovers, []string{scratch}) {
		t.Fatalf("leftovers = %v, want [%s]", leftovers, scratch)
	}
	if want := []time.Duration{100 * time.Millisecond, 100 * time.Millisecond, 50 * time.Millisecond}; !slices.Equal(sleeps, want) {
		t.Fatalf("sleeps = %v, want %v", sleeps, want)
	}
	found := false
	for _, record := range decodeScratchLogs(t, logs.String()) {
		if record["level"] == "WARN" && record["operation"] == "remove" && record["path"] == scratch {
			found = true
		}
	}
	if !found {
		t.Fatalf("timed out removal was not logged:\n%s", logs.String())
	}
	if _, err := os.Stat(scratch); err != nil {
		t.Fatalf("scratch directory after cleanup: %v", err)
	}
}
