// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"archive/tar"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDownloadResolvesLocalDestination(t *testing.T) { //nolint:paralleltest // Not parallel: changes the working directory.
	needPOSIX(t)
	c, server, org := newTestClient(t, "")
	session := newSession(t, c, server, org, posixGuestOS())

	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(t *testing.T, path, want string) {
		t.Helper()
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Errorf("read %q = %q, %v, want %q", path, got, err, want)
		}
	}
	write(filepath.Join(session.GetWorkspacePath(), "guest.txt"), "downloaded")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	if err := os.MkdirAll("target/child", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target/child", "link"); err != nil {
		t.Fatal(err)
	}
	write("out.txt", "lexical sentinel")
	write("old.txt", "symlink target sentinel")
	if err := os.Symlink("../old.txt", "target/out.txt"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink("link/../out.txt"); err != nil || got != "../old.txt" {
		t.Fatalf("filesystem resolution = %q, %v, want ../old.txt", got, err)
	}

	for _, tc := range []struct{ name, input, want string }{
		{"replace symlink", "link/../out.txt", "target/out.txt"},
		{"create parents after traversal", root + "/link/../new/nested/out.txt", "target/new/nested/out.txt"},
		{"relative path", "relative/out.txt", "relative/out.txt"},
		{"absolute path", root + "/absolute/out.txt", "absolute/out.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := c.Download(t.Context(), DownloadParams{
				OrganizationID: org, DevSessionID: session.GetDevSessionId(),
				GuestPath: "guest.txt", LocalPath: tc.input,
			})
			if err != nil {
				t.Fatal(err)
			}
			if want := filepath.Join(root, tc.want); res.LocalPath != want {
				t.Errorf("download destination = %q, want %q", res.LocalPath, want)
			}
			read(t, tc.want, "downloaded")
			read(t, "out.txt", "lexical sentinel")
			read(t, "old.txt", "symlink target sentinel")
		})
	}
}

func TestDownloadArchiveRootEntry(t *testing.T) {
	t.Parallel()
	for _, existing := range []bool{false, true} {
		t.Run(map[bool]string{false: "absent", true: "existing"}[existing], func(t *testing.T) {
			file := &tar.Header{Name: "./file.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1}
			for _, root := range []string{"/", `\`, "C:/"} {
				t.Run("absolute "+root, func(t *testing.T) {
					parent := t.TempDir()
					dest, result, err := downloadCaseArchive(t, parent, existing,
						&tar.Header{Name: root, Typeflag: tar.TypeDir, Mode: 0o755}, file)
					if result != nil || err == nil || !strings.Contains(err.Error(), "has an absolute path") {
						t.Fatalf("download = %+v, %v, want an absolute path error", result, err)
					}
					if existing {
						checkDownloadedFiles(t, dest, []string{"keep.txt"}, []string{"old"})
					} else if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("failed download changed absent destination: %v", err)
					}
				})
			}
			for _, root := range []string{"./", "."} {
				t.Run("root "+root, func(t *testing.T) {
					parent := t.TempDir()
					dest, result, err := downloadCaseArchive(t, parent, existing,
						&tar.Header{Name: root, Typeflag: tar.TypeDir, Mode: 0o755}, file)
					if err != nil || result == nil || !result.Directory || result.Files != 1 {
						t.Fatalf("download = %+v, %v", result, err)
					}
					checkDownloadedFiles(t, dest, []string{"file.txt"}, []string{"x"})
				})
			}
		})
	}
}
