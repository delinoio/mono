// SPDX-License-Identifier: Apache-2.0

package operator

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func release(t *testing.T) {
	t.Helper()
	previous := version
	version = "v1.2.3"
	t.Cleanup(func() { version = previous })
}

func directoryFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, entry := range entries {
		content, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[entry.Name()] = string(content)
	}
	return files
}

func envValue(t *testing.T, content, name string) string {
	t.Helper()
	match := regexp.MustCompile(`(?m)^` + name + `=(.*)$`).FindStringSubmatch(content)
	if match == nil {
		t.Fatalf("missing %s", name)
	}
	return match[1]
}

func TestInitWritesInstallation(t *testing.T) { //nolint:paralleltest // Not parallel: replaces version.
	release(t)
	dir := filepath.Join(t.TempDir(), "nested", "it's here")
	output, err := command(t, "", nil, "init", dir)
	if err != nil {
		t.Fatal(err)
	}
	files := directoryFiles(t, dir)
	if len(files) != 3 || files[".gitignore"] != ".env\n" {
		t.Fatalf("unexpected files: %d", len(files))
	}
	for name := range files {
		info, err := os.Stat(filepath.Join(dir, name))
		// Windows has no permission bits. The files inherit the access list of
		// the directory there.
		if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v, error %v", name, info.Mode(), err)
		}
	}
	key, password := envValue(t, files[".env"], "MASTER_KEY"), envValue(t, files[".env"], "GATEWAY_DATABASE_PASSWORD")
	if raw, err := base64.StdEncoding.DecodeString(key); err != nil || len(raw) != 32 {
		t.Error("MASTER_KEY does not encode 32 bytes")
	}
	if len(password) != 64 {
		t.Error("weak database password")
	}
	for _, text := range []string{output, files["compose.yaml"]} {
		if strings.Contains(text, key) || strings.Contains(text, password) {
			t.Error("secret outside .env")
		}
	}
	for _, text := range []string{"WARNING", "MASTER_KEY", "bootstrap owner@example.org", "IFS= read -rs -p", `it'\''s here`, "http://127.0.0.1:8080"} {
		if !strings.Contains(output, text) {
			t.Errorf("output does not contain %q", text)
		}
	}

	var compose struct {
		Name     string
		Services map[string]struct {
			Image       string
			Ports       []string
			EnvFile     string `yaml:"env_file"`
			Environment map[string]string
			Volumes     []string
			Healthcheck map[string]any
			StopGrace   string `yaml:"stop_grace_period"`
		}
		Volumes map[string]any
	}
	if err := yaml.Unmarshal([]byte(files["compose.yaml"]), &compose); err != nil {
		t.Fatal(err)
	}
	gateway, postgres := compose.Services["gateway"], compose.Services["postgres"]
	if gateway.Image != "ghcr.io/delinoio/mono/delino-gateway:v1.2.3" || gateway.StopGrace != "35s" || gateway.EnvFile != ".env" ||
		!slices.Equal(gateway.Ports, []string{"127.0.0.1:8080:8080"}) {
		t.Errorf("unexpected gateway service: %+v", gateway)
	}
	if postgres.Image != "postgres:17-alpine" || len(postgres.Ports) != 0 || postgres.Healthcheck == nil || len(postgres.Volumes) != 1 || len(compose.Volumes) != 1 {
		t.Errorf("unexpected postgres service: %+v", postgres)
	}
	if _, leaked := postgres.Environment["MASTER_KEY"]; leaked || postgres.EnvFile != "" {
		t.Error("postgres receives the installation key")
	}

	// Another installation has its own key, volume and project.
	other := filepath.Join(t.TempDir(), "other")
	if _, err := command(t, "", nil, "init", other, "--port", "18080", "--image", "registry.example.org:5000/gateway@sha256:abc"); err != nil {
		t.Fatal(err)
	}
	second := directoryFiles(t, other)
	if envValue(t, second[".env"], "MASTER_KEY") == key || strings.Contains(second["compose.yaml"], compose.Name) {
		t.Error("installations share an identity")
	}
	if !strings.Contains(second["compose.yaml"], `"127.0.0.1:18080:8080"`) || !strings.Contains(second["compose.yaml"], "image: registry.example.org:5000/gateway@sha256:abc\n") {
		t.Error("options not applied")
	}
}

