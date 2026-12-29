// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/delino-gateway/internal/login"
	"github.com/delinoio/mono/cmds/internal/credstore"
	"github.com/zalando/go-keyring"
)

const setupTestKey = "dgv_virtual-key-of-the-setup-test"

// setupHome isolates a test from the home directory and the shell of this
// machine.
func setupHome(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("setup supports Linux and macOS")
	}
	// The temporary directory of macOS is a link.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "user's home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	names := []string{"XDG_CONFIG_HOME", "DELINO_GATEWAY_URL", "DELINO_GATEWAY_KEY", "DELINO_GATEWAY_TOKEN", "DELINO_GATEWAY_WORKSPACE", "DELINO_GATEWAY_CLOUD_TOKEN"}
	for _, spec := range setupClients {
		names = append(append(names, spec.override), spec.competing...)
	}
	for _, name := range names {
		t.Setenv(name, "")
	}
	return home
}

func setupPrivate(t *testing.T) string {
	t.Helper()
	files, err := newSetupFiles(clientCodex)
	if err != nil {
		t.Fatal(err)
	}
	return files.directory
}

func setupWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o640); err != nil {
		t.Fatal(err)
	}
}

func setupRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func setupRun(t *testing.T, input string, args ...string) setupResult {
	t.Helper()
	output, err := command(t, input, nil, append([]string{"setup", "--json"}, args...)...)
	var result setupResult
	if err != nil || json.Unmarshal([]byte(output), &result) != nil {
		t.Fatalf("%v: output %q, error %v", args, output, err)
	}
	if strings.Contains(output, setupTestKey) {
		t.Fatal("output contains the key")
	}
	return result
}

type setupFixture struct {
	client                      setupClient
	path, before, after, model2 string
}

// The files keep comments, order and unusual formatting.
var setupFixtures = []setupFixture{
	{clientClaudeCode, ".claude/settings.json", `{
    "permissions": { "allow": ["Bash(ls)"] },
    "env": {
        "ANTHROPIC_API_KEY": "old-secret",
        "KEEP": "1"
    },
    "big": 9007199254740993
}
`, `{
    "permissions": { "allow": ["Bash(ls)"] },
    "env": {
        "KEEP": "1",
        "ANTHROPIC_BASE_URL": "http://127.0.0.1:8080",
        "ANTHROPIC_MODEL": "coding",
        "ANTHROPIC_DEFAULT_FABLE_MODEL": "coding",
        "ANTHROPIC_DEFAULT_OPUS_MODEL": "coding",
        "ANTHROPIC_DEFAULT_SONNET_MODEL": "coding",
        "ANTHROPIC_DEFAULT_HAIKU_MODEL": "coding"
    },
    "big": 9007199254740993,
    "apiKeyHelper": "cat 'KEYFILE'"
}
`, `"ANTHROPIC_MODEL": "other"`},
	{clientCodex, ".codex/config.toml", `# my config
model = "gpt" # favourite
approval_policy = "on-request"

[history] # keep
persistence = "none"

# about the server
[mcp_servers.docs]
command = """
[model_providers.delino-gateway]
"""`, `model_provider = "delino-gateway"
# my config
model = "coding" # favourite
approval_policy = "on-request"

[history] # keep
persistence = "none"

# about the server
[mcp_servers.docs]
command = """
[model_providers.delino-gateway]
"""

[model_providers.delino-gateway]
name = "Delino Gateway"
base_url = "http://127.0.0.1:8080/v1"
wire_api = "responses"

[model_providers.delino-gateway.auth]
command = "cat"
args = ["KEYFILE"]
`, `model = "other" # favourite`},
	{clientOpenCode, ".config/opencode/opencode.jsonc", `{
  // theme
  "username": "alice", // me
  "providers": {
    /* mine */
    "acme": { "name": "Acme", }, // keep, this
  },
}
`, `{
  // theme
  "username": "alice", // me
  "providers": {
    /* mine */
    "acme": { "name": "Acme", }, // keep, this
    "delino-gateway": {
      "models": {
        "coding": {
          "name": "coding"
        }
      },
      "name": "Delino Gateway",
      "package": "@opencode/ai/providers/openai-compatible",
      "settings": {
        "apiKey": "{file:KEYFILE}",
        "baseURL": "http://127.0.0.1:8080/v1"
      }
    },
  },
  "model": "delino-gateway/coding",
}
`, `"model": "delino-gateway/other",`},
}

