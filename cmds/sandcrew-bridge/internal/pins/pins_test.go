// SPDX-License-Identifier: Apache-2.0

package pins

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

var sha256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func TestEmbeddedPinsAreComplete(t *testing.T) {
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
			if !strings.HasPrefix(archive.URL, "https://nodejs.org/dist/v"+runtime.Version+"/") || !strings.Contains(archive.URL, archive.Root) {
				t.Errorf("runtime %s %s: URL %s does not match version %s and root %s", name, target, archive.URL, runtime.Version, archive.Root)
			}
			if archive.Format != ArchiveTarGz && archive.Format != ArchiveZip {
				t.Errorf("runtime %s %s: unknown format %q", name, target, archive.Format)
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
	if got, ok := TargetFor("windows", "arm64"); !ok || got != TargetWindowsARM64 {
		t.Fatalf("TargetFor(windows, arm64) = %q, %v", got, ok)
	}
	if _, ok := TargetFor("darwin", "amd64"); ok {
		t.Fatal("darwin-amd64 is not a release target")
	}
}
