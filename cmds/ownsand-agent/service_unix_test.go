// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/service"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
)

func TestServiceDefinitionsRenderEveryAgentVariable(t *testing.T) { //nolint:paralleltest // Not parallel: setAllAgentEnv changes the process environment.
	setAllAgentEnv(t)
	env := serviceEnv("")
	unit, err := service.SystemdUnit("/usr/bin/ownsand-agent", env)
	if err != nil {
		t.Fatal(err)
	}
	plist, err := service.LaunchdDaemon("/usr/bin/ownsand-agent", env)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range config.EnvNames {
		if !strings.Contains(unit, `Environment="`+name+`=v-`+name+`"`) {
			t.Errorf("systemd unit misses %s:\n%s", name, unit)
		}
		if !strings.Contains(plist, "<key>"+name+"</key>\n\t\t<string>v-"+name+"</string>") {
			t.Errorf("launchd daemon misses %s:\n%s", name, plist)
		}
	}
}

// An explicit --state-dir wins over a conflicting OWNSAND_AGENT_STATE_DIR in
// the unit and in the launchd daemon that `service print` and `service
// install` render.
func TestServiceDefinitionUsesTheExplicitStateDir(t *testing.T) {
	clearAgentEnv(t)
	const (
		exe      = "/usr/bin/ownsand-agent"
		flagDir  = "/var/lib/from-flag"
		envDir   = "/var/lib/from-env"
		guestBin = envDir + "/ownsand-guest"
	)
	t.Setenv(config.EnvStateDir, envDir)
	t.Setenv(config.EnvGuestBinary, guestBin)
	render := func(t *testing.T, flag string) string {
		t.Helper()
		def, err := serviceDefinition(exe, flag)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkServiceEnvironment(def, config.EnvGuestBinary, guestBin); err != nil {
			t.Fatal(err)
		}
		return def
	}

	for _, tc := range []struct{ name, flag, want string }{
		{"explicit", flagDir, flagDir},
		{"fallback", "", envDir},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := checkServiceEnvironment(render(t, tc.flag), config.EnvStateDir, tc.want); err != nil {
				t.Fatal(err)
			}
		})
	}

	for _, tc := range []struct{ name, stateDir string }{
		{"missing-state", ""},
		{"wrong-state", "/var/lib/wrong"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(config.EnvStateDir, tc.stateDir)
			def := render(t, "")
			for _, want := range []string{flagDir, envDir} {
				if err := checkServiceEnvironment(def, config.EnvStateDir, want); err == nil {
					t.Errorf("accepted %s = %q, want rejection when expecting %q", config.EnvStateDir, tc.stateDir, want)
				}
			}
		})
	}
}

