// SPDX-License-Identifier: Apache-2.0

package pins

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

var sha256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func TestEmbeddedPinsAreComplete(t *testing.T) {
	t.Parallel()
	p, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for name, runtime := range p.Runtimes {
		// Renovate changes Version; the checksums must follow in the same
		// change.
		if runtime.ChecksumsVersion != runtime.Version {
			t.Errorf("runtime %s: checksums are for %s, not %s; copy the SHA-256 values of the new release", name, runtime.ChecksumsVersion, runtime.Version)
		}
		if runtime.ReportedVersion != "v"+runtime.Version {
			t.Errorf("runtime %s: reported version %q does not match %q", name, runtime.ReportedVersion, runtime.Version)
		}
		for _, target := range Targets {
			archive, ok := runtime.Targets[target]
			if !ok {
				t.Errorf("runtime %s has no archive for %s", name, target)
				continue
			}
			if !sha256Pattern.MatchString(archive.SHA256) {
				t.Errorf("runtime %s %s: malformed SHA-256", name, target)
			}
			for _, problem := range archiveTargetProblems(name, runtime.Version, target, archive) {
				t.Error(problem)
			}
			if archive.Executable == "" || archive.NpmCli == "" || archive.GlobalModules == "" {
				t.Errorf("runtime %s %s: incomplete layout", name, target)
			}
		}
	}
	for _, vendor := range []sandcrewv1.AgentVendor{sandcrewv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE, sandcrewv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX} {
		v, ok := p.Vendor(vendor)
		if !ok {
			t.Errorf("no pins for %s", vendor)
			continue
		}
		for _, target := range Targets {
			if !v.Supports(target) {
				t.Errorf("%s does not support %s", vendor, target)
			}
		}
	}
}

// nodeArchiveSuffixes and nodeArchiveFormats state, independently of the
// embedded entries, which official Node.js archive each release target must
// install: the platform suffix of the archive name and its format. They are
// test data on purpose: deriving them from pins.json would accept an entry
// that is complete but belongs to another target.
var (
	nodeArchiveSuffixes = map[Target]string{
		TargetLinuxAMD64:   "linux-x64",
		TargetLinuxARM64:   "linux-arm64",
		TargetDarwinARM64:  "darwin-arm64",
		TargetWindowsAMD64: "win-x64",
		TargetWindowsARM64: "win-arm64",
	}
	nodeArchiveFormats = map[Target]ArchiveFormat{
		TargetLinuxAMD64:   ArchiveTarGz,
		TargetLinuxARM64:   ArchiveTarGz,
		TargetDarwinARM64:  ArchiveTarGz,
		TargetWindowsAMD64: ArchiveZip,
		TargetWindowsARM64: ArchiveZip,
	}
)

// archiveTargetProblems returns one message for each field of archive that
// differs from the official Node.js archive of release target target at
// version. Each message names the runtime, the release target and the
// mismatched field. It returns nil when the archive matches.
func archiveTargetProblems(runtime RuntimeName, version string, target Target, archive RuntimeArchive) []string {
	if runtime != RuntimeNode {
		return []string{fmt.Sprintf("runtime %s %s: no archive expectation for this runtime", runtime, target)}
	}
	suffix, ok := nodeArchiveSuffixes[target]
	format, formatOK := nodeArchiveFormats[target]
	if !ok || !formatOK {
		return []string{fmt.Sprintf("runtime %s %s: no archive expectation for this release target", runtime, target)}
	}
	wantRoot := "node-v" + version + "-" + suffix
	wantURL := "https://nodejs.org/dist/v" + version + "/" + wantRoot + "." + string(format)
	var problems []string
	if archive.URL != wantURL {
		problems = append(problems, fmt.Sprintf("runtime %s %s: field url is %q, want %q", runtime, target, archive.URL, wantURL))
	}
	if archive.Root != wantRoot {
		problems = append(problems, fmt.Sprintf("runtime %s %s: field root is %q, want %q", runtime, target, archive.Root, wantRoot))
	}
	if archive.Format != format {
		problems = append(problems, fmt.Sprintf("runtime %s %s: field format is %q, want %q", runtime, target, archive.Format, format))
	}
	return problems
}