func TestSetupMergesAndRestores(t *testing.T) {
	for _, tt := range setupFixtures {
		t.Run(string(tt.client), func(t *testing.T) {
			home := setupHome(t)
			path := filepath.Join(home, tt.path)
			setupWrite(t, path, tt.before)
			client := string(tt.client)
			private := setupPrivate(t)
			keyFile := filepath.Join(private, client+".key")

			// A dry run reads nothing from stdin and writes nothing.
			o, err := parse([]string{"setup", client, "--model", "coding", "--dry-run"})
			if err != nil {
				t.Fatal(err)
			}
			var out strings.Builder
			if err := run(t.Context(), o, unreadInput{t}, &out, nil); err != nil || !strings.Contains(out.String(), "********") {
				t.Fatalf("output %q, error %v", out.String(), err)
			}
			if strings.Contains(out.String(), "old-secret") {
				t.Error("dry run shows a previous secret")
			}
			if _, err := os.Lstat(private); !os.IsNotExist(err) || setupRead(t, path) != tt.before {
				t.Fatal("dry run wrote a file")
			}

			result := setupRun(t, setupTestKey+"\n", client, "--model", "coding")
			encodedKeyFile := strings.Trim(jsonText(shellQuote(keyFile)), `"'`)
			if tt.client != clientClaudeCode {
				encodedKeyFile = strings.Trim(jsonText(keyFile), `"`)
			}
			after := strings.ReplaceAll(tt.after, "KEYFILE", encodedKeyFile)
			if got := setupRead(t, path); got != after {
				t.Fatalf("unexpected configuration:\n%s", got)
			}
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o640 {
				t.Error("changed the mode of the configuration")
			}
			if result.KeyFile != keyFile || setupRead(t, keyFile) != setupTestKey+"\n" || setupRead(t, result.Backup) != tt.before || setupRead(t, filepath.Join(private, ".gitignore")) != "*\n" {
				t.Error("unexpected private files")
			}
			if err := filepath.WalkDir(private, func(path string, entry fs.DirEntry, err error) error {
				if info, e := entry.Info(); e != nil || info.Mode().Perm()&0o077 != 0 {
					t.Errorf("%s is readable by other people", path)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}

			// The same command changes nothing and keeps the key.
			if result := setupRun(t, "", client, "--model", "coding"); len(result.Changes) != 0 || setupRead(t, path) != after {
				t.Errorf("repeated setup changed %v", result.Changes)
			}
			setupRun(t, "", client, "--model", "other", "--context", "100000")
			if got := setupRead(t, path); !strings.Contains(got, tt.model2) {
				t.Errorf("model not changed:\n%s", got)
			}
			if result := setupRun(t, "", client, "--model", "coding"); len(result.Changes) == 0 || setupRead(t, path) != after {
				t.Errorf("did not remove the context limit:\n%s", setupRead(t, path))
			}

			if result := setupRun(t, "", client, "--undo", "--dry-run"); result.Undone || len(result.Changes) == 0 || setupRead(t, path) != after {
				t.Error("dry undo changed the configuration")
			}
			if result := setupRun(t, "", client, "--undo"); !result.Undone || setupRead(t, path) != tt.before {
				t.Errorf("undo did not restore the file:\n%s", setupRead(t, path))
			}
			if entries, err := os.ReadDir(private); err != nil || len(entries) != 2 || entries[0].Name() != ".gitignore" || entries[1].Name() != credstore.LockFileName {
				t.Errorf("undo left private files: %v, %v", entries, err)
			}
			if _, err := command(t, "", nil, "setup", client, "--undo"); err == nil {
				t.Error("repeated undo succeeded")
			}
		})
	}
}

func TestSetupContext(t *testing.T) {
	for _, tt := range []struct {
		client, path, before, set string
	}{
		{"claude-code", ".claude/settings.json", "{\n  \"env\": {\n    \"CLAUDE_CODE_MAX_CONTEXT_TOKENS\": \"5\"\n  }\n}\n", `"CLAUDE_CODE_MAX_CONTEXT_TOKENS": "100000"`},
		{"codex", ".codex/config.toml", "model_context_window = 272_000 # mine\n", "model_context_window = 100000 # mine\n"},
		{"codex", ".codex/config.toml", "approval_policy = \"never\"\n", "model_context_window = 100000\n"},
		{"opencode", ".config/opencode/opencode.jsonc", "{}\n", `"context": 100000`},
	} {
		t.Run(tt.client, func(t *testing.T) {
			path := filepath.Join(setupHome(t), tt.path)
			setupWrite(t, path, tt.before)
			setupRun(t, setupTestKey, tt.client, "--model", "coding")
			without := setupRead(t, path)
			setupRun(t, "", tt.client, "--model", "coding", "--context", "100000")
			if got := setupRead(t, path); !strings.Contains(got, tt.set) {
				t.Errorf("context not set:\n%s", got)
			}
			// Without the option, the previous value is active again.
			if result := setupRun(t, "", tt.client, "--model", "coding"); len(result.Changes) != 1 || setupRead(t, path) != without {
				t.Errorf("unexpected changes %v:\n%s", result.Changes, setupRead(t, path))
			}
			setupRun(t, "", tt.client, "--model", "coding", "--context", "100000")
			setupRun(t, "", tt.client, "--undo")
			if got := setupRead(t, path); got != tt.before {
				t.Errorf("undo did not restore the file:\n%s", got)
			}
		})
	}
}

func TestSetupRerunsOnOneLineFile(t *testing.T) {
	path := filepath.Join(setupHome(t), ".config/opencode/opencode.json")
	setupWrite(t, path, `{"providers": {"other": {"name": "Other"}}}`)
	for _, model := range []string{"first", "second"} {
		setupRun(t, setupTestKey, "opencode", "--model", model)
		format := jsonConfig{}
		tree, err := format.decode([]byte(setupRead(t, path)))
		if err != nil {
			t.Fatalf("model %s: %v", model, err)
		}
		if got, _ := lookup(tree, []string{"model"}); got != "delino-gateway/"+model {
			t.Errorf("model %v, want %s", got, model)
		}
		if got, _ := lookup(tree, []string{"providers", "delino-gateway", "models", model, "name"}); got != model {
			t.Errorf("provider model %v, want %s", got, model)
		}
		if got, _ := lookup(tree, []string{"providers", "other"}); !reflect.DeepEqual(got, map[string]any{"name": "Other"}) {
			t.Errorf("other provider changed: %v", got)
		}
	}
}

func TestSetupUndoKeepsLaterChanges(t *testing.T) {
	for _, tt := range setupFixtures {
		t.Run(string(tt.client), func(t *testing.T) {
			home := setupHome(t)
			path := filepath.Join(home, tt.path)
			client := string(tt.client)
			format := setupClients[tt.client].format
			for _, before := range []string{"", tt.before} {
				if before != "" {
					setupWrite(t, path, before)
				}
				setupRun(t, setupTestKey, client, "--model", "coding")
				if before == "" {
					if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
						t.Fatal("unexpected mode of a new file")
					}
				}
				// Somebody adds a setting and changes the model.
				data := setupRead(t, path)
				added, err := format.set([]byte(data), []string{"added"}, `"later"`)
				if err != nil {
					t.Fatal(err)
				}
				modelPath := []string{"model"}
				if tt.client == clientClaudeCode {
					modelPath = []string{"env", "ANTHROPIC_MODEL"}
				}
				if added, err = format.set(added, modelPath, `"mine"`); err != nil {
					t.Fatal(err)
				}
				setupWrite(t, path, string(added))
				result := setupRun(t, "", client, "--undo")
				if !slices.ContainsFunc(result.Changes, func(c setupChange) bool {
					return c.Setting == strings.Join(modelPath, ".") && c.Action == setupKeep
				}) {
					t.Errorf("changed model not reported: %v", result.Changes)
				}
				want, err := format.decode([]byte(before))
				if err != nil {
					t.Fatal(err)
				}
				assign(want, []string{"added"}, "later", false)
				assign(want, modelPath, "mine", false)
				got, err := format.decode([]byte(setupRead(t, path)))
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("unexpected settings after undo:\n%s", setupRead(t, path))
				}
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			// Without later changes, undo removes a file that setup created.
			setupRun(t, setupTestKey, client, "--model", "coding")
			setupRun(t, "", client, "--undo")
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Error("undo kept the new file")
			}
		})
	}
}

func TestSetupUndoFollowsLaterLinks(t *testing.T) {
	for _, tt := range setupFixtures {
		// The user moves the file or its directory and leaves a link.
		for _, moved := range []string{tt.path, filepath.Dir(tt.path)} {
			t.Run(string(tt.client)+" "+moved, func(t *testing.T) {
				home := setupHome(t)
				path, client := filepath.Join(home, tt.path), string(tt.client)
				setupWrite(t, path, tt.before)
				setupRun(t, setupTestKey, client, "--model", "coding")
				link, target := filepath.Join(home, moved), filepath.Join(home, "moved")
				if err := os.Rename(link, target); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, link); err != nil {
					t.Fatal(err)
				}
				setupRun(t, "", client, "--model", "other")
				setupRun(t, "", client, "--undo")
				if got, err := os.Readlink(link); err != nil || got != target || setupRead(t, path) != tt.before {
					t.Errorf("link %q, error %v, content:\n%s", got, err, setupRead(t, path))
				}
			})
		}
	}
}

func TestSetupUndoFinishesAndKeepsData(t *testing.T) {
	for _, tt := range setupFixtures {
		t.Run(string(tt.client), func(t *testing.T) {
			path, client := filepath.Join(setupHome(t), tt.path), string(tt.client)
			private := setupPrivate(t)
			state, key, backup := filepath.Join(private, client+".json"), filepath.Join(private, client+".key"), filepath.Join(private, client+".backup")
			format := setupClients[tt.client].format
			missing := func(paths ...string) {
				t.Helper()
				for _, path := range paths {
					if _, err := os.Lstat(path); !os.IsNotExist(err) {
						t.Errorf("%s exists", path)
					}
				}
			}

			// An undo that stopped after it restored the configuration.
			setupWrite(t, path, tt.before)
			setupRun(t, setupTestKey, client, "--model", "coding")
			setupWrite(t, path, tt.before)
			if result := setupRun(t, "", client, "--undo"); len(result.Changes) != 0 || result.Backup != "" || setupRead(t, path) != tt.before {
				t.Errorf("unexpected result %+v", result)
			}
			missing(state, key, backup)

			// The settings come back without the backup.
			setupRun(t, setupTestKey, client, "--model", "coding")
			if err := os.Remove(backup); err != nil {
				t.Fatal(err)
			}
			setupRun(t, "", client, "--undo")
			want, _ := format.decode([]byte(tt.before))
			if got, err := format.decode([]byte(setupRead(t, path))); err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("unexpected settings:\n%s", setupRead(t, path))
			}

			// An empty file is not a new one.
			setupWrite(t, path, "")
			setupRun(t, setupTestKey, client, "--model", "coding")
			if err := os.Remove(backup); err != nil {
				t.Fatal(err)
			}
			setupRun(t, "", client, "--undo")
			if _, err := os.Lstat(path); err != nil {
				t.Error("undo removed an empty file")
			}

			// The backup is the only copy when the configuration is gone.
			setupWrite(t, path, tt.before)
			setupRun(t, setupTestKey, client, "--model", "coding")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if result := setupRun(t, "", client, "--undo"); result.Backup != backup || setupRead(t, backup) != tt.before || !strings.Contains(strings.Join(result.Notes, " "), "no longer exists") {
				t.Errorf("unexpected result %+v", result)
			}
			missing(path, state, key)

			// A new file that got a comment stays.
			if tt.client == clientClaudeCode {
				return // The file is strict JSON.
			}
			setupRun(t, setupTestKey, client, "--model", "coding")
			comment := "// mine\n"
			if tt.client == clientCodex {
				comment = "# mine\n"
			}
			setupWrite(t, path, comment+setupRead(t, path))
			setupRun(t, "", client, "--undo")
			if !strings.HasPrefix(setupRead(t, path), comment) {
				t.Errorf("lost the comment:\n%s", setupRead(t, path))
			}
		})
	}
}

