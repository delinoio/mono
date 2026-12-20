// SPDX-License-Identifier: Apache-2.0

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestArchive(t *testing.T) {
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

func TestReleaseGate(t *testing.T) {
	expected := template(candidate{"v1.2.3", "revision", map[string]string{"archive": "digest"}}, map[string]string{"image": "id"})
	if err := expected.validate(expected); err == nil {
		t.Fatal("accepted empty template")
	}
	makeEvidence := func() evidence {
		e := template(expected.Candidate, expected.Images)
		e.Workload = "chat"
		e.Environment = "fixture"
		e.P95Milliseconds, e.RequestsPerSecond, e.ConcurrentRequests = 1, 1, 1
		for k := range e.Checks {
			e.Checks[k] = check{"test", "pass", "synthetic"}
		}
		return e
	}
	if err := makeEvidence().validate(expected); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{
		"operation/POST /v1/responses/input_tokens",
		"operation/GET /v1/files/{id}/content",
		"operation/POST /v1beta/models/{model}:countTokens",
		"operation/GET /api/v1/videos/{id}/content",
		"operation/GET /metrics",
		"management/key.derive",
		"management/usage.reconcile",
		"secret-store/vault",
		"hybrid/Fetch",
		"hybrid/Deliver",
		"live/video",
		"hybrid-peer",
		"contract/realtime",
		"preset/openai",
		"native-archive/arm64",
		"native-image/amd64",
	} {
		e := makeEvidence()
		if _, ok := e.Checks[k]; !ok {
			t.Fatalf("missing gate %s", k)
		}
		e.Checks[k] = check{"test", "skipped", "unavailable"}
		if e.validate(expected) == nil {
			t.Fatalf("skipped check %s passed", k)
		}
	}
	for _, mutate := range []func(*evidence){
		func(e *evidence) { e.Candidate.Revision = "different" },
		func(e *evidence) { e.Images = map[string]string{"image": "wrong-id"} },
		func(e *evidence) { e.Candidate.Archives = nil },
		func(e *evidence) { delete(e.Checks, "sdk") },
		func(e *evidence) { e.ConcurrentRequests = 0 },
		func(e *evidence) { e.Unperformed = []string{"recovery"} },
	} {
		e := makeEvidence()
		mutate(&e)
		if e.validate(expected) == nil {
			t.Fatal("accepted incomplete or stale evidence")
		}
	}
}

func TestInspectRejectsCorruptArchive(t *testing.T) {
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
	if err := os.WriteFile(filepath.Join(dir, c.name("amd64")), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := inspect(dir, "fixture"); err == nil {
		t.Fatal("accepted corrupt archive")
	}
}