// Every supported target resolves to its own versioned archive, and an
// archive entry that belongs to another target is rejected even when it is
// complete and uses the same format.
func TestArchiveTargetProblems(t *testing.T) {
	t.Parallel()
	p, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	node, ok := p.Runtimes[RuntimeNode]
	if !ok {
		t.Fatal("no node runtime pin")
	}
	for _, target := range Targets {
		archive, ok := node.Targets[target]
		if !ok {
			t.Fatalf("node has no archive for %s", target)
		}
		if problems := archiveTargetProblems(RuntimeNode, node.Version, target, archive); len(problems) != 0 {
			t.Errorf("committed %s entry is rejected: %s", target, strings.Join(problems, "; "))
		}
	}
	tests := []struct {
		name string
		// from is the target whose committed entry is copied under to.
		from, to Target
		// wantFields are the archive fields that the rejection names.
		wantFields []string
	}{
		{name: "linux-amd64 entry under linux-arm64", from: TargetLinuxAMD64, to: TargetLinuxARM64, wantFields: []string{"url", "root"}},
		{name: "windows-amd64 entry under windows-arm64 with the same zip format", from: TargetWindowsAMD64, to: TargetWindowsARM64, wantFields: []string{"url", "root"}},
		{name: "linux-amd64 entry under windows-amd64 with another format", from: TargetLinuxAMD64, to: TargetWindowsAMD64, wantFields: []string{"url", "root", "format"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mutated := node.Targets[tc.from]
			problems := archiveTargetProblems(RuntimeNode, node.Version, tc.to, mutated)
			if len(problems) == 0 {
				t.Fatalf("%s entry under %s is accepted", tc.from, tc.to)
			}
			message := strings.Join(problems, "; ")
			for _, want := range append([]string{string(RuntimeNode), string(tc.to)}, tc.wantFields...) {
				if !strings.Contains(message, want) {
					t.Errorf("rejection %q does not contain %q", message, want)
				}
			}
			// Restoring the original entry passes.
			if restored := archiveTargetProblems(RuntimeNode, node.Version, tc.to, node.Targets[tc.to]); len(restored) != 0 {
				t.Errorf("committed %s entry is rejected: %s", tc.to, strings.Join(restored, "; "))
			}
		})
	}
	t.Run("other format fields are checked on their own", func(t *testing.T) {
		t.Parallel()
		archive := node.Targets[TargetLinuxARM64]
		archive.Format = ArchiveZip
		problems := archiveTargetProblems(RuntimeNode, node.Version, TargetLinuxARM64, archive)
		if len(problems) != 1 || !strings.Contains(problems[0], "field format") || !strings.Contains(problems[0], string(TargetLinuxARM64)) {
			t.Fatalf("problems = %q, want one problem naming %s and field format", problems, TargetLinuxARM64)
		}
	})
}

// npmLockfile is the part of an npm lockfile (version 3) that the pin checks
// read.
type npmLockfile struct {
	LockfileVersion int                         `json:"lockfileVersion"`
	Packages        map[string]npmLockedPackage `json:"packages"`
}

type npmLockedPackage struct {
	Version   string `json:"version"`
	Resolved  string `json:"resolved"`
	Integrity string `json:"integrity"`
	Link      bool   `json:"link"`
}

// resolvedVersion returns the locked version of the package agent as the
// adapter package resolves it, and the lockfile path of that entry. Node.js
// resolves a copy nested in node_modules/<adapter>/node_modules first and
// the hoisted copy in node_modules second, which is the order of
// install.resolvedVersion. It returns "" when neither entry exists.
func (l npmLockfile) resolvedVersion(adapter, agent string) (version, path string) {
	for _, candidate := range []string{
		"node_modules/" + adapter + "/node_modules/" + agent,
		"node_modules/" + agent,
	} {
		if pkg, ok := l.Packages[candidate]; ok {
			return pkg.Version, candidate
		}
	}
	return "", ""
}