func TestSetupUndoKeepsReferencedKey(t *testing.T) {
	for _, tt := range []struct {
		name, client, path, old, new string
		used                         bool
	}{
		{"changed helper", "claude-code", ".claude/settings.json", `"cat '`, `"exec cat '`, true},
		{"changed model", "claude-code", ".claude/settings.json", `"ANTHROPIC_MODEL": "coding"`, `"ANTHROPIC_MODEL": "mine"`, false},
		{"changed table", "codex", ".codex/config.toml", `name = "Delino Gateway"`, `name = "Mine"`, true},
		{"inline table", "codex", ".codex/config.toml", "[model_providers.delino-gateway]\nname = \"Delino Gateway\"\nbase_url = \"http://127.0.0.1:8080/v1\"\nwire_api = \"responses\"\n\n[model_providers.delino-gateway.auth]\ncommand = \"cat\"\nargs = [\"KEYFILE\"]\n",
			"[model_providers]\ndelino-gateway = { auth = { command = \"cat\", args = [\"~/.config/delino-gateway/setup/codex.key\"] } }\n", true},
		{"renamed table", "codex", ".codex/config.toml", "[model_providers.delino-gateway", "[model_providers.mine", true},
		{"changed provider", "opencode", ".config/opencode/opencode.jsonc", `"name": "coding"`, `"name": "Mine"`, true},
		{"renamed provider", "opencode", ".config/opencode/opencode.jsonc", `"delino-gateway": {`, `"mine": {`, true},
		{"other key", "opencode", ".config/opencode/opencode.jsonc", "KEYFILE", "/other", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(setupHome(t), tt.path)
			keyFile := setupRun(t, setupTestKey, tt.client, "--model", "coding").KeyFile
			data := setupRead(t, path)
			changed := strings.ReplaceAll(data, strings.ReplaceAll(tt.old, "KEYFILE", keyFile), tt.new)
			if changed == data {
				t.Fatalf("no change:\n%s", data)
			}
			setupWrite(t, path, changed)
			for _, args := range [][]string{{tt.client, "--undo", "--dry-run"}, {tt.client, "--undo"}} {
				result := setupRun(t, "", args...)
				if (result.KeyFile == keyFile) != tt.used || strings.Contains(strings.Join(result.Notes, " "), "key file") != tt.used {
					t.Errorf("%v: unexpected result %+v", args, result)
				}
			}
			if _, err := os.Lstat(keyFile); (err == nil) != tt.used {
				t.Errorf("key file: %v", err)
			}
			if tt.used && setupRead(t, keyFile) != setupTestKey+"\n" {
				t.Error("undo changed the key")
			}
		})
	}
}

func TestSetupIssuesKey(t *testing.T) {
	home := setupHome(t)
	var actions []string
	workspaces := `[{"ID":"ws-1"}]`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg map[string]string
		if r.URL.Path != executePath || r.Header.Get("Authorization") != "Bearer management" || json.NewDecoder(r.Body).Decode(&msg) != nil {
			t.Error("unexpected management request")
		}
		actions = append(actions, msg["action"]+" "+msg["workspace"])
		result := `{"Workspaces":` + workspaces + `}`
		if msg["action"] == "key.issue" {
			host, _ := os.Hostname()
			var input map[string]string
			if json.Unmarshal([]byte(msg["inputJson"]), &input) != nil || !reflect.DeepEqual(input, map[string]string{"Name": "codex on " + host}) {
				t.Errorf("unexpected input %s", msg["inputJson"])
			}
			result = `{"KeyID":"key-1","Token":"` + setupTestKey + `"}`
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"resultJson": result})
	}))
	defer server.Close()
	args := []string{"codex", "--model", "coding", "--issue-key", "--url", server.URL + "/"}
	if _, err := command(t, "", nil, append([]string{"setup"}, args...)...); err == nil || !strings.Contains(err.Error(), "DELINO_GATEWAY_TOKEN") {
		t.Fatalf("missing token: %v", err)
	}
	t.Setenv("DELINO_GATEWAY_TOKEN", "management")
	if result := setupRun(t, "", append(args, "--dry-run")...); result.KeyID != "" || len(actions) != 0 {
		t.Fatal("dry run called the gateway")
	}
	workspaces = `[{"ID":"ws-1"},{"ID":"ws-2"}]`
	if _, err := command(t, "", nil, append([]string{"setup"}, args...)...); err == nil || !strings.Contains(err.Error(), "--workspace") {
		t.Fatalf("ambiguous workspace: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, ".codex")); !os.IsNotExist(err) {
		t.Fatal("failed setup wrote a configuration")
	}
	setupWrite(t, filepath.Join(home, ".codex", "config.toml"), "# local settings\n")
	workspaces, actions = `[{"ID":"ws-1"}]`, nil
	result := setupRun(t, "", args...)
	if result.KeyID != "key-1" || result.Workspace != "ws-1" || result.URL != server.URL || setupRead(t, result.KeyFile) != setupTestKey+"\n" {
		t.Errorf("unexpected result: %+v", result)
	}
	t.Setenv("DELINO_GATEWAY_TOKEN", "")
	files, err := newSetupFiles(clientCodex)
	if err != nil {
		t.Fatal(err)
	}
	before := map[string]string{
		result.Config: setupRead(t, result.Config),
		files.key:     setupRead(t, files.key),
		files.state:   setupRead(t, files.state),
		files.backup:  setupRead(t, files.backup),
	}
	refuseWorkspace := func(flags ...string) {
		t.Helper()
		// Change the model too, so a mistaken reuse would edit the config.
		change := append([]string{"setup", "codex", "--model", "other", "--issue-key", "--url", server.URL}, flags...)
		if _, err := command(t, "", nil, change...); err == nil {
			t.Error("reused a key in a different workspace")
		} else {
			for _, want := range []string{"ws-1", "ws-2", "setup codex --undo", "key.revoke"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err, want)
				}
			}
			if strings.Contains(err.Error(), setupTestKey) {
				t.Error("error contains the key")
			}
		}
		for path, previous := range before {
			if setupRead(t, path) != previous {
				t.Errorf("changed %s after refusing the workspace", path)
			}
		}
	}
	refuseWorkspace("--workspace", "ws-2")
	t.Setenv("DELINO_GATEWAY_WORKSPACE", "ws-2")
	refuseWorkspace()
	refuseWorkspace("--dry-run")
	// A repeated command does not collect unused keys.
	if result := setupRun(t, "", append(args, "--workspace", "ws-1")...); result.KeyID != "key-1" || result.Workspace != "ws-1" {
		t.Errorf("unexpected result: %+v", result)
	}
	t.Setenv("DELINO_GATEWAY_WORKSPACE", "")
	if result := setupRun(t, "", args...); result.KeyID != "key-1" || result.Workspace != "ws-1" {
		t.Errorf("unexpected result: %+v", result)
	}
	if !slices.Equal(actions, []string{"identity.list ", "key.issue ws-1"}) {
		t.Errorf("unexpected calls: %v", actions)
	}
	// A stored key never goes to another gateway.
	if _, err := command(t, "", nil, "setup", "codex", "--model", "coding", "--url", "https://other.example.org"); err == nil || !strings.Contains(err.Error(), "supply a virtual key") {
		t.Errorf("reused the key: %v", err)
	}
	if result := setupRun(t, "", "codex", "--undo"); result.KeyID != "key-1" || result.Workspace != "ws-1" || !strings.Contains(strings.Join(result.Notes, " "), "key.revoke") {
		t.Errorf("undo does not report the key: %+v", result)
	}

	actions = nil
	t.Setenv("DELINO_GATEWAY_TOKEN", "management")
	t.Setenv("DELINO_GATEWAY_WORKSPACE", "ws-env")
	if result := setupRun(t, "", args...); result.Workspace != "ws-env" {
		t.Errorf("unexpected workspace: %q", result.Workspace)
	}
	t.Setenv("DELINO_GATEWAY_TOKEN", "self-hosted")
	t.Setenv("DELINO_GATEWAY_CLOUD_TOKEN", "management")
	setupRun(t, "", "codex", "--undo")
	cloudArgs := append(args, "--cloud", "--workspace", "ws-cloud")
	if result := setupRun(t, "", cloudArgs...); result.Workspace != "ws-cloud" {
		t.Errorf("unexpected workspace: %q", result.Workspace)
	}
	t.Setenv("DELINO_GATEWAY_CLOUD_TOKEN", "")
	text, err := command(t, "", nil, append([]string{"setup"}, cloudArgs...)...)
	if err != nil || !strings.Contains(text, "Workspace: ws-cloud\n") || strings.Contains(text, setupTestKey) {
		t.Error("text result did not report the workspace and mask the key")
	}

	manualArgs := []string{"codex", "--model", "coding", "--url", server.URL}
	if result := setupRun(t, "", manualArgs...); result.Workspace != "ws-cloud" || result.KeyID != "key-1" {
		t.Errorf("reuse without --issue-key lost the key metadata: %+v", result)
	}
	const replacementKey = "dgv_setup-fixture-replacement"
	result = setupRun(t, replacementKey, manualArgs...)
	if state, err := files.load(); err != nil || state == nil || state.Workspace != "" || state.KeyID != "" {
		t.Errorf("replacement left issued key metadata in the record: %+v, %v", state, err)
	}
	if result.Workspace != "" || result.KeyID != "" || setupRead(t, files.key) != replacementKey+"\n" {
		t.Error("replacement did not store the supplied key and clear the issued key metadata")
	}
	if !slices.Equal(actions, []string{"key.issue ws-env", "key.issue ws-cloud"}) {
		t.Errorf("unexpected calls: %v", actions)
	}
}

