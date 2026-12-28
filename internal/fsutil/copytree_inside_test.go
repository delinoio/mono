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

// buildLinkedInsideTree creates a source tree that holds a link to a directory
// outside it and a link to one of its own directories. The outside directory
// links back into the source.
func buildLinkedInsideTree(t *testing.T) (root, src, other string) {
	t.Helper()
	requireSymlinks(t)
	root = t.TempDir()
	src = buildInsideTree(t, root)
	other = filepath.Join(root, "other")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatalf("create outside directory: %v", err)
	}
	links := map[string]string{
		filepath.Join(src, "link"):   other,
		filepath.Join(src, "alias"):  filepath.Join(src, "a"),
		filepath.Join(other, "back"): filepath.Join(src, "a"),
	}
	for link, target := range links {
		if err := os.Symlink(target, link); err != nil {
			t.Fatalf("create symlink: %v", err)
		}
	}
	return root, src, other
}

func TestCopyTreeAllowsDestinationBehindSymlinkInSourceToOutside(t *testing.T) {
	t.Parallel()
	copiers := map[string]func(src, dst string) error{
		"CopyTree": CopyTree,
		"CopyTreeContext": func(src, dst string) error {
			return CopyTreeContext(context.Background(), src, dst)
		},
	}
	for name, copyTree := range copiers {
		for caseName, rel := range map[string]string{
			"new child":        "copy",
			"new nested child": filepath.Join("new", "deeper", "copy"),
		} {
			t.Run(name+"/"+caseName, func(t *testing.T) {
				t.Parallel()
				_, src, other := buildLinkedInsideTree(t)
				// Modes that differ from the fixture defaults show that the
				// copy takes the bits of its source.
				for path, perm := range map[string]os.FileMode{
					filepath.Join(src, "a", "b"):      0o750,
					filepath.Join(src, "a", "b", "f"): 0o640,
				} {
					if err := os.Chmod(path, perm); err != nil {
						t.Fatalf("set fixture mode: %v", err)
					}
				}
				if err := copyTree(src, filepath.Join(src, "link", rel)); err != nil {
					t.Fatalf("copy: %v", err)
				}
				copied := filepath.Join(other, rel)
				got, err := os.ReadFile(filepath.Join(copied, "a", "b", "f"))
				if err != nil || string(got) != "x" {
					t.Fatalf("copied file = %q, %v; want %q", got, err, "x")
				}
				for _, entry := range []string{filepath.Join("a", "b"), filepath.Join("a", "b", "f")} {
					want, err := os.Stat(filepath.Join(src, entry))
					if err != nil {
						t.Fatal(err)
					}
					have, err := os.Stat(filepath.Join(copied, entry))
					if err != nil {
						t.Fatal(err)
					}
					if have.Mode() != want.Mode() {
						t.Fatalf("mode of %s = %v, want %v", entry, have.Mode(), want.Mode())
					}
				}
				requireNotExist(t, filepath.Join(src, "copy"))
				requireNotExist(t, filepath.Join(src, "new"))
			})
		}
	}
}

func TestCopyTreeRejectsDestinationBehindSymlinkInSourceIntoSource(t *testing.T) {
	t.Parallel()
	cases := map[string][]string{
		"link into the source":      {"alias", "copy"},
		"outside link back into it": {"link", "back", "copy"},
	}
	for name, rel := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, src, _ := buildLinkedInsideTree(t)
			err := CopyTree(src, filepath.Join(append([]string{src}, rel...)...))
			if !errors.Is(err, ErrDestinationInsideSource) {
				t.Fatalf("error = %v, want ErrDestinationInsideSource", err)
			}
			requireNotExist(t, filepath.Join(src, "a", "copy"))
		})
	}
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
