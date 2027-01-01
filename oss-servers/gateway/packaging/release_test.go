// SPDX-License-Identifier: Apache-2.0

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The release builds from an archive of `sources`, so a repository package
// outside that list breaks only the release build.
func TestSourcesCoverCommandImports(t *testing.T) {
	t.Parallel()
	const module = "github.com/delinoio/mono/"
	for _, arch := range platforms {
		t.Run(arch, func(t *testing.T) {
			t.Parallel()
			out, err := command("", arch, "go", "list", "-mod=readonly", "-tags=timetzdata", "-deps", module+"cmds/delino-gateway")
			if err != nil {
				t.Fatal(err)
			}
			for pkg := range strings.FieldsSeq(string(out)) {
				dir, ok := strings.CutPrefix(pkg, module)
				if ok && !slices.ContainsFunc(sources, func(s string) bool { return strings.HasPrefix(dir+"/", s+"/") }) {
					t.Errorf("the release archive has no %s", dir)
				}
			}
		})
	}
}

// TestSourcesCoverSharedBackoff checks that the release archive includes the
// shared backoff sleep helper that the gateway connect checks compile into the
// command.
func TestSourcesCoverSharedBackoff(t *testing.T) {
	t.Parallel()
	if !slices.Contains(sources, "internal/backoff") {
		t.Fatal("the release archive has no internal/backoff source for the gateway connect checks")
	}
	out, err := command("", "amd64", "go", "list", "-mod=readonly", "-tags=timetzdata", "-deps", "github.com/delinoio/mono/cmds/delino-gateway")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(strings.Fields(string(out)), "github.com/delinoio/mono/internal/backoff") {
		t.Fatal("the gateway command no longer imports internal/backoff; update TestSourcesCoverSharedBackoff")
	}
}

// TestSourcesCoverSharedFileLock checks that the release archive includes the
// shared file lock helper that the credential store compiles into the gateway.
func TestSourcesCoverSharedFileLock(t *testing.T) {
	t.Parallel()
	if !slices.Contains(sources, "internal/filelock") {
		t.Fatal("the release archive has no internal/filelock source for the credential store lock")
	}
	out, err := command("", "amd64", "go", "list", "-mod=readonly", "-tags=timetzdata", "-deps", "github.com/delinoio/mono/cmds/delino-gateway")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(strings.Fields(string(out)), "github.com/delinoio/mono/internal/filelock") {
		t.Fatal("the gateway command no longer imports internal/filelock; update TestSourcesCoverSharedFileLock")
	}
}

// TestSourcesCoverCredentialStoreOwnerAccess checks that the release archive
// includes the directory helper that the credential store compiles into the
// gateway.
func TestSourcesCoverCredentialStoreOwnerAccess(t *testing.T) {
	t.Parallel()
	if !slices.Contains(sources, "internal/fsutil") {
		t.Fatal("the release archive has no internal/fsutil source for credential store directory creation")
	}
	out, err := command("", "amd64", "go", "list", "-mod=readonly", "-tags=timetzdata", "-deps", "github.com/delinoio/mono/cmds/delino-gateway")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(strings.Fields(string(out)), "github.com/delinoio/mono/internal/fsutil") {
		t.Fatal("the gateway command no longer imports internal/fsutil; update TestSourcesCoverCredentialStoreOwnerAccess")
	}
}

func TestSourcesCoverConsoleDependencies(t *testing.T) {
	t.Parallel()
	var manifest struct {
		Dependencies map[string]string
	}
	data, err := os.ReadFile("../../../apps/gateway/package.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	for name, version := range manifest.Dependencies {
		if strings.HasPrefix(version, "workspace:") && !slices.Contains(sources, "packages/"+name) {
			t.Errorf("the release archive has no source for console dependency %s", name)
		}
	}
}

func TestArchive(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	members := map[string]int64{"delino-gateway": 0755, "LICENSE": 0644, "NOTICE": 0644, "THIRD_PARTY_NOTICES": 0644}
	for name := range members {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("excluded"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "bundle.tar.gz")
	var first []byte
	for range 2 {
		if err := archive(dir, path); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if first != nil && !bytes.Equal(first, b) {
			t.Fatal("same inputs produced different archives")
		}
		first = b
	}
	gz, err := gzip.NewReader(bytes.NewReader(first))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(tr)
		mode, ok := members[h.Name]
		if err != nil || !ok || mode != h.Mode || string(b) != h.Name {
			t.Fatalf("unexpected archive entry %v", h)
		}
		delete(members, h.Name)
	}
	if len(members) > 0 {
		t.Fatalf("missing members %v", members)
	}
	if err = os.Remove(filepath.Join(dir, "NOTICE")); err != nil {
		t.Fatal(err)
	}
	if err = archive(dir, path); err == nil {
		t.Fatal("packaged without notice")
	}
}

func TestInspectRejectsCorruptArchive(t *testing.T) {
	t.Parallel()
	// Exercise the revision check without requiring the Go test runner to live
	// in a Git checkout (source distributions can run the same tests).
	dir := t.TempDir()
	c := candidate{"v1.0.0", "fixture", map[string]string{}}
	for _, arch := range platforms {
		name := c.name(arch)
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(arch), 0600); err != nil {
			t.Fatal(err)
		}
		digest, err := checksum(path)
		if err != nil {
			t.Fatal(err)
		}
		c.Archives[name] = digest
	}
	if err := writeJSON(filepath.Join(dir, "candidate.json"), c); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(c.sums()), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := inspect(dir, "fixture"); err != nil {
		t.Fatal(err)
	}
	if _, err := inspect(dir, "another"); err == nil {
		t.Fatal("accepted stale release revision")
	}
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte("stale"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := inspect(dir, "fixture"); err == nil {
		t.Fatal("accepted a stale checksum file")
	}
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(c.sums()), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, c.name("amd64")), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := inspect(dir, "fixture"); err == nil {
		t.Fatal("accepted corrupt archive")
	}
}
