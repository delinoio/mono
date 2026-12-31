// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"golang.org/x/sys/windows"
)

func TestWritePublishUsesOpenedDirectory(t *testing.T) {
	t.Parallel()
	const staging, target = "staging.tmp", "target.txt"
	dir, other := t.TempDir(), t.TempDir()
	stagePath := filepath.Join(dir, staging)
	if err := os.WriteFile(stagePath, []byte("upload"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, parent := range []string{dir, other} {
		if err := os.WriteFile(filepath.Join(parent, target), []byte("existing"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	identity, err := identityOfPath(stagePath)
	if err != nil {
		t.Fatal(err)
	}

	// The entry paths name the other directory on disk. The opener selects
	// which directory the handle names. If publication uses either entry
	// path again, it will miss the staging file or replace the other target.
	e := &writeEntry{tmp: filepath.Join(other, staging), target: filepath.Join(other, target)}
	directoryAtOpen := other
	opens := 0
	openDirectory := func(path string) (windows.Handle, error) {
		opens++
		if path != prefixLongPath(other) {
			t.Fatalf("open directory %q, want %q", path, prefixLongPath(other))
		}
		handle, err := openWritePublishDirectory(extendedPath(directoryAtOpen))
		directoryAtOpen = other
		return handle, err
	}

	if err := publishWriteWithDirectory(e, identity, openDirectory); !errors.Is(err, errUnverifiedStaging) || e.recordOnly {
		t.Fatalf("publish with missing staging = %v, record only = %t", err, e.recordOnly)
	}
	assertWritePublicationContent(t, filepath.Join(dir, target), "existing")
	assertWritePublicationContent(t, filepath.Join(other, target), "existing")

	directoryAtOpen = dir
	if err := publishWriteWithDirectory(e, identity, openDirectory); err != nil {
		t.Fatal(err)
	}
	if opens != 2 || !e.recordOnly {
		t.Fatalf("after publication: directory opens = %d, record only = %t", opens, e.recordOnly)
	}
	assertWritePublicationContent(t, filepath.Join(dir, target), "upload")
	assertWritePublicationContent(t, filepath.Join(other, target), "existing")
	if _, err := os.Stat(stagePath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("staging file after publication = %v, want absent", err)
	}
}

func TestWriteFinishReplacesFileInJunctionAndLongPaths(t *testing.T) {
	t.Parallel()
	for _, pathKind := range []string{"junction", "long", "extended"} {
		t.Run(pathKind, func(t *testing.T) {
			t.Parallel()
			var path, target string
			if pathKind == "junction" {
				dir := t.TempDir()
				link := filepath.Join(t.TempDir(), "junction")
				createJunction(t, link, dir)
				target, path = filepath.Join(dir, "file.txt"), filepath.Join(link, "file.txt")
				if err := os.WriteFile(target, []byte("existing"), 0o600); err != nil {
					t.Fatal(err)
				}
			} else {
				target = makeLongFile(t, "existing")
				path = target
				if pathKind == "extended" {
					path = prefixLongPath(path)
				}
			}

			finishWindowsTestUpload(t, path)
			assertWritePublicationContent(t, target, "upload")
		})
	}
}

func TestWriteFinishPreservesVerbatimTargetName(t *testing.T) {
	t.Parallel()
	for label, suffix := range map[string]string{"period": ".", "space": " "} {
		t.Run(label, func(t *testing.T) {
			t.Parallel()
			sibling := filepath.Join(prefixLongPath(t.TempDir()), "file.txt")
			target := sibling + suffix
			writePublicationFixture(t, sibling, "sibling")
			writePublicationFixture(t, target, "existing")
			assertWritePublicationContent(t, sibling, "sibling")

			finishWindowsTestUpload(t, target)
			assertWritePublicationContent(t, target, "upload")
			assertWritePublicationContent(t, sibling, "sibling")
		})
	}
}

func TestWriteFinishPreservesTrailingSpaceInParentName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		extended     bool
		plainSibling bool
	}{
		{name: "ordinary"},
		{name: "extended", extended: true},
		{name: "ordinary with sibling", plainSibling: true},
		{name: "extended with sibling", extended: true, plainSibling: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			plainDir := filepath.Join(aliasDir(t), "directory")
			spaceDir := plainDir + " "
			if err := os.Mkdir(prefixLongPath(spaceDir), 0o700); err != nil {
				t.Fatal(err)
			}
			sibling := filepath.Join(plainDir, "file.txt")
			if tc.plainSibling {
				if err := os.Mkdir(plainDir, 0o700); err != nil {
					t.Fatal(err)
				}
				writePublicationFixture(t, sibling, "sibling")
			}
			path := filepath.Join(spaceDir, "file.txt")
			target := prefixLongPath(path)
			writePublicationFixture(t, target, "existing")
			if tc.extended {
				path = target
			}
			assertWritePublicationContent(t, path, "existing")

			finishWindowsTestUpload(t, path)
			assertWritePublicationContent(t, target, "upload")
			if tc.plainSibling {
				assertWritePublicationContent(t, sibling, "sibling")
			} else if _, err := os.Stat(plainDir); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("directory without trailing space after finish = %v, want absent", err)
			}
		})
	}
}

func writePublicationFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertWritePublicationContent(t *testing.T, path, want string) {
	t.Helper()
	if data, err := os.ReadFile(path); err != nil || string(data) != want {
		t.Fatalf("read %q = %q, %v, want %q", path, data, err, want)
	}
}

func finishWindowsTestUpload(t *testing.T, path string) {
	t.Helper()
	h := newHarness(t, nil)
	req := &ownsandv1.WriteFileRequest{
		SandboxId: testSandbox, WriteId: newID(t), Path: path,
		BindingSalt: make([]byte, 32), Data: []byte("upload"),
	}
	if _, err := h.write(req); err != nil {
		t.Fatal(err)
	}
	req.Data, req.Offset = nil, 6
	req.Finish = &ownsandv1.WriteFileFinish{SizeBytes: 6}
	if _, err := h.write(req); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tempPath(path, req.GetWriteId())); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("staging file after finish = %v, want absent", err)
	}
}
