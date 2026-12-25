// SPDX-License-Identifier: FSL-1.1-ALv2

package config

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

func env(m map[string]string) Lookup {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestEnvNamesPinTheDocumentedVariables(t *testing.T) {
	want := []string{
		"OWNSAND_AGENT_STATE_DIR",
		"OWNSAND_AGENT_API_URL",
		"OWNSAND_AGENT_RUNTIME",
		"OWNSAND_AGENT_GUEST_BINARY",
		"OWNSAND_AGENT_RELEASE_MANIFEST_URL",
		"OWNSAND_AGENT_RELEASE_PUBLIC_KEYS",
		"OWNSAND_AGENT_LOG_LEVEL",
		"OWNSAND_AGENT_FIRECRACKER_BINARY",
		"OWNSAND_AGENT_LINUX_KERNEL",
		"OWNSAND_AGENT_LINUX_ROOTFS",
		"OWNSAND_AGENT_MEMORY_STATE_PAUSE",
	}
	if !slices.Equal(EnvNames, want) {
		t.Fatalf("EnvNames = %v, want %v", EnvNames, want)
	}
}

func TestFromEnvLogLevel(t *testing.T) {
	valid := map[string]string{
		"debug": "DEBUG",
		"DEBUG": "DEBUG",
		"Warn":  "WARN",
		"Error": "ERROR",
		"iNfO":  "INFO",
		" info": "INFO", // FromEnv trims white space first
	}
	for value, want := range valid {
		cfg, err := FromEnv(env(map[string]string{EnvLogLevel: value}))
		if err != nil {
			t.Errorf("log level %q rejected: %v", value, err)
			continue
		}
		if cfg.LogLevel.String() != want {
			t.Errorf("log level %q = %s, want %s", value, cfg.LogLevel, want)
		}
	}
	for _, value := range []string{"ınfo", "ınfo+1", "info+1", "warn-2", "İNFO", "verbose"} {
		_, err := FromEnv(env(map[string]string{EnvLogLevel: value}))
		if err == nil {
			t.Errorf("log level %q accepted", value)
			continue
		}
		want := fmt.Sprintf("config: invalid %s %q", EnvLogLevel, value)
		if err.Error() != want {
			t.Errorf("log level %q error = %q, want %q", value, err, want)
		}
	}
}

func TestFromEnv(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	cfg, err := FromEnv(env(map[string]string{
		EnvStateDir:          "/tmp/x",
		EnvRuntime:           "process",
		EnvReleasePublicKeys: base64.StdEncoding.EncodeToString(pub) + ", " + base64.RawURLEncoding.EncodeToString(pub),
		EnvLogLevel:          "debug",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StateDir != "/tmp/x" || cfg.Runtime != RuntimeKindProcess || len(cfg.ReleasePublicKeys) != 2 || cfg.LogLevel.String() != "DEBUG" {
		t.Fatalf("config %+v", cfg)
	}
	if _, err := FromEnv(env(map[string]string{EnvRuntime: "qemu"})); err == nil {
		t.Fatal("unknown runtime accepted")
	}
	if _, err := FromEnv(env(map[string]string{EnvReleasePublicKeys: "abc"})); err == nil {
		t.Fatal("bad key accepted")
	}
	cfg, _ = FromEnv(env(nil))
	if cfg.StateDir != DefaultStateDir() || cfg.Runtime != DefaultRuntime() || cfg.ReleaseManifestURL != DefaultReleaseManifestURL {
		t.Fatalf("defaults %+v", cfg)
	}
	cfg, _ = FromEnv(env(map[string]string{EnvReleaseManifestURL: " https://example.test/manifest.json "}))
	if cfg.ReleaseManifestURL != "https://example.test/manifest.json" {
		t.Fatalf("manifest URL override %q", cfg.ReleaseManifestURL)
	}
}

func TestFromEnvPathSettingsKeepWhitespace(t *testing.T) {
	t.Parallel()
	settings := []struct {
		name string
		env  string
		got  func(Config) string
	}{
		{"GuestBinary", EnvGuestBinary, func(c Config) string { return c.GuestBinary }},
		{"FirecrackerBinary", EnvFirecrackerBinary, func(c Config) string { return c.FirecrackerBinary }},
		{"LinuxKernel", EnvLinuxKernel, func(c Config) string { return c.LinuxKernel }},
		{"LinuxRootfs", EnvLinuxRootfs, func(c Config) string { return c.LinuxRootfs }},
	}
	values := []struct {
		name  string
		value string
		set   bool
		want  string
	}{
		{"unset", "", false, ""},
		{"empty", "", true, ""},
		{"whitespace only", " \t\n", true, ""},
		{"ordinary", "/opt/agent/bin", true, "/opt/agent/bin"},
		{"interior space", "/opt/my agent/bin", true, "/opt/my agent/bin"},
		{"leading space", " /opt/agent/bin", true, " /opt/agent/bin"},
		{"trailing space", "/opt/agent/bin ", true, "/opt/agent/bin "},
		{"surrounding spaces", " /opt/agent/bin ", true, " /opt/agent/bin "},
	}
	for _, s := range settings {
		for _, v := range values {
			t.Run(s.name+"/"+v.name, func(t *testing.T) {
				t.Parallel()
				m := map[string]string{}
				if v.set {
					m[s.env] = v.value
				}
				cfg, err := FromEnv(env(m))
				if err != nil {
					t.Fatal(err)
				}
				if got := s.got(cfg); got != v.want {
					t.Errorf("%s = %q, want %q", s.name, got, v.want)
				}
			})
		}
	}
}

func TestFromEnvStateDir(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"unset", nil, DefaultStateDir()},
		{"empty", map[string]string{EnvStateDir: ""}, DefaultStateDir()},
		{"whitespace only", map[string]string{EnvStateDir: " \t\n"}, DefaultStateDir()},
		{"interior space", map[string]string{EnvStateDir: "agent state"}, "agent state"},
		{"surrounding spaces", map[string]string{EnvStateDir: " agent state "}, " agent state "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := FromEnv(env(tc.env))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.StateDir != tc.want {
				t.Errorf("StateDir = %q, want %q", cfg.StateDir, tc.want)
			}
		})
	}
}

func TestRedactedErrorNamesInvalidSettings(t *testing.T) {
	const raw = "private-fixture-value"
	for setting, reason := range map[string]string{
		EnvRuntime:           "expected firecracker, virtualization, hyperv or process",
		EnvLogLevel:          "expected debug, info, warn or error",
		EnvReleasePublicKeys: "expected a comma-separated list of base64 Ed25519 public keys",
	} {
		_, err := FromEnv(env(map[string]string{setting: raw}))
		if err == nil {
			t.Fatalf("%s accepted an invalid value", setting)
		}
		if got, want := RedactedError(err), "invalid "+setting+": "+reason; got != want {
			t.Errorf("RedactedError = %q, want %q", got, want)
		}
	}
	if got := RedactedError(fmt.Errorf("unexpected error: %s", raw)); strings.Contains(got, raw) {
		t.Errorf("RedactedError exposed an unexpected error: %q", got)
	}
}

// The release workflow publishes the manifest at the URL in the package
// manifest; the default must name the same object.
func TestDefaultReleaseManifestURLMatchesThePackageManifest(t *testing.T) {
	b, err := os.ReadFile("../../package.json")
	if err != nil {
		t.Fatal(err)
	}
	var pkg struct {
		Deploy struct {
			UpdateManifest struct {
				PublicURL string `json:"publicUrl"`
			} `json:"updateManifest"`
		} `json:"deploy"`
	}
	if err := json.Unmarshal(b, &pkg); err != nil {
		t.Fatal(err)
	}
	if got := pkg.Deploy.UpdateManifest.PublicURL; got != DefaultReleaseManifestURL {
		t.Fatalf("package.json deploy.updateManifest.publicUrl = %q, DefaultReleaseManifestURL = %q", got, DefaultReleaseManifestURL)
	}
}

func TestRunAPIURLReplacesTheLegacyAPIHost(t *testing.T) {
	if DefaultAPIURL != "https://ownsand-relay.api.delino.io" {
		t.Fatalf("DefaultAPIURL = %q", DefaultAPIURL)
	}
	for _, tc := range []struct {
		saved    string
		migrated bool
	}{
		{LegacyAPIURL, true},
		{"https://ownsand.api.delino.io/", true},
		{"https://OwnSand.API.delino.io", true},
		{"https://ownsand.api.delino.io:443", true},
		{"https://ownsand.api.delino.io:0443", true},
		{"https://ownsand.api.delino.io:000443", true},
		{"https://ownsand.api.delino.io:08443", false},
		{"https://ownsand.api.delino.io:000", false},
		{DefaultAPIURL, false},
		{"http://ownsand.api.delino.io", false},
		{"https://ownsand.api.delino.io:8443", false},
		{"https://ownsand.api.delino.io/v1", false},
		{"https://ownsand.api.delino.io?x", false},
		{"https://user@ownsand.api.delino.io", false},
		{"http://127.0.0.1:18300", false},
		{"", false},
	} {
		got, migrated := RunAPIURL(tc.saved)
		want := tc.saved
		if tc.migrated {
			want = DefaultAPIURL
		}
		if got != want || migrated != tc.migrated {
			t.Errorf("RunAPIURL(%q) = %q, %v; want %q, %v", tc.saved, got, migrated, want, tc.migrated)
		}
	}
}

func TestFromEnvReleasePublicKeys(t *testing.T) {
	t.Parallel()
	pubA, _, _ := ed25519.GenerateKey(rand.Reader)
	pubB, _, _ := ed25519.GenerateKey(rand.Reader)
	a := base64.StdEncoding.EncodeToString(pubA)
	b := base64.RawURLEncoding.EncodeToString(pubB)
	valid := []struct {
		name  string
		set   bool
		value string
		keys  int
	}{
		{"unset", false, "", 0},
		{"empty", true, "", 0},
		{"whitespace only", true, "  \t ", 0},
		{"single key", true, a, 1},
		{"trailing separator", true, a + ",", 1},
		{"leading separator", true, " , " + a, 1},
		{"two keys", true, a + ", " + b, 2},
	}
	for _, tc := range valid {
		vars := map[string]string{}
		if tc.set {
			vars[EnvReleasePublicKeys] = tc.value
		}
		cfg, err := FromEnv(env(vars))
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if len(cfg.ReleasePublicKeys) != tc.keys {
			t.Errorf("%s: got %d keys, want %d", tc.name, len(cfg.ReleasePublicKeys), tc.keys)
		}
	}
	for _, value := range []string{",", " , ,", ",,"} {
		_, err := FromEnv(env(map[string]string{EnvReleasePublicKeys: value}))
		if err == nil {
			t.Errorf("separator-only %q accepted", value)
			continue
		}
		want := "invalid " + EnvReleasePublicKeys + ": expected a comma-separated list of base64 Ed25519 public keys"
		if got := RedactedError(err); got != want {
			t.Errorf("separator-only %q: RedactedError = %q, want %q", value, got, want)
		}
	}
}

func TestFromEnvMemoryStatePause(t *testing.T) {
	for value, want := range map[string]bool{"": false, " ": false, "false": false, "0": false, "true": true, " 1 ": true} {
		cfg, err := FromEnv(env(map[string]string{EnvMemoryStatePause: value}))
		if err != nil || cfg.MemoryStatePause != want {
			t.Errorf("%q = %v, %v, want %v", value, cfg.MemoryStatePause, err, want)
		}
	}
	if _, err := FromEnv(env(map[string]string{EnvMemoryStatePause: "sometimes"})); err == nil || !strings.Contains(RedactedError(err), EnvMemoryStatePause) {
		t.Errorf("an invalid value = %v", err)
	}
}
