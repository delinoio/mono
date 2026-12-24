// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package install

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/delinoio/mono/oss/byoa/internal/agenttest"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

func program(t *testing.T, dir, version string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "byoa-test-agent")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho 'agent "+version+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSearchOrder(t *testing.T) {
	home, onPath, selected := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin")
	finder := &Finder{Command: "byoa-test-agent", HomeDirs: []string{".vendor/bin"}, MinimumVersion: "1.0.0"}
	if _, err := finder.Find(t.Context()); agenttest.Code(err) != byoav1.ErrorCode_ERROR_CODE_AGENT_NOT_INSTALLED {
		t.Fatalf("error %v", err)
	}
	if got := finder.Status(t.Context(), byoav1.Agent_AGENT_GROK).GetInstallState(); got != byoav1.InstallState_INSTALL_STATE_NOT_INSTALLED {
		t.Fatalf("state %v", got)
	}
	want := func(path, version string) {
		t.Helper()
		found, err := finder.Find(t.Context())
		if err != nil || found.Path != path || found.Version != version {
			t.Fatalf("found %+v, %v; want %s %s", found, err, path, version)
		}
	}
	want(program(t, filepath.Join(home, ".local/bin"), "v1.0.1"), "1.0.1")
	want(program(t, filepath.Join(home, ".vendor/bin"), "1.0.2 (build 9.9.9)"), "1.0.2")
	path := program(t, onPath, "1.0.3-beta.1")
	t.Setenv("PATH", onPath+":/usr/bin:/bin")
	want(path, "1.0.3-beta.1")
	finder.Selected = program(t, selected, "0.9.0")
	want(finder.Selected, "0.9.0")
	if got := finder.Status(t.Context(), byoav1.Agent_AGENT_GROK); got.GetInstallState() != byoav1.InstallState_INSTALL_STATE_INCOMPATIBLE || got.GetVersion() != "0.9.0" || got.GetMinimumVersion() != "1.0.0" {
		t.Fatalf("status %v", got)
	}
	// An update changes the version without a restart of byoa.
	program(t, selected, "1.10.0")
	want(finder.Selected, "1.10.0")
	// A missing selection does not silently use another program.
	finder.Selected = filepath.Join(selected, "missing")
	if _, err := finder.Find(t.Context()); agenttest.Code(err) != byoav1.ErrorCode_ERROR_CODE_AGENT_NOT_INSTALLED {
		t.Fatalf("error %v", err)
	}
}

func TestVersionPattern(t *testing.T) {
	for output, want := range map[string]string{
		"codex-cli 0.180.0":           "0.180.0",
		"2.1.352 (Claude Code)":       "2.1.352",
		"opencode v2.6.7":             "2.6.7",
		"grok 1.0.104 (c886b8920efa)": "1.0.104",
		"node 1.2":                    "",
	} {
		got := ""
		if match := versionPattern.FindStringSubmatch(output); match != nil {
			got = match[1]
		}
		if got != want {
			t.Errorf("%q: %q, want %q", output, got, want)
		}
	}
}

// An application that the macOS desktop starts has a short PATH. A program
// that is a script still finds its interpreter next to the program.
func TestEnvironmentAddsTheProgramDirectories(t *testing.T) {
	t.Setenv("PATH", "/usr/bin:/bin")
	real, linked := t.TempDir(), t.TempDir()
	target := program(t, real, "1.0.0")
	link := filepath.Join(linked, "agent")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	env := Env(link, "EXTRA=1")
	if env[len(env)-1] != "EXTRA=1" {
		t.Error("the additional value is not last")
	}
	resolved, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	dirs := strings.Split(strings.TrimPrefix(env[len(env)-2], "PATH="), ":")
	if dirs[0] != "/usr/bin" || !slices.Contains(dirs, linked) || !slices.Contains(dirs, resolved) {
		t.Errorf("PATH %v", dirs)
	}
}
