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
	opened, err := openWritePublishDirectory(extendedPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(opened)
	otherOpened, err := openWritePublishDirectory(extendedPath(other))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(otherOpened)

	if err := publishWriteInDirectory(otherOpened, staging, target, identity); !errors.Is(err, errUnverifiedStaging) {
		t.Fatalf("publish in directory without staging = %v, want an unverified staging error", err)
	}
	if err := publishWriteInDirectory(opened, staging, target, identity); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, target)); err != nil || string(data) != "upload" {
		t.Fatalf("published file = %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(other, target)); err != nil || string(data) != "existing" {
		t.Fatalf("file in other directory = %q, %v", data, err)
	}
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
			if data, err := os.ReadFile(target); err != nil || string(data) != "upload" {
				t.Fatalf("published file = %q, %v", data, err)
			}
			if _, err := os.Stat(tempPath(path, req.GetWriteId())); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("staging file after finish = %v, want absent", err)
			}
		})
	}
}