// The adapter and agent versions of pins.json equal the committed npm
// package and lockfile, and every locked package has an integrity hash.
func TestNpmLockfilesMatchPins(t *testing.T) {
	t.Parallel()
	p, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for name, vendor := range p.Vendors {
		packageJSON, packageLock, err := NpmFiles(vendor.PackageDir)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var manifest struct {
			Dependencies map[string]string `json:"dependencies"`
		}
		if err := json.Unmarshal(packageJSON, &manifest); err != nil {
			t.Fatalf("%s: package.json: %v", name, err)
		}
		if got := manifest.Dependencies[vendor.Adapter.Name]; got != vendor.Adapter.Version || len(manifest.Dependencies) != 1 {
			t.Errorf("%s: package.json depends on %v, want only %s %s", name, manifest.Dependencies, vendor.Adapter.Name, vendor.Adapter.Version)
		}
		var lock npmLockfile
		if err := json.Unmarshal(packageLock, &lock); err != nil {
			t.Fatalf("%s: package-lock.json: %v", name, err)
		}
		if lock.LockfileVersion != 3 {
			t.Errorf("%s: lockfile version %d, want 3", name, lock.LockfileVersion)
		}
		if got := lock.Packages["node_modules/"+vendor.Adapter.Name].Version; got != vendor.Adapter.Version {
			t.Errorf("%s: lockfile has adapter %s, want %s", name, got, vendor.Adapter.Version)
		}
		// An absent entry resolves to "" with no path, which must not pass
		// as a match for an empty pinned version.
		if got, where := lock.resolvedVersion(vendor.Adapter.Name, vendor.Agent.Name); where == "" || got != vendor.Agent.Version {
			t.Errorf("%s: lockfile resolves agent to %q at %q, want %s", name, got, where, vendor.Agent.Version)
		}
		for path, pkg := range lock.Packages {
			if path == "" || pkg.Link {
				continue
			}
			if !strings.HasPrefix(pkg.Integrity, "sha512-") {
				t.Errorf("%s: %s has no sha512 integrity", name, path)
			}
			if !strings.HasPrefix(pkg.Resolved, "https://registry.npmjs.org/") {
				t.Errorf("%s: %s resolves outside the npm registry: %s", name, path, pkg.Resolved)
			}
		}
	}
}

func TestNpmLockfileResolvesAgentLikeInstall(t *testing.T) {
	t.Parallel()
	const (
		adapter = "@example/adapter"
		agent   = "@example/agent"
	)
	nested := "node_modules/" + adapter + "/node_modules/" + agent
	hoisted := "node_modules/" + agent
	tests := []struct {
		name        string
		packages    map[string]npmLockedPackage
		wantVersion string
		wantPath    string
		// wantMatch is whether the resolved version equals the pin.
		wantMatch bool
	}{
		{
			name: "nested mismatch with matching hoisted resolves the nested version",
			packages: map[string]npmLockedPackage{
				nested:  {Version: "1.0.0"},
				hoisted: {Version: "2.0.0"},
			},
			wantVersion: "1.0.0",
			wantPath:    nested,
			wantMatch:   false,
		},
		{
			name: "nested match resolves the nested version",
			packages: map[string]npmLockedPackage{
				nested:  {Version: "2.0.0"},
				hoisted: {Version: "1.0.0"},
			},
			wantVersion: "2.0.0",
			wantPath:    nested,
			wantMatch:   true,
		},
		{
			name:        "hoisted only resolves the hoisted version",
			packages:    map[string]npmLockedPackage{hoisted: {Version: "2.0.0"}},
			wantVersion: "2.0.0",
			wantPath:    hoisted,
			wantMatch:   true,
		},
		{
			name:     "no entry resolves to nothing",
			packages: map[string]npmLockedPackage{"node_modules/" + adapter: {Version: "1.0.0"}},
		},
	}
	const pinned = "2.0.0"
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			lock := npmLockfile{Packages: tc.packages}
			version, path := lock.resolvedVersion(adapter, agent)
			if version != tc.wantVersion || path != tc.wantPath {
				t.Fatalf("resolvedVersion = %q at %q, want %q at %q", version, path, tc.wantVersion, tc.wantPath)
			}
			if got := version == pinned; got != tc.wantMatch {
				t.Fatalf("version %q equals pin %s = %v, want %v", version, pinned, got, tc.wantMatch)
			}
		})
	}
}

func TestParseRejectsIncompleteAgentPin(t *testing.T) {
	t.Parallel()
	const vendorName = "AGENT_VENDOR_CLAUDE_CODE"
	tests := []struct {
		name   string
		mutate func(agent map[string]any, vendor map[string]any)
	}{
		{name: "omitted agent", mutate: func(_, vendor map[string]any) { delete(vendor, "agent") }},
		{name: "empty name", mutate: func(agent, _ map[string]any) { agent["name"] = "" }},
		{name: "empty version", mutate: func(agent, _ map[string]any) { agent["version"] = "" }},
		{name: "omitted name", mutate: func(agent, _ map[string]any) { delete(agent, "name") }},
		{name: "omitted version", mutate: func(agent, _ map[string]any) { delete(agent, "version") }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			data, err := files.ReadFile("pins.json")
			if err != nil {
				t.Fatal(err)
			}
			var doc map[string]any
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			vendor := doc["vendors"].(map[string]any)[vendorName].(map[string]any)
			agent, _ := vendor["agent"].(map[string]any)
			tc.mutate(agent, vendor)
			mutated, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			_, err = Parse(mutated)
			if err == nil {
				t.Fatal("Parse accepted an incomplete agent pin")
			}
			for _, want := range []string{vendorName, "incomplete agent pin"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err, want)
				}
			}
		})
	}
	if _, err := Load(); err != nil {
		t.Fatalf("committed pins are rejected: %v", err)
	}
}