func TestSetupReusesLegacyIssuedKey(t *testing.T) {
	setupHome(t)
	args := []string{"codex", "--model", "coding"}
	setupRun(t, setupTestKey, args...)
	files, err := newSetupFiles(clientCodex)
	if err != nil {
		t.Fatal(err)
	}
	var record map[string]json.RawMessage
	if err := json.Unmarshal([]byte(setupRead(t, files.state)), &record); err != nil {
		t.Fatal(err)
	}
	record["KeyID"] = json.RawMessage(`"legacy-key"`)
	delete(record, "Workspace")
	legacy, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	setupWrite(t, files.state, string(legacy))

	args = append(args, "--issue-key")
	for _, workspace := range []string{"", "ws-requested"} {
		t.Setenv("DELINO_GATEWAY_WORKSPACE", workspace)
		result := setupRun(t, "", args...)
		notes := strings.Join(result.Notes, " ")
		if result.KeyID != "legacy-key" || result.Workspace != "" || setupRead(t, files.key) != setupTestKey+"\n" {
			t.Errorf("legacy key was not kept with an unknown workspace: %+v", result)
		}
		if hasNote := strings.Contains(notes, "no workspace for the stored key"); hasNote != (workspace != "") || hasNote && !strings.Contains(notes, workspace) {
			t.Errorf("unexpected notes for workspace %q: %s", workspace, notes)
		}
	}
	if strings.Contains(setupRead(t, files.state), `"Workspace"`) {
		t.Error("the requested workspace was written into the legacy record")
	}
}

