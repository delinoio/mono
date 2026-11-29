// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestRemainingStatePaths(t *testing.T) {
	t.Parallel()
	t.Run("empty directory", func(t *testing.T) {
		left, err := remainingStatePaths(t.TempDir())
		if err != nil || len(left) != 0 {
			t.Fatalf("remainingStatePaths = %v, %v, want no paths and no error", left, err)
		}
	})
	t.Run("leftover file", func(t *testing.T) {
		root := t.TempDir()
		leftover := filepath.Join(root, "device.key")
		if err := os.WriteFile(leftover, []byte("key"), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		left, err := remainingStatePaths(root)
		if err != nil {
			t.Fatalf("remainingStatePaths: %v", err)
		}
		if len(left) != 1 || left[0] != leftover {
			t.Fatalf("remainingStatePaths = %v, want [%s]", left, leftover)
		}
	})
	t.Run("regular file as root", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "state")
		if err := os.WriteFile(root, nil, 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		left, err := remainingStatePaths(root)
		if err == nil || len(left) != 0 {
			t.Fatalf("remainingStatePaths = %v, %v, want no paths and an error", left, err)
		}
		if !strings.Contains(err.Error(), strconv.Quote(root)) {
			t.Fatalf("error %q does not name the path %s", err, root)
		}
	})
	t.Run("missing directory", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "never-created")
		left, err := remainingStatePaths(root)
		if err == nil {
			t.Fatalf("remainingStatePaths = %v, nil, want an error", left)
		}
		if !strings.Contains(err.Error(), root) {
			t.Fatalf("error %q does not name the path %s", err, root)
		}
	})
}

func TestCheckRemovedDeviceState(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name       string
		files      map[string]string
		dir        string
		removeRoot bool
		wantError  string
	}{
		{name: "empty lock", files: map[string]string{enrollmentLockName: ""}},
		{name: "missing lock", wantError: "want only"},
		{name: "nonempty lock", files: map[string]string{enrollmentLockName: "data"}, wantError: "has 4 bytes"},
		{name: "lock directory", dir: enrollmentLockName, wantError: "is not a regular file"},
		{name: "extra file", files: map[string]string{enrollmentLockName: "", "device.key": "key"}, wantError: "device.key"},
		{name: "extra directory", files: map[string]string{enrollmentLockName: ""}, dir: "snapshots", wantError: "snapshots"},
		{name: "missing root", removeRoot: true, wantError: "list state paths"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			if test.removeRoot {
				root = filepath.Join(root, "never-created")
			}
			for name, data := range test.files {
				if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0o600); err != nil {
					t.Fatalf("WriteFile: %v", err)
				}
			}
			if test.dir != "" {
				if err := os.Mkdir(filepath.Join(root, test.dir), 0o700); err != nil {
					t.Fatalf("Mkdir: %v", err)
				}
			}

			err := checkRemovedDeviceState(root)
			if test.wantError == "" {
				if err != nil {
					t.Fatalf("checkRemovedDeviceState: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Fatalf("checkRemovedDeviceState = %v, want error containing %q", err, test.wantError)
			}
		})
	}
}
