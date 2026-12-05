// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"archive/tar"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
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

// TestExtractAcceptsLinksThatResolveInsideOnUnix checks that a relative link
// whose ".." follows another link is judged by the filesystem resolution of the
// staged tree, as the operating system resolves it, and not by cleaning the
// target text. Windows resolves ".." lexically, so the text check still
// applies there and these archives are rejected.
func TestExtractAcceptsLinksThatResolveInsideOnUnix(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("Windows resolves .. lexically and rejects these targets")
	}
	dir := filepath.Join(t.TempDir(), "dest")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	extractor := archiveExtractor{fileLimit: 100, totalLimit: 1000}
	_, err := extractor.extractArchive(t.Context(), tarOf(t,
		&tar.Header{Typeflag: tar.TypeReg, Name: "notes.txt", Mode: 0o644, Size: 5},
		&tar.Header{Typeflag: tar.TypeDir, Name: "projects/", Mode: 0o755},
		&tar.Header{Typeflag: tar.TypeDir, Name: "projects/current/", Mode: 0o755},
		&tar.Header{Typeflag: tar.TypeSymlink, Name: "shortcut", Linkname: "projects/current"},
		&tar.Header{Typeflag: tar.TypeSymlink, Name: "result", Linkname: "shortcut/../../notes.txt"},
		&tar.Header{Typeflag: tar.TypeSymlink, Name: "hop", Linkname: "shortcut"},
		&tar.Header{Typeflag: tar.TypeSymlink, Name: "result2", Linkname: "hop/../../notes.txt"},
	), dir)
	if err != nil {
		t.Fatalf("extraction of links that resolve inside = %v", err)
	}
	for _, link := range []struct{ name, target string }{
		{"result", "shortcut/../../notes.txt"},
		{"hop", "shortcut"},
		{"result2", "hop/../../notes.txt"},
		{"shortcut", "projects/current"},
	} {
		if got, err := os.Readlink(filepath.Join(dir, link.name)); err != nil || got != link.target {
			t.Errorf("Readlink(%q) = %q, %v, want %q", link.name, got, err, link.target)
		}
	}
	for _, name := range []string{"result", "result2"} {
		if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(data) != "xxxxx" {
			t.Errorf("reading %s = %q, %v, want the content of notes.txt", name, data, err)
		}
	}
}

// TestExtractStillRejectsUnverifiableLinks checks the links that must fail
// before publication on every system: targets that are empty or absolute,
// targets that leave the root once the tree resolves, and chains that the
// resolution cannot finish.
func TestExtractStillRejectsUnverifiableLinks(t *testing.T) {
	t.Parallel()

	long := []*tar.Header{{Typeflag: tar.TypeDir, Name: "logs/", Mode: 0o755}}
	for i := 0; i <= maxLinkHops; i++ {
		target := fmt.Sprintf("h%d", i+1)
		if i == maxLinkHops {
			target = "logs"
		}
		long = append(long, &tar.Header{Typeflag: tar.TypeSymlink, Name: fmt.Sprintf("h%d", i), Linkname: target})
	}
	for name, entries := range map[string][]*tar.Header{
		"empty target":    {{Typeflag: tar.TypeSymlink, Name: "l", Linkname: ""}},
		"absolute target": {{Typeflag: tar.TypeSymlink, Name: "l", Linkname: "/etc/passwd"}},
		"parent target":   {{Typeflag: tar.TypeSymlink, Name: "l", Linkname: "../x"}},
		"parent of root through a link": {
			{Typeflag: tar.TypeDir, Name: "d/", Mode: 0o755},
			{Typeflag: tar.TypeSymlink, Name: "d/up", Linkname: ".."},
			{Typeflag: tar.TypeSymlink, Name: "l", Linkname: "d/up/../../x"},
		},
		"link cycle": {
			{Typeflag: tar.TypeSymlink, Name: "a", Linkname: "b"},
			{Typeflag: tar.TypeSymlink, Name: "b", Linkname: "a"},
			{Typeflag: tar.TypeSymlink, Name: "c", Linkname: "a/../x"},
		},
		"chain longer than the limit": long,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			parent := t.TempDir()
			dir := filepath.Join(parent, "dest")
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "keep"), []byte("old"), 0o644); err != nil {
				t.Fatal(err)
			}
			// extractArchive stages in a separate directory in the download
			// path, so extract into an empty one here and keep dir apart.
			staged := filepath.Join(parent, "staged")
			if err := os.Mkdir(staged, 0o755); err != nil {
				t.Fatal(err)
			}
			extractor := archiveExtractor{fileLimit: 100, totalLimit: 1000}
			if _, err := extractor.extractArchive(t.Context(), tarOf(t, entries...), staged); err == nil {
				t.Fatal("extraction accepted a link that the SDK cannot verify")
			}
			if data, err := os.ReadFile(filepath.Join(dir, "keep")); err != nil || !strings.HasPrefix(string(data), "old") {
				t.Errorf("the existing destination changed: %q, %v", data, err)
			}
		})
	}
}

// TestDownloadAcceptsLinksThatResolveInsideOnUnix runs the public download
// path on a guest directory whose link only resolves inside the directory in
// filesystem order, and on one whose link leaves it.
func TestDownloadAcceptsLinksThatResolveInsideOnUnix(t *testing.T) {
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, posixGuestOS())
	for name, escape := range map[string]bool{"inside": false, "outside": true} {
		guest := filepath.Join(ds.GetWorkspacePath(), name)
		if err := os.MkdirAll(filepath.Join(guest, "projects", "current"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(guest, "notes.txt"), []byte("notes"), 0o644); err != nil {
			t.Fatal(err)
		}
		resultTarget := "shortcut/../../notes.txt"
		if escape {
			resultTarget = "shortcut/../../../notes.txt"
		}
		for link, target := range map[string]string{"shortcut": "projects/current", "result": resultTarget} {
			if err := os.Symlink(target, filepath.Join(guest, link)); err != nil {
				t.Skipf("the guest does not support symbolic links: %v", err)
			}
		}
		local := filepath.Join(t.TempDir(), "result")
		_, err := c.Download(t.Context(), DownloadParams{
			OrganizationID: org, DevSessionID: ds.GetDevSessionId(),
			GuestPath: name, LocalPath: local,
		})
		if escape {
			if err == nil {
				t.Errorf("%s: the download accepted a link that leaves the destination", name)
			}
			if _, statErr := os.Lstat(local); !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("%s: a rejected download published the destination: %v", name, statErr)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: download = %v", name, err)
		}
		if data, err := os.ReadFile(filepath.Join(local, "result")); err != nil || string(data) != "notes" {
			t.Errorf("%s: reading result = %q, %v, want the content of notes.txt", name, data, err)
		}
	}
}