func TestSetupUsesSavedLogin(t *testing.T) {
	setupHome(t)
	keyring.MockInit()
	type call struct{ token, action, workspace string }
	serve := func(calls *[]call) string {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var msg map[string]string
			if json.NewDecoder(r.Body).Decode(&msg) != nil {
				t.Error("unexpected management request")
			}
			*calls = append(*calls, call{strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), msg["action"], msg["workspace"]})
			_ = json.NewEncoder(w).Encode(map[string]string{"resultJson": `{"KeyID":"key-1","Token":"` + setupTestKey + `"}`})
		}))
		t.Cleanup(server.Close)
		return server.URL
	}
	var ownCalls, otherCalls []call
	own, other := serve(&ownCalls), serve(&otherCalls)
	save := func(l login.Login, token string, expires time.Time) {
		t.Helper()
		store, err := login.Open()
		if err == nil {
			_, err = store.Save(t.Context(), l, login.Secret{Token: token, ExpiresAt: expires})
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	later := time.Now().Add(time.Hour)
	save(login.Login{Kind: login.Installation, URL: own, Workspace: "ws-saved"}, "saved", later)
	save(login.Login{Kind: login.Cloud, URL: own, Resource: login.CloudResource, Workspace: "ws-cloud"}, "saved-cloud", later)
	run := func(want setupResult, args ...string) {
		t.Helper()
		if got := setupRun(t, "", append([]string{"codex", "--model", "coding"}, args...)...); got.URL != want.URL || got.KeyID != want.KeyID || got.Workspace != want.Workspace {
			t.Errorf("%v: got %s with key %q in workspace %q, want %+v", args, got.URL, got.KeyID, got.Workspace, want)
		}
		if !want.DryRun {
			setupRun(t, "", "codex", "--undo")
		}
	}
	refuse := func(message string, args ...string) {
		t.Helper()
		if _, err := command(t, "", nil, append([]string{"setup", "codex", "--model", "coding"}, args...)...); err == nil || !strings.Contains(err.Error(), message) {
			t.Errorf("%v: error %v, want %q", args, err, message)
		}
	}

	run(setupResult{URL: own, DryRun: true}, "--issue-key", "--dry-run")
	if len(ownCalls) != 0 {
		t.Fatal("dry run called the gateway")
	}
	// The saved login supplies the server, the token and the workspace.
	run(setupResult{URL: own, KeyID: "key-1", Workspace: "ws-saved"}, "--issue-key")
	run(setupResult{URL: own, KeyID: "key-1", Workspace: "ws-flag"}, "--issue-key", "--workspace", "ws-flag", "--url", own+"/")
	run(setupResult{URL: own, KeyID: "key-1", Workspace: "ws-cloud"}, "--issue-key", "--cloud", "--url", own)
	if want := []call{{"saved", "key.issue", "ws-saved"}, {"saved", "key.issue", "ws-flag"}, {"saved-cloud", "key.issue", "ws-cloud"}}; !slices.Equal(ownCalls, want) {
		t.Errorf("unexpected calls: %v", ownCalls)
	}

	// A saved token goes only to its own server.
	refuse("needs a login for "+other, "--issue-key", "--url", other)
	refuse("needs a Cloud login for "+other, "--issue-key", "--cloud", "--url", other)
	refuse("needs a Cloud login for "+login.CloudURL, "--issue-key", "--cloud")
	t.Setenv("DELINO_GATEWAY_URL", other)
	refuse("needs a login for "+other, "--issue-key")
	t.Setenv("DELINO_GATEWAY_URL", "")
	if len(otherCalls) != 0 {
		t.Errorf("another gateway received %v", otherCalls)
	}

	// Neither an environment token nor a supplied key goes to the saved server.
	t.Setenv("DELINO_GATEWAY_TOKEN", "environment")
	run(setupResult{URL: login.DefaultURL, DryRun: true}, "--issue-key", "--dry-run")
	run(setupResult{URL: other, KeyID: "key-1", Workspace: "ws-1"}, "--issue-key", "--workspace", "ws-1", "--url", other)
	if want := []call{{"environment", "key.issue", "ws-1"}}; !slices.Equal(otherCalls, want) {
		t.Errorf("unexpected calls: %v", otherCalls)
	}
	t.Setenv("DELINO_GATEWAY_TOKEN", "")
	t.Setenv("DELINO_GATEWAY_KEY", setupTestKey)
	run(setupResult{URL: login.DefaultURL})
	t.Setenv("DELINO_GATEWAY_KEY", "")

	// A repeated command can read the default address without using its login.
	args := []string{"codex", "--model", "coding", "--issue-key"}
	setupRun(t, "", args...)
	issued := len(ownCalls)
	save(login.Login{Kind: login.Installation, URL: own, Workspace: "ws-other"}, "expired", time.Now().Add(-time.Hour))
	if result := setupRun(t, "", args...); result.KeyID != "key-1" || result.Workspace != "ws-saved" || len(ownCalls) != issued {
		t.Errorf("the repeated command did not keep the key: %+v", result)
	}
	refuse("You requested workspace \"ws-other\"", "--issue-key", "--workspace", "ws-other")
	setupRun(t, "", "codex", "--undo")
	refuse("the saved login expired", "--issue-key")
}

func TestSetupFailureKeepsPreviousRecord(t *testing.T) {
	for _, tt := range setupFixtures {
		t.Run(string(tt.client), func(t *testing.T) {
			home := setupHome(t)
			path := filepath.Join(home, tt.path)
			client := string(tt.client)
			format := setupClients[tt.client].format
			setupWrite(t, path, tt.before)
			private := func() map[string]string {
				files := map[string]string{}
				entries, err := os.ReadDir(setupPrivate(t))
				if err != nil {
					t.Fatal(err)
				}
				for _, entry := range entries {
					files[entry.Name()] = setupRead(t, filepath.Join(setupPrivate(t), entry.Name()))
				}
				return files
			}
			// The client changes its configuration while the gateway issues
			// the key.
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				data, err := format.set([]byte(setupRead(t, path)), []string{"added"}, `"later"`)
				if err == nil {
					err = os.WriteFile(path, data, 0o600)
				}
				if err != nil {
					t.Error(err)
				}
				_ = json.NewEncoder(w).Encode(map[string]string{"resultJson": `{"KeyID":"key-1","Token":"dgv_second"}`})
			}))
			defer server.Close()
			t.Setenv("DELINO_GATEWAY_TOKEN", "management")
			reject := func(model string) {
				t.Helper()
				_, err := command(t, "", nil, "setup", client, "--model", model, "--issue-key", "--workspace", "ws-1", "--url", server.URL)
				if err == nil || !strings.Contains(err.Error(), "changed during setup") || !strings.Contains(err.Error(), "key-1") {
					t.Fatalf("error %v", err)
				}
			}

			// A failed first setup leaves nothing to undo.
			reject("coding")
			checkNoPrivateFiles := func() {
				t.Helper()
				for name := range private() {
					if name != ".gitignore" && name != credstore.LockFileName {
						t.Errorf("failed setup left private file %s", name)
					}
				}
			}
			checkNoPrivateFiles()
			setupWrite(t, path, tt.before)
			failWrite := func(model string) {
				t.Helper()
				if os.Getuid() == 0 {
					return // Permission bits do not stop root.
				}
				if err := os.Chmod(filepath.Dir(path), 0o500); err != nil {
					t.Fatal(err)
				}
				_, err := command(t, "dgv_third", nil, "setup", client, "--model", model)
				if e := os.Chmod(filepath.Dir(path), 0o700); e != nil {
					t.Fatal(e)
				}
				if err == nil || err.Error() != "could not write "+path {
					t.Fatalf("error %v", err)
				}
			}
			failWrite("coding")
			checkNoPrivateFiles()
			setupRun(t, setupTestKey, client, "--model", "coding")
			want := private()
			reject("other")
			if !reflect.DeepEqual(private(), want) {
				t.Error("rejected setup changed the private files")
			}
			failWrite("other")
			if !reflect.DeepEqual(private(), want) {
				t.Error("failed setup changed the private files")
			}
			setupRun(t, "", client, "--model", "other")
			result := setupRun(t, "", client, "--undo")
			if slices.ContainsFunc(result.Changes, func(c setupChange) bool { return c.Action == setupKeep }) {
				t.Errorf("undo kept settings: %v", result.Changes)
			}
			settings, err := format.decode([]byte(tt.before))
			if err != nil {
				t.Fatal(err)
			}
			assign(settings, []string{"added"}, "later", false)
			if got, err := format.decode([]byte(setupRead(t, path))); err != nil || !reflect.DeepEqual(got, settings) {
				t.Errorf("unexpected settings after undo:\n%s", setupRead(t, path))
			}
		})
	}
}

// A lost answer leaves a key that the person must find.
func TestSetupWithAnUnknownKey(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer func(http.ResponseWriter)
		named  bool
	}{
		{"no answer", func(http.ResponseWriter) { panic(http.ErrAbortHandler) }, true},
		{"unavailable", func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"code":"unavailable"}`)
		}, true},
		{"truncated", func(w http.ResponseWriter) { _, _ = io.WriteString(w, `{"resultJson":"{`) }, true},
		{"no token", func(w http.ResponseWriter) { _, _ = io.WriteString(w, `{"resultJson":"{\"KeyID\":\"key-1\"}"}`) }, true},
		{"refused", func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"code":"permission_denied"}`)
		}, false},
	} {
		setupHome(t)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			tc.answer(w)
		}))
		t.Setenv("DELINO_GATEWAY_TOKEN", "session")
		_, err := command(t, "", nil, "setup", "codex", "--model", "coding", "--issue-key", "--workspace", "ws-1", "--url", server.URL)
		if err == nil || strings.Contains(err.Error(), "key.list") != tc.named || strings.Contains(err.Error(), `name "codex`) != tc.named {
			t.Errorf("%s: %v", tc.name, err)
		}
		server.Close()
	}
}

// Another setup can finish while the gateway issues the key.
func TestSetupKeepsConcurrentSetup(t *testing.T) {
	setupHome(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		setupRun(t, setupTestKey, "codex", "--model", "first")
		_ = json.NewEncoder(w).Encode(map[string]string{"resultJson": `{"KeyID":"key-1","Token":"dgv_second"}`})
	}))
	defer server.Close()
	t.Setenv("DELINO_GATEWAY_TOKEN", "management")
	_, err := command(t, "", nil, "setup", "codex", "--model", "second", "--issue-key", "--workspace", "ws-1", "--url", server.URL)
	if err == nil || !strings.Contains(err.Error(), "changed during setup") || !strings.Contains(err.Error(), "key-1") {
		t.Fatalf("error %v", err)
	}
	if got := setupRead(t, filepath.Join(setupPrivate(t), "codex.key")); got != setupTestKey+"\n" {
		t.Error("replaced the key of the other setup")
	}
	result := setupRun(t, "", "codex", "--undo")
	if _, err := os.Lstat(result.Config); !os.IsNotExist(err) {
		t.Error("undo did not remove the configuration of the other setup")
	}
}

