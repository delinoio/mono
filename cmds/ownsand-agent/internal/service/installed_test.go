// SPDX-License-Identifier: FSL-1.1-ALv2

package service

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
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

var setupNoticeNames = []string{"LICENSE", "GO-LICENSE", "THIRD-PARTY-LICENSES.txt"}

func TestIsSetupFileOwnsOnlySetupFiles(t *testing.T) {
	t.Parallel()
	digest := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name string
		want bool
	}{
		{name: "ownsand-service.exe", want: true},
		{name: PackageStateDirName, want: true},
		{name: "selected", want: true},
		{name: "installer.lock", want: true},
		{name: "payload-" + digest + ".exe", want: true},
		{name: "run-" + digest + ".exe.new", want: true},
		{name: ".selected.tmp-12", want: true},
		{name: ".payload-" + digest + ".exe.tmp-3", want: true},
		{name: ".ownsand-service.exe.tmp-123", want: true},
		{name: ".package-state-dir.tmp-7", want: true},
		{name: ".LICENSE.tmp-1", want: true},
		{name: ".GO-LICENSE.tmp-20", want: true},
		{name: ".THIRD-PARTY-LICENSES.txt.tmp-9", want: true},
		{name: "setup-notes"},
		{name: "unrelated.txt"},
		{name: ".ownsand-service.exe.tmp-x"},
		{name: ".ownsand-service.exe.tmp-"},
		{name: ".ownsand-service.exe.tmp-12.old"},
		{name: "ownsand-service.exe.tmp-12"},
		{name: ".package-state-dir.tmp-"},
		{name: "package-state-dir.tmp-1"},
		{name: ".LICENSE"},
		{name: "LICENSE.tmp-1"},
		{name: ".NOTICE.tmp-1"},
		{name: ".tmp-1"},
	} {
		if got := IsSetupFile(tc.name, setupNoticeNames); got != tc.want {
			t.Errorf("IsSetupFile(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestRemoveSetupFilesKeepsUnrelatedEntries(t *testing.T) {
	t.Parallel()
	digest := strings.Repeat("b", 64)
	dir := t.TempDir()
	for _, name := range []string{
		"ownsand-service.exe",
		PackageStateDirName,
		"selected",
		"payload-" + digest + ".exe",
		".selected.tmp-5",
		".payload-" + digest + ".exe.tmp-4",
		".ownsand-service.exe.tmp-123",
		".package-state-dir.tmp-8",
		".LICENSE.tmp-1",
		".GO-LICENSE.tmp-2",
		".THIRD-PARTY-LICENSES.txt.tmp-3",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("setup"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	keptFiles := []string{"setup-notes", ".ownsand-service.exe.tmp-x", "unrelated.txt", InstallerLockName}
	for _, name := range keptFiles {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	keptDirs := []string{"setup-scratch", ".ownsand-service.exe.tmp-9", ".LICENSE.tmp-5"}
	for _, name := range keptDirs {
		if err := os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := RemoveSetupFiles(dir, setupNoticeNames); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, entry := range entries {
		got = append(got, entry.Name())
	}
	want := append(slices.Clone(keptFiles), keptDirs...)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("entries after cleanup = %q, want %q", got, want)
	}
	if err := os.Remove(dir); err == nil {
		t.Fatal("cleanup removed the directory while unrelated entries exist")
	}
}

func TestRemoveSetupFilesLeavesDirectoryRemovable(t *testing.T) {
	t.Parallel()
	digest := strings.Repeat("c", 64)
	dir := t.TempDir()
	for _, name := range []string{
		"ownsand-service.exe",
		PackageStateDirName,
		"selected",
		"payload-" + digest + ".exe",
		".selected.tmp-1",
		".ownsand-service.exe.tmp-2",
		".package-state-dir.tmp-3",
		".LICENSE.tmp-4",
		".GO-LICENSE.tmp-5",
		".THIRD-PARTY-LICENSES.txt.tmp-6",
		InstallerLockName,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("setup"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := RemoveSetupFiles(dir, setupNoticeNames); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, InstallerLockName)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatalf("removing the launcher directory after cleanup: %v", err)
	}
}
