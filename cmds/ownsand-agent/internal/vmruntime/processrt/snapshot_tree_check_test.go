// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeSnapshotTree creates the fixture tree that snapshotTree describes.
func writeSnapshotTree(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	if err := os.Chmod(base, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "ro", "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, entry := range snapshotTree {
		if entry.dir {
			continue
		}
		path := filepath.Join(base, name)
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, entry.mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"ro/nested", "ro"} {
		if err := os.Chmod(filepath.Join(base, name), snapshotTree[name].mode); err != nil {
			t.Fatal(err)
		}
	}
	// Writable again before t.TempDir removes the tree.
	t.Cleanup(func() {
		_ = os.Chmod(filepath.Join(base, "ro"), 0o755)
		_ = os.Chmod(filepath.Join(base, "ro", "nested"), 0o755)
	})
	return base
}

func TestSnapshotTreeCheckAcceptsTheFixtureTree(t *testing.T) {
	t.Parallel()
	if problems := checkSnapshotTree(writeSnapshotTree(t)); len(problems) != 0 {
		t.Fatalf("checkSnapshotTree = %v; want no problem", problems)
	}
}

func TestSnapshotTreeCheckRejectsWrongTypeWithMatchingMode(t *testing.T) {
	t.Parallel()
	base := writeSnapshotTree(t)
	h := filepath.Join(base, "h")
	if err := os.Remove(h); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(h, 0o755); err != nil {
		t.Fatal(err)
	}
	// The directory carries the permission bits of the expected file.
	if err := os.Chmod(h, 0o664); err != nil {
		t.Fatal(err)
	}
	problems := checkSnapshotTree(base)
	if len(problems) != 1 || !strings.Contains(problems[0], "h is a directory, want a regular file") {
		t.Fatalf("checkSnapshotTree = %v; want one wrong-type problem for h", problems)
	}
}

func TestSnapshotTreeCheckRejectsFileWhereDirectoryIsExpected(t *testing.T) {
	t.Parallel()
	base := writeSnapshotTree(t)
	nested := filepath.Join(base, "ro", "nested")
	if err := os.Chmod(filepath.Join(base, "ro"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(nested); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nested, []byte("ro/nested"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(nested, 0o555); err != nil {
		t.Fatal(err)
	}
	problems := checkSnapshotTree(base)
	if !containsProblem(problems, "ro/nested is a regular file, want a directory") {
		t.Fatalf("checkSnapshotTree = %v; want a wrong-type problem for ro/nested", problems)
	}
}

func TestSnapshotTreeCheckStillChecksModeAndContent(t *testing.T) {
	t.Parallel()
	base := writeSnapshotTree(t)
	if err := os.Chmod(filepath.Join(base, "h"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "ro", "g"), []byte("other"), 0o770); err != nil {
		t.Fatal(err)
	}
	problems := checkSnapshotTree(base)
	if !containsProblem(problems, "h has mode 600, want 664") || !containsProblem(problems, `content of ro/g = "other"`) {
		t.Fatalf("checkSnapshotTree = %v; want a mode problem for h and a content problem for ro/g", problems)
	}
}

func TestSnapshotTreeCheckReportsAMissingEntry(t *testing.T) {
	t.Parallel()
	base := writeSnapshotTree(t)
	if err := os.Remove(filepath.Join(base, "h")); err != nil {
		t.Fatal(err)
	}
	if problems := checkSnapshotTree(base); !containsProblem(problems, "h: ") {
		t.Fatalf("checkSnapshotTree = %v; want a problem for the missing h", problems)
	}
}

func containsProblem(problems []string, fragment string) bool {
	for _, problem := range problems {
		if strings.Contains(problem, fragment) {
			return true
		}
	}
	return false
}