func TestServiceStateDirWithTrailingSpace(t *testing.T) {
	clearAgentEnv(t)
	dir := filepath.Join(t.TempDir(), "agent state ")
	if _, err := store.Open(dir); err != nil {
		t.Fatal(err)
	}
	identity := []byte(`{"device_id":"fixture-device","organization_id":"fixture-org"}`)
	if err := os.WriteFile(filepath.Join(dir, store.IdentityFile), identity, 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if code := run([]string{"service", "print", "--state-dir", dir}, nil, &out, &errOut); code != exitOK {
		t.Fatalf("service print: exit %d, stderr %q", code, errOut.String())
	}
	if err := checkServiceEnvironment(out.String(), config.EnvStateDir, dir); err != nil {
		t.Fatal(err)
	}

	args := []string{"status", "--no-color"}
	out.Reset()
	errOut.Reset()
	if code := run(append(args, "--state-dir", dir), nil, &out, &errOut); code != exitOK {
		t.Fatalf("status with flag: exit %d, stderr %q", code, errOut.String())
	}
	want := out.String()

	t.Setenv(config.EnvStateDir, dir)
	out.Reset()
	errOut.Reset()
	if code := run(args, nil, &out, &errOut); code != exitOK || out.String() != want {
		t.Fatalf("status with service environment: exit %d, stdout %q, stderr %q, want stdout %q",
			code, out.String(), errOut.String(), want)
	}
}

func checkServiceEnvironment(definition, name, want string) error {
	if runtime.GOOS == "darwin" {
		return checkLaunchdEnvironment(definition, name, want)
	}

	prefix := `Environment="` + name + "="
	var assignment string
	for line := range strings.SplitSeq(definition, "\n") {
		if strings.HasPrefix(line, prefix) {
			if assignment != "" {
				return fmt.Errorf("systemd unit contains multiple assignments for %s", name)
			}
			assignment = line
		}
	}
	expected := "Environment=" + strings.ReplaceAll(strconv.Quote(name+"="+want), "%", "%%")
	if assignment != expected {
		return fmt.Errorf("systemd assignment = %q, want %q", assignment, expected)
	}
	return nil
}

type servicePlistElement struct {
	XMLName  xml.Name
	Text     string                `xml:",chardata"`
	Children []servicePlistElement `xml:",any"`
}

func plistDictionaryValue(dict servicePlistElement, key string) servicePlistElement {
	if dict.XMLName.Local == "dict" {
		for i := 0; i+1 < len(dict.Children); i += 2 {
			if entry := dict.Children[i]; entry.XMLName.Local == "key" && entry.Text == key {
				return dict.Children[i+1]
			}
		}
	}
	return servicePlistElement{}
}

func checkLaunchdEnvironment(definition, name, want string) error {
	var plist struct {
		XMLName xml.Name            `xml:"plist"`
		Dict    servicePlistElement `xml:"dict"`
	}
	if err := xml.Unmarshal([]byte(definition), &plist); err != nil {
		return fmt.Errorf("decode launchd plist: %w", err)
	}
	env := plistDictionaryValue(plist.Dict, "EnvironmentVariables")
	got := plistDictionaryValue(env, name)
	if got.XMLName.Local != "string" || got.Text != want {
		return fmt.Errorf("launchd EnvironmentVariables[%s] = <%s>%q, want string %q", name, got.XMLName.Local, got.Text, want)
	}
	return nil
}

// A definition that cannot be rendered ends `service install` before any
// write: an existing definition keeps its content.
func TestInstallServiceDefinitionKeepsTheExistingFileWhenRenderFails(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "definition")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	render := func(exe, stateDir string) (string, error) { return "", errors.New("cannot render") }
	if code := installServiceDefinition(path, "next", "exe", "", render, &stdout, &stderr); code != exitError {
		t.Fatalf("exit code = %d, want %d", code, exitError)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "old" {
		t.Fatalf("existing definition = %q, %v; want it untouched", got, err)
	}
	if !strings.Contains(stderr.String(), "cannot render") || stdout.Len() != 0 {
		t.Fatalf("stdout %q, stderr %q", stdout.String(), stderr.String())
	}

	render = func(exe, stateDir string) (string, error) { return "new", nil }
	if code := installServiceDefinition(path, "next", "exe", "", render, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit code = %d, want %d", code, exitOK)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "new" {
		t.Fatalf("definition = %q, %v; want the new content", got, err)
	}
}

// The state directory of a service definition must name the directory that
// the direct commands open, also when the flag value walks ".." after a
// symlink: a lexical clean would drop the symlink and name another directory.
func TestServiceStateDirKeepsParentAfterSymlink(t *testing.T) {
	clearAgentEnv(t)
	root := t.TempDir()
	sub := filepath.Join(root, "real", "sub")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "work"), 0o700); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(root, "work")
	if err := os.Symlink(sub, filepath.Join(work, "link")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	absThroughLink := filepath.Join(work, "link") + "/../state"
	for _, tc := range []struct{ name, flag, printed string }{
		{"relative through symlink", "link/../state", cwd + "/link/../state"},
		{"absolute through symlink", absThroughLink, absThroughLink},
		{"plain relative control", "state", cwd + "/state"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want, err := physicalStateDir(tc.flag)
			if err != nil {
				t.Fatal(err)
			}
			var out, errOut bytes.Buffer
			if code := run([]string{"service", "print", "--state-dir", tc.flag}, nil, &out, &errOut); code != exitOK {
				t.Fatalf("service print: exit %d, stderr %q", code, errOut.String())
			}
			if err := checkServiceEnvironment(out.String(), config.EnvStateDir, tc.printed); err != nil {
				t.Fatal(err)
			}
			got, err := physicalStateDir(tc.printed)
			if err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Errorf("service definition names %q (from %q); direct resolution names %q", got, tc.printed, want)
			}
		})
	}
}

