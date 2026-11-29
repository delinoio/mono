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
