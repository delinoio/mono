// SPDX-License-Identifier: Apache-2.0

package fsutil

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// buildInsideTree creates a source tree with a nested directory and a file.
func buildInsideTree(t *testing.T, root string) string {
	t.Helper()
	src := filepath.Join(root, "src")
	if err := os.MkdirAll(filepath.Join(src, "a", "b"), 0o755); err != nil {
		t.Fatalf("create fixture directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(src, "a", "b", "f"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write fixture file: %v", err)
	}
	return src
}

func requireNotExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Lstat(%q) error = %v, want the path to not exist", path, err)
	}
}

func TestCopyTreeRejectsDestinationInsideSource(t *testing.T) {
	t.Parallel()
	copiers := map[string]func(src, dst string) error{
		"CopyTree": CopyTree,
		"CopyTreeContext": func(src, dst string) error {
			return CopyTreeContext(context.Background(), src, dst)
		},
	}
	for name, copyTree := range copiers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			src := buildInsideTree(t, root)
			cases := map[string]string{
				"new child":              filepath.Join(src, "copy"),
				"new nested child":       filepath.Join(src, "new", "deeper", "copy"),
				"below an existing dir":  filepath.Join(src, "a", "b", "copy"),
				"unclean path":           filepath.Join(src, "a") + string(filepath.Separator) + ".." + string(filepath.Separator) + "copy",
				"source itself":          src,
				"source with trailing /": src + string(filepath.Separator),
			}
			for caseName, dst := range cases {
				t.Run(caseName, func(t *testing.T) {
					err := copyTree(src, dst)
					if !errors.Is(err, ErrDestinationInsideSource) {
						t.Fatalf("error = %v, want ErrDestinationInsideSource", err)
					}
					// The guard runs before the copy creates any directory.
					for _, path := range []string{
						filepath.Join(src, "copy"),
						filepath.Join(src, "new"),
						filepath.Join(src, "a", "b", "copy"),
					} {
						requireNotExist(t, path)
					}
				})
			}
		})
	}
}

func TestCopyTreeRejectsRelativeDestinationInsideSource(t *testing.T) {
	// Not parallel: the test changes the working directory of the process.
	root := t.TempDir()
	src := buildInsideTree(t, root)
	t.Chdir(root)
	err := CopyTree("src", filepath.Join("src", "copy"))
	if !errors.Is(err, ErrDestinationInsideSource) {
		t.Fatalf("error = %v, want ErrDestinationInsideSource", err)
	}
	requireNotExist(t, filepath.Join(src, "copy"))
}

func TestCopyTreeRejectsDestinationBehindSymlinkIntoSource(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	root := t.TempDir()
	src := buildInsideTree(t, root)
	// The link lives outside src, but its target is inside src.
	link := filepath.Join(root, "link")
	if err := os.Symlink(filepath.Join(src, "a"), link); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	err := CopyTree(src, filepath.Join(link, "copy"))
	if !errors.Is(err, ErrDestinationInsideSource) {
		t.Fatalf("error = %v, want ErrDestinationInsideSource", err)
	}
	requireNotExist(t, filepath.Join(src, "a", "copy"))
}

func TestCopyTreeRejectsDestinationDifferingOnlyInCase(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	src := buildInsideTree(t, root)
	upper := filepath.Join(root, "SRC")
	if _, err := os.Stat(upper); err != nil {
		t.Skip("the file system of the temporary directory is case-sensitive")
	}
	err := CopyTree(src, filepath.Join(upper, "copy"))
	if !errors.Is(err, ErrDestinationInsideSource) {
		t.Fatalf("error = %v, want ErrDestinationInsideSource", err)
	}
	requireNotExist(t, filepath.Join(src, "copy"))
}

func TestCopyTreeAllowsDestinationOutsideSource(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	src := buildInsideTree(t, root)
	cases := map[string]string{
		"separate tree": filepath.Join(t.TempDir(), "copy"),
		"sibling":       filepath.Join(root, "copy"),
		// A shared name prefix is not containment.
		"sibling with the source name as prefix": src + "-copy",
		"parent of the source":                   filepath.Join(root, "parent", "copy"),
	}
	for name, dst := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if err := CopyTree(src, dst); err != nil {
				t.Fatalf("CopyTree: %v", err)
			}
			got, err := os.ReadFile(filepath.Join(dst, "a", "b", "f"))
			if err != nil || string(got) != "x" {
				t.Fatalf("copied file = %q, %v; want %q", got, err, "x")
			}
		})
	}
}

func TestCopyTreeAllowsDestinationBehindSymlinkOutsideSource(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	root := t.TempDir()
	src := buildInsideTree(t, root)
	other := filepath.Join(root, "other")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(other, link); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	if err := CopyTree(src, filepath.Join(link, "copy")); err != nil {
		t.Fatalf("CopyTree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(other, "copy", "a", "b", "f")); err != nil {
		t.Fatalf("copied file: %v", err)
	}
}

func TestRejectDestinationInsideSourceErrorNamesPaths(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	src := buildInsideTree(t, root)
	dst := filepath.Join(src, "copy")
	err := CopyTree(src, dst)
	// The error formats both paths with %q, which escapes Windows path
	// separators, so compare against the quoted form instead of the raw path.
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%q", dst)) || !strings.Contains(err.Error(), fmt.Sprintf("%q", src)) {
		t.Fatalf("error = %v, want it to name both paths", err)
	}
}
