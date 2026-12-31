// SPDX-License-Identifier: FSL-1.1-ALv2

package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
)

func TestInstallerMatchesHealthyCopiesOnly(t *testing.T) {
	t.Parallel()
	p := Payloads{Dir: t.TempDir(), Write: store.WriteFileAtomic}
	data := []byte("agent")
	if err := p.Initialize(data); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(p.Dir, "ownsand-service.exe")
	working := p.working(digestBytes(data))
	retained := p.retained(digestBytes(data))
	if p.Matches(data) {
		t.Fatal("missing launcher reported healthy")
	}
	if err := os.WriteFile(launcher, data, 0700); err != nil {
		t.Fatal(err)
	}
	if !p.Matches(data) {
		t.Fatal("a repeated installation would stop a healthy service")
	}
	for _, path := range []string{working, retained, launcher} {
		if err := os.WriteFile(path, []byte("new version"), 0700); err != nil {
			t.Fatal(err)
		}
		if p.Matches(data) {
			t.Fatalf("%s changed", path)
		}
		if err := os.WriteFile(path, data, 0700); err != nil {
			t.Fatal(err)
		}
		if !IsServiceFile(filepath.Base(path)) {
			t.Fatalf("cleanup would miss %s", path)
		}
	}
	for _, name := range []string{"run-user-data", "payload-readme", "selected.old", "agent.json"} {
		if IsServiceFile(name) {
			t.Fatalf("cleanup would delete %s", name)
		}
	}
	if !IsServiceFile("installer.lock") {
		t.Fatal("cleanup would miss installer.lock")
	}
}
