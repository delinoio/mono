// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestResolvesToDirectory checks the resolution that decides the type of a
// Windows directory link. It uses only Lstat and Readlink, so the answer must
// not depend on the order of the links, on a trailing separator or on the
// length of the chain.
func TestResolvesToDirectory(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "logs", "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{
		"a":       "b" + string(filepath.Separator),
		"b":       "logs",
		"z":       "y" + string(filepath.Separator),
		"y":       "logs",
		"file":    "file.txt",
		"fchain":  "file",
		"dangle":  "absent",
		"nested":  filepath.Join("logs", "inner"),
		"through": filepath.Join("a", "inner"),
		"self":    ".",
	}
	// A chain that is longer than the eight links of os.Root.Stat.
	const chain = 9
	for i := 1; i <= chain; i++ {
		target := fmt.Sprintf("c%d", i+1)
		if i == chain {
			target = "logs"
		}
		links[fmt.Sprintf("c%d", i)] = target
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Skipf("the destination does not support symbolic links: %v", err)
		}
	}

	for _, tc := range []struct {
		rel  string
		want bool
	}{
		{"logs", true},
		{"a", true},
		{"b", true},
		{"z", true},
		{"y", true},
		{"nested", true},
		{"through", true},
		{"self", true},
		{"c1", true},
		{"c5", true},
		{"c9", true},
		{"file.txt", false},
		{"file", false},
		{"fchain", false},
		{"dangle", false},
		{"absent", false},
		{filepath.Join("file.txt", "x"), false},
	} {
		got, err := resolvesToDirectory(dir, tc.rel)
		if err != nil || got != tc.want {
			t.Errorf("resolvesToDirectory(%q) = %v, %v, want %v", tc.rel, got, err, tc.want)
		}
	}
}

func TestResolvesToDirectoryRejectsEscapesAndLongChains(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "outside"), filepath.Join(dir, "escape")); err != nil {
		t.Skipf("the destination does not support symbolic links: %v", err)
	}
	for i := 0; i <= maxLinkHops; i++ {
		target := fmt.Sprintf("h%d", i+1)
		if i == maxLinkHops {
			target = "logs"
		}
		if err := os.Symlink(target, filepath.Join(dir, fmt.Sprintf("h%d", i))); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{"escape", "h0"} {
		if got, err := resolvesToDirectory(dir, rel); err != nil || got {
			t.Errorf("resolvesToDirectory(%q) = %v, %v, want false", rel, got, err)
		}
	}
	if got, err := resolvesToDirectory(dir, "h1"); err != nil || !got {
		t.Errorf("resolvesToDirectory(%q) = %v, %v, want true", "h1", got, err)
	}
}

// TestDirectoryLinkRepairOrder checks the order in which the Windows repair
// recreates links. os.Root.Symlink decides the type of a new link by resolving
// its target through the links that exist then, so a link must come after the
// links on its own resolution path, whatever the order of the entries.
func TestDirectoryLinkRepairOrder(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	sep := string(filepath.Separator)
	links := map[string]string{
		"a":      "b" + sep,
		"b":      "c" + sep,
		"c":      "logs",
		"d":      "logs",
		"file":   "file.txt",
		"dangle": "absent",
		"via":    filepath.Join("a", "inner"),
	}
	// A chain that is longer than the eight links of os.Root.Stat.
	const chain = 9
	for i := 1; i <= chain; i++ {
		target := fmt.Sprintf("h%d", i+1)
		if i == chain {
			target = "logs"
		}
		links[fmt.Sprintf("h%d", i)] = target
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Skipf("the destination does not support symbolic links: %v", err)
		}
	}

	// The walk of the repair visits the links in lexical order.
	rels := []string{"a", "b", "c", "d", "dangle", "file", "h1", "h2", "h3", "h4", "h5", "h6", "h7", "h8", "h9", "via"}
	got, err := directoryLinkRepairOrder(dir, rels)
	if err != nil {
		t.Fatal(err)
	}
	// Links with the same number of followed links keep their order. "via"
	// names a path that does not exist, so it is left out.
	want := []string{"c", "d", "h9", "b", "h8", "a", "h7", "h6", "h5", "h4", "h3", "h2", "h1"}
	if !slices.Equal(got, want) {
		t.Fatalf("directoryLinkRepairOrder = %v, want %v", got, want)
	}
}