func TestInitKeepsExistingInstallation(t *testing.T) { //nolint:paralleltest // Not parallel: replaces version.
	release(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("mine\n.env\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := command(t, "", nil, "init", dir); err != nil {
		t.Fatal(err)
	}
	before := directoryFiles(t, dir)
	if before[".gitignore"] != "mine\n.env\n" {
		t.Error("overwrote .gitignore")
	}
	// An operator edit and an override file must not block the report.
	if err := os.WriteFile(filepath.Join(dir, "compose.override.yaml"), []byte("services: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	version = "v2.0.0"
	for _, args := range [][]string{{"init", dir, "--json"}, {"init", dir, "--json", "--dry-run"}, {"init", dir, "--image", "other", "--json"}} {
		output, err := command(t, "", nil, args...)
		var result initResult
		if err != nil || json.Unmarshal([]byte(output), &result) != nil {
			t.Fatalf("output %q, error %v", output, err)
		}
		if result.Image != "" || !slices.Equal(result.Files, []initFile{{"compose.yaml", initExists}, {".env", initExists}}) {
			t.Errorf("unexpected report: %+v", result)
		}
	}
	after := directoryFiles(t, dir)
	for name, content := range before {
		if after[name] != content {
			t.Errorf("changed %s", name)
		}
	}
}

func TestInitRefusesUnsafeDirectory(t *testing.T) { //nolint:paralleltest // Not parallel: replaces version.
	release(t)
	for _, tt := range []struct {
		name    string
		files   map[string]string
		message string
	}{
		{"lost key", map[string]string{"compose.yaml": "services: {}\n"}, "Restore .env"},
		{"lost compose file", map[string]string{".env": "MASTER_KEY=existing\n"}, "Restore compose.yaml"},
		{"other project", map[string]string{"compose.yaml": "services: {}\n", ".env": "OTHER=1\n"}, "another Compose project"},
		{"legacy name", map[string]string{"docker-compose.yml": "services: {}\n"}, "docker-compose.yml"},
		{"secrets not ignored", map[string]string{".gitignore": "mine\n"}, "does not exclude .env"},
		{"override only", map[string]string{"compose.override.yaml": "services: {}\n"}, "compose.override.yaml"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, content := range tt.files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for _, args := range [][]string{{"init", dir}, {"init", dir, "--dry-run"}} {
				output, err := command(t, "", nil, args...)
				if output != "" || err == nil || !strings.Contains(err.Error(), tt.message) {
					t.Errorf("output %q, error %v", output, err)
				}
			}
			after := directoryFiles(t, dir)
			if len(after) != len(tt.files) {
				t.Error("wrote files")
			}
			for name, content := range tt.files {
				if after[name] != content {
					t.Errorf("changed %s", name)
				}
			}
		})
	}
	// A dangling link must not redirect the key to another location.
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "target")
	if err := os.Symlink(target, filepath.Join(dir, ".env")); err != nil {
		t.Fatal(err)
	}
	if _, err := command(t, "", nil, "init", dir); err == nil {
		t.Error("accepted a linked .env")
	}
	if _, err := os.Lstat(target); err == nil {
		t.Error("wrote through a link")
	}
}

func TestInitChecksIgnoreRules(t *testing.T) { //nolint:paralleltest // Not parallel: replaces version.
	for content, want := range map[string]bool{
		"":                       false,
		"mine\n":                 false,
		"# .env\n":               false,
		".env.local\n":           false,
		".env/\n":                false,
		"config/.env\n":          false,
		".env\n!.env\n":          false,
		"*\n!.env*\n":            false,
		".env\t\n":               false,
		"[!.]env\n":              false,
		".env":                   true,
		"mine\r\n.env  \r\n":     true,
		"/.env\n":                true,
		"**/.env\n":              true,
		".env*\n!.env.example\n": true,
		"*\n!compose.yaml\n":     true,
		"!.env\n.env\n":          true,
		"[!a]env\n":              true,
	} {
		if got := ignoresEnv(content); got != want {
			t.Errorf("%q: ignored %v, want %v", content, got, want)
		}
	}
	// Git does not follow a linked .gitignore.
	release(t)
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte(".env\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, ".gitignore")); err != nil {
		t.Fatal(err)
	}
	if _, err := command(t, "", nil, "init", dir); err == nil {
		t.Error("accepted a linked .gitignore")
	}
	if _, err := os.Lstat(filepath.Join(dir, ".env")); !os.IsNotExist(err) {
		t.Error("wrote secrets that Git does not ignore")
	}
}

func TestInitDryRunAndArguments(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "new")
	output, err := command(t, "", nil, "init", dir)
	if output != "" || err == nil || !strings.Contains(err.Error(), "no published image") {
		t.Fatalf("development build: output %q, error %v", output, err)
	}
	output, err = command(t, "", nil, "init", dir, "--dry-run", "--image", "local/gateway:dev")
	if err != nil || !strings.Contains(output, "compose.yaml planned") || !strings.Contains(output, "local/gateway:dev") || strings.Contains(output, "MASTER_KEY") {
		t.Fatalf("output %q, error %v", output, err)
	}
	for _, args := range [][]string{
		{"init", dir, "second"},
		{"init", dir, "--unknown"},
		{"init", dir, "--image"},
		{"init", dir, "--image", "a b"},
		{"init", dir, "--image", "image\nports: []"},
		{"init", dir, "--image", "${IMAGE}"},
		{"init", dir, "--port", "0", "--image", "a"},
		{"init", dir, "--port", "65536", "--image", "a"},
		{"init", dir, "--input", "-"},
		{"init", dir, "--help"},
	} {
		output, err := command(t, "", nil, args...)
		if err == nil && output != help {
			t.Errorf("%v: accepted", args)
		}
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Error("created the directory")
	}
	defaults, err := parseInit(nil)
	if err != nil || defaults != (initOptions{directory: "delino-gateway", port: 8080}) {
		t.Errorf("unexpected defaults: %+v, %v", defaults, err)
	}
}