func TestSetupConcurrentCommits(t *testing.T) {
	for _, test := range []struct {
		name, existingModel string
	}{
		{name: "first setup"},
		{name: "key replacement", existingModel: "coding"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(setupHome(t), ".codex/config.toml")
			const before = "model = 'previous'\n"
			setupWrite(t, path, before)
			if test.existingModel != "" {
				setupRun(t, setupTestKey, "codex", "--model", test.existingModel)
			}
			files, err := newSetupFiles(clientCodex)
			if err != nil {
				t.Fatal(err)
			}
			spec := setupClients[clientCodex]
			keys := []string{"dgv_first", "dgv_second"}
			plans := make([]*configPlan, len(keys))
			for i := range plans {
				target := setupTarget{url: login.DefaultURL, model: "coding", keyFile: files.key}
				plans[i], err = planConfig(spec, files, "setup codex", path, target.url, spec.edits(target))
				if err != nil {
					t.Fatal(err)
				}
			}
			start := make(chan struct{})
			type outcome struct {
				key string
				err error
			}
			results := make(chan outcome, len(plans))
			for i, plan := range plans {
				go func() {
					<-start
					_, err := plan.commit(t.Context(), keys[i])
					results <- outcome{keys[i], err}
				}()
			}
			close(start)
			winner, loser := <-results, <-results
			if winner.err != nil {
				winner, loser = loser, winner
			}
			if winner.err != nil || loser.err == nil || !strings.Contains(loser.err.Error(), "changed during setup") {
				t.Fatalf("wanted one successful commit and one rejected stale plan, got %v and %v", winner.err, loser.err)
			}
			if setupRead(t, files.key) != winner.key+"\n" || setupRead(t, files.backup) != before {
				t.Fatal("the losing setup changed the winner's private files")
			}
			state, err := files.load()
			if err != nil || state == nil || state.Written != digest([]byte(setupRead(t, path))) {
				t.Fatalf("the setup record does not match the configuration: %v", err)
			}
			setupRun(t, "", "codex", "--undo")
			if setupRead(t, path) != before {
				t.Fatal("undo did not restore the original configuration")
			}
			for _, path := range []string{files.key, files.state, files.backup} {
				if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("undo left %s: %v", path, err)
				}
			}
		})
	}
}

func TestSetupWaitsForDirectoryLock(t *testing.T) {
	const helperDir = "GATEWAY_TEST_HOLD_SETUP_LOCK"
	if dir := os.Getenv(helperDir); dir != "" {
		store := credstore.Store{Dir: dir}
		if err := store.WithLock(func() error {
			if _, err := os.Stdout.Write([]byte{1}); err != nil {
				return err
			}
			_, err := io.Copy(io.Discard, os.Stdin)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return
	}
	for _, args := range [][]string{{"setup", "codex", "--model", "coding"}, {"setup", "codex", "--undo"}} {
		t.Run(strings.Join(args[2:], " "), func(t *testing.T) {
			path := filepath.Join(setupHome(t), ".codex/config.toml")
			const before = "model = 'previous'\n"
			setupWrite(t, path, before)
			undo := args[2] == "--undo"
			if undo {
				setupRun(t, setupTestKey, "codex", "--model", "coding")
			}
			original := setupRead(t, path)
			helperCtx, stop := context.WithTimeout(t.Context(), 10*time.Second)
			t.Cleanup(stop)
			cmd := exec.CommandContext(helperCtx, os.Args[0], "-test.run=^TestSetupWaitsForDirectoryLock$")
			cmd.Env = append(cmd.Environ(), helperDir+"="+setupPrivate(t))
			cmd.Stderr = os.Stderr
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				stop()
				if cmd.ProcessState == nil {
					_ = cmd.Wait()
				}
			})
			var ready [1]byte
			if _, err := io.ReadFull(stdout, ready[:]); err != nil || ready[0] != 1 {
				t.Fatalf("lock holder did not acquire the lock: %v", err)
			}
			run := func(ctx context.Context, args []string) error {
				o, err := parse(args)
				if err != nil {
					return err
				}
				return o.setup(ctx, strings.NewReader(setupTestKey), io.Discard)
			}
			wait, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			if err := run(wait, args); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("setup did not wait for the other process: %v", err)
			}
			preview, stopPreview := context.WithTimeout(t.Context(), time.Second)
			defer stopPreview()
			if err := run(preview, append(slices.Clone(args), "--dry-run")); err != nil {
				t.Fatalf("dry run failed while the directory was locked: %v", err)
			}
			if setupRead(t, path) != original {
				t.Fatal("the locked configuration changed")
			}
			done := make(chan error, 1)
			go func() { done <- run(helperCtx, args) }()
			select {
			case err := <-done:
				t.Fatalf("setup finished before the other process released the lock: %v", err)
			case <-time.After(25 * time.Millisecond):
			}
			if err := stdin.Close(); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Wait(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatalf("setup failed after the other process released the lock: %v", err)
			}
			if restored := setupRead(t, path) == before; restored != undo {
				t.Fatalf("configuration did not change as expected after %v", args)
			}
		})
	}
}

func TestSetupReplacesKey(t *testing.T) {
	path := filepath.Join(setupHome(t), ".codex/config.toml")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"resultJson": `{"KeyID":"key-1","Token":"dgv_issued"}`})
	}))
	defer server.Close()
	t.Setenv("DELINO_GATEWAY_TOKEN", "management")
	result := setupRun(t, "", "codex", "--model", "coding", "--issue-key", "--workspace", "ws-1", "--url", server.URL)
	if result.Backup != "" {
		t.Error("reported a backup of a new file")
	}
	// The command names an issued key that it stops using.
	result = setupRun(t, setupTestKey, "codex", "--model", "coding", "--url", server.URL)
	if notes := strings.Join(result.Notes, " "); result.Backup != "" || result.KeyID != "" || !strings.Contains(notes, "key-1") || !strings.Contains(notes, server.URL) {
		t.Errorf("unexpected result %+v", result)
	}
	// Somebody keeps the provider under another name. It must not get the key
	// of a different gateway.
	setupWrite(t, path, strings.ReplaceAll(setupRead(t, path), "model_providers.delino-gateway", "model_providers.mine"))
	other := []string{"codex", "--model", "coding", "--url", "https://other.example.org"}
	reject := func() {
		t.Helper()
		before := setupRead(t, path)
		_, err := command(t, "dgv_other", nil, append([]string{"setup"}, other...)...)
		if err == nil || !strings.Contains(err.Error(), "another setting") || setupRead(t, path) != before || setupRead(t, result.KeyFile) != setupTestKey+"\n" {
			t.Errorf("error %v", err)
		}
	}
	reject()
	setupRun(t, "", "codex", "--undo")
	reject()
	if err := os.Remove(result.KeyFile); err != nil {
		t.Fatal(err)
	}
	setupRun(t, "dgv_other", other...)
}

// Previous values of a deleted file do not come back in a new file.
func TestSetupAfterDeletedConfiguration(t *testing.T) {
	for _, tt := range setupFixtures {
		t.Run(string(tt.client), func(t *testing.T) {
			path := filepath.Join(setupHome(t), tt.path)
			client := string(tt.client)
			setupWrite(t, path, tt.before)
			setupRun(t, setupTestKey, client, "--model", "coding")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			setupRun(t, "", client, "--model", "coding")
			setupRun(t, "", client, "--undo")
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Errorf("undo kept the new file:\n%s", setupRead(t, path))
			}
		})
	}
}

