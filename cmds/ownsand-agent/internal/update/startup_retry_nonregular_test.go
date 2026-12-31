// SPDX-License-Identifier: FSL-1.1-ALv2

package update

import (
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
)

// newTrackedStartupLeftover starts an updater whose startup removal of
// ownsand-agent-1.1.0-1 fails once, so the path is tracked as a startup
// leftover. The returned slice records every later removal call.
func newTrackedStartupLeftover(t *testing.T) (*Updater, *store.Store, string, *[]string) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const name = "ownsand-agent-1.1.0-1"
	writeUpdateFile(t, st, name, 10)
	path := st.Path(store.UpdateDir, name)
	var removed []string
	failFirst := true
	opts := Options{Store: st, Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), Busy: func() bool { return true }}
	u, err := newWithFileSeams(opts, os.ReadDir, func(p string) error {
		if failFirst {
			failFirst = false
			return errors.New("injected removal failure")
		}
		removed = append(removed, p)
		return os.Remove(p)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(u.artifactCleanup) != 1 || !u.artifactCleanup[0].startup {
		t.Fatalf("cleanup list = %+v, want one startup entry", u.artifactCleanup)
	}
	return u, st, path, &removed
}

func retryStartupCleanup(u *Updater) ([]abandonedArtifact, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	err := u.retryArtifactCleanupLocked(false)
	return slices.Clone(u.artifactCleanup), err
}

func TestStartupRetryDropsNonRegularEntry(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"directory", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			u, st, path, removed := newTrackedStartupLeftover(t)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "directory":
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				target := st.Path("keep-target")
				if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, path); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			}
			left, err := retryStartupCleanup(u)
			if err != nil {
				t.Fatalf("retry error = %v", err)
			}
			if len(*removed) != 0 {
				t.Fatalf("removal calls = %v, want none", *removed)
			}
			if len(left) != 0 {
				t.Fatalf("cleanup list = %+v, want the record dropped", left)
			}
			if _, err := os.Lstat(path); err != nil {
				t.Fatalf("entry was not preserved: %v", err)
			}
		})
	}
}

func TestStartupRetryClearsAbsentPath(t *testing.T) {
	t.Parallel()
	u, _, path, removed := newTrackedStartupLeftover(t)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	left, err := retryStartupCleanup(u)
	if err != nil || len(*removed) != 0 || len(left) != 0 {
		t.Fatalf("retry = %v, removal calls = %v, cleanup list = %+v", err, *removed, left)
	}
}

func TestStartupRetryKeepsRecordOnInspectionError(t *testing.T) {
	t.Parallel()
	u, st, path, removed := newTrackedStartupLeftover(t)
	inspectErr := errors.New("injected inspection failure")
	fail := true
	u.lstatArtifact = func(p string) (fs.FileInfo, error) {
		if fail {
			return nil, inspectErr
		}
		return os.Lstat(p)
	}
	left, err := retryStartupCleanup(u)
	if !errors.Is(err, inspectErr) {
		t.Fatalf("retry error = %v, want the inspection error", err)
	}
	if len(*removed) != 0 || len(left) != 1 || !left[0].startup {
		t.Fatalf("removal calls = %v, cleanup list = %+v, want one pending record and no removal", *removed, left)
	}
	requireUpdateEntries(t, st, "ownsand-agent-1.1.0-1")

	// A regular abandoned file is still removed once the error clears.
	fail = false
	left, err = retryStartupCleanup(u)
	if err != nil || len(left) != 0 {
		t.Fatalf("retry after recovery = %v, cleanup list = %+v", err, left)
	}
	if !slices.Equal(*removed, []string{path}) {
		t.Fatalf("removal calls = %v, want [%s]", *removed, path)
	}
	requireUpdateEntries(t, st)
}
