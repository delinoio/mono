// SPDX-License-Identifier: Apache-2.0

package operator

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

type setupClient string

const (
	clientClaudeCode setupClient = "claude-code"
	clientCodex      setupClient = "codex"
	clientOpenCode   setupClient = "opencode"
)

// setupProvider is the provider ID in the files of Codex and OpenCode.
const setupProvider = "delino-gateway"

type setupTarget struct {
	url, model, keyFile string
	context             int
}

// configFormat edits one file format and keeps the bytes that an edit does not
// concern. Raw text is a value in the syntax of the format.
type configFormat interface {
	decode(data []byte) (map[string]any, error)
	decodeRaw(path []string, raw string) (any, error)
	get(data []byte, path []string) (string, bool, error)
	set(data []byte, path []string, raw string) ([]byte, error)
	remove(data []byte, path []string) ([]byte, error)
}

// setupEdit is the wanted state of one setting. A nil value removes it.
type setupEdit struct {
	path  []string
	value *string
}

type clientSpec struct {
	title string
	// override is the variable that moves the user configuration directory.
	override string
	// directory is relative to the home directory. files are in order of
	// preference, and the first one is the name of a new file.
	directory string
	files     []string
	format    configFormat
	operation string
	edits     func(setupTarget) []setupEdit
	// competing variables in the shell take precedence over the file.
	competing []string
}

func text(s string) *string { return &s }

var setupClients = map[setupClient]clientSpec{
	// https://code.claude.com/docs/en/llm-gateway-connect
	clientClaudeCode: {
		title: "Claude Code", override: "CLAUDE_CONFIG_DIR", directory: ".claude", files: []string{"settings.json"},
		format: jsonConfig{}, operation: "/v1/messages",
		competing: []string{"ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"},
		edits: func(t setupTarget) []setupEdit {
			edits := []setupEdit{
				{[]string{"apiKeyHelper"}, text(jsonText("cat " + shellQuote(t.keyFile)))},
				{[]string{"env", "ANTHROPIC_BASE_URL"}, text(jsonText(t.url))},
			}
			// Claude Code picks a model by itself for background work and
			// for subagents. The gateway knows only the alias.
			for _, name := range []string{"ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_FABLE_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL"} {
				edits = append(edits, setupEdit{[]string{"env", name}, text(jsonText(t.model))})
			}
			if t.context > 0 {
				edits = append(edits, setupEdit{[]string{"env", "CLAUDE_CODE_MAX_CONTEXT_TOKENS"}, text(jsonText(jsonText(t.context)))})
			}
			// These settings take precedence over apiKeyHelper or select
			// another endpoint.
			for _, name := range []string{"ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"} {
				edits = append(edits, setupEdit{[]string{"env", name}, nil})
			}
			return edits
		},
	},
	// https://learn.chatgpt.com/docs/config-file/config-advanced#custom-model-providers
	clientCodex: {
		title: "Codex", override: "CODEX_HOME", directory: ".codex", files: []string{"config.toml"},
		format: tomlConfig{}, operation: "/v1/responses",
		edits: func(t setupTarget) []setupEdit {
			// A JSON string without control characters is a TOML basic string.
			edits := []setupEdit{
				{[]string{"model_provider"}, text(jsonText(setupProvider))},
				{[]string{"model"}, text(jsonText(t.model))},
			}
			if t.context > 0 {
				edits = append(edits, setupEdit{[]string{"model_context_window"}, text(jsonText(t.context))})
			}
			table := "[model_providers." + setupProvider + "]\n" +
				"name = \"Delino Gateway\"\n" +
				"base_url = " + jsonText(t.url+"/v1") + "\n" +
				"wire_api = \"responses\"\n\n" +
				"[model_providers." + setupProvider + ".auth]\n" +
				"command = \"cat\"\n" +
				"args = [" + jsonText(t.keyFile) + "]"
			return append(edits, setupEdit{[]string{"model_providers", setupProvider}, &table})
		},
	},
	// https://opencode.ai/docs/providers
	clientOpenCode: {
		title: "OpenCode", override: "XDG_CONFIG_HOME", directory: filepath.Join(".config", "opencode"), files: []string{"opencode.jsonc", "opencode.json"},
		format: jsonConfig{comments: true}, operation: "/v1/chat/completions",
		edits: func(t setupTarget) []setupEdit {
			model := map[string]any{"name": t.model}
			if t.context > 0 {
				model["limit"] = map[string]int{"context": t.context, "output": min(32000, max(1, t.context/4))}
			}
			provider := map[string]any{
				"name":     "Delino Gateway",
				"package":  "@opencode/ai/providers/openai-compatible",
				"settings": map[string]string{"baseURL": t.url + "/v1", "apiKey": "{file:" + t.keyFile + "}"},
				"models":   map[string]any{t.model: model},
			}
			return []setupEdit{
				{[]string{"model"}, text(jsonText(setupProvider + "/" + t.model))},
				{[]string{"providers", setupProvider}, text(jsonText(provider))},
			}
		},
	},
}

// config returns the user-level configuration file. It never selects a file of
// a project, because other people can read it.
func (c clientSpec) config() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", errors.New("could not find the home directory")
	}
	dir := filepath.Join(home, c.directory)
	if value := os.Getenv(c.override); value != "" {
		if dir, err = filepath.Abs(value); err != nil {
			return "", errors.New("could not resolve " + c.override)
		}
		if insideRepository(dir, home) {
			return "", errors.New(c.override + " points into a Git repository. Use a user-level configuration directory")
		}
		if c.override == "XDG_CONFIG_HOME" {
			dir = filepath.Join(dir, filepath.Base(c.directory))
		}
	}
	for _, name := range c.files {
		path := filepath.Join(dir, name)
		// Follow a link, for example to a dotfiles checkout, so that the
		// atomic replacement keeps the link.
		target, err := filepath.EvalSymlinks(path)
		if err == nil {
			return target, nil
		}
		if _, e := os.Lstat(path); e == nil || !errors.Is(err, fs.ErrNotExist) {
			return "", errors.New("could not read " + path)
		}
	}
	// Name a new file as the next run finds it, when the directory is a link.
	dir, err = resolveDirectory(dir)
	return filepath.Join(dir, c.files[0]), err
}

// resolveDirectory follows links also when the end of the path does not exist
// yet.
func resolveDirectory(dir string) (string, error) {
	target, err := filepath.EvalSymlinks(dir)
	if err == nil {
		return target, nil
	}
	parent := filepath.Dir(dir)
	if _, e := os.Lstat(dir); e == nil || !errors.Is(err, fs.ErrNotExist) || parent == dir {
		return "", errors.New("could not read " + dir)
	}
	parent, err = resolveDirectory(parent)
	return filepath.Join(parent, filepath.Base(dir)), err
}

// insideRepository reports whether a parent of dir is a Git work tree. A home
// directory or a configuration directory can be a repository of its own.
func insideRepository(dir, home string) bool {
	for parent := filepath.Dir(dir); parent != home && parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
		if _, err := os.Lstat(filepath.Join(parent, ".git")); err == nil {
			return true
		}
	}
	return false
}