func TestSetupAddressAndKeySources(t *testing.T) {
	home := setupHome(t)
	t.Setenv("DELINO_GATEWAY_URL", "https://gateway.example.org/base/")
	t.Setenv("DELINO_GATEWAY_KEY", setupTestKey)
	result := setupRun(t, "", "claude-code", "--model", "coding")
	if result.URL != "https://gateway.example.org/base" || setupRead(t, result.KeyFile) != setupTestKey+"\n" {
		t.Errorf("unexpected result: %+v", result)
	}
	if result := setupRun(t, "", "claude-code", "--model", "coding", "--cloud", "--dry-run"); result.URL != cloudResource {
		t.Errorf("unexpected Cloud URL %s", result.URL)
	}
	t.Setenv("ANTHROPIC_API_KEY", "shell-secret")
	result = setupRun(t, "", "claude-code", "--model", "coding")
	if notes := strings.Join(result.Notes, " "); !strings.Contains(notes, "ANTHROPIC_API_KEY is set") || strings.Contains(notes, "shell-secret") {
		t.Errorf("unexpected notes: %s", notes)
	}
	setupRun(t, "", "claude-code", "--undo")

	for _, tt := range []struct {
		key, message string
		args         []string
	}{
		{"", "supply a virtual key", nil},
		{"dgs_management-token", "not a gateway virtual key", nil},
		{"dgv_one\ndgv_two", "not a gateway virtual key", nil},
		{setupTestKey, "HTTPS", []string{"--url", "http://gateway.example.org"}},
	} {
		t.Setenv("DELINO_GATEWAY_KEY", "")
		_, err := command(t, tt.key, nil, append([]string{"setup", "claude-code", "--model", "coding"}, tt.args...)...)
		if err == nil || !strings.Contains(err.Error(), tt.message) || tt.key != "" && strings.Contains(err.Error(), tt.key) {
			t.Errorf("%q: error %v", tt.message, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(home, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Error("failed setup wrote a configuration")
	}
}

func TestSetupRefusesUnsafeConfiguration(t *testing.T) {
	for _, tt := range []struct {
		name, client, path, content, message string
	}{
		{"invalid JSON", "claude-code", ".claude/settings.json", `{"env": `, "not a valid JSON object"},
		{"comment in strict JSON", "claude-code", ".claude/settings.json", "{\n// no\n}", "not a valid JSON object"},
		{"repeated key", "claude-code", ".claude/settings.json", `{"env":{},"env":{}}`, "not a valid JSON object"},
		{"wrong type", "claude-code", ".claude/settings.json", `{"env":"x"}`, "object is expected"},
		{"invalid TOML", "codex", ".codex/config.toml", `model = `, "not valid TOML"},
		{"wrong TOML type", "codex", ".codex/config.toml", `model = true`, "not a string"},
		{"foreign provider table", "codex", ".codex/config.toml", "[model_providers.delino-gateway]\nname = \"mine\"\n", "already defines"},
		{"inline provider", "codex", ".codex/config.toml", `model_providers = { delino-gateway = { name = "mine" } }`, "cannot edit"},
		{"inline providers", "codex", ".codex/config.toml", `model_providers = { other = { name = "mine" } }`, "Nothing was written"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := setupHome(t)
			path := filepath.Join(home, tt.path)
			setupWrite(t, path, tt.content)
			_, err := command(t, setupTestKey, nil, "setup", tt.client, "--model", "coding")
			if err == nil || !strings.Contains(err.Error(), tt.message) {
				t.Errorf("error %v", err)
			}
			if setupRead(t, path) != tt.content {
				t.Error("changed the file")
			}
			if _, err := os.Lstat(setupPrivate(t)); !os.IsNotExist(err) {
				t.Error("wrote private files")
			}
		})
	}
	for client, variable := range map[string]string{"claude-code": "CLAUDE_CONFIG_DIR", "codex": "CODEX_HOME", "opencode": "XDG_CONFIG_HOME"} {
		home := setupHome(t)
		project := filepath.Join(home, "project")
		if err := os.MkdirAll(filepath.Join(project, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(variable, filepath.Join(project, ".config"))
		if _, err := command(t, setupTestKey, nil, "setup", client, "--model", "coding"); err == nil || !strings.Contains(err.Error(), "Git repository") {
			t.Errorf("%s: error %v", client, err)
		}
		// A user-level directory of its own is allowed, also as a repository.
		own := filepath.Join(home, "own")
		if err := os.MkdirAll(filepath.Join(own, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(variable, own)
		if result := setupRun(t, setupTestKey, client, "--model", "coding"); !strings.HasPrefix(result.Config, own) {
			t.Errorf("%s: unexpected configuration %s", client, result.Config)
		}
	}
}

func TestSetupSelectsFile(t *testing.T) {
	home := setupHome(t)
	// A link to a dotfiles checkout stays a link.
	target := filepath.Join(home, "dotfiles", "claude.json")
	setupWrite(t, target, "{}\n")
	link := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	setupRun(t, setupTestKey, "claude-code", "--model", "coding")
	if got, err := os.Readlink(link); err != nil || got != target || strings.Contains(setupRead(t, target), setupTestKey) || !strings.Contains(setupRead(t, target), "apiKeyHelper") {
		t.Error("did not edit the target of the link")
	}

	directory := filepath.Join(home, ".config", "opencode")
	setupWrite(t, filepath.Join(directory, "opencode.json"), "{}\n")
	if result := setupRun(t, "", "opencode", "--model", "coding", "--dry-run"); filepath.Base(result.Config) != "opencode.json" {
		t.Errorf("unexpected file %s", result.Config)
	}
	setupRun(t, setupTestKey, "opencode", "--model", "coding")
	// OpenCode prefers opencode.jsonc. Do not leave two configured files.
	setupWrite(t, filepath.Join(directory, "opencode.jsonc"), "{}\n")
	if _, err := command(t, "", nil, "setup", "opencode", "--model", "coding"); err == nil || !strings.Contains(err.Error(), "--undo first") {
		t.Errorf("error %v", err)
	}
	setupRun(t, "", "opencode", "--undo")
	if setupRead(t, filepath.Join(directory, "opencode.json")) != "{}\n" {
		t.Error("undo changed the wrong file")
	}
}

func TestSetupFollowsDirectoryLinks(t *testing.T) {
	for _, tt := range setupFixtures {
		// The link is the configuration directory or a parent of it.
		for _, link := range slices.Compact([]string{filepath.Dir(tt.path), strings.Split(tt.path, "/")[0]}) {
			t.Run(string(tt.client)+" "+link, func(t *testing.T) {
				home := setupHome(t)
				target := filepath.Join(home, "dotfiles", "client")
				link := filepath.Join(home, link)
				for _, directory := range []string{target, filepath.Dir(link)} {
					if err := os.MkdirAll(directory, 0o700); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.Symlink(target, link); err != nil {
					t.Fatal(err)
				}
				client := string(tt.client)
				config := setupRun(t, setupTestKey, client, "--model", "coding").Config
				if !strings.HasPrefix(config, target) {
					t.Errorf("unexpected configuration %s", config)
				}
				if result := setupRun(t, "", client, "--model", "other"); result.Config != config || len(result.Changes) == 0 {
					t.Errorf("unexpected result %+v", result)
				}
				setupRun(t, "", client, "--undo")
				if _, err := os.Lstat(filepath.Join(home, tt.path)); !os.IsNotExist(err) {
					t.Error("undo kept the new file")
				}
				if got, err := os.Readlink(link); err != nil || got != target {
					t.Error("replaced the link")
				}

				// A link without a target fails before a write.
				if err := os.RemoveAll(target); err != nil {
					t.Fatal(err)
				}
				if _, err := command(t, setupTestKey, nil, "setup", client, "--model", "coding"); err == nil || !strings.Contains(err.Error(), "could not read "+link) {
					t.Errorf("error %v", err)
				}
			})
		}
	}
}

func TestSetupArguments(t *testing.T) {
	for _, args := range [][]string{
		{}, {"cursor", "--model", "coding"}, {"codex"}, {"codex", "opencode", "--model", "a"}, {"codex", "--model"}, {"codex", "--model", "--undo"},
		{"codex", "--model", "a b"}, {"codex", "--model", "a\nb"}, {"codex", "--model", "a", "--context", "0"}, {"codex", "--model", "a", "--context", "x"},
		{"codex", "--model", "a", "--undo"}, {"codex", "--undo", "--cloud"}, {"codex", "--model", "a", "--project"}, {"codex", "--model", "a", "--input", "-"},
	} {
		if output, err := command(t, setupTestKey, nil, append([]string{"setup"}, args...)...); err == nil || output != "" {
			t.Errorf("%v: output %q, error %v", args, output, err)
		}
	}
	// Options of setup stay unknown to other commands.
	if _, err := parse([]string{"rpc", "key.list", "--undo"}); err == nil {
		t.Error("accepted --undo with rpc")
	}
}

func TestJSONConfigEdits(t *testing.T) {
	c := jsonConfig{comments: true}
	for _, tt := range []struct {
		name, before, after string
		path                []string
	}{
		{"empty file", "", "{\n  \"a\": {\n    \"b\": 1\n  }\n}\n", []string{"a", "b"}},
		{"empty object", "{}", "{\n  \"a\": {\n    \"b\": 1\n  }\n}", []string{"a", "b"}},
		{"object with a comment", "{\n  // note\n}\n", "{\n  \"b\": 1\n  // note\n}\n", []string{"b"}},
		{"one line", `{"x":[1,{"y":"}"}]}`, `{"x":[1,{"y":"}"}], "b": 1}`, []string{"b"}},
		{"one line with a comma", `{"x":1,}`, `{"x":1, "b": 1,}`, []string{"b"}},
		{"tabs", "{\n\t\"x\": 1\n}", "{\n\t\"x\": 1,\n\t\"b\": 1\n}", []string{"b"}},
		{"comment after the last value", "{\n  \"x\": 1 // one, two\n  // end\n}", "{\n  \"x\": 1, // one, two\n  \"b\": 1\n  // end\n}", []string{"b"}},
		{"nested empty object", "{\n  \"a\": {}\n}", "{\n  \"a\": {\n    \"b\": 1\n  }\n}", []string{"a", "b"}},
		{"Windows line ends", "{\r\n  \"x\": 1\r\n}", "{\r\n  \"x\": 1,\n  \"b\": 1\r\n}", []string{"b"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := c.set([]byte(tt.before), tt.path, "1")
			if err != nil || string(got) != tt.after {
				t.Fatalf("got %q, error %v", got, err)
			}
			removed, err := c.remove(got, tt.path)
			if err != nil {
				t.Fatal(err)
			}
			want, _ := c.decode([]byte(tt.before))
			if len(tt.path) > 1 {
				assign(want, tt.path[:1], map[string]any{}, false)
			}
			if tree, err := c.decode(removed); err != nil || !reflect.DeepEqual(tree, want) {
				t.Errorf("after removal: %q, %v", removed, err)
			}
		})
	}
	// A replaced object gets the leading white space of its line as its prefix,
	// also when other members precede it on that line.
	for _, tt := range []struct {
		name, before, after string
		comments            bool
	}{
		{"one line replacement", `{"x":{},"a":{"b":0},"y":1}`, "{\"x\":{},\"a\":{\n  \"b\": 1\n},\"y\":1}", false},
		{"one line replacement with comments", `{/* mine */"x":{},"a":{"b":0},} // end`, "{/* mine */\"x\":{},\"a\":{\n  \"b\": 1\n},} // end", true},
		{"replacement on an indented line", "{\n  \"x\": {}, \"a\": {}\n}", "{\n  \"x\": {}, \"a\": {\n    \"b\": 1\n  }\n}", false},
		{"pretty replacement", "{\n  \"a\": {}\n}", "{\n  \"a\": {\n    \"b\": 1\n  }\n}", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			format := jsonConfig{comments: tt.comments}
			got, err := format.set([]byte(tt.before), []string{"a"}, `{"b":1}`)
			if err != nil || string(got) != tt.after {
				t.Fatalf("got %q, error %v", got, err)
			}
		})
	}
	for _, text := range []string{"[]", "1", "{", `{"a"}`, `{"a":}`, `{"a":1 "b":2}`, `{,}`, `{"a":1,,}`, `{"a":01}`, `{"a":"\x"}`, `{"a":1}}`, `{"a":/* 1}`, `{"a":tru}`, "{\"a\":\"\n\"}", `{"a":"`, strings.Repeat(`{"a":`, 300)} {
		if _, err := c.decode([]byte(text)); err == nil {
			t.Errorf("accepted %q", text)
		}
	}
}

func FuzzJSONConfig(f *testing.F) {
	for _, tt := range setupFixtures {
		f.Add(tt.before)
	}
	f.Add(`{"a":[true,null,{"b":"\u00e9\\"}],"c":{}}`)
	f.Fuzz(func(t *testing.T, text string) {
		strict := jsonConfig{}
		tree, err := strict.decode([]byte(text))
		var want map[string]any
		decoder := json.NewDecoder(strings.NewReader(text))
		decoder.UseNumber()
		if err != nil {
			return
		}
		if text = strings.TrimSpace(text); text != "" && (decoder.Decode(&want) != nil || !reflect.DeepEqual(tree, want)) {
			t.Fatalf("decoded %v, want %v", tree, want)
		}
		for _, format := range []configFormat{strict, jsonConfig{comments: true}} {
			edit, err := newEditor(format, []byte(text))
			if err != nil {
				t.Fatal(err)
			}
			value := `{"v":[1]}`
			if raw, exists, err := format.get(edit.data, []string{"env", "new"}); err != nil || exists && raw == "" {
				return
			}
			if err := edit.apply([]string{"env", "new"}, &value); err != nil {
				t.Fatal(err)
			}
			if err := edit.finish(); err != nil {
				t.Fatalf("set in %q: %q", text, edit.data)
			}
			if err := edit.apply([]string{"env", "new"}, nil); err != nil || edit.finish() != nil {
				t.Fatalf("remove from %q: %q", text, edit.data)
			}
		}
	})
}

func TestTOMLTableSpans(t *testing.T) {
	const (
		primary = "[a.b]\nx = \"\"\"\n# heading\"\"\"\n\n[c]\ny = 1\n"
		kept    = "\n[c]\ny = 1\n"
	)
	config := tomlConfig{}
	path := []string{"a", "b"}

	for _, tt := range []struct{ name, data, table, removed string }{
		{"basic string closing line", primary, "[a.b]\nx = \"\"\"\n# heading\"\"\"", kept},
		{"closing delimiter on its own line", "[a.b]\nx = \"\"\"\n# heading\n\"\"\"\n\n[c]\ny = 1\n",
			"[a.b]\nx = \"\"\"\n# heading\n\"\"\"", kept},
		{"literal string", "[a.b]\nx = '''\n# heading'''\n\n[c]\ny = 1\n", "[a.b]\nx = '''\n# heading'''", kept},
		{"indented line", "[a.b]\nx = \"\"\"\n  # heading\"\"\"\n\n[c]\ny = 1\n",
			"[a.b]\nx = \"\"\"\n  # heading\"\"\"", kept},
		{"CRLF", "[a.b]\r\nx = \"\"\"\r\n# heading\"\"\"\r\n\r\n[c]\r\ny = 1\r\n",
			"[a.b]\r\nx = \"\"\"\r\n# heading\"\"\"", "\r\n[c]\r\ny = 1\r\n"},
		{"end of file", "[c]\ny = 1\n\n[a.b]\nx = \"\"\"\n# heading\"\"\"\n",
			"[a.b]\nx = \"\"\"\n# heading\"\"\"", "[c]\ny = 1\n"},
		{"comment before the next header", "[a.b]\nx = 1\n# note about c\n\n[c]\ny = 1\n",
			"[a.b]\nx = 1", "# note about c\n\n[c]\ny = 1\n"},
		{"comment after a multi-line string", "[a.b]\nx = \"\"\"\n# heading\"\"\"\n# note about c\n\n[c]\ny = 1\n",
			"[a.b]\nx = \"\"\"\n# heading\"\"\"", "# note about c\n\n[c]\ny = 1\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			table, exists, err := config.get([]byte(tt.data), path)
			if err != nil || !exists || table != tt.table {
				t.Errorf("get = %q, %v, %v, want %q", table, exists, err, tt.table)
			}
			removed, err := config.remove([]byte(tt.data), path)
			if err != nil || string(removed) != tt.removed {
				t.Errorf("remove = %q, %v, want %q", removed, err, tt.removed)
			}
		})
	}

	t.Run("set", func(t *testing.T) {
		data, err := config.set([]byte(primary), path, "[a.b]\nx = 2")
		if err != nil {
			t.Fatal(err)
		}
		tree, err := config.decode(data)
		want := map[string]any{
			"a": map[string]any{"b": map[string]any{"x": int64(2)}},
			"c": map[string]any{"y": int64(1)},
		}
		if err != nil || !reflect.DeepEqual(tree, want) || strings.Contains(string(data), "heading") {
			t.Fatalf("set = %q, %v", data, err)
		}
	})
}
