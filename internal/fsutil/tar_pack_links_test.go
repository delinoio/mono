// SPDX-License-Identifier: Apache-2.0

package fsutil

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// packLinks creates the symbolic links of links (name to slash-separated
// target) in a new directory and packs it.
func packLinks(t *testing.T, links [][2]string) (*bytes.Buffer, string, error) {
	t.Helper()
	requireSymlinks(t)
	src := t.TempDir()
	for _, l := range links {
		if err := os.Symlink(filepath.FromSlash(l[1]), filepath.Join(src, filepath.FromSlash(l[0]))); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	return &buf, src, WriteTar(&buf, src)
}

func TestWriteTarRejectsLinksThatImportCannotResolve(t *testing.T) {
	// A chain of more links than os.Root follows.
	deep := [][2]string{{"l00", "l01"}, {"l01", "l02"}, {"l02", "l03"}, {"l03", "l04"}, {"l04", "l05"},
		{"l05", "l06"}, {"l06", "l07"}, {"l07", "l08"}, {"l08", "l09"}, {"l09", "l10"}, {"l10", "end"}}
	tests := []struct {
		name  string
		links [][2]string
		entry string
		// secret is a link target that the error must not contain.
		secret string
	}{
		{name: "link to itself", links: [][2]string{{"self", "self"}}, entry: "self"},
		{name: "two links to each other", links: [][2]string{{"loop-a", "loop-b"}, {"loop-b", "loop-a"}}, entry: "loop-a", secret: "loop-b"},
		{name: "dot-dot after a link to the root", links: [][2]string{{"a", "."}, {"b", "a/.."}}, entry: "b", secret: filepath.FromSlash("a/..")},
		{name: "chain that is too deep", links: deep, entry: "l00", secret: "l01"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			buf, _, err := packLinks(t, tt.links)
			if err == nil {
				// Windows cleans ".." lexically, so os.Root can accept a
				// link there. A pack that succeeds must still import.
				if rerr := ReadTar(buf, t.TempDir()); rerr != nil {
					t.Fatalf("WriteTar packed an archive that ReadTar rejects: %v", rerr)
				}
				if runtime.GOOS != "windows" {
					t.Fatal("WriteTar packed a link that does not resolve inside the source")
				}
				return
			}
			if !strings.Contains(err.Error(), `"`+tt.entry+`"`) {
				t.Errorf("error %q does not name the entry %q", err, tt.entry)
			}
			if tt.secret != "" && strings.Contains(err.Error(), tt.secret) {
				t.Errorf("error %q leaks the link target", err)
			}
		})
	}
}

func TestWriteTarKeepsLinksThatImportAccepts(t *testing.T) {
	requireSymlinks(t)
	src := t.TempDir()
	if err := os.Mkdir(filepath.Join(src, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "sub", "data"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{
		"root":      ".",
		"file":      "sub/data",
		"dir":       "sub",
		"through":   "dir/..",
		"dangling":  "sub/missing",
		"past-file": "sub/data/x",
	}
	for name, target := range links {
		if err := os.Symlink(filepath.FromSlash(target), filepath.Join(src, name)); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	if err := WriteTar(&buf, src); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := ReadTar(&buf, dst); err != nil {
		t.Fatal(err)
	}
	for name, want := range links {
		got, err := os.Readlink(filepath.Join(dst, name))
		if err != nil || filepath.ToSlash(got) != want {
			t.Errorf("Readlink(%s) = %q, %v; want %q", name, got, err, want)
		}
	}
}
