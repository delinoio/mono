// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMacOSStaleBuildRemovalWithCaseOnlySibling keeps a separate directory
// whose name differs from staging only in letter case next to staging. Only a
// case-sensitive filesystem can hold both.
func TestMacOSStaleBuildRemovalWithCaseOnlySibling(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		mount   func(t *testing.T, build, sibling string) string
		wantErr string
	}{
		{name: "mount below the sibling", mount: func(_ *testing.T, _, sibling string) string {
			return filepath.Join(sibling, "mnt")
		}},
		{name: "mount at the sibling", mount: func(_ *testing.T, _, sibling string) string {
			return sibling
		}},
		{name: "symlink into the sibling", mount: func(t *testing.T, _, sibling string) string {
			return macOSTestSymlink(t, filepath.Join(sibling, "mnt"))
		}},
		{name: "mount below staging", mount: func(_ *testing.T, build, _ string) string {
			return filepath.Join(build, "mnt")
		}, wantErr: "is still active"},
		{name: "symlink into staging", mount: func(t *testing.T, build, _ string) string {
			return macOSTestSymlink(t, filepath.Join(build, "mnt"))
		}, wantErr: "is still active"},
		{name: "unresolved mount below staging", mount: func(_ *testing.T, build, _ string) string {
			return filepath.Join(build, "vanished")
		}, wantErr: "verify host mount point"},
		// The identity of an unresolved path is unknown, so its letter case
		// does not show that it is unrelated.
		{name: "unresolved mount below the sibling", mount: func(_ *testing.T, _, sibling string) string {
			return filepath.Join(sibling, "vanished")
		}, wantErr: "verify host mount point"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			build := filepath.Join(root, "macos.build")
			sibling := filepath.Join(root, "MACOS.BUILD")
			if err := os.Mkdir(build, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(sibling, 0o700); errors.Is(err, os.ErrExist) {
				t.Skip("requires a case-sensitive filesystem")
			} else if err != nil {
				t.Fatal(err)
			}
			sentinels := []string{filepath.Join(build, "mnt", "sentinel"), filepath.Join(sibling, "mnt", "sentinel")}
			for _, path := range sentinels {
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("preserve"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			mount := tc.mount(t, build, sibling)
			mounts := func() ([]string, error) { return []string{mount}, nil }
			run := func(context.Context, string, ...string) ([]byte, error) {
				return []byte(emptyDiskInventory), nil
			}

			err := removeMacOSBuild(t.Context(), run, mounts, build, slog.New(slog.NewTextHandler(io.Discard, nil)))

			preserved := sentinels
			if tc.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(build); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("staging stat error = %v, want os.ErrNotExist", err)
				}
				preserved = sentinels[1:]
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("cleanup error = %v, want %q", err, tc.wantErr)
			}
			for _, path := range preserved {
				if got, err := os.ReadFile(path); err != nil || string(got) != "preserve" {
					t.Fatalf("sentinel %q = %q, %v", path, got, err)
				}
			}
		})
	}
}
