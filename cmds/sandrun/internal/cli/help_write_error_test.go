// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

type failingHelpWriter struct {
	output       bytes.Buffer
	writesBefore int
	failures     int
	err          error
}

func (w *failingHelpWriter) Write(p []byte) (int, error) {
	if w.writesBefore == 0 {
		w.failures++
		return 0, w.err
	}
	w.writesBefore--
	return w.output.Write(p)
}

func TestHelpAndVersionWriteErrors(t *testing.T) {
	writeErr := errors.New("stdout write rejected")
	for _, tc := range []struct {
		name         string
		args         []string
		writesBefore int
	}{
		{name: "help command", args: []string{"help"}},
		{name: "root short flag", args: []string{"-h"}},
		{name: "root long flag", args: []string{"--help"}},
		{name: "root help after a global flag", args: []string{"--no-color", "--help"}},
		{name: "org list help", args: []string{"org", "list", "--help"}},
		{name: "session exec help", args: []string{"session", "exec", "--help"}},
		{name: "version", args: []string{"version"}},
		{name: "version help", args: []string{"version", "--help"}},
		{name: "root command list", args: []string{"help"}, writesBefore: 1},
		{name: "subcommand flag list", args: []string{"org", "list", "--help"}, writesBefore: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout := &failingHelpWriter{writesBefore: tc.writesBefore, err: writeErr}
			var stderr bytes.Buffer
			code := Run(context.Background(), Env{
				Args: tc.args, Stdout: stdout, Stderr: &stderr,
				LookupEnv: func(key string) (string, bool) { return "", key == EnvNoColor },
			})
			if code != ExitError || stderr.String() != "error: "+writeErr.Error()+"\n" {
				t.Fatalf("exit = %d, stderr = %q, want exit %d and the write error", code, stderr.String(), ExitError)
			}
			if stdout.failures != 1 {
				t.Errorf("failed writes = %d, want one", stdout.failures)
			}
			if tc.writesBefore > 0 && !strings.HasPrefix(stdout.output.String(), "Usage: sandrun ") {
				t.Errorf("partial stdout = %q, want usage prefix", stdout.output.String())
			}
		})
	}
}

