// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// realTempDir returns a temporary directory without symbolic links in its
// path, so that expected reservation paths can be written literally.
func realTempDir(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestResolveExistingPrefixPOSIX(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	root := realTempDir(t)
	for _, dir := range []string{"real/sub", "exists"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("real/sub", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("nowhere/deeper", filepath.Join(root, "dangling")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ name, input, want string }{
		{"existing parent with trailing separator", root + "/exists/", root + "/exists"},
		{"one missing component with trailing separator", root + "/new/", root + "/new"},
		{"two missing components with trailing separator", root + "/new/dir/", root + "/new/dir"},
		{"three missing components", root + "/a/b/c", root + "/a/b/c"},
		{"missing below existing", root + "/exists/a/b/", root + "/exists/a/b"},
		{"dot components", root + "/./new/./dir/", root + "/new/dir"},
		{"parent of missing", root + "/new/dir/../other", root + "/new/other"},
		{"parent past all missing", root + "/new/../exists/x", root + "/exists/x"},
		{"symbolic link", root + "/link/x", root + "/real/sub/x"},
		{"parent after symbolic link", root + "/link/../absent/out", root + "/real/absent/out"},
		{"parent after symbolic link and missing", root + "/link/../absent/deeper/", root + "/real/absent/deeper"},
		{"missing then parent then symbolic link", root + "/new/../link/..", root + "/real"},
		{"dangling symbolic link", root + "/dangling/x/", root + "/dangling/x"},
		{"root", "/", "/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveExistingPrefixPOSIX(tc.input)
			if err != nil || got != tc.want {
				t.Errorf("resolveExistingPrefixPOSIX(%q) = %q, %v, want %q", tc.input, got, err, tc.want)
			}
		})
	}
	if got, err := resolveExistingPrefixPOSIX(root + "/file/below/"); err == nil {
		t.Errorf("a regular file used as a directory resolved to %q, want an error", got)
	}
	for _, p := range []string{"link/../absent/out", "real/absent/out"} {
		// Concatenate: filepath.Join would clean away the ".." after the link.
		pub, err := newDownloadPublication(root + "/" + p)
		if err != nil {
			t.Fatal(err)
		}
		if want := root + "/real/absent/out"; pub.path != want || pub.parent != nil {
			t.Errorf("reservation of %q = %q (no parent: %v), want %q without parent", p, pub.path, pub.parent == nil, want)
		}
	}
}

// TestDownloadSameMissingParentWaits checks that a second download to the
// same destination waits for a paused first one even though the first one
// reserved while its parent directories were missing and then created them.
func TestDownloadSameMissingParentWaits(t *testing.T) {
	t.Parallel()
	f := newReservationFixture(t)
	f.writeGuest(t, "first.txt", "first")
	f.writeGuest(t, "second.txt", "second")
	for _, tc := range []struct {
		name string
		path func(root string) string
	}{
		{"one missing component", func(root string) string { return filepath.Join(root, "new", "out.txt") }},
		{"two missing components", func(root string) string { return filepath.Join(root, "new", "dir", "out.txt") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := realTempDir(t)
			dest := tc.path(root)
			first := f.start(t, "first.txt", dest, true)
			first.waitDownloading(t)
			if _, err := os.Stat(filepath.Dir(dest)); err != nil {
				t.Fatalf("the first download did not create the parent directory: %v", err)
			}
			stages := leftovers(t, root)

			second := f.start(t, "second.txt", dest, false)
			second.waitPreparing(t)
			second.assertWaiting(t, "second download")
			if got := leftovers(t, root); len(got) != len(stages) {
				t.Errorf("staging while the second download waits = %v, want %v", got, stages)
			}

			first.resume()
			if err := first.wait(t); err != nil {
				t.Fatalf("first download: %v", err)
			}
			if err := second.wait(t); err != nil {
				t.Fatalf("second download: %v", err)
			}
			assertContent(t, dest, "second")
			if got := leftovers(t, root); len(got) != 0 {
				t.Errorf("leftovers = %v, want none", got)
			}
		})
	}
}

// TestDownloadAliasedMissingParentWaits checks that two spellings of one
// destination share a reservation when the parent is missing, including a
// spelling that goes through a directory symbolic link and "..".
func TestDownloadAliasedMissingParentWaits(t *testing.T) {
	t.Parallel()
	f := newReservationFixture(t)
	f.writeGuest(t, "first.txt", "first")
	f.writeGuest(t, "second.txt", "second")
	for _, tc := range []struct{ name, first, second string }{
		{"symbolic link first", "link/../absent/out.txt", "real/absent/out.txt"},
		{"symbolic link second", "real/absent/out.txt", "link/../absent/out.txt"},
		{"both through the link", "link/../absent/out.txt", "link/../absent/./out.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := realTempDir(t)
			if err := os.MkdirAll(filepath.Join(root, "real", "sub"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("real/sub", filepath.Join(root, "link")); err != nil {
				t.Fatal(err)
			}
			dest := filepath.Join(root, "real", "absent", "out.txt")

			first := f.start(t, "first.txt", root+"/"+tc.first, true)
			first.waitDownloading(t)
			stages := leftovers(t, root)

			second := f.start(t, "second.txt", root+"/"+tc.second, false)
			second.waitPreparing(t)
			second.assertWaiting(t, "second download")
			if got := leftovers(t, root); len(got) != len(stages) {
				t.Errorf("staging while the second download waits = %v, want %v", got, stages)
			}

			first.resume()
			if err := first.wait(t); err != nil {
				t.Fatalf("first download: %v", err)
			}
			if err := second.wait(t); err != nil {
				t.Fatalf("second download: %v", err)
			}
			assertContent(t, dest, "second")
			if got := leftovers(t, root); len(got) != 0 {
				t.Errorf("leftovers = %v, want none", got)
			}
		})
	}
}

// TestDownloadAliasedAncestorWaitsWithMissingParent checks that a download
// below the destination of a paused download waits when the destination is
// spelled through a symbolic link and its parent was missing.
func TestDownloadAliasedAncestorWaitsWithMissingParent(t *testing.T) {
	t.Parallel()
	f := newReservationFixture(t)
	f.writeGuest(t, "tree/file.txt", "tree")
	f.writeGuest(t, "leaf.txt", "leaf")
	root := realTempDir(t)
	if err := os.MkdirAll(filepath.Join(root, "real", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real/sub", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(root, "real", "absent", "tree")

	// Written as a string: filepath.Join would clean away the ".." after the link.
	ancestor := f.start(t, "tree", root+"/link/../absent/tree", true)
	ancestor.waitDownloading(t)

	descendant := f.start(t, "leaf.txt", filepath.Join(tree, "leaf.txt"), false)
	descendant.waitPreparing(t)
	descendant.assertWaiting(t, "descendant")
	assertMissing(t, tree, "the waiting descendant created the ancestor destination")

	ancestor.resume()
	if err := ancestor.wait(t); err != nil {
		t.Fatalf("ancestor download: %v", err)
	}
	if err := descendant.wait(t); err != nil {
		t.Fatalf("descendant download: %v", err)
	}
	assertContent(t, filepath.Join(tree, "leaf.txt"), "leaf")
	assertContent(t, filepath.Join(tree, "file.txt"), "tree")
	if got := leftovers(t, root); len(got) != 0 {
		t.Errorf("leftovers = %v, want none", got)
	}
}

// TestDownloadNestedMissingParentsWait checks that a download below the
// destination of a paused download waits when neither has a parent directory
// yet, and that independent destinations with missing parents stay
// concurrent.
func TestDownloadNestedMissingParentsWait(t *testing.T) {
	t.Parallel()
	f := newReservationFixture(t)
	f.writeGuest(t, "sub/inner.txt", "inner")
	f.writeGuest(t, "leaf.txt", "leaf")
	f.writeGuest(t, "other.txt", "other")

	for _, tc := range []struct {
		name         string
		parentExists bool
	}{
		{"both parents missing", false},
		{"one parent exists", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := realTempDir(t)
			newDir := filepath.Join(root, "new")
			if tc.parentExists {
				if err := os.Mkdir(newDir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			sub := filepath.Join(newDir, "sub")

			ancestor := f.start(t, "sub", sub, true)
			ancestor.waitDownloading(t)
			stages := leftovers(t, root)

			descendant := f.start(t, "leaf.txt", filepath.Join(sub, "x.txt"), false)
			descendant.waitPreparing(t)
			descendant.assertWaiting(t, "descendant")
			assertMissing(t, sub, "the waiting descendant created the ancestor destination")
			if got := leftovers(t, root); len(got) != len(stages) {
				t.Errorf("staging while the descendant waits = %v, want %v", got, stages)
			}

			ancestor.resume()
			if err := ancestor.wait(t); err != nil {
				t.Fatalf("ancestor download: %v", err)
			}
			if err := descendant.wait(t); err != nil {
				t.Fatalf("descendant download: %v", err)
			}
			assertContent(t, filepath.Join(sub, "x.txt"), "leaf")
			assertContent(t, filepath.Join(sub, "inner.txt"), "inner")
			if got := leftovers(t, root); len(got) != 0 {
				t.Errorf("leftovers = %v, want none", got)
			}
		})
	}

	t.Run("independent destinations stay concurrent", func(t *testing.T) {
		root := realTempDir(t)
		first := f.start(t, "leaf.txt", filepath.Join(root, "new", "a"), true)
		first.waitDownloading(t)
		second := f.start(t, "other.txt", filepath.Join(root, "new", "b"), false)
		if err := second.wait(t); err != nil {
			t.Fatalf("independent download: %v", err)
		}
		assertContent(t, filepath.Join(root, "new", "b"), "other")
		first.resume()
		if err := first.wait(t); err != nil {
			t.Fatalf("paused download: %v", err)
		}
		assertContent(t, filepath.Join(root, "new", "a"), "leaf")
		if got := leftovers(t, root); len(got) != 0 {
			t.Errorf("leftovers = %v, want none", got)
		}
	})

	t.Run("canceled wait leaves nothing", func(t *testing.T) {
		root := realTempDir(t)
		sub := filepath.Join(root, "new", "sub")
		ancestor := f.start(t, "sub", sub, true)
		ancestor.waitDownloading(t)
		descendant := f.start(t, "leaf.txt", filepath.Join(sub, "x.txt"), false)
		descendant.waitPreparing(t)
		descendant.assertWaiting(t, "descendant")
		descendant.cancel()
		if err := descendant.wait(t); !errors.Is(err, context.Canceled) {
			t.Errorf("canceled download error = %v, want context cancellation", err)
		}
		assertMissing(t, sub, "the canceled download created the ancestor destination")

		ancestor.resume()
		if err := ancestor.wait(t); err != nil {
			t.Fatalf("ancestor download: %v", err)
		}
		assertContent(t, filepath.Join(sub, "inner.txt"), "inner")
		assertMissing(t, filepath.Join(sub, "x.txt"), "the canceled download published")
		if got := leftovers(t, root); len(got) != 0 {
			t.Errorf("leftovers = %v, want none", got)
		}
	})
}
