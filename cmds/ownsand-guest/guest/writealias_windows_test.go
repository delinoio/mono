// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// win32Aliases returns spellings that Win32 can resolve to the entry
// ".ownsand-<id>.tmp". "OWNSAN~1.TMP" is the 8.3 name that the entry would
// have if it were not a hard link; it guards a change of how staging is made.
func win32Aliases(id string) map[string]string {
	name := ".ownsand-" + id + ".tmp"
	return map[string]string{
		"dot":       name + ".",
		"dots":      name + "...",
		"space":     name + " ",
		"dot space": name + " . ",
		"case dot":  strings.ToUpper(name) + ".",
		"short":     "OWNSAN~1.TMP",
	}
}

// aliasDir returns a short directory. Go adds the extended-length prefix to a
// long path, and Win32 does not normalize such a path.
func aliasDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "wa")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func requireAbsent(t *testing.T, path string) {
	t.Helper()
	if data, err := os.ReadFile(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("destination visible before finish: %q, %v", data, err)
	}
}

func TestWriteStagingSeparateFromWin32Alias(t *testing.T) {
	t.Parallel()
	for label := range win32Aliases("") {
		t.Run(label, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, nil)
			dir := aliasDir(t)
			id := newID(t)
			target := dir + `\` + win32Aliases(id)[label]
			req := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: id, Path: target, BindingSalt: make([]byte, 32), Data: []byte("hello")}
			if _, errd := h.write(req); errd != nil {
				t.Fatal(errd)
			}
			requireAbsent(t, target)
			req.Data, req.Offset = nil, 5
			req.Finish = &ownsandv1.WriteFileFinish{SizeBytes: 5}
			if _, errd := h.write(req); errd != nil {
				t.Fatal(errd)
			}
			if got, err := os.ReadFile(target); err != nil || string(got) != "hello" {
				t.Fatalf("destination after finish: %q, %v", got, err)
			}
			if items, err := os.ReadDir(dir); err != nil || len(items) != 1 {
				t.Fatalf("directory after finish: %v, %v", items, err)
			}
		})
	}
}

// A "::$DATA" suffix names the default data stream of the file, so it is one
// more spelling of the staging entry.
func TestWriteStagingSeparateFromDefaultStreamName(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	id := newID(t)
	target := filepath.Join(aliasDir(t), ".ownsand-"+id+".tmp::$DATA")
	req := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: id, Path: target, BindingSalt: make([]byte, 32), Data: []byte("hello")}
	if _, errd := h.write(req); errd != nil {
		t.Fatal(errd)
	}
	requireAbsent(t, target)
}

func TestWriteExpiryOfWin32AliasTarget(t *testing.T) {
	t.Parallel()
	for label := range win32Aliases("") {
		t.Run(label, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, nil)
			dir := aliasDir(t)
			id := newID(t)
			target := dir + `\` + win32Aliases(id)[label]
			req := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: id, Path: target, BindingSalt: make([]byte, 32), Data: []byte("partial")}
			if _, errd := h.write(req); errd != nil {
				t.Fatal(errd)
			}
			h.clock.Advance(16 * time.Minute)
			h.srv.Sweep()
			requireAbsent(t, target)
			if items, err := os.ReadDir(dir); err != nil || len(items) != 0 {
				t.Fatalf("directory after expiry: %v, %v", items, err)
			}
		})
	}
}

func TestWriteKeepsPriorContentOfWin32AliasTarget(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	id := newID(t)
	target := aliasDir(t) + `\.ownsand-` + id + ".tmp."
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	req := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: id, Path: target, BindingSalt: make([]byte, 32), Data: []byte("new")}
	if _, errd := h.write(req); errd != nil {
		t.Fatal(errd)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "old" {
		t.Fatalf("destination before finish: %q, %v", got, err)
	}
	h.clock.Advance(16 * time.Minute)
	h.srv.Sweep()
	if got, err := os.ReadFile(target); err != nil || string(got) != "old" {
		t.Fatalf("destination after expiry: %q, %v", got, err)
	}
}
