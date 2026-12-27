// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package main

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The reset confirmation names the physical directory that reset wiped, not
// the lexical cleaning of a path with a symlinked parent followed by "..".
func TestResetReportsResolvedStateDir(t *testing.T) {
	clearAgentEnv(t)
	t.Setenv("OWNSAND_AGENT_RUNTIME", "process")
	t.Setenv("NO_COLOR", "1")
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	resolved := filepath.Join(base, "real", "state")
	lexical := filepath.Join(base, "state")
	spelled := filepath.Join(base, "link") + string(filepath.Separator) + ".." + string(filepath.Separator) + "state"
	if err := os.MkdirAll(filepath.Join(base, "real", "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("real", "sub"), filepath.Join(base, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	var markers []string
	for _, dir := range []string{resolved, lexical} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		marker := filepath.Join(dir, "sentinel")
		if err := os.WriteFile(marker, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		markers = append(markers, marker)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"reset", "--yes", "--state-dir", spelled}, nil, &out, &errb); code != exitOK {
		t.Fatalf("reset: %d, stderr %q", code, errb.String())
	}
	want := "Local agent data deleted from " + resolved
	if got := strings.TrimSpace(out.String()); got != want {
		t.Fatalf("stdout %q, want %q", got, want)
	}
	if strings.Contains(out.String(), lexical+"\n") {
		t.Fatalf("stdout names the lexical directory: %q", out.String())
	}
	if _, err := os.Stat(markers[0]); !os.IsNotExist(err) {
		t.Fatalf("resolved sentinel survived: %v", err)
	}
	if _, err := os.Stat(markers[1]); err != nil {
		t.Fatalf("lexical sentinel changed: %v", err)
	}
}

// An absent state directory is named by its cleaned configured path, not by
// the physical path that it would have, and reset changes nothing.
func TestResetReportsConfiguredPathForAbsentStateDir(t *testing.T) {
	sep := string(filepath.Separator)
	for _, tc := range []struct {
		name  string
		dirs  []string
		links map[string]string
		// spelled is relative to the base directory and is not cleaned.
		spelled string
	}{
		{
			name:    "symlink followed by dot-dot",
			dirs:    []string{"real/sub"},
			links:   map[string]string{"link": "real/sub"},
			spelled: "link" + sep + ".." + sep + "state",
		},
		{
			name:    "symlinked parent",
			dirs:    []string{"real"},
			links:   map[string]string{"link": "real"},
			spelled: "link" + sep + "state",
		},
		{name: "no symlink", spelled: "state"},
		{
			name:    "unresolvable",
			links:   map[string]string{"dangle": "missing"},
			spelled: "dangle" + sep + "state",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearAgentEnv(t)
			t.Setenv("OWNSAND_AGENT_RUNTIME", "process")
			t.Setenv("NO_COLOR", "1")
			base, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			for _, dir := range tc.dirs {
				if err := os.MkdirAll(filepath.Join(base, dir), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			for name, target := range tc.links {
				if err := os.Symlink(target, filepath.Join(base, name)); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			}
			before := treeEntries(t, base)
			spelled := base + sep + tc.spelled
			var out, errb bytes.Buffer
			if code := run([]string{"reset", "--yes", "--state-dir", spelled}, nil, &out, &errb); code != exitOK {
				t.Fatalf("reset: %d, stderr %q", code, errb.String())
			}
			want := "Local agent data deleted from " + filepath.Clean(spelled) + "\n"
			if got := out.String(); got != want {
				t.Fatalf("stdout %q, want %q", got, want)
			}
			if after := treeEntries(t, base); !slices.Equal(after, before) {
				t.Fatalf("reset changed the tree: %q, want %q", after, before)
			}
		})
	}
}

// treeEntries lists every entry below root without following symlinks.
func treeEntries(t *testing.T, root string) []string {
	t.Helper()
	var entries []string
	if err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		entries = append(entries, path)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return entries
}