func TestTargetFor(t *testing.T) {
	t.Parallel()
	if got, ok := TargetFor("windows", "arm64"); !ok || got != TargetWindowsARM64 {
		t.Fatalf("TargetFor(windows, arm64) = %q, %v", got, ok)
	}
	if _, ok := TargetFor("darwin", "amd64"); ok {
		t.Fatal("darwin-amd64 is not a release target")
	}
}

// Every release target that a vendor supports has a native agent package in
// the lockfile, because the installer verifies it before it reuses a cache.
func TestNativePackagesCoverEverySupportedTarget(t *testing.T) {
	t.Parallel()
	p, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for name, vendor := range p.Vendors {
		_, packageLock, err := NpmFiles(vendor.PackageDir)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		agent := vendor.Agent
		for _, target := range vendor.Targets {
			natives, err := NativePackages(packageLock, target)
			if err != nil {
				t.Fatalf("%s %s: %v", name, target, err)
			}
			if len(natives) == 0 {
				t.Errorf("%s %s: the lockfile has no optional native package", name, target)
			}
			for _, native := range natives {
				if !strings.HasPrefix(native.Name, agent.Name+"-") {
					t.Errorf("%s %s: native package %s is not a platform package of %s", name, target, native.Name, agent.Name)
				}
				if native.Version == "" {
					t.Errorf("%s %s: native package %s has no version", name, target, native.Name)
				}
			}
		}
	}
}

func TestNativePackagesSelectByPlatformAndCPU(t *testing.T) {
	t.Parallel()
	lock := []byte(`{"packages": {
  "": {"version": "1.0.0"},
  "node_modules/adapter": {"version": "1.0.0"},
  "node_modules/agent-linux-x64": {"version": "2.0.0", "optional": true, "os": ["linux"], "cpu": ["x64"], "libc": ["glibc"]},
  "node_modules/agent-linux-x64-musl": {"version": "2.0.0", "optional": true, "os": ["linux"], "cpu": ["x64"], "libc": ["musl"]},
  "node_modules/agent-linux-arm64": {"version": "2.0.0", "optional": true, "os": ["linux"], "cpu": ["arm64"]},
  "node_modules/agent-darwin-arm64": {"version": "2.0.1", "optional": true, "os": ["darwin"], "cpu": ["arm64"]},
  "node_modules/agent-win32-x64": {"version": "2.0.2", "optional": true, "os": ["win32"], "cpu": ["x64"]},
  "node_modules/agent-win32-arm64": {"version": "2.0.3", "optional": true, "os": ["win32"], "cpu": ["arm64"]},
  "node_modules/other/node_modules/nested-linux-x64": {"version": "3.0.0", "optional": true, "os": ["linux"], "cpu": ["x64"]},
  "node_modules/required-linux-x64": {"version": "4.0.0", "os": ["linux"], "cpu": ["x64"]}
}}`)
	for _, tc := range []struct {
		target Target
		want   []NativePackage
	}{
		{TargetLinuxAMD64, []NativePackage{{"agent-linux-x64", "2.0.0"}, {"agent-linux-x64-musl", "2.0.0"}}},
		{TargetLinuxARM64, []NativePackage{{"agent-linux-arm64", "2.0.0"}}},
		{TargetDarwinARM64, []NativePackage{{"agent-darwin-arm64", "2.0.1"}}},
		{TargetWindowsAMD64, []NativePackage{{"agent-win32-x64", "2.0.2"}}},
		{TargetWindowsARM64, []NativePackage{{"agent-win32-arm64", "2.0.3"}}},
	} {
		got, err := NativePackages(lock, tc.target)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.target, got, tc.want)
		}
	}
	if _, err := NativePackages([]byte("{"), TargetLinuxAMD64); err == nil {
		t.Error("an invalid lockfile has no error")
	}
	if _, err := NativePackages(lock, Target("linux")); err == nil {
		t.Error("an invalid target has no error")
	}
}