func TestHelpAndVersionOutput(t *testing.T) {
	f := &fixture{
		t:   t,
		env: map[string]string{EnvConfigDir: t.TempDir(), EnvNoColor: "1"},
		httpClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			t.Error("unexpected HTTP request")
			return nil, errors.New("unexpected HTTP request")
		})},
	}
	for _, tc := range []struct {
		name   string
		args   []string
		prefix string
		suffix string
	}{
		{name: "root help", args: []string{"help"}, prefix: "Usage: sandrun [global flags]", suffix: "file of a --*-file flag, never from command-line arguments.\n"},
		{name: "root short help", args: []string{"-h"}, prefix: "Usage: sandrun [global flags]", suffix: "file of a --*-file flag, never from command-line arguments.\n"},
		{name: "root long help", args: []string{"--help"}, prefix: "Usage: sandrun [global flags]", suffix: "file of a --*-file flag, never from command-line arguments.\n"},
		{name: "help with global flag", args: []string{"help", "--output", "json"}, prefix: "Usage: sandrun [global flags]", suffix: "file of a --*-file flag, never from command-line arguments.\n"},
		{name: "help long flag", args: []string{"help", "--help"}, prefix: "Usage: sandrun [global flags]", suffix: "file of a --*-file flag, never from command-line arguments.\n"},
		{name: "help with trailing global flags", args: []string{"help", "--help", "--output", "json", "--no-color"}, prefix: "Usage: sandrun [global flags]", suffix: "file of a --*-file flag, never from command-line arguments.\n"},
		{name: "help with repeated help flags", args: []string{"help", "-h", "--help"}, prefix: "Usage: sandrun [global flags]", suffix: "file of a --*-file flag, never from command-line arguments.\n"},
		{name: "help flag then empty terminator", args: []string{"help", "--help", "--"}, prefix: "Usage: sandrun [global flags]", suffix: "file of a --*-file flag, never from command-line arguments.\n"},
		{name: "help with repeated valid formats", args: []string{"--output", "json", "help", "--output", "table", "--help", "--output="}, prefix: "Usage: sandrun [global flags]", suffix: "file of a --*-file flag, never from command-line arguments.\n"},
		{name: "flag value that looks like an output flag", args: []string{"--api-url", "--output=yaml", "org", "list", "--help"}, prefix: "Usage: sandrun org list [flags]\n\nFlags:\n", suffix: "write structured debug logs to standard error\n"},
		{name: "version help with trailing global flags", args: []string{"version", "-h", "--output", "json", "--verbose"}, prefix: "Usage: sandrun version [flags]\n\nFlags:\n", suffix: "write structured debug logs to standard error\n"},
		{name: "subcommand help", args: []string{"org", "list", "--help"}, prefix: "Usage: sandrun org list [flags]\n\nFlags:\n", suffix: "write structured debug logs to standard error\n"},
		{name: "version short help", args: []string{"version", "-h"}, prefix: "Usage: sandrun version [flags]\n\nFlags:\n", suffix: "write structured debug logs to standard error\n"},
		{name: "version long help", args: []string{"version", "--help"}, prefix: "Usage: sandrun version [flags]\n\nFlags:\n", suffix: "write structured debug logs to standard error\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := f.run("", tc.args...)
			if r.code != ExitOK || r.stderr != "" {
				t.Fatalf("exit = %d, stderr = %q, want exit %d and empty stderr", r.code, r.stderr, ExitOK)
			}
			if !strings.HasPrefix(r.stdout, tc.prefix) || !strings.HasSuffix(r.stdout, tc.suffix) {
				t.Errorf("stdout = %q, want prefix %q and suffix %q", r.stdout, tc.prefix, tc.suffix)
			}
		})
	}

	checkVersion := func(t *testing.T, want string) {
		t.Helper()
		for _, args := range [][]string{
			{"version"},
			{"version", "--"},
			{"--output", "json", "version"},
			{"version", "--output", "json"},
		} {
			r := f.run("", args...)
			if r.code != ExitOK || r.stdout != want || r.stderr != "" {
				t.Errorf("sandrun %v: exit = %d, stdout = %q, stderr = %q, want exit %d, stdout %q, and empty stderr", args, r.code, r.stdout, r.stderr, ExitOK, want)
			}
		}
	}
	t.Run("default version", func(t *testing.T) {
		checkVersion(t, "dev\n")
	})
	t.Run("injected version", func(t *testing.T) {
		previousVersion := Version
		t.Cleanup(func() { Version = previousVersion })
		Version = "0.1.0"
		checkVersion(t, "0.1.0\n")
	})

	const formatError = `unknown output format "yaml" (want text or json)`
	const operandError = "usage: sandrun version [flags]"
	for _, tc := range []struct {
		name    string
		args    []string
		message string
	}{
		{name: "help unknown flag", args: []string{"help", "--bogus"}, message: "help: flag provided but not defined: -bogus"},
		{name: "help missing flag value", args: []string{"help", "--output"}, message: "help: flag needs an argument: -output"},
		{name: "help invalid format", args: []string{"help", "--output", "yaml"}, message: formatError},
		{name: "help extra operand", args: []string{"help", "extra"}, message: "usage: sandrun help [flags]"},
		{name: "help flag after terminator", args: []string{"help", "--", "--help"}, message: "usage: sandrun help [flags]"},
		{name: "help flag after root terminator", args: []string{"--", "help", "--help"}, message: "usage: sandrun help [flags]"},
		{name: "version invalid format before command", args: []string{"--output", "yaml", "version"}, message: formatError},
		{name: "version invalid format after command", args: []string{"version", "--output", "yaml"}, message: formatError},
		{name: "version extra operand", args: []string{"version", "extra"}, message: operandError},
		{name: "version unknown flag", args: []string{"version", "--unknown"}, message: "version: flag provided but not defined: -unknown"},
		{name: "version missing flag value", args: []string{"version", "--output"}, message: "version: flag needs an argument: -output"},
		{name: "help invalid format before help flag", args: []string{"help", "--output=yaml", "-h"}, message: formatError},
		{name: "help invalid format before long help flag", args: []string{"help", "--output", "yaml", "--help"}, message: formatError},
		{name: "help extra operand before help flag", args: []string{"help", "extra", "-h"}, message: "usage: sandrun help [flags]"},
		{name: "version invalid format before help flag", args: []string{"version", "--output=yaml", "--help"}, message: formatError},
		{name: "version invalid format before short help flag", args: []string{"version", "--output", "yaml", "-h"}, message: formatError},
		{name: "version extra operand before help flag", args: []string{"version", "extra", "--help"}, message: operandError},
		{name: "version help after terminator", args: []string{"version", "--", "--help"}, message: operandError},
		{name: "help extra operand after help flag", args: []string{"help", "--help", "extra"}, message: "usage: sandrun help [flags]"},
		{name: "help extra operand after short help flag", args: []string{"help", "-h", "extra"}, message: "usage: sandrun help [flags]"},
		{name: "help operand after help flag and terminator", args: []string{"help", "--help", "--", "extra"}, message: "usage: sandrun help [flags]"},
		{name: "help unknown flag after help flag", args: []string{"help", "-h", "--bogus"}, message: "help: flag provided but not defined: -bogus"},
		{name: "help missing flag value after help flag", args: []string{"help", "--help", "--output"}, message: "help: flag needs an argument: -output"},
		{name: "help invalid format after help flag", args: []string{"help", "--help", "--output", "yaml"}, message: formatError},
		{name: "version extra operand after help flag", args: []string{"version", "--help", "extra"}, message: operandError},
		{name: "version extra operand after short help flag", args: []string{"version", "-h", "extra"}, message: operandError},
		{name: "version operand after help flag and terminator", args: []string{"version", "--help", "--", "extra"}, message: operandError},
		{name: "version unknown flag after help flag", args: []string{"version", "-h", "--bogus"}, message: "version: flag provided but not defined: -bogus"},
		{name: "version missing flag value after help flag", args: []string{"version", "-h", "--output"}, message: "version: flag needs an argument: -output"},
		{name: "version invalid format after help flag", args: []string{"version", "--help", "--output=yaml"}, message: formatError},
		{name: "root-level invalid format with help flag after command", args: []string{"--output", "yaml", "help", "--help"}, message: formatError},
		{name: "help invalid format hidden before help flag", args: []string{"help", "--output", "yaml", "--help", "--output", "json"}, message: formatError},
		{name: "help invalid format hidden after help flag", args: []string{"help", "--help", "--output=yaml", "--output=json"}, message: formatError},
		{name: "help invalid format hidden without help flag", args: []string{"help", "--output", "yaml", "--output", "text"}, message: formatError},
		{name: "version invalid format hidden before help flag", args: []string{"version", "--output", "yaml", "--output", "text", "-h"}, message: formatError},
		{name: "version invalid format hidden without help flag", args: []string{"version", "--output=yaml", "--output=json"}, message: formatError},
		{name: "root invalid format overridden by command", args: []string{"--output", "yaml", "version", "--output", "json"}, message: formatError},
		{name: "root invalid format overridden at root", args: []string{"--output", "yaml", "--output", "json", "help"}, message: formatError},
		{name: "first invalid format is reported", args: []string{"version", "--output", "yaml", "--output", "xml"}, message: formatError},
		{name: "invalid format before root help alias", args: []string{"--output", "yaml", "--help"}, message: formatError},
		{name: "hidden invalid format before root help alias", args: []string{"--output", "yaml", "--output", "json", "-h"}, message: formatError},
		{name: "hidden invalid format before subcommand help alias", args: []string{"org", "list", "--output", "yaml", "--output", "json", "--help"}, message: formatError},
		{name: "help short flag with malformed value", args: []string{"help", "-h=bogus"}, message: `help: help flag takes no value, got "bogus"`},
		{name: "help long flag with malformed value", args: []string{"help", "--help=bogus"}, message: `help: help flag takes no value, got "bogus"`},
		{name: "help single-dash long flag with malformed value", args: []string{"help", "-help=bogus"}, message: `help: help flag takes no value, got "bogus"`},
		{name: "help flag with empty value", args: []string{"help", "--help="}, message: `help: help flag takes no value, got ""`},
		{name: "help flag with boolean value", args: []string{"help", "-h=true"}, message: `help: help flag takes no value, got "true"`},
		{name: "help flag with false value", args: []string{"help", "--help=false"}, message: `help: help flag takes no value, got "false"`},
		{name: "help flag with escaped value", args: []string{"help", "--help=a\nb"}, message: `help: help flag takes no value, got "a\nb"`},
		{name: "help flag with value after valid help flag", args: []string{"help", "--help", "-h=x"}, message: `help: help flag takes no value, got "x"`},
		{name: "version short flag with malformed value", args: []string{"version", "-h=x"}, message: `version: help flag takes no value, got "x"`},
		{name: "version long flag with malformed value", args: []string{"version", "--help=garbage"}, message: `version: help flag takes no value, got "garbage"`},
		{name: "version flag with boolean value", args: []string{"version", "--help=true"}, message: `version: help flag takes no value, got "true"`},
		{name: "version flag with value after global flag", args: []string{"version", "--output", "json", "-h=x"}, message: `version: help flag takes no value, got "x"`},
		{name: "root global flag before help flag with value", args: []string{"--no-color", "help", "--help=x"}, message: `help: help flag takes no value, got "x"`},
		{name: "hidden invalid format on a command", args: []string{"org", "list", "--output", "yaml", "--output", "json"}, message: formatError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantStderr := "error: " + tc.message + "\nRun 'sandrun help' for usage.\n"
			r := f.run("", tc.args...)
			if r.code != ExitUsage || r.stdout != "" || r.stderr != wantStderr {
				t.Errorf("exit = %d, stdout = %q, stderr = %q, want exit %d, empty stdout, and stderr %q", r.code, r.stdout, r.stderr, ExitUsage, wantStderr)
			}
		})
	}
}

func TestNoArgumentsPrintsUsageToStderr(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), Env{Stdout: &stdout, Stderr: &stderr})
	if code != ExitUsage || stdout.Len() != 0 || !strings.HasPrefix(stderr.String(), "Usage: sandrun [global flags]") {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q, want exit %d and usage on stderr", code, stdout.String(), stderr.String(), ExitUsage)
	}
}