// physicalStateDir names the directory that the operating system selects for
// a state directory that does not exist yet: the kernel follows every symlink
// in the parent chain before it applies "..", and the final entry stays as
// written. It does not clean the path lexically. The test uses this local
// resolver because this branch has no exported store resolver.
func physicalStateDir(path string) (string, error) {
	if !filepath.IsAbs(path) {
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		path = cwd + "/" + path
	}
	i := strings.LastIndex(path, "/")
	parent, err := filepath.EvalSymlinks(path[:i+1])
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, path[i+1:]), nil
}

// A state directory that is not valid UTF-8 cannot be written to a systemd
// unit or a launchd plist without changing it, so `service print` and
// `service install` fail with a render error before they print or write
// anything, whether the directory comes from --state-dir or from
// OWNSAND_AGENT_STATE_DIR, and an existing definition stays untouched.
func TestServiceDefinitionRejectsInvalidUTF8StateDir(t *testing.T) {
	const badDir = "/var/lib/agent\xff"
	for _, tc := range []struct {
		name string
		flag string
		env  string
	}{
		{"flag", badDir, ""},
		{"environment", "", badDir},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearAgentEnv(t)
			t.Setenv(config.EnvStateDir, tc.env)

			var out, errOut bytes.Buffer
			args := []string{"service", "print"}
			if tc.flag != "" {
				args = append(args, "--state-dir", tc.flag)
			}
			if code := run(args, nil, &out, &errOut); code != exitError {
				t.Fatalf("service print: exit %d, want %d (stderr %q)", code, exitError, errOut.String())
			}
			if out.Len() != 0 {
				t.Errorf("service print wrote %q to standard output, want nothing", out.String())
			}
			if !strings.Contains(errOut.String(), "render service definition:") ||
				!strings.Contains(errOut.String(), config.EnvStateDir) {
				t.Errorf("service print stderr %q does not report the render error for %s", errOut.String(), config.EnvStateDir)
			}

			path := filepath.Join(t.TempDir(), "definition")
			if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
				t.Fatal(err)
			}
			out.Reset()
			errOut.Reset()
			if code := installServiceDefinition(path, "next", "/usr/bin/ownsand-agent", tc.flag, serviceDefinition, &out, &errOut); code != exitError {
				t.Fatalf("install: exit %d, want %d (stderr %q)", code, exitError, errOut.String())
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != "old" {
				t.Fatalf("existing definition = %q, %v; want it untouched", got, err)
			}
			if out.Len() != 0 || !strings.Contains(errOut.String(), "render service definition:") {
				t.Errorf("install stdout %q, stderr %q", out.String(), errOut.String())
			}
		})
	}
}

// TestRunConfigErrorOmitsEnvironmentValues checks the startup path of the
// systemd unit and the launchd daemon (both run `ownsand-agent run`): the
// standard error names the invalid setting and holds no environment value, and
// the exit code stays the usage code.
func TestRunConfigErrorOmitsEnvironmentValues(t *testing.T) {
	for _, tc := range []struct {
		name    string
		setting string
		want    string
	}{
		{"runtime", config.EnvRuntime, "ownsand-agent: invalid " + config.EnvRuntime + ": expected firecracker, virtualization, hyperv or process\n"},
		{"log level", config.EnvLogLevel, "ownsand-agent: invalid " + config.EnvLogLevel + ": expected debug, info, warn or error\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearAgentEnv(t)
			const marker = "fixture-secret-marker-6221"
			t.Setenv(tc.setting, marker)
			var stdout, stderr bytes.Buffer
			code := runWithConfigErrorHandler([]string{"run"}, nil, &stdout, &stderr, runConfigError)
			if code != exitUsage {
				t.Errorf("exit code = %d, want %d", code, exitUsage)
			}
			if strings.Contains(stderr.String(), marker) || stdout.Len() != 0 {
				t.Errorf("output holds the value: stdout = %q, stderr = %q", stdout.String(), stderr.String())
			}
			if stderr.String() != tc.want {
				t.Errorf("stderr = %q, want %q", stderr.String(), tc.want)
			}
		})
	}
	t.Run("usage error keeps the flag output", func(t *testing.T) {
		clearAgentEnv(t)
		var stderr bytes.Buffer
		code := runWithConfigErrorHandler([]string{"run", "--unknown-flag"}, nil, io.Discard, &stderr, runConfigError)
		if code != exitUsage || strings.Count(stderr.String(), "flag provided but not defined: -unknown-flag") != 1 {
			t.Errorf("run = %d, stderr = %q", code, stderr.String())
		}
	})
}
