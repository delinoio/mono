// SPDX-License-Identifier: Apache-2.0

package gitexclude

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestEnsureKeepsUserRulesAcrossRepeatedCalls(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name     string
		existing string
		want     string
		result   Result
	}{
		{name: "empty", existing: "", want: "*\n", result: ResultAppended},
		{name: "user rules", existing: "*.tmp\n!keep\n", want: "*.tmp\n!keep\n*\n", result: ResultAppended},
		{name: "no final newline", existing: "*.tmp", want: "*.tmp\n*\n", result: ResultAppended},
		{name: "negation after the rule", existing: "*\n!keep\n", want: "*\n!keep\n", result: ResultPresent},
		{name: "CRLF and trailing space", existing: "* \r\n", want: "* \r\n", result: ResultPresent},
		{name: "leading space is another pattern", existing: " *\n", want: " *\n*\n", result: ResultAppended},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			path := filepath.Join(dir, FileName)
			if err := os.WriteFile(path, []byte(test.existing), 0o600); err != nil {
				t.Fatal(err)
			}
			before, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			requireResult(t, dir, test.result)
			requireResult(t, dir, ResultPresent)
			if content, err := os.ReadFile(path); err != nil || string(content) != test.want {
				t.Fatalf("content %q %v, want %q", content, err, test.want)
			}
			after, err := os.Stat(path)
			if err != nil || after.Mode() != before.Mode() {
				t.Fatalf("mode %v %v, want %v", after.Mode(), err, before.Mode())
			}
		})
	}
}

func TestEnsureRejectsAnIgnoreFileThatIsNotRegular(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, FileName), 0o700); err != nil {
		t.Fatal(err)
	}
	if result, err := Ensure(dir); err == nil {
		t.Fatalf("Ensure = %q, want an error", result)
	}
}

// TestEnsureExcludesStateFromAnEnclosingWorktree stages a disposable worktree
// with an ordinary source file and inert state files.
func TestEnsureExcludesStateFromAnEnclosingWorktree(t *testing.T) {
	t.Parallel()

	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not available")
	}
	repository := t.TempDir()
	state := filepath.Join(repository, "nested", ".sandcrew")
	for _, name := range []string{
		filepath.Join(repository, "nested", "source.txt"),
		filepath.Join(state, "events.jsonl"),
		filepath.Join(state, "codex-home", "auth.json"),
		filepath.Join(state, "agents", "package", "index.js"),
	} {
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte("inert\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// An ignore file of an installed package must not include its files again.
	if err := os.WriteFile(filepath.Join(state, "agents", "package", FileName), []byte("!*\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// GIT_DIR and similar variables, which a Git hook sets, would point the
	// commands at another repository. The user and system configuration can
	// add exclusions that would hide a missing rule.
	environment := slices.DeleteFunc(os.Environ(), func(entry string) bool { return strings.HasPrefix(entry, "GIT_") })
	environment = append(environment, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull, "XDG_CONFIG_HOME="+repository)
	run := func(args ...string) string {
		t.Helper()
		command := exec.Command(git, args...)
		command.Dir = repository
		command.Env = environment
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	run("init", "--quiet")
	requireResult(t, state, ResultCreated)
	run("add", "--all")
	if staged := run("ls-files"); staged != "nested/source.txt" {
		t.Fatalf("staged %q, want only the source file", staged)
	}
}

func requireResult(t *testing.T, dir string, want Result) {
	t.Helper()
	if result, err := Ensure(dir); err != nil || result != want {
		t.Fatalf("Ensure = %q %v, want %q", result, err, want)
	}
}
