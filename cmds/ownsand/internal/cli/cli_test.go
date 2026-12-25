// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/cmds/internal/credstore"
	ownsand "github.com/delinoio/mono/go/ownsand"
	"github.com/delinoio/mono/internal/logto"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

type result struct {
	code   int
	stdout string
	stderr string
}

type runner struct {
	t     *testing.T
	f     *fakeServer
	env   map[string]string
	stdin string
}

func newRunner(t *testing.T) *runner {
	f := newFakeServer(t)
	return &runner{t: t, f: f, env: map[string]string{
		EnvAPIURL:               f.srv.URL,
		ownsand.EnvAPIKey:       "osk_testkey",
		ownsand.EnvOrganization: f.org,
		EnvTransport:            "relay",
		EnvConfigDir:            filepath.Join(t.TempDir(), "config"),
	}}
}

func (r *runner) run(args ...string) result {
	r.t.Helper()
	var out, errb bytes.Buffer
	code := r.runWriters(&out, &errb, args...)
	return result{code: code, stdout: out.String(), stderr: errb.String()}
}

// runWriters runs one invocation on the given standard output and error and
// returns the exit status.
func (r *runner) runWriters(stdout, stderr io.Writer, args ...string) int {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return Run(ctx, Env{
		Args:   args,
		Stdin:  strings.NewReader(r.stdin),
		Stdout: stdout,
		Stderr: stderr,
		LookupEnv: func(k string) (string, bool) {
			v, ok := r.env[k]
			return v, ok
		},
		LoginPollInterval: 10 * time.Millisecond,
	})
}

func TestUsageErrors(t *testing.T) {
	r := newRunner(t)
	for _, args := range [][]string{
		{},
		{"nope"},
		{"sandbox"},
		{"sandbox", "nope"},
		{"sandbox", "create", "--image", "linux", "--vcpu", "1", "--memory", "512", "--disk", "5"},                                                         // no TTL
		{"sandbox", "create", "--image", "linux", "--idle-ttl", "10m", "--max-ttl", "1h"},                                                                  // no resources
		{"sandbox", "create", "--image", "linux", "--snapshot", "x", "--idle-ttl", "1m", "--max-ttl", "1h", "--vcpu", "1", "--memory", "1", "--disk", "1"}, // two sources
		{"sandbox", "create", "--image", "linux", "--idle-ttl", "2h", "--max-ttl", "1h", "--vcpu", "1", "--memory", "1", "--disk", "1"},                    // idle above max
		{"sandbox", "create", "--image", "linux", "--idle-ttl", "169h", "--vcpu", "1", "--memory", "1", "--disk", "1"},                                     // idle above 7 days without max
		{"sandbox", "create", "--image", "linux", "--idle-ttl", "1h", "--max-ttl", "", "--vcpu", "1", "--memory", "1", "--disk", "1"},                      // empty max
		{"sandbox", "create", "--image", "linux", "--idle-ttl", "1h", "--max-ttl", "0s", "--vcpu", "1", "--memory", "1", "--disk", "1"},                    // zero max
		{"sandbox", "exec", "not-an-id", "--", "ls"},
		{"sandbox", "exec", r.f.sb},
		{"member", "accept", "osi_secret_as_argument"},
		{"device", "set-limits", r.f.dev, "--vcpu", "1"},
		{"--format", "yaml", "org", "list"},
		{"--format=", "org", "list"},
		{"org", "list", "--format", ""},
		{"file", "write", r.f.sb, "/tmp/x", "--mode", "0"},
		{"file", "write", r.f.sb, "/tmp/x", "--mode", "0000"},
		{"file", "write", r.f.sb, "/tmp/x", "--mode", "00"},
	} {
		res := r.run(args...)
		if res.code != ExitUsage {
			t.Errorf("%v: exit %d, want %d (stderr %q)", args, res.code, ExitUsage, res.stderr)
		}
	}
	for _, c := range r.f.callNames() {
		if c == "CreateSandbox" || c == "AcceptInvitation" || c == "ReplaceDeviceLimits" {
			t.Fatalf("%s sent for an invalid command", c)
		}
	}
	r.f.mu.Lock()
	writes := r.f.writes
	r.f.mu.Unlock()
	if writes != 0 {
		t.Fatalf("%d WriteFile requests sent for an invalid --mode", writes)
	}
}

func TestUsageErrorsRespectParsedColor(t *testing.T) {
	const (
		unknownFlag = "org list: flag provided but not defined: -unknown"
		badFormat   = `unknown format "yaml" (want text or json)`
		badBoolean  = `org list: invalid boolean value "invalid" for -no-color: parse error`
		badSandbox  = "sandbox-id: invalid sandbox-id: must be a canonical UUID v7"
	)
	empty, nonempty := "", "1"
	for _, tc := range []struct {
		name    string
		args    []string
		noColor *string
		message string
		color   bool
	}{
		{"flag error after opt-out", []string{"org", "list", "--no-color", "--unknown"}, nil, unknownFlag, false},
		{"format error after opt-out", []string{"org", "list", "--no-color", "--format", "yaml"}, &empty, badFormat, false},
		{"root opt-out", []string{"--no-color", "org", "list", "--unknown"}, nil, unknownFlag, false},
		{"nonempty environment", []string{"org", "list", "--no-color=false", "--unknown"}, &nonempty, unknownFlag, false},
		{"unset environment", []string{"org", "list", "--unknown"}, nil, unknownFlag, true},
		{"empty environment", []string{"org", "list", "--unknown"}, &empty, unknownFlag, true},
		{"stop at first flag error", []string{"org", "list", "--unknown", "--no-color"}, nil, unknownFlag, true},
		{"flag error before format validation", []string{"org", "list", "--no-color", "--format", "yaml", "--unknown"}, nil, unknownFlag, false},
		{"subcommand overrides root", []string{"--no-color", "org", "list", "--no-color=false", "--unknown"}, nil, unknownFlag, true},
		{"invalid value keeps prior opt-out", []string{"org", "list", "--no-color", "--no-color=invalid"}, nil, badBoolean, false},
		{"option terminator", []string{"org", "list", "--", "--no-color"}, nil, "usage: ownsand org list [flags]", true},
		{"guest argument", []string{"sandbox", "exec", "not-an-id", "echo", "--no-color"}, nil, badSandbox, true},
		{"root parse error", []string{"--unknown"}, nil, "ownsand: flag provided but not defined: -unknown", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRunner(t)
			if tc.noColor != nil {
				r.env[EnvNoColor] = *tc.noColor
			}
			prefix := "error:"
			if tc.color {
				prefix = "\x1b[31merror:\x1b[0m"
			}
			wantStderr := prefix + " " + tc.message + "\nRun 'ownsand help' for usage.\n"
			res := r.run(tc.args...)
			if res.code != ExitUsage || res.stdout != "" || res.stderr != wantStderr {
				t.Errorf("exit %d, stdout %q, stderr %q; want exit %d, empty stdout, stderr %q",
					res.code, res.stdout, res.stderr, ExitUsage, wantStderr)
			}
			if calls := r.f.callNames(); len(calls) != 0 {
				t.Errorf("sent RPCs for a usage error: %v", calls)
			}
		})
	}
}

// TestFileWriteMode checks that file write rejects a zero mode before any RPC
// and names --mode in the error. It also checks that the relay receives the
// default and explicit modes.
func TestFileWriteMode(t *testing.T) {
	for _, mode := range []string{"0", "0000", "00"} {
		r := newRunner(t)
		r.stdin = "x"
		res := r.run("file", "write", r.f.sb, "/tmp/x", "--mode", mode)
		if res.code != ExitUsage || !strings.Contains(res.stderr, "--mode") {
			t.Errorf("--mode %s: %+v", mode, res)
		}
		if calls := r.f.callNames(); len(calls) != 0 {
			t.Errorf("--mode %s sent RPCs: %v", mode, calls)
		}
	}
	for _, c := range []struct {
		args []string
		want uint32
	}{
		{nil, 0o644},
		{[]string{"--mode", "0600"}, 0o600},
		{[]string{"--mode", "07777"}, 0o7777},
	} {
		r := newRunner(t)
		r.stdin = "x"
		res := r.run(append([]string{"file", "write", r.f.sb, "/tmp/x"}, c.args...)...)
		if res.code != ExitOK {
			t.Errorf("%v: %+v", c.args, res)
			continue
		}
		r.f.mu.Lock()
		modes := append([]uint32(nil), r.f.writeModes...)
		r.f.mu.Unlock()
		if len(modes) != 1 || modes[0] != c.want {
			t.Errorf("%v: finish modes %v, want [%#o]", c.args, modes, c.want)
		}
	}
}

func TestFileWriteConfirmation(t *testing.T) {
	const path = "/tmp/upload"
	const contents = "uploaded bytes"
	for _, tc := range []struct {
		name       string
		format     string
		failStderr bool
		shortWrite bool
		wantCode   int
	}{
		{name: "failed text confirmation", format: "text", failStderr: true, wantCode: ExitError},
		{name: "short text confirmation", format: "text", shortWrite: true, wantCode: ExitError},
		{name: "text confirmation", format: "text", wantCode: ExitOK},
		{name: "JSON result", format: "json", failStderr: true, wantCode: ExitOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRunner(t)
			r.stdin = contents
			var stdout, stderr bytes.Buffer
			var errWriter io.Writer = &stderr
			if tc.failStderr {
				errWriter = &failingWriter{err: errDiskFull}
			}
			if tc.shortWrite {
				// A writer that breaks the io.Writer contract: fewer bytes, nil error.
				errWriter = outputWriterFunc(func(p []byte) (int, error) { return len(p) - 1, nil })
			}

			code := r.runWriters(&stdout, errWriter, "file", "write", r.f.sb, path, "--format", tc.format)
			if code != tc.wantCode {
				t.Errorf("exit %d, want %d", code, tc.wantCode)
			}
			r.f.mu.Lock()
			writes, stored := r.f.writes, string(r.f.files[path])
			r.f.mu.Unlock()
			if writes != 1 || stored != contents {
				t.Errorf("relay received %d writes and stored %q, want one write with %q", writes, stored, contents)
			}

			var wantStdout, wantStderr string
			switch tc.name {
			case "text confirmation":
				wantStderr = fmt.Sprintf("Wrote %d bytes.\n", len(contents))
			case "JSON result":
				wantStdout = fmt.Sprintf("{\"sandbox_id\":%q,\"size_bytes\":%d}\n", r.f.sb, len(contents))
			}
			if stdout.String() != wantStdout || stderr.String() != wantStderr {
				t.Errorf("stdout %q, stderr %q, want stdout %q, stderr %q", stdout.String(), stderr.String(), wantStdout, wantStderr)
			}
		})
	}
}

// TestRootHelpPrintsUsage checks that every form of the root help prints the
// full command usage on standard output and exits with 0, also when the
// help flag comes before the command (the root flag set reads it there).
func TestRootHelpPrintsUsage(t *testing.T) {
	r := newRunner(t)
	for _, args := range [][]string{
		{"help"}, {"-h"}, {"--help"}, {"--no-color", "--help"}, {"--", "help"},
		{"--format", "json", "help"}, {"help", "--format=json", "--org", "example", "--no-color"},
		{"help", "--help", "--format=text"}, {"help", "--", "--bogus"}, {"--", "help", "--bogus"},
	} {
		res := r.run(args...)
		if res.code != ExitOK {
			t.Errorf("%v: exit %d, want %d (stderr %q)", args, res.code, ExitOK, res.stderr)
		}
		if !strings.HasPrefix(res.stdout, "Usage: ownsand [global flags] <command>") || !strings.Contains(res.stdout, "sandbox ") {
			t.Errorf("%v: stdout %q, want the full usage", args, res.stdout)
		}
		if strings.Contains(res.stdout, "ownsand ownsand") {
			t.Errorf("%v: stdout repeats the program name: %q", args, res.stdout)
		}
	}
	for _, arg := range []string{"-h", "--help"} {
		res := r.run("--", arg)
		if res.code != ExitUsage || res.stdout != "" || !strings.Contains(res.stderr, "unknown command") {
			t.Errorf("-- %s: %+v, want an unknown command error", arg, res)
		}
	}
	// A subcommand help still lists the subcommand flags.
	if res := r.run("sandbox", "create", "--help"); res.code != ExitOK || !strings.HasPrefix(res.stdout, "Usage: ownsand sandbox create [flags]") {
		t.Errorf("sandbox create --help = (%d, %q)", res.code, res.stdout)
	} else if want := "Windows sources (--image windows, or a Windows-backed --snapshot or --template) require an explicit --network none"; !strings.Contains(res.stdout, want) {
		t.Errorf("sandbox create --help lacks the Windows network rule %q: %q", want, res.stdout)
	}
}

func TestHelpRejectsInvalidFlags(t *testing.T) {
	r := newRunner(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"help", "--bogus"}, "flag provided but not defined: -bogus"},
		{[]string{"help", "--format", "yaml"}, `unknown format "yaml"`},
		{[]string{"--format", "yaml", "help"}, `unknown format "yaml"`},
		{[]string{"help", "--help", "--bogus"}, "flag provided but not defined: -bogus"},
		{[]string{"help", "--format=yaml", "-h"}, `unknown format "yaml"`},
		{[]string{"--format=yaml", "--format=text", "help"}, `unknown format "yaml"`},
		{[]string{"help", "--format=yaml", "--format=text"}, `unknown format "yaml"`},
		// An explicitly empty format is unsupported, not the text default.
		{[]string{"help", "--format="}, `unknown format ""`},
		{[]string{"help", "--format", ""}, `unknown format ""`},
		{[]string{"--format=", "help"}, `unknown format ""`},
	} {
		res := r.run(tc.args...)
		if res.code != ExitUsage || res.stdout != "" || !strings.Contains(res.stderr, tc.want) {
			t.Errorf("%v: %+v, want exit %d, empty stdout, and diagnostic containing %q", tc.args, res, ExitUsage, tc.want)
		}
	}
}

// TestImplicitHelpValidatesLaterArguments checks that an unknown flag or an
// invalid format after -h or --help is a usage error, as it is after the
// explicit help command, and that the help alias stays valid before them.
func TestImplicitHelpValidatesLaterArguments(t *testing.T) {
	r := newRunner(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--help", "--bogus"}, "flag provided but not defined: -bogus"},
		{[]string{"-h", "--bogus"}, "flag provided but not defined: -bogus"},
		{[]string{"org", "list", "--help", "--bogus"}, "flag provided but not defined: -bogus"},
		{[]string{"org", "list", "-h", "--bogus"}, "flag provided but not defined: -bogus"},
		{[]string{"--help", "--format", "yaml"}, `unknown format "yaml"`},
		{[]string{"org", "list", "--help", "--format=yaml"}, `unknown format "yaml"`},
		// An explicitly empty format is unsupported, also at the help
		// boundary, and a later valid value does not hide it.
		{[]string{"--help", "--format="}, `unknown format ""`},
		{[]string{"--format=", "--help"}, `unknown format ""`},
		{[]string{"--help", "--format", ""}, `unknown format ""`},
		{[]string{"-h", "--format="}, `unknown format ""`},
		{[]string{"--help", "--format=", "--format=json"}, `unknown format ""`},
		{[]string{"org", "list", "--help", "--format="}, `unknown format ""`},
		{[]string{"org", "list", "--format=", "-h"}, `unknown format ""`},
		{[]string{"--help", "org", "list", "--format="}, `unknown format ""`},
		{[]string{"--help", "org", "list", "--format=json", "--format="}, `unknown format ""`},
		{[]string{"--help", "org", "--format", ""}, `unknown format ""`},
		// A later valid value does not hide an earlier unsupported one, and
		// the first unsupported value is the one reported.
		{[]string{"--help", "--format=yaml", "--format=text"}, `unknown format "yaml"`},
		{[]string{"--format", "yaml", "--help", "--format", "json"}, `unknown format "yaml"`},
		{[]string{"--help", "--format=yaml", "--format=xml"}, `unknown format "yaml"`},
		{[]string{"org", "list", "--help", "--format=yaml", "--format=text"}, `unknown format "yaml"`},
		{[]string{"org", "list", "--format=yaml", "-h", "--format=json"}, `unknown format "yaml"`},
		{[]string{"--help", "org", "--format=yaml", "--format=text"}, `unknown format "yaml"`},
		{[]string{"--help", "org", "list", "--format", "yaml", "--format", "text"}, `unknown format "yaml"`},
		{[]string{"--help", "sandbox", "exec", "--format=yaml", "--format=text", "id", "ls"}, `unknown format "yaml"`},
		// The value of a subcommand flag is not the first unsupported format.
		{[]string{"--help", "org", "create", "--name", "--format=xml", "--format=yaml"}, `unknown format "yaml"`},
		{[]string{"--format=yaml", "--help"}, `unknown format "yaml"`},
		{[]string{"--format=yaml", "-h"}, `unknown format "yaml"`},
		{[]string{"org", "list", "--format=yaml", "--help"}, `unknown format "yaml"`},
		{[]string{"org", "list", "--format=yaml", "-h"}, `unknown format "yaml"`},
		{[]string{"org", "list", "--bogus", "--help"}, "flag provided but not defined: -bogus"},
		{[]string{"org", "list", "--help", "-h", "--bogus"}, "flag provided but not defined: -bogus"},
		{[]string{"sandbox", "exec", "--help", "--bogus", "id", "--", "ls"}, "flag provided but not defined: -bogus"},
		// The alias at the root stops the parse at the group; the global
		// flags after the group still validate.
		{[]string{"--help", "org", "--format", "yaml"}, `unknown format "yaml"`},
		{[]string{"-h", "org", "--format=yaml"}, `unknown format "yaml"`},
		{[]string{"-h", "org", "--format", "yaml"}, `unknown format "yaml"`},
		{[]string{"--help", "org", "list", "--format", "yaml"}, `unknown format "yaml"`},
		{[]string{"--help", "sandbox", "exec", "--format=yaml", "id", "ls"}, `unknown format "yaml"`},
		{[]string{"--help", "org", "--format"}, "flag needs an argument: -format"},
		{[]string{"--help", "org", "--no-color=maybe"}, "invalid value"},
		// The flags of the command that follows the group validate too.
		{[]string{"--help", "org", "list", "--bogus"}, "flag provided but not defined: -bogus"},
		{[]string{"-h", "org", "list", "--bogus"}, "flag provided but not defined: -bogus"},
		{[]string{"--help", "org", "list", "--page-size", "many"}, "invalid value"},
		{[]string{"--help", "org", "list", "--page-size"}, "flag needs an argument: -page-size"},
		{[]string{"--help", "sandbox", "create", "--vcpu", "many"}, "invalid value"},
		{[]string{"--help", "sandbox", "create", "--wait=maybe"}, "invalid boolean value"},
		{[]string{"--help", "sandbox", "exec", "--bogus", "id", "ls"}, "flag provided but not defined: -bogus"},
		{[]string{"--help", "sandbox", "exec", "--timeout"}, "flag needs an argument: -timeout"},
		{[]string{"--help", "org", "list", "--help", "--bogus"}, "flag provided but not defined: -bogus"},
		{[]string{"--org", "example", "--help", "device", "get", "--bogus", "id"}, "flag provided but not defined: -bogus"},
	} {
		res := r.run(tc.args...)
		if res.code != ExitUsage || res.stdout != "" || !strings.Contains(res.stderr, tc.want) {
			t.Errorf("%v: %+v, want exit %d, empty stdout, and diagnostic containing %q", tc.args, res, ExitUsage, tc.want)
		}
	}
}

// TestImplicitHelpControls pins the valid help forms and the arguments that
// stay outside the help alias.
func TestImplicitHelpControls(t *testing.T) {
	r := newRunner(t)
	for _, args := range [][]string{
		{"--help", "--no-color"},
		{"--org", "example", "-h", "--format=json"},
		{"org", "list", "--help", "--format", "json"},
		{"--format=json", "--help"},
		{"--format=text", "--help"},
		{"org", "list", "--help", "--format=text"},
		{"--help", "--format=json", "--format=text"},
		{"org", "list", "--help", "--format=text", "--format=json"},
		// A subcommand flag value that looks like a format flag is not one.
		{"--help", "org", "create", "--name", "--format=yaml"},
		{"--help", "org", "create", "--name", "--format=yaml", "--format=text"},
		{"--help", "org", "create", "--name", "--format", "--format=text"},
		{"org", "list", "--format=json", "-h"},
		{"org", "list", "--help", "--", "--bogus"},
		{"sandbox", "exec", "--help", "id", "--", "ls", "--bogus"},
		{"sandbox", "exec", "--help", "id", "ls", "--bogus"},
		{"--help", "org", "list"},
		{"--help", "org", "--format", "json"},
		{"-h", "org", "--bogus"},
		{"--help", "org", "--", "--format", "yaml"},
		{"--help", "org", "list", "--", "--format=yaml"},
		{"--help", "org", "list", "--", "--bogus"},
		{"--help", "org", "--", "list", "--bogus"},
		{"--help", "org", "list", "--format", "json", "--page-size", "5"},
		{"--help", "org", "list", "--page-size=5", "extra"},
		{"-h", "sandbox", "create", "--vcpu", "2", "--label", "a=b"},
		{"--help", "sandbox", "exec", "--env", "A=B", "id", "ls", "--bogus"},
		{"--help", "sandbox", "exec", "--timeout", "1m", "id", "--", "ls", "--bogus"},
		{"--help", "org", "nosuch", "--bogus"},
		{"--help", "sandbox", "exec", "id", "ls", "--bogus"},
		{"--help", "sandbox", "exec", "id", "--", "ls", "--format", "yaml"},
		{"--help", "sandbox", "exec", "id", "ls", "--format", "yaml"},
		{"-h", "sandbox", "exec", "id", "ls", "--format=yaml"},
	} {
		res := r.run(args...)
		if res.code != ExitOK || !strings.HasPrefix(res.stdout, "Usage: ownsand") || res.stderr != "" {
			t.Errorf("%v: %+v, want help on stdout and exit 0", args, res)
		}
	}
	// "--" ends the flag parsing, so a later help token is not an alias.
	for _, args := range [][]string{
		{"org", "list", "--", "--help"},
		{"--", "org", "list", "--help"},
	} {
		res := r.run(args...)
		if strings.HasPrefix(res.stdout, "Usage: ownsand") {
			t.Errorf("%v: printed help after the terminator: %+v", args, res)
		}
	}
}

// TestImplicitHelpValidatesEveryCommandWithoutRunning checks that every
// command of the table validates its flags after a root help alias: an unknown
// flag is a usage error with empty stdout, a valid flag keeps the help, and
// neither sends a request.
func TestImplicitHelpValidatesEveryCommandWithoutRunning(t *testing.T) {
	r := newRunner(t)
	for group, subs := range commandTable {
		for sub := range subs {
			res := r.run("--help", group, sub, "--bogus")
			if res.code != ExitUsage || res.stdout != "" || !strings.Contains(res.stderr, "flag provided but not defined: -bogus") {
				t.Errorf("--help %s %s --bogus: %+v, want exit %d, empty stdout and an unknown flag diagnostic", group, sub, res, ExitUsage)
			}
			res = r.run("-h", group, sub, "--format", "json", "--no-color")
			if res.code != ExitOK || !strings.HasPrefix(res.stdout, "Usage: ownsand") || res.stderr != "" {
				t.Errorf("-h %s %s --format json: %+v, want the root usage and exit 0", group, sub, res)
			}
		}
	}
	if calls := r.f.callNames(); len(calls) != 0 {
		t.Fatalf("the validation sent requests: %v", calls)
	}
}

// TestSubcommandHelpShowsOperands checks that the usage line of a
// subcommand help lists the operands that the command accepts, and that a
// command without operands keeps the plain flag synopsis.
func TestSubcommandHelpShowsOperands(t *testing.T) {
	r := newRunner(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"device", "get", "--help"}, "Usage: ownsand device get [flags] <device-id>\n"},
		{[]string{"device", "get", "-h"}, "Usage: ownsand device get [flags] <device-id>\n"},
		{[]string{"sandbox", "get", "--help"}, "Usage: ownsand sandbox get [flags] <sandbox-id>\n"},
		{[]string{"sandbox", "exec", "--help"}, "Usage: ownsand sandbox exec [flags] <sandbox-id> [--] <command> [arguments]\n"},
		{[]string{"file", "read", "--help"}, "Usage: ownsand file read [flags] <sandbox-id> <guest-path>\n"},
		{[]string{"file", "write", "--help"}, "Usage: ownsand file write [flags] <sandbox-id> <guest-path>\n"},
		{[]string{"member", "set-role", "--help"}, "Usage: ownsand member set-role [flags] <user-id>\n"},
		{[]string{"org", "list", "--help"}, "Usage: ownsand org list [flags]\n"},
		{[]string{"sandbox", "create", "--help"}, "Usage: ownsand sandbox create [flags]\n"},
	} {
		res := r.run(tc.args...)
		if res.code != ExitOK || res.stderr != "" || !strings.HasPrefix(res.stdout, tc.want+"\nFlags:\n") {
			t.Errorf("%v: %+v, want exit 0 and stdout starting with %q", tc.args, res, tc.want)
		}
	}
}

func TestMissingOrganizationFailsBeforeRequest(t *testing.T) {
	r := newRunner(t)
	delete(r.env, ownsand.EnvOrganization)
	res := r.run("sandbox", "list")
	if res.code != ExitUsage || !strings.Contains(res.stderr, "organization") {
		t.Fatalf("%+v", res)
	}
	if len(r.f.callNames()) != 0 {
		t.Fatal("a request was sent")
	}
	// Organization-less commands ignore the missing organization.
	if res := r.run("org", "list"); res.code != 0 {
		t.Fatalf("org list: %+v", res)
	}
}

func TestExecExitStatus(t *testing.T) {
	r := newRunner(t)
	cases := []struct {
		cmd  string
		code int
		msg  string
	}{
		{"echo", 0, ""},
		{"exit3", 3, ""},
		{"exit300", 255, ""},
		{"sig9", 137, ""},
		{"timeout", 124, "timeout"},
		{"fail", 127, "could not start"},
		{"ended", 125, "max-ttl-expired"},
		{"trunc", 255, "stdout bytes 2 to 5"},
		{"denied", 255, "data path"},
	}
	for _, c := range cases {
		res := r.run("sandbox", "exec", r.f.sb, "--", c.cmd, "hello", "world")
		if res.code != c.code || !strings.Contains(res.stderr, c.msg) {
			t.Errorf("%s: exit %d stderr %q, want %d and %q", c.cmd, res.code, res.stderr, c.code, c.msg)
		}
	}
	res := r.run("sandbox", "exec", r.f.sb, "--", "echo", "hello", "world")
	if res.stdout != "hello world\n" || !strings.Contains(res.stderr, "err\xff\n") {
		t.Fatalf("streams: %+v", res)
	}
}

func TestExecDiagnosticsEscapeTextAndPreserveJSON(t *testing.T) {
	r := newRunner(t)
	for _, tc := range []struct {
		command, event, diagnostic, escaped string
		textStatus, jsonStatus              int
	}{
		{"fail-control", "failed", execFailureDiagnostic, "program missing\\nline two\\t日本語", ExitCommandNotStart, ExitOK},
		{"denied-control", "data_path_error", "permission_denied: " + execDeniedDiagnostic, "data path: permission_denied: request denied\\r\\nline two", ExitDataPath, ExitDataPath},
	} {
		t.Run(tc.command, func(t *testing.T) {
			res := r.run("--no-color", "sandbox", "exec", r.f.sb, "--", tc.command)
			if res.code != tc.textStatus || res.stdout != "" || strings.Count(res.stderr, "\n") != 1 || !strings.Contains(res.stderr, tc.escaped) {
				t.Fatalf("text result: %+v", res)
			}
			assertNoControlBytes(t, res.stderr)

			res = r.run("--format", "json", "sandbox", "exec", r.f.sb, "--", tc.command)
			if res.code != tc.jsonStatus || res.stderr != "" {
				t.Fatalf("JSON result: %+v", res)
			}
			lines := strings.Split(strings.TrimSpace(res.stdout), "\n")
			var event struct {
				Event   string
				Message string
			}
			if err := json.Unmarshal([]byte(lines[len(lines)-1]), &event); err != nil {
				t.Fatal(err)
			}
			if event.Event != tc.event || event.Message != tc.diagnostic {
				t.Fatalf("JSON event = %+v, want %s with message %q", event, tc.event, tc.diagnostic)
			}
		})
	}
}

func TestSecretFilePathErrorIsEscaped(t *testing.T) {
	r := newRunner(t)
	path := filepath.Join(t.TempDir(), "missing\nfile")
	res := r.run("member", "accept", "--no-color", "--secret-file", path)
	if res.code != ExitError || strings.Count(res.stderr, "\n") != 1 || !strings.Contains(res.stderr, "missing\\nfile") {
		t.Fatalf("missing secret file: %+v", res)
	}
	assertNoControlBytes(t, res.stderr)
}

func TestExecJSONEvents(t *testing.T) {
	r := newRunner(t)
	res := r.run("--format", "json", "sandbox", "exec", r.f.sb, "--", "exit3")
	if res.code != 0 {
		t.Fatalf("exit %d", res.code)
	}
	lines := strings.Split(strings.TrimSpace(res.stdout), "\n")
	var last map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil {
		t.Fatal(err)
	}
	if lines[0] == "" || !strings.Contains(lines[0], `"event":"started"`) || last["event"] != "exited" || last["exit_code"] != float64(3) || last["timed_out"] != false {
		t.Fatalf("events %q", res.stdout)
	}
	if _, ok := last["signal"]; ok {
		t.Fatal("exited carries both exit_code and signal")
	}
	res = r.run("--format", "json", "sandbox", "exec", r.f.sb, "--", "echo", "hi")
	if !strings.Contains(res.stdout, `"data":"err�\n"`) {
		t.Fatalf("invalid UTF-8 not replaced: %s", res.stdout)
	}
	res = r.run("--format", "json", "sandbox", "exec", "--binary", r.f.sb, "--", "echo", "hi")
	if !strings.Contains(res.stdout, `"data_base64":"aGkK"`) {
		t.Fatalf("binary: %s", res.stdout)
	}
	for _, c := range []struct {
		cmd  string
		code int
		ev   string
	}{{"fail", 0, "failed"}, {"ended", 0, "sandbox_ended"}, {"sig9", 0, "exited"}, {"denied", 255, "data_path_error"}} {
		res := r.run("--format", "json", "sandbox", "exec", r.f.sb, "--", c.cmd)
		if res.code != c.code || !strings.Contains(res.stdout, `"event":"`+c.ev+`"`) {
			t.Errorf("%s: %+v", c.cmd, res)
		}
	}
	for _, tt := range []struct {
		cmd           string
		missingStderr *[2]int
	}{
		{cmd: "trunc"},
		{cmd: "truncboth", missingStderr: &[2]int{4, 8}},
	} {
		t.Run(tt.cmd, func(t *testing.T) {
			res := r.run("--format", "json", "sandbox", "exec", r.f.sb, "--", tt.cmd)
			if res.code != 255 {
				t.Fatalf("exit %d, want 255: %+v", res.code, res)
			}
			var truncated map[string]any
			for _, event := range decodeExecJSONEvents(t, res.stdout) {
				if event["event"] == "output_truncated" {
					if truncated != nil {
						t.Fatalf("multiple output_truncated events: %s", res.stdout)
					}
					truncated = event
				}
			}
			if truncated == nil {
				t.Fatalf("missing output_truncated event: %s", res.stdout)
			}
			assertExecJSONMissingRange(t, truncated, "missing_stdout", &[2]int{2, 5})
			assertExecJSONMissingRange(t, truncated, "missing_stderr", tt.missingStderr)
		})
	}
}

func decodeExecJSONEvents(t *testing.T, output string) []map[string]any {
	t.Helper()
	var events []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		events = append(events, event)
	}
	return events
}

func assertExecJSONMissingRange(t *testing.T, event map[string]any, field string, want *[2]int) {
	t.Helper()
	value, present := event[field]
	if want == nil {
		if present {
			t.Errorf("%s = %v, want field omitted", field, value)
		}
		return
	}
	got, ok := value.(map[string]any)
	if !ok || got["from"] != float64(want[0]) || got["to"] != float64(want[1]) {
		t.Errorf("%s = %v, want [%d, %d)", field, value, want[0], want[1])
	}
}

func TestExecJSONDataPathErrorCarriesExecID(t *testing.T) {
	r := newRunner(t)
	res := r.run("--format", "json", "sandbox", "exec", r.f.sb, "--", "denied")
	if res.code != 255 {
		t.Fatalf("exit %d, want 255: %+v", res.code, res)
	}
	lines := strings.Split(strings.TrimSpace(res.stdout), "\n")
	var last map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil {
		t.Fatal(err)
	}
	r.f.mu.Lock()
	ids := append([]string(nil), r.f.execIDs...)
	r.f.mu.Unlock()
	if len(ids) == 0 || ids[0] == "" {
		t.Fatalf("the fake recorded no exec ID: %q", ids)
	}
	if last["event"] != "data_path_error" || last["exec_id"] != ids[len(ids)-1] {
		t.Fatalf("last line %v, want data_path_error with exec_id %q", last, ids[len(ids)-1])
	}
	if message, ok := last["message"].(string); !ok || message == "" {
		t.Fatalf("message = %#v, want a non-empty string", last["message"])
	}
	// Text mode is unchanged: no JSON on stdout.
	res = r.run("sandbox", "exec", r.f.sb, "--", "denied")
	if res.code != 255 || res.stdout != "" || !strings.Contains(res.stderr, "data path") {
		t.Fatalf("text mode: %+v", res)
	}
}

func TestDataPathErrorEventWithoutExecID(t *testing.T) {
	// An error before the data path is wrapped without an operation ID, so
	// the line omits exec_id.
	err := &ownsand.DataPathError{Operation: "exec", Err: errors.New("no credential")}
	var out bytes.Buffer
	if werr := writeJSON(&out, dataPathErrorEvent(err)); werr != nil {
		t.Fatal(werr)
	}
	var line map[string]any
	if jerr := json.Unmarshal(out.Bytes(), &line); jerr != nil {
		t.Fatal(jerr)
	}
	if _, ok := line["exec_id"]; ok || line["event"] != "data_path_error" {
		t.Fatalf("line %v", line)
	}
	if message, ok := line["message"].(string); !ok || message == "" {
		t.Fatalf("message = %#v, want a non-empty string", line["message"])
	}
	with := dataPathErrorEvent(&ownsand.DataPathError{Operation: "exec", OperationID: "e1", Err: errors.New("x")})
	if with.ExecID != "e1" {
		t.Fatalf("exec ID %q", with.ExecID)
	}
}

func TestExecJSONDecodesUTF8AcrossChunks(t *testing.T) {
	r := newRunner(t)
	lines := func(output string, missingStdout *[2]int) []string {
		var out []string
		for _, event := range decodeExecJSONEvents(t, output) {
			switch event["event"] {
			case "stdout", "stderr":
				out = append(out, fmt.Sprintf("%s@%v:%s", event["event"], event["offset"], event["data"]))
			case "output_truncated":
				assertExecJSONMissingRange(t, event, "missing_stdout", missingStdout)
				assertExecJSONMissingRange(t, event, "missing_stderr", nil)
				out = append(out, "output_truncated")
			default:
				out = append(out, event["event"].(string))
			}
		}
		return out
	}
	res := r.run("--format", "json", "sandbox", "exec", r.f.sb, "--", "split")
	want := []string{"started", "stdout@0:h", "stdout@1:é ", "stdout@4:€", "stderr@0:x", "stderr@1:\ufffd", "exited"}
	if got := lines(res.stdout, nil); res.code != 0 || !slices.Equal(got, want) {
		t.Fatalf("split: exit %d and events %q, want exit 0 and %q", res.code, got, want)
	}
	res = r.run("--format", "json", "sandbox", "exec", r.f.sb, "--", "splitgap")
	want = []string{"started", "stdout@0:a", "stdout@1:\ufffd", "output_truncated", "stdout@5:\ufffdz", "exited"}
	if got := lines(res.stdout, &[2]int{3, 5}); res.code != 255 || !slices.Equal(got, want) {
		t.Fatalf("splitgap: exit %d and events %q, want exit 255 and %q", res.code, got, want)
	}
	for _, tt := range []struct {
		command string
		want    []string
	}{
		{"invalidutf8", []string{"started", "stdout@0:�z�", "stderr@0:�", "output_truncated", "stdout@8:�", "stderr@3:s", "stderr@4:é", "stderr@6:�", "exited"}},
		{"invalidutf8split", []string{"started", "stdout@0:�", "stderr@0:�", "stdout@2:z", "stdout@3:�", "output_truncated", "stdout@8:�", "stderr@3:s", "stderr@4:é", "stderr@6:�", "exited"}},
	} {
		t.Run(tt.command, func(t *testing.T) {
			res := r.run("--format", "json", "sandbox", "exec", r.f.sb, "--", tt.command)
			if got := lines(res.stdout, &[2]int{5, 8}); res.code != 255 || !slices.Equal(got, tt.want) {
				t.Fatalf("exit %d and events %q, want exit 255 and %q", res.code, got, tt.want)
			}
		})
	}
}

func TestExecJSONUTF8Partitions(t *testing.T) {
	t.Parallel()
	// Include an encoded U+FFFD and a valid four-byte rune alongside malformed bytes.
	data := []byte("\xff\xfez\xff�😀\xff\xc3")
	want := strings.ToValidUTF8(string(data), "�")
	for breaks := 0; breaks < 1<<(len(data)-1); breaks++ {
		var decoder utf8Stream
		var output strings.Builder
		start := 0
		for end := 1; end <= len(data); end++ {
			if end < len(data) && breaks&(1<<(end-1)) == 0 {
				continue
			}
			_, text := decoder.decode(int64(start), data[start:end])
			output.WriteString(text)
			start = end
		}
		_, tail, _ := decoder.flush()
		output.WriteString(tail)
		if got := output.String(); got != want {
			t.Fatalf("partition %b: got %q, want %q", breaks, got, want)
		}
	}
}

func TestSecretsPrintedOnceOnStdout(t *testing.T) {
	r := newRunner(t)
	res := r.run("api-key", "create", "--name", "ci")
	if res.code != 0 || res.stdout != "osk_newsecretvalue\n" || !strings.Contains(res.stderr, "osk_new") || strings.Contains(res.stderr, "osk_newsecretvalue") {
		t.Fatalf("%+v", res)
	}
	res = r.run("member", "invite", "--role", "admin")
	if res.code != 0 || res.stdout != "osi_abcdefsecret\n" {
		t.Fatalf("%+v", res)
	}
	res = r.run("--format", "json", "api-key", "create", "--name", "ci")
	var v map[string]any
	if err := json.Unmarshal([]byte(res.stdout), &v); err != nil || v["api_key_secret"] != "osk_newsecretvalue" || v["name"] != "ci" {
		t.Fatalf("json: %q %v", res.stdout, err)
	}
	if strings.Count(strings.TrimSpace(res.stdout), "\n") != 0 {
		t.Fatal("JSON secret output must be one object")
	}
}

func TestAPIKeyTakesPrecedenceOverStoredTokens(t *testing.T) {
	r := newRunner(t)
	st := credstore.Store{Dir: r.env[EnvConfigDir]}
	if err := st.Save(&credstore.Credentials{RefreshToken: "r", AccessToken: "stored-access-token", AccessTokenExpiry: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if res := r.run("org", "get"); res.code != 0 {
		t.Fatalf("%+v", res)
	}
	if got := r.f.lastAuth(); got != "Bearer osk_testkey" {
		t.Fatalf("Authorization %q", got)
	}
	delete(r.env, ownsand.EnvAPIKey)
	if res := r.run("org", "get"); res.code != 0 {
		t.Fatalf("%+v", res)
	}
	if got := r.f.lastAuth(); got != "Bearer stored-access-token" {
		t.Fatalf("Authorization %q", got)
	}
	_ = st.Delete()
	res := r.run("org", "get")
	if res.code != ExitError || !strings.Contains(res.stderr, "ownsand login") {
		t.Fatalf("%+v", res)
	}
}

// fakeLogto serves the device flow and the refresh token grant.
type fakeLogto struct {
	mu                      sync.Mutex
	polls                   int
	refreshes               []string
	deviceAuthorizationBody string
	resourceTokenBody       string
}

func (l *fakeLogto) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		l.mu.Lock()
		defer l.mu.Unlock()
		switch {
		case r.URL.Path == "/oidc/device/auth":
			if r.Form.Get("client_id") != "app" || !strings.Contains(r.Form.Get("scope"), "offline_access") || !slices.Contains(strings.Fields(r.Form.Get("scope")), RequiredLogtoScope) || r.Form.Get("resource") != DefaultLogtoResource {
				t.Errorf("device auth form %v", r.Form)
			}
			if l.deviceAuthorizationBody != "" {
				fmt.Fprint(w, l.deviceAuthorizationBody)
				return
			}
			fmt.Fprint(w, `{"device_code":"dev-secret","user_code":"ABCD-EFGH","verification_uri":"https://login.example/device","expires_in":60,"interval":0}`)
		case r.URL.Path == "/oidc/token" && r.Form.Get("grant_type") == "urn:ietf:params:oauth:grant-type:device_code":
			l.polls++
			if l.polls < 3 {
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"error":"authorization_pending"}`)
				return
			}
			fmt.Fprint(w, `{"access_token":"opaque","refresh_token":"refresh-1","expires_in":3600}`)
		case r.URL.Path == "/oidc/token" && r.Form.Get("grant_type") == "refresh_token":
			l.refreshes = append(l.refreshes, r.Form.Get("refresh_token"))
			if r.Form.Get("resource") != DefaultLogtoResource {
				t.Errorf("refresh without the resource: %v", r.Form)
			}
			if l.resourceTokenBody != "" {
				fmt.Fprint(w, l.resourceTokenBody)
				return
			}
			n := len(l.refreshes)
			fmt.Fprintf(w, `{"access_token":"jwt-%d","refresh_token":"refresh-%d","expires_in":1}`, n, n+1)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func TestLoginRejectsInvalidTokenLifetime(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing credentials=%t", existing), func(t *testing.T) {
			r := newRunner(t)
			delete(r.env, ownsand.EnvAPIKey)
			lg := &fakeLogto{resourceTokenBody: `{"access_token":"bad-access","refresh_token":"bad-rotation","expires_in":9223372037}`}
			ls := httptest.NewServer(lg.handler(t))
			t.Cleanup(ls.Close)
			r.env[EnvLogtoEndpoint] = ls.URL
			r.env[EnvLogtoAppID] = "app"
			store := credstore.Store{Dir: r.env[EnvConfigDir]}
			if existing {
				if err := store.Save(&credstore.Credentials{RefreshToken: "existing"}); err != nil {
					t.Fatal(err)
				}
			}
			before, err := os.ReadFile(store.Path())
			if existing && err != nil {
				t.Fatal(err)
			}

			res := r.run("login", "--no-color")
			const want = "Open https://login.example/device in a browser and enter the code ABCD-EFGH to sign in.\n" +
				"error: logto: invalid token response: expires_in must be an integer in the supported duration range\n"
			if res != (result{code: ExitError, stderr: want}) {
				t.Errorf("login = %+v, want exit %d and stderr %q", res, ExitError, want)
			}
			after, err := os.ReadFile(store.Path())
			if existing {
				if err != nil || !bytes.Equal(after, before) {
					t.Errorf("login changed the existing credential file: %v", err)
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				t.Errorf("credential file after rejected login: %v, want no file", err)
			}
		})
	}
}

func TestLoginStoresUserOnlyCredentialsAndLogout(t *testing.T) {
	r := newRunner(t)
	delete(r.env, ownsand.EnvAPIKey)
	lg := &fakeLogto{}
	ls := httptest.NewServer(lg.handler(t))
	defer ls.Close()
	r.env[EnvLogtoEndpoint] = ls.URL
	r.env[EnvLogtoAppID] = "app"
	res := r.run("login")
	if res.code != 0 {
		t.Fatalf("login: %+v", res)
	}
	if !strings.Contains(res.stderr, "https://login.example/device") || !strings.Contains(res.stderr, "ABCD-EFGH") {
		t.Fatalf("login output %q", res.stderr)
	}
	for _, secret := range []string{"dev-secret", "refresh-", "jwt-"} {
		if strings.Contains(res.stdout+res.stderr, secret) {
			t.Fatalf("login printed a secret: %q", res.stdout+res.stderr)
		}
	}
	path := filepath.Join(r.env[EnvConfigDir], credstore.FileName)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("credential file mode %v", info.Mode().Perm())
		}
		dir, _ := os.Stat(r.env[EnvConfigDir])
		if dir.Mode().Perm() != 0o700 {
			t.Fatalf("credential directory mode %v", dir.Mode().Perm())
		}
	}
	// The stored access token expires in one second, so the next command
	// refreshes it and stores the rotated refresh token.
	if res := r.run("org", "get"); res.code != 0 {
		t.Fatalf("%+v", res)
	}
	if got := r.f.lastAuth(); got != "Bearer jwt-2" {
		t.Fatalf("Authorization %q", got)
	}
	creds, err := credstore.Store{Dir: r.env[EnvConfigDir]}.Load()
	if err != nil || creds.RefreshToken != "refresh-3" {
		t.Fatalf("rotated refresh token not stored: %v", err)
	}
	if res := r.run("logout"); res.code != 0 {
		t.Fatalf("logout: %+v", res)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("logout left the credential file")
	}
}

// login and logout take no operands, also none after the "--" terminator. A
// rejected logout must leave the stored credentials untouched and a rejected
// login must not send a request to Logto.
func TestLoginAndLogoutRejectOperands(t *testing.T) {
	r := newRunner(t)
	delete(r.env, ownsand.EnvAPIKey)
	var requests atomic.Int32
	ls := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ls.Close()
	r.env[EnvLogtoEndpoint] = ls.URL
	r.env[EnvLogtoAppID] = "app"
	st := credstore.Store{Dir: r.env[EnvConfigDir]}
	if err := st.Save(&credstore.Credentials{SessionID: "s", LogtoEndpoint: ls.URL, AppID: "app", RefreshToken: "keep"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(r.env[EnvConfigDir], credstore.FileName)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"logout", "extra"},
		{"logout", "--", "extra"},
		{"login", "extra"},
		{"login", "--", "extra"},
		{"--", "logout", "--format", "json"},
		{"--", "login", "--help"},
		{"--", "logout", "--"},
		// The help alias must not hide an operand.
		{"login", "--help", "--", "extra"},
		{"login", "--help", "extra"},
		{"login", "extra", "--help"},
		{"logout", "--help", "--", "extra"},
		{"logout", "--help", "extra"},
		{"logout", "-h", "--", "extra"},
	} {
		res := r.run(args...)
		cmd := args[0]
		if cmd == "--" {
			cmd = args[1]
		}
		if res.code != ExitUsage || res.stdout != "" || !strings.Contains(res.stderr, "usage: ownsand "+cmd) {
			t.Errorf("%v = %+v, want a usage error", args, res)
		}
		after, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(before, after) {
			t.Errorf("%v changed the credential file: %v", args, err)
		}
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("a rejected command sent %d request(s) to Logto", n)
	}
	for _, name := range []string{"login", "logout"} {
		if res := r.run(name, "--help"); res.code != ExitOK || !strings.HasPrefix(res.stdout, "Usage: ownsand "+name) {
			t.Errorf("%s --help = (%d, %q)", name, res.code, res.stdout)
		}
	}
	// A valid logout still works.
	if res := r.run("logout"); res.code != ExitOK {
		t.Fatalf("logout: %+v", res)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("logout left the credential file")
	}
}

// A device code that expires while the user has not signed in ends the login
// with the expiry message at the expiry time, not after the polling interval,
// and without a token request after that point.
func TestLoginReportsExpiryWithoutLateTokenRequest(t *testing.T) {
	r := newRunner(t)
	delete(r.env, ownsand.EnvAPIKey)
	r.env[EnvLogtoAppID] = "app"
	var tokenRequests atomic.Int32
	ls := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch req.URL.Path {
		case "/oidc/device/auth":
			// A long interval and a lifetime of one second.
			fmt.Fprint(w, `{"device_code":"dev-secret","user_code":"ABCD-EFGH","verification_uri":"https://login.example/device","expires_in":1,"interval":5}`)
		case "/oidc/token":
			tokenRequests.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"authorization_pending"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ls.Close()
	r.env[EnvLogtoEndpoint] = ls.URL
	start := time.Now()
	res := r.run("login")
	elapsed := time.Since(start)
	if res.code != ExitError || !strings.Contains(res.stderr, logto.ErrExpired.Error()) {
		t.Fatalf("%+v", res)
	}
	if elapsed > 4*time.Second {
		t.Fatalf("login took %v, want about 1s", elapsed)
	}
	if n := tokenRequests.Load(); n != 0 {
		t.Fatalf("%d token requests after the code expired", n)
	}
}

// slowWriter blocks each write for delay, like a terminal that the user does
// not read yet.
type slowWriter struct {
	buf   bytes.Buffer
	delay time.Duration
}

func (w *slowWriter) Write(p []byte) (int, error) {
	time.Sleep(w.delay)
	return w.buf.Write(p)
}

// The device code lifetime starts at the device authorization response, so a
// sign-in prompt write that blocks past the lifetime ends the login with the
// expiry message, without any token request and without stored credentials.
func TestLoginCountsPromptWriteTimeAgainstCodeLifetime(t *testing.T) {
	r := newRunner(t)
	delete(r.env, ownsand.EnvAPIKey)
	r.env[EnvLogtoAppID] = "app"
	var tokenRequests atomic.Int32
	ls := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch req.URL.Path {
		case "/oidc/device/auth":
			fmt.Fprint(w, `{"device_code":"dev-secret","user_code":"ABCD-EFGH","verification_uri":"https://login.example/device","expires_in":1,"interval":0}`)
		case "/oidc/token":
			tokenRequests.Add(1)
			fmt.Fprint(w, `{"access_token":"opaque","refresh_token":"refresh-1","expires_in":3600}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ls.Close()
	r.env[EnvLogtoEndpoint] = ls.URL
	var out bytes.Buffer
	errw := &slowWriter{delay: 1200 * time.Millisecond}
	code := r.runWriters(&out, errw, "login")
	stderr := errw.buf.String()
	if code != ExitError || !strings.Contains(stderr, logto.ErrExpired.Error()) {
		t.Fatalf("code %d stderr %q", code, stderr)
	}
	if n := tokenRequests.Load(); n != 0 {
		t.Fatalf("%d token requests after the code expired", n)
	}
	if _, err := os.Stat(filepath.Join(r.env[EnvConfigDir], credstore.FileName)); !os.IsNotExist(err) {
		t.Fatalf("the expired login stored credentials: %v", err)
	}
}

func TestStoredCredentialsRejectChangedLogtoConfiguration(t *testing.T) {
	r := newRunner(t)
	delete(r.env, ownsand.EnvAPIKey)
	lg := &fakeLogto{}
	ls := httptest.NewServer(lg.handler(t))
	defer ls.Close()
	st := credstore.Store{Dir: r.env[EnvConfigDir]}
	if err := st.Save(&credstore.Credentials{LogtoEndpoint: ls.URL, AppID: "app", Resource: DefaultLogtoResource, RefreshToken: "old-refresh", AccessToken: "stored-access-token", AccessTokenExpiry: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	// Matching or unset configuration uses the stored tokens; a trailing
	// slash on the endpoint does not change the tenant.
	r.env[EnvLogtoEndpoint] = ls.URL + "/"
	r.env[EnvLogtoAppID] = "app"
	if res := r.run("org", "get"); res.code != 0 || r.f.lastAuth() != "Bearer stored-access-token" {
		t.Fatalf("%+v %q", res, r.f.lastAuth())
	}
	for _, c := range []struct{ key, value string }{
		{EnvLogtoEndpoint, "https://other-tenant.example"},
		{EnvLogtoAppID, "other-app"},
		{EnvLogtoResource, "https://other.example"},
	} {
		prev, had := r.env[c.key]
		r.env[c.key] = c.value
		before := len(r.f.callNames())
		res := r.run("org", "get")
		if res.code != ExitError || !strings.Contains(res.stderr, c.key) || !strings.Contains(res.stderr, "ownsand login") {
			t.Errorf("%s: %+v", c.key, res)
		}
		if len(r.f.callNames()) != before {
			t.Errorf("%s: the CLI sent a request with mismatched credentials", c.key)
		}
		if had {
			r.env[c.key] = prev
		} else {
			delete(r.env, c.key)
		}
	}
	if len(lg.refreshes) != 0 {
		t.Fatalf("refresh token sent: %v", lg.refreshes)
	}
}

func TestLoginWithoutConfiguration(t *testing.T) {
	r := newRunner(t)
	res := r.run("login")
	if res.code != ExitError || !strings.Contains(res.stderr, EnvLogtoEndpoint) {
		t.Fatalf("%+v", res)
	}
}

func TestMemberAcceptReadsSecretFromStdinOrFile(t *testing.T) {
	for _, tc := range []struct {
		name     string
		contents string
		fromFile bool
	}{
		{name: "stdin", contents: "osi_from_stdin\n"},
		{name: "file without newline", contents: " osi_from_stdin ", fromFile: true},
		{name: "file with newline", contents: " osi_from_stdin \nignored second line\n", fromFile: true},
		{name: "file at read limit", contents: strings.Repeat(" ", 4096-len("osi_from_stdin")) + "osi_from_stdinignored", fromFile: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRunner(t)
			args := []string{"--no-color", "member", "accept"}
			if tc.fromFile {
				file := filepath.Join(t.TempDir(), "secret")
				if err := os.WriteFile(file, []byte(tc.contents), 0o600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--secret-file", file)
			} else {
				r.stdin = tc.contents
			}
			if res := r.run(args...); res.code != ExitOK {
				t.Fatalf("member accept: %+v", res)
			}
			if calls := r.f.callNames(); !slices.Equal(calls, []string{"AcceptInvitation"}) {
				t.Errorf("want one AcceptInvitation request, got %v", calls)
			}
		})
	}
}

func TestMemberAcceptMissingSecretFile(t *testing.T) {
	r := newRunner(t)
	missing := filepath.Join(t.TempDir(), "missing")
	res := r.run("--no-color", "member", "accept", "--secret-file", missing)
	if res.code != ExitError || res.stdout != "" || !strings.HasPrefix(res.stderr, "error: open the secret file: ") {
		t.Errorf("want the secret-file open error, got %+v", res)
	}
	if calls := r.f.callNames(); len(calls) != 0 {
		t.Errorf("API received calls for a missing secret file: %v", calls)
	}
}

// countingReader counts the Read calls that reach standard input.
type countingReader struct {
	reads int
}

func (c *countingReader) Read([]byte) (int, error) {
	c.reads++
	return 0, io.EOF
}

func TestMemberAcceptRejectsEmptySecretFile(t *testing.T) {
	for _, args := range [][]string{
		{"--no-color", "member", "accept", "--secret-file="},
		{"--no-color", "member", "accept", "--secret-file", ""},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			r := newRunner(t)
			stdin := &countingReader{}
			var out, errb bytes.Buffer
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			code := Run(ctx, Env{
				Args:   args,
				Stdin:  stdin,
				Stdout: &out,
				Stderr: &errb,
				LookupEnv: func(k string) (string, bool) {
					v, ok := r.env[k]
					return v, ok
				},
			})
			if code != ExitUsage || out.Len() != 0 || !strings.Contains(errb.String(), "--secret-file") {
				t.Errorf("want a usage error naming --secret-file, got code %d stdout %q stderr %q", code, out.String(), errb.String())
			}
			if stdin.reads != 0 {
				t.Errorf("want zero standard input reads, got %d", stdin.reads)
			}
			if calls := r.f.callNames(); len(calls) != 0 {
				t.Errorf("API received calls for an empty secret file path: %v", calls)
			}
		})
	}
}

func TestDeviceSetLimitsValidatesBeforeSetup(t *testing.T) {
	const id = "01900000-0000-7000-8000-000000000001"
	const required = "--vcpu, --memory and --disk are required"
	const invalidPercent = "--vcpu-overcommit: invalid limits.vcpu_overcommit_percent: must be 100 to 400 in steps of 25"

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"invalid device ID", []string{"invalid-id", "--vcpu", "-1"}, "invalid device-id:"},
		{"missing vCPU", []string{id, "--memory", "-1", "--disk", "1"}, required},
		{"missing memory", []string{id, "--vcpu", "1", "--disk", "1"}, required},
		{"missing disk", []string{id, "--vcpu", "1", "--memory", "1"}, required},
		{"negative vCPU", []string{"--vcpu", "-1", id, "--memory", "1", "--disk", "1"}, "--vcpu: invalid limits.vcpu_count: must not be negative"},
		{"negative memory", []string{id, "--vcpu", "1", "--memory", "-512", "--disk", "1"}, "--memory: invalid limits.memory_mib: must not be negative"},
		{"negative disk", []string{id, "--vcpu", "1", "--memory", "1", "--disk", "-10"}, "--disk: invalid limits.disk_gib: must not be negative"},
		{"negative vCPU with overcommit", []string{id, "--vcpu", "-1", "--memory", "1", "--disk", "1", "--vcpu-overcommit", "100"}, "--vcpu: invalid limits.vcpu_count: must not be negative"},
		{"negative memory with overcommit", []string{id, "--vcpu", "1", "--memory", "-512", "--disk", "1", "--vcpu-overcommit", "100"}, "--memory: invalid limits.memory_mib: must not be negative"},
		{"negative disk with overcommit", []string{id, "--vcpu", "1", "--memory", "1", "--disk", "-10", "--vcpu-overcommit", "100"}, "--disk: invalid limits.disk_gib: must not be negative"},
		{"negative overcommit", []string{"--vcpu", "1", "--vcpu-overcommit=-25", id, "--memory", "1", "--disk", "1"}, invalidPercent},
		{"zero overcommit", []string{id, "--vcpu", "1", "--memory", "1", "--disk", "1", "--vcpu-overcommit", "0"}, invalidPercent},
		{"overcommit between steps", []string{"--vcpu", "1", "--memory", "1", "--disk", "1", "--vcpu-overcommit", "110", id}, invalidPercent},
		{"overcommit above maximum", []string{id, "--vcpu", "1", "--memory", "1", "--disk", "1", "--vcpu-overcommit", "425"}, invalidPercent},
		{"overcommit above int32", []string{id, "--vcpu", "1", "--memory", "1", "--disk", "1", "--vcpu-overcommit", "2147483648"}, invalidPercent},
		{"overcommit below int32", []string{id, "--vcpu", "1", "--memory", "1", "--disk", "1", "--vcpu-overcommit=-2147483649"}, invalidPercent},
		{"overcommit above int64", []string{id, "--vcpu", "1", "--memory", "1", "--disk", "1", "--vcpu-overcommit", "9223372036854775808"}, invalidPercent},
	}
	for _, setup := range []struct {
		name      string
		configure func(*runner)
	}{
		{"configured", func(*runner) {}},
		{"no organization", func(r *runner) { delete(r.env, ownsand.EnvOrganization) }},
		{"invalid organization", func(r *runner) { r.env[ownsand.EnvOrganization] = "not-a-uuid" }},
		{"no credentials", func(r *runner) { delete(r.env, ownsand.EnvAPIKey) }},
	} {
		t.Run(setup.name, func(t *testing.T) {
			r := newRunner(t)
			setup.configure(r)
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					res := r.run(append([]string{"device", "set-limits"}, tc.args...)...)
					if res.code != ExitUsage || !strings.Contains(res.stderr, tc.want) {
						t.Errorf("exit %d, stderr %q, want exit %d and %q", res.code, res.stderr, ExitUsage, tc.want)
					}
					if calls := r.f.callNames(); len(calls) != 0 {
						t.Errorf("unexpected calls: %v", calls)
					}
				})
			}
		})
	}
}

func TestDeviceSetLimitsSurfacesRejectedPreservation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		legacy  bool
		percent int32
		want    string
	}{
		{"invalid stored percentage", false, 0, "limits.vcpu_overcommit_percent: must be 100 to 400 in steps of 25"},
		{"older API", true, 150, "limits.vcpu_overcommit_percent: is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRunner(t)
			r.f.mu.Lock()
			r.f.deviceLimits.VcpuOvercommitPercent = tc.percent
			r.f.legacyLimitsAPI = tc.legacy
			r.f.mu.Unlock()
			res := r.run("device", "set-limits", r.f.dev, "--vcpu", "4", "--memory", "1", "--disk", "1")
			if res.code != ExitError || !strings.Contains(res.stderr, tc.want) {
				t.Errorf("expected an API error containing %q: %+v", tc.want, res)
			}
			if calls := r.f.callNames(); !slices.Equal(calls, []string{"ReplaceDeviceLimits"}) {
				t.Errorf("calls %v, want only ReplaceDeviceLimits", calls)
			}
		})
	}
}

// TestDeviceSetLimitsOvercommitFlag checks local validation and the two
// request modes over Connect.
func TestDeviceSetLimitsOvercommitFlag(t *testing.T) {
	base := []string{"--vcpu", "8", "--memory", "16384", "--disk", "200"}
	for _, tc := range []struct {
		name      string
		flag      []string
		wantCode  int
		wantCalls []string
		wantPct   int32
	}{
		{name: "absent keeps the current value", wantCalls: []string{"ReplaceDeviceLimits"}, wantPct: 150},
		{name: "explicit 100", flag: []string{"--vcpu-overcommit", "100"}, wantCalls: []string{"ReplaceDeviceLimits"}, wantPct: 100},
		{name: "explicit 200", flag: []string{"--vcpu-overcommit", "200"}, wantCalls: []string{"ReplaceDeviceLimits"}, wantPct: 200},
		{name: "explicit 400", flag: []string{"--vcpu-overcommit=400"}, wantCalls: []string{"ReplaceDeviceLimits"}, wantPct: 400},
		{name: "explicit 110", flag: []string{"--vcpu-overcommit", "110"}, wantCode: ExitUsage},
		{name: "explicit -1", flag: []string{"--vcpu-overcommit", "-1"}, wantCode: ExitUsage},
		{name: "explicit -25", flag: []string{"--vcpu-overcommit=-25"}, wantCode: ExitUsage},
		{name: "explicit minimum int32", flag: []string{"--vcpu-overcommit", "-2147483648"}, wantCode: ExitUsage},
		{name: "explicit maximum int32", flag: []string{"--vcpu-overcommit", "2147483647"}, wantCode: ExitUsage},
		{name: "explicit above int32", flag: []string{"--vcpu-overcommit", "2147483648"}, wantCode: ExitUsage},
		{name: "explicit below int32", flag: []string{"--vcpu-overcommit", "-2147483649"}, wantCode: ExitUsage},
		{name: "explicit above int64", flag: []string{"--vcpu-overcommit=9223372036854775808"}, wantCode: ExitUsage},
		{name: "explicit below int64", flag: []string{"--vcpu-overcommit=-9223372036854775809"}, wantCode: ExitUsage},
		{name: "explicit hexadecimal 200", flag: []string{"--vcpu-overcommit", "0xc8"}, wantCalls: []string{"ReplaceDeviceLimits"}, wantPct: 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRunner(t)
			args := append([]string{"device", "set-limits", r.f.dev}, base...)
			res := r.run(append(args, tc.flag...)...)
			if res.code != tc.wantCode {
				t.Fatalf("exit code %d, want %d: %+v", res.code, tc.wantCode, res)
			}
			if calls := r.f.callNames(); !slices.Equal(calls, tc.wantCalls) {
				t.Fatalf("calls %v, want %v", calls, tc.wantCalls)
			}
			r.f.mu.Lock()
			req, percent := r.f.replacement, r.f.deviceLimits.GetVcpuOvercommitPercent()
			r.f.mu.Unlock()
			if tc.wantCode != 0 {
				if !strings.Contains(res.stderr, "--vcpu-overcommit") || !strings.Contains(res.stderr, "limits.vcpu_overcommit_percent") || !strings.Contains(res.stderr, "100 to 400 in steps of 25") {
					t.Fatalf("stderr does not name the option, the field and the allowed range: %q", res.stderr)
				}
				if req != nil {
					t.Fatalf("limits were sent: %v", req)
				}
				return
			}
			l := req.GetLimits()
			if l.GetVcpuCount() != 8 || l.GetMemoryMib() != 16384 || l.GetDiskGib() != 200 || percent != tc.wantPct {
				t.Fatalf("limits %v, stored percentage %d, want %d", l, percent, tc.wantPct)
			}
			if len(tc.flag) == 0 {
				if !req.GetPreserveVcpuOvercommit() || l.VcpuOvercommitPercent != nil {
					t.Fatalf("expected a preservation request: %v", req)
				}
			} else if req.GetPreserveVcpuOvercommit() || l.VcpuOvercommitPercent == nil || l.GetVcpuOvercommitPercent() != tc.wantPct {
				t.Fatalf("expected a complete replacement: %v", req)
			}
		})
	}
}

// TestDeviceSetLimitsOvercommitMalformed keeps the flag parse error for text
// that is not an integer: only well-formed integers become a percentage
// validation error.
func TestDeviceSetLimitsOvercommitMalformed(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"abc", "", "1.5", "12x"} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()

			r := newRunner(t)
			res := r.run("device", "set-limits", r.f.dev, "--vcpu", "8", "--memory", "16384", "--disk", "200", "--vcpu-overcommit="+value)
			if res.code != ExitUsage {
				t.Fatalf("exit code %d, want %d: %+v", res.code, ExitUsage, res)
			}
			if !strings.Contains(res.stderr, "-vcpu-overcommit") || !strings.Contains(res.stderr, "parse error") || strings.Contains(res.stderr, "limits.vcpu_overcommit_percent") {
				t.Fatalf("stderr is not the flag parse error: %q", res.stderr)
			}
			if calls := r.f.callNames(); len(calls) != 0 {
				t.Fatalf("calls %v, want none", calls)
			}
		})
	}
}

// TestDeviceSetLimitsOvercommitWithZeroCapacities checks that an explicit
// valid percentage still reaches the server with zero capacities.
func TestDeviceSetLimitsOvercommitWithZeroCapacities(t *testing.T) {
	t.Parallel()

	r := newRunner(t)
	res := r.run("device", "set-limits", r.f.dev, "--vcpu", "0", "--memory", "0", "--disk", "0", "--vcpu-overcommit", "225")
	if res.code != 0 {
		t.Fatalf("exit code %d: %+v", res.code, res)
	}
	if calls := r.f.callNames(); !slices.Equal(calls, []string{"ReplaceDeviceLimits"}) {
		t.Fatalf("calls %v, want one ReplaceDeviceLimits", calls)
	}
	r.f.mu.Lock()
	req := r.f.replacement
	r.f.mu.Unlock()
	l := req.GetLimits()
	if req.GetPreserveVcpuOvercommit() || l.VcpuCount == nil || l.MemoryMib == nil || l.DiskGib == nil || l.GetVcpuOvercommitPercent() != 225 {
		t.Fatalf("expected a complete replacement with explicit zero capacities: %v", req)
	}
}

func TestDeviceLimitsPersistAcrossCLIInvocations(t *testing.T) {
	t.Parallel()

	r := newRunner(t)
	initial := &ownsandv1.DeviceLimits{VcpuCount: 9, MemoryMib: 16384, DiskGib: 200, VcpuOvercommitPercent: 175}
	updated := &ownsandv1.DeviceLimits{VcpuCount: 1500000000, MemoryMib: 8192, DiskGib: 100, VcpuOvercommitPercent: 175}
	for _, step := range []struct {
		name      string
		args      []string
		limits    *ownsandv1.DeviceLimits
		effective int32
		exact     int64
	}{
		{"replace all limits", []string{"set-limits", r.f.dev, "--vcpu", "9", "--memory", "16384", "--disk", "200", "--vcpu-overcommit", "175"}, initial, 15, 15},
		{"read replacement", []string{"get", r.f.dev}, initial, 15, 15},
		{"replace capacities", []string{"set-limits", r.f.dev, "--vcpu", "1500000000", "--memory", "8192", "--disk", "100"}, updated, 2147483647, 2625000000},
		{"read preserved percentage", []string{"get", r.f.dev}, updated, 2147483647, 2625000000},
	} {
		res := r.run(append([]string{"--format", "json", "device"}, step.args...)...)
		if res.code != 0 {
			t.Fatalf("%s: %+v", step.name, res)
		}
		var device ownsandv1.Device
		if err := protojson.Unmarshal([]byte(res.stdout), &device); err != nil {
			t.Fatalf("%s: decode device: %v", step.name, err)
		}
		if !proto.Equal(device.GetLimits(), step.limits) || device.GetEffectiveVcpuLimit() != step.effective || device.GetEffectiveVcpuLimitCount() != step.exact {
			t.Fatalf("%s: limits %v, effective vCPU %d (%d exact), want %v, %d (%d exact)",
				step.name, device.GetLimits(), device.GetEffectiveVcpuLimit(), device.GetEffectiveVcpuLimitCount(), step.limits, step.effective, step.exact)
		}
		t.Logf("%s: %v, effective vCPU %d (%d exact)", step.name, device.GetLimits(), device.GetEffectiveVcpuLimit(), device.GetEffectiveVcpuLimitCount())
	}
}

// TestDeviceSetLimitsSendsExplicitZero checks that a zero flag value is sent
// as a present zero in both replacement modes.
func TestDeviceSetLimitsSendsExplicitZero(t *testing.T) {
	for _, tc := range []struct {
		name string
		flag []string
	}{
		{"preserve", nil},
		{"replace", []string{"--vcpu-overcommit", "100"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRunner(t)
			args := []string{"device", "set-limits", "--vcpu", "0", r.f.dev, "--memory", "0", "--disk", "0"}
			if res := r.run(append(args, tc.flag...)...); res.code != 0 {
				t.Fatalf("%+v", res)
			}
			if calls := r.f.callNames(); !slices.Equal(calls, []string{"ReplaceDeviceLimits"}) {
				t.Fatalf("calls %v, want only ReplaceDeviceLimits", calls)
			}
			r.f.mu.Lock()
			req := r.f.replacement
			r.f.mu.Unlock()
			l := req.GetLimits()
			if l == nil || l.VcpuCount == nil || l.MemoryMib == nil || l.DiskGib == nil {
				t.Fatalf("a capacity is missing in %v", req)
			}
			if l.GetVcpuCount() != 0 || l.GetMemoryMib() != 0 || l.GetDiskGib() != 0 {
				t.Fatalf("capacities are not zero in %v", req)
			}
		})
	}
}

func TestSandboxCreateWaitsAndSendsFlags(t *testing.T) {
	r := newRunner(t)
	res := r.run("--format", "json", "sandbox", "create", "--image", "linux", "--idle-ttl", "30m", "--max-ttl", "7d",
		"--vcpu", "2", "--memory", "2048", "--disk", "20", "--network", "none", "--os", "linux", "--arch", "amd64", "--label", "team=ci")
	if res.code != 0 || !strings.Contains(res.stdout, `"state":"SANDBOX_STATE_RUNNING"`) {
		t.Fatalf("%+v", res)
	}
	r.f.mu.Lock()
	if len(r.f.creat) != 1 {
		n := len(r.f.creat)
		r.f.mu.Unlock()
		t.Fatalf("captured %d CreateSandbox requests, want 1", n)
	}
	req := r.f.creat[0]
	polled := slices.Clone(r.f.getSandboxIDs)
	r.f.mu.Unlock()
	// The wait must poll the sandbox that CreateSandbox returned, not another
	// one, and must poll at least once.
	if len(polled) == 0 {
		t.Fatal("create did not poll GetSandbox")
	}
	for _, id := range polled {
		if id != r.f.sb {
			t.Fatalf("GetSandbox polled %q, want the created sandbox %q (all polls %v)", id, r.f.sb, polled)
		}
	}
	if !strings.Contains(res.stdout, r.f.sb) {
		t.Fatalf("output does not carry the created sandbox ID %q: %s", r.f.sb, res.stdout)
	}
	// The getters are nil-safe, so a missing placement fails here with a
	// message instead of a panic.
	if got := req.GetPlacement().GetHostOs(); got != ownsandv1.HostOs_HOST_OS_LINUX {
		t.Fatalf("placement.host_os %v, want %v (placement %v)", got, ownsandv1.HostOs_HOST_OS_LINUX, req.GetPlacement())
	}
	if got := req.GetPlacement().GetArch(); got != ownsandv1.Arch_ARCH_AMD64 {
		t.Fatalf("placement.arch %v, want %v (placement %v)", got, ownsandv1.Arch_ARCH_AMD64, req.GetPlacement())
	}
	// The resource getters are nil-safe, so a dropped resources message fails
	// here with a message instead of a panic.
	if got := req.GetResources().GetVcpuCount(); got != 2 {
		t.Fatalf("resources.vcpu_count %d, want 2 (resources %v)", got, req.GetResources())
	}
	if got := req.GetResources().GetMemoryMib(); got != 2048 {
		t.Fatalf("resources.memory_mib %d, want 2048 (resources %v)", got, req.GetResources())
	}
	if got := req.GetResources().GetDiskGib(); got != 20 {
		t.Fatalf("resources.disk_gib %d, want 20 (resources %v)", got, req.GetResources())
	}
	if req.GetMaxTtl().AsDuration() != 7*24*time.Hour || req.GetNetwork().GetMode().String() != "NETWORK_MODE_NONE" || req.GetLabels()["team"] != "ci" || len(req.GetIdempotencyKey()) != 36 {
		t.Fatalf("request %v", req)
	}
}

// TestSandboxCreateWithoutMaxTTL checks that an omitted --max-ttl sends no
// max_ttl.
func TestSandboxCreateWithoutMaxTTL(t *testing.T) {
	r := newRunner(t)
	res := r.run("--format", "json", "sandbox", "create", "--image", "linux", "--idle-ttl", "7d", "--vcpu", "1", "--memory", "512", "--disk", "5")
	if res.code != ExitOK || strings.Contains(res.stdout, "max_ttl") {
		t.Fatalf("%+v", res)
	}
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	if len(r.f.creat) != 1 || r.f.creat[0].MaxTtl != nil || r.f.creat[0].GetIdleTtl().AsDuration() != 7*24*time.Hour {
		t.Fatalf("requests %v, want one with idle_ttl of 7 days and no max_ttl", r.f.creat)
	}
}

// TestSandboxCreateProgressEscapesServerID checks that the progress line on
// standard error prints no control byte from a server-supplied sandbox ID, and
// that --wait=false prints no progress line.
func TestSandboxCreateProgressEscapesServerID(t *testing.T) {
	const hostile = "sb\x1b]0;PWNED\x07\x1b[2K\rforged\nerror: fake"
	args := []string{"--format", "json", "sandbox", "create", "--image", "linux", "--idle-ttl", "30m", "--max-ttl", "7d",
		"--vcpu", "1", "--memory", "512", "--disk", "5"}
	r := newRunner(t)
	r.f.sb = hostile
	res := r.run(args...)
	want := `Created sandbox sb\x1b]0;PWNED\x07\x1b[2K\rforged\nerror: fake; waiting until it is ready...` + "\n"
	if !strings.Contains(res.stderr, want) || strings.ContainsAny(strings.TrimSuffix(res.stderr, "\n"), "\x1b\x07\r\n") {
		t.Fatalf("stderr %q, want the escaped progress line %q and no control byte", res.stderr, want)
	}
	r = newRunner(t)
	r.f.sb = hostile
	if res := r.run(append(args, "--wait=false")...); strings.Contains(res.stderr, "Created sandbox") {
		t.Fatalf("--wait=false printed a progress line: %q", res.stderr)
	}
}

// TestSandboxCreateTerminalReplySkipsWait checks that `sandbox create` prints
// the sandbox record that CreateSandbox returned, without a progress line and
// without a GetSandbox request, when that reply is already FAILED or DELETED,
// as an idempotent replay of an ended sandbox returns it. A CREATING reply
// still polls.
func TestSandboxCreateTerminalReplySkipsWait(t *testing.T) {
	t.Parallel()
	createArgs := []string{"--format", "json", "sandbox", "create", "--image", "linux", "--idle-ttl", "30m", "--max-ttl", "7d",
		"--vcpu", "1", "--memory", "512", "--disk", "5"}
	for _, tc := range []struct {
		name       string
		state      ownsandv1.SandboxState
		endReason  ownsandv1.SandboxEndReason
		wantCode   int
		wantStdout []string
		wantStderr string
		wantPolls  int
	}{
		{
			name: "failed", state: ownsandv1.SandboxState_SANDBOX_STATE_FAILED,
			endReason:  ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED,
			wantCode:   ExitError,
			wantStdout: []string{`"state":"SANDBOX_STATE_FAILED"`, `"end_reason":"SANDBOX_END_REASON_CREATE_FAILED"`},
			wantStderr: "error: sandbox %s failed (create-failed)\n",
		},
		{
			name: "deleted", state: ownsandv1.SandboxState_SANDBOX_STATE_DELETED,
			endReason:  ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER,
			wantCode:   ExitOK,
			wantStdout: []string{`"state":"SANDBOX_STATE_DELETED"`, `"end_reason":"SANDBOX_END_REASON_DELETED_BY_CALLER"`},
		},
		{
			name: "creating still polls", state: ownsandv1.SandboxState_SANDBOX_STATE_CREATING,
			wantCode:   ExitOK,
			wantStdout: []string{`"state":"SANDBOX_STATE_RUNNING"`},
			wantStderr: "Created sandbox %s; waiting until it is ready...\n",
			wantPolls:  1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			r.f.createState = tc.state
			r.f.createEndReason = tc.endReason
			res := r.run(append([]string{"--no-color"}, createArgs...)...)
			wantStderr := tc.wantStderr
			if strings.Contains(wantStderr, "%s") {
				wantStderr = fmt.Sprintf(wantStderr, r.f.sb)
			}
			if res.code != tc.wantCode || res.stderr != wantStderr {
				t.Fatalf("exit %d, stderr %q; want exit %d, stderr %q", res.code, res.stderr, tc.wantCode, wantStderr)
			}
			for _, want := range tc.wantStdout {
				if !strings.Contains(res.stdout, want) {
					t.Fatalf("stdout %q does not contain %s", res.stdout, want)
				}
			}
			r.f.mu.Lock()
			defer r.f.mu.Unlock()
			if len(r.f.creat) != 1 {
				t.Fatalf("captured %d CreateSandbox requests, want 1", len(r.f.creat))
			}
			if len(r.f.getSandboxIDs) != tc.wantPolls {
				t.Fatalf("GetSandbox requests %v, want %d", r.f.getSandboxIDs, tc.wantPolls)
			}
		})
	}
}

func TestFileReadWrite(t *testing.T) {
	r := newRunner(t)
	r.stdin = "file contents"
	if res := r.run("file", "write", r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("write: %+v", res)
	}
	res := r.run("--format", "json", "file", "read", r.f.sb, "/tmp/x")
	if res.code != 0 || res.stdout != "file contents" {
		t.Fatalf("read: %+v", res)
	}
	to := filepath.Join(t.TempDir(), "out")
	if res := r.run("file", "read", "--to", to, r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("read --to: %+v", res)
	}
	if b, _ := os.ReadFile(to); string(b) != "file contents" {
		t.Fatalf("--to content %q", b)
	}
	if res := r.run("file", "read", r.f.sb, "/missing"); res.code != ExitError || !strings.Contains(res.stderr, "not_found") {
		t.Fatalf("missing: %+v", res)
	}
}

const invalidGuestPathStderr = "error: invalid path: must be an absolute guest path\nRun 'ownsand help' for usage.\n"

func TestFileReadInvalidGuestPathBeforeSettingUpDestination(t *testing.T) {
	r := newRunner(t)
	to := filepath.Join(t.TempDir(), "missing", "out.txt")
	res := r.run("--no-color", "file", "read", r.f.sb, "relative.txt", "--to", to)
	if res != (result{code: ExitUsage, stderr: invalidGuestPathStderr}) {
		t.Errorf("want an invalid guest path error before setting up the destination, got %+v", res)
	}
	if calls := r.f.callNames(); len(calls) != 0 {
		t.Errorf("API received calls for an invalid guest path: %v", calls)
	}
}

// TestFileReadShortStdoutWriteExitsWithError checks that a stdout that
// accepts fewer bytes than offered, without an error, fails the raw output.
func TestFileReadShortStdoutWriteExitsWithError(t *testing.T) {
	r := newRunner(t)
	r.f.files["/tmp/x"] = []byte("file contents")
	stdout := outputWriterFunc(func(p []byte) (int, error) { return len(p) - 1, nil })
	var stderr bytes.Buffer
	if code := r.runWriters(stdout, &stderr, "file", "read", r.f.sb, "/tmp/x"); code != ExitError {
		t.Errorf("exit %d, want %d", code, ExitError)
	}
	if got := stderr.String(); !strings.Contains(got, io.ErrShortWrite.Error()) {
		t.Errorf("stderr %q, want the short write error", got)
	}
}

// TestFileGuestPathValidatedBeforeCredentials checks that file read and file
// write reject a relative guest path with the same usage error whether or not
// credentials exist, and before any API call or local file access.
func TestFileGuestPathValidatedBeforeCredentials(t *testing.T) {
	for _, withCredentials := range []bool{true, false} {
		for _, cmd := range []string{"read", "write"} {
			name := cmd + "/no-credentials"
			if withCredentials {
				name = cmd + "/credentials"
			}
			t.Run(name, func(t *testing.T) {
				r := newRunner(t)
				if !withCredentials {
					delete(r.env, ownsand.EnvAPIKey)
					delete(r.env, ownsand.EnvOrganization)
				}
				local := filepath.Join(t.TempDir(), "missing", "local.txt")
				flag := "--to"
				if cmd == "write" {
					flag = "--from"
				}
				res := r.run("--no-color", "file", cmd, flag, local, r.f.sb, "relative.txt")
				if res != (result{code: ExitUsage, stderr: invalidGuestPathStderr}) {
					t.Errorf("want the invalid guest path usage error, got %+v", res)
				}
				if calls := r.f.callNames(); len(calls) != 0 {
					t.Errorf("API received calls for an invalid guest path: %v", calls)
				}
				if _, err := os.Stat(filepath.Dir(local)); !os.IsNotExist(err) {
					t.Errorf("local path was touched: %v", err)
				}
			})
		}
	}
}

// TestFileEmptyTransferPathIsUsageError checks that an explicitly empty --to or
// --from is a usage error before any credential load, API call or stream I/O,
// and that omitting the flag still selects the standard stream.
func TestFileEmptyTransferPathIsUsageError(t *testing.T) {
	for _, withCredentials := range []bool{true, false} {
		for _, tc := range []struct {
			cmd, flag string
			args      func(sb, flagArg string) []string
		}{
			{"read", "--to", func(sb, a string) []string { return []string{"file", "read", sb, "/tmp/x", a} }},
			{"write", "--from", func(sb, a string) []string { return []string{"file", "write", sb, "/tmp/x", a} }},
		} {
			for _, split := range []bool{false, true} {
				r := newRunner(t)
				if !withCredentials {
					delete(r.env, ownsand.EnvAPIKey)
					delete(r.env, ownsand.EnvOrganization)
				}
				r.f.files["/tmp/x"] = []byte("secret contents")
				r.stdin = "data"
				args := tc.args(r.f.sb, tc.flag+"=")
				if split {
					args = append(tc.args(r.f.sb, tc.flag), "")
				}
				res := r.run(append([]string{"--no-color"}, args...)...)
				if res.code != ExitUsage || res.stdout != "" || !strings.Contains(res.stderr, tc.flag+" must not be empty") {
					t.Errorf("%s %v credentials=%v: got %+v", tc.cmd, args, withCredentials, res)
				}
				if calls := r.f.callNames(); len(calls) != 0 {
					t.Errorf("%s %v: API received calls: %v", tc.cmd, args, calls)
				}
			}
		}
	}
	r := newRunner(t)
	r.f.files["/tmp/x"] = []byte("from omitted")
	if res := r.run("file", "read", r.f.sb, "/tmp/x"); res.code != ExitOK || res.stdout != "from omitted" {
		t.Errorf("omitted --to must write to stdout: %+v", res)
	}
	r.stdin = "from stdin"
	if res := r.run("file", "write", r.f.sb, "/tmp/y"); res.code != ExitOK {
		t.Errorf("omitted --from must read stdin: %+v", res)
	}
	if got := string(r.f.files["/tmp/y"]); got != "from stdin" {
		t.Errorf("uploaded %q, want stdin contents", got)
	}
}

func TestFileReadDotDotAfterMissingDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows can normalize user-typed paths before lookup")
	}
	r := newRunner(t)
	r.f.files["/tmp/x"] = []byte("downloaded contents")
	for _, tc := range []struct {
		name  string
		dir   string
		file  string
		guest string
	}{
		{name: "missing directory", dir: "missing", file: "out.txt", guest: "/tmp/x"},
		{name: "dangling directory link", dir: "dangling-link", file: "out.txt", guest: "/tmp/x"},
		{name: "existing ancestor file", dir: "missing", file: "existing.txt", guest: "/tmp/x"},
		{name: "missing guest file", dir: "missing", file: "out.txt", guest: "/missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			var wantEntries []string
			if tc.dir == "dangling-link" {
				if err := os.Symlink("missing", filepath.Join(dir, tc.dir)); err != nil {
					t.Fatal(err)
				}
				wantEntries = append(wantEntries, tc.dir)
			}
			if tc.file == "existing.txt" {
				if err := os.WriteFile(filepath.Join(dir, tc.file), []byte("original"), 0o644); err != nil {
					t.Fatal(err)
				}
				wantEntries = append(wantEntries, tc.file)
			}

			// Keep the missing component in the path passed to the CLI.
			to := filepath.Join(dir, tc.dir) + "/../" + tc.file
			dst, err := openDownloadTarget(t.Context(), to)
			if dst != nil {
				t.Error("opening the invalid destination created a staging file")
				_ = dst.finish(errors.New("discard staging file"))
			}
			var pathErr *os.PathError
			if !errors.Is(err, os.ErrNotExist) || !errors.As(err, &pathErr) || pathErr.Op != "open" {
				t.Errorf("openDownloadTarget: got %v, want a local open error wrapping os.ErrNotExist", err)
			}

			before := len(r.f.callNames())
			res := r.run("file", "read", "--to", to, r.f.sb, tc.guest)
			if res.code != ExitError || !strings.Contains(res.stderr, "open "+filepath.Join(dir, tc.dir)+"/../.ownsand-") {
				t.Errorf("read --to: got %+v, want a local staging open error", res)
			}
			for _, call := range r.f.callNames()[before:] {
				if call == "AuthorizeRelay" || call == "ReadFile" {
					t.Errorf("sent %s for an invalid local destination", call)
				}
			}
			if entries := mustReadDir(t, dir); !slices.Equal(entries, wantEntries) {
				t.Errorf("destination directory entries: got %v, want %v", entries, wantEntries)
			}
			if tc.file == "existing.txt" {
				if b, err := os.ReadFile(filepath.Join(dir, tc.file)); err != nil || string(b) != "original" {
					t.Errorf("ancestor file: got %q, %v, want original contents", b, err)
				}
			}
		})
	}
}

func TestFileReadBareDestination(t *testing.T) {
	r := newRunner(t)
	r.f.files["/tmp/x"] = []byte("downloaded contents")
	dir := t.TempDir()
	t.Chdir(dir)
	if res := r.run("file", "read", "--to", "out.txt", r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("read --to: %+v", res)
	}
	if b, err := os.ReadFile("out.txt"); err != nil || string(b) != "downloaded contents" {
		t.Fatalf("destination content %q, %v", b, err)
	}
	if entries := mustReadDir(t, dir); !slices.Equal(entries, []string{"out.txt"}) {
		t.Fatalf("unexpected destination directory entries: %v", entries)
	}
}

func TestFileReadDotDotAfterDirectorySymlink(t *testing.T) {
	r := newRunner(t)
	r.f.files["/tmp/x"] = []byte("downloaded contents")
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	if err := os.MkdirAll(filepath.Join(real, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "real-link")
	if err := os.Symlink(filepath.Join(real, "sub"), link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	to := link + string(filepath.Separator) + ".." + string(filepath.Separator) + "out.txt"
	if res := r.run("file", "read", "--to", to, r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("read --to: %+v", res)
	}
	if b, err := os.ReadFile(filepath.Join(real, "out.txt")); err != nil || string(b) != "downloaded contents" {
		t.Fatalf("destination content %q, %v", b, err)
	}
	if entries := mustReadDir(t, dir); !slices.Equal(entries, []string{"real", "real-link"}) {
		t.Fatalf("unexpected ancestor directory entries: %v", entries)
	}
	if entries := mustReadDir(t, real); !slices.Equal(entries, []string{"out.txt", "sub"}) {
		t.Fatalf("unexpected destination directory entries: %v", entries)
	}
}

func TestFileReadFailureKeepsDestination(t *testing.T) {
	r := newRunner(t)
	dir := t.TempDir()
	to := filepath.Join(dir, "out")
	if err := os.WriteFile(to, []byte("previous contents"), 0o640); err != nil {
		t.Fatal(err)
	}
	// Set the exact mode after creation because the umask can mask group read.
	if runtime.GOOS != "windows" {
		if err := os.Chmod(to, 0o640); err != nil {
			t.Fatalf("set destination mode: %v", err)
		}
	}
	if res := r.run("file", "read", "--to", to, r.f.sb, "/missing"); res.code != ExitError || !strings.Contains(res.stderr, "not_found") {
		t.Fatalf("missing: %+v", res)
	}
	if b, err := os.ReadFile(to); err != nil || string(b) != "previous contents" {
		t.Fatalf("a failed read changed the destination: %q %v", b, err)
	}
	r.stdin = "new contents"
	if res := r.run("file", "write", r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("write: %+v", res)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(to, link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if res := r.run("file", "read", "--to", link, r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("read --to: %+v", res)
	}
	if b, _ := os.ReadFile(to); string(b) != "new contents" {
		t.Fatalf("--to content %q", b)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the download replaced the symbolic link")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(to)
		if err != nil {
			t.Fatalf("stat destination: %v", err)
		}
		if info.Mode().Perm() != 0o640 {
			t.Fatalf("the download changed the mode to %v", info.Mode().Perm())
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("temporary files left: %v", entries)
	}
}

func TestFileReadPartialFailureKeepsDestination(t *testing.T) {
	r := newRunner(t)
	dir := t.TempDir()
	to := filepath.Join(dir, "out")
	const previous = "previous contents"
	if err := os.WriteFile(to, []byte(previous), 0o600); err != nil {
		t.Fatal(err)
	}
	res := r.run("--no-color", "file", "read", "--to", to, r.f.sb, "/tmp/fail-after-chunk")
	if res.code != ExitError || res.stderr != "error: aborted: fixture failed after chunk\n" {
		t.Fatalf("partial read: %+v", res)
	}
	if b, err := os.ReadFile(to); err != nil || string(b) != previous {
		t.Errorf("a failed read changed the destination: %q, %v", b, err)
	}
	if entries := mustReadDir(t, dir); !slices.Equal(entries, []string{"out"}) {
		t.Errorf("unexpected destination directory entries: %v", entries)
	}
}

func TestFileReadDanglingSymlink(t *testing.T) {
	r := newRunner(t)
	r.stdin = "downloaded contents"
	if res := r.run("file", "write", r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("write: %+v", res)
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if res := r.run("file", "read", "--to", link, r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("read --to: %+v", res)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the download replaced the dangling symbolic link")
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "downloaded contents" {
		t.Fatalf("target content %q %v", b, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Fatalf("temporary files left: %v", entries)
	}

	// A relative link in a chain resolves against the directory of the link.
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(sub, "inner")
	if err := os.Symlink(filepath.Join("..", "chain-target"), inner); err != nil {
		t.Skipf("symlink: %v", err)
	}
	outer := filepath.Join(dir, "outer")
	if err := os.Symlink(inner, outer); err != nil {
		t.Fatal(err)
	}
	if res := r.run("file", "read", "--to", outer, r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("read --to chain: %+v", res)
	}
	for _, l := range []string{outer, inner} {
		if info, err := os.Lstat(l); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("the download replaced the symbolic link %s", l)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "chain-target")); err != nil || string(b) != "downloaded contents" {
		t.Fatalf("chain target content %q %v", b, err)
	}
}

func TestFileReadDanglingSymlinkThroughSymlinkedDirectory(t *testing.T) {
	r := newRunner(t)
	r.stdin = "downloaded contents"
	if res := r.run("file", "write", r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("write: %+v", res)
	}
	// alias -> real/sub and real/sub/link -> ../target: the target of link is
	// real/target. A lexical join would pick the unrelated file "target" that
	// lies beside alias.
	dir := t.TempDir()
	sub := filepath.Join(dir, "real", "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("real", "sub"), filepath.Join(dir, "alias")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if err := os.Symlink(filepath.Join("..", "target"), filepath.Join(sub, "link")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	unrelated := filepath.Join(dir, "target")
	if err := os.WriteFile(unrelated, []byte("unrelated"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := r.run("file", "read", "--to", filepath.Join(dir, "alias", "link"), r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("read --to: %+v", res)
	}
	if b, err := os.ReadFile(unrelated); err != nil || string(b) != "unrelated" {
		t.Fatalf("the download changed an unrelated file: %q %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "real", "target")); err != nil || string(b) != "downloaded contents" {
		t.Fatalf("target content %q %v", b, err)
	}
	if info, err := os.Lstat(filepath.Join(sub, "link")); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the download replaced the symbolic link")
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "real")); len(entries) != 2 {
		t.Fatalf("temporary files left: %v", entries)
	}
}

func TestFileReadRootRelativeDanglingSymlink(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows volume-rooted symbolic links")
	}

	for _, tc := range []struct {
		name     string
		target   string
		want     string
		relative bool
		sibling  bool
		chain    bool
		alias    bool
	}{
		{name: "absolute", target: `sub\out.txt`, want: `sub\out.txt`},
		{name: "unrelated sibling", target: `sub\out.txt`, want: `sub\out.txt`, sibling: true},
		{name: "relative", target: `sub\out.txt`, want: `sub\out.txt`, relative: true},
		{name: "chain", target: `sub\out.txt`, want: `sub\out.txt`, chain: true},
		{name: "directory symlink before dot dot", target: `alias\..\out.txt`, want: `real\out.txt`, alias: true},
		{name: "missing directory before dot dot", target: `sub\missing\..\out.txt`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			makeLink := func(target, path string) {
				t.Helper()
				const privilegeNotHeld = syscall.Errno(1314) // Windows ERROR_PRIVILEGE_NOT_HELD.
				if err := os.Symlink(target, path); errors.Is(err, privilegeNotHeld) {
					t.Skipf("symlink: %v", err)
				} else if err != nil {
					t.Fatal(err)
				}
			}
			dir := t.TempDir()
			volume := filepath.VolumeName(dir)
			if volume == "" {
				t.Fatalf("temporary directory %q has no volume", dir)
			}
			linkDir := filepath.Join(dir, "links")
			for _, d := range []string{linkDir, filepath.Join(dir, "sub")} {
				if err := os.Mkdir(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}

			// Append the target without cleaning any intermediate components.
			root := strings.TrimPrefix(dir, volume) + `\`
			target := root + tc.target
			link := filepath.Join(linkDir, "link")
			links := []string{link}
			if tc.chain {
				inner := filepath.Join(dir, "sub", "inner")
				makeLink(target, inner)
				links = append(links, inner)
				target = root + `sub\inner`
			}
			makeLink(target, link)
			if stored, err := os.Readlink(link); err != nil || stored != target {
				t.Fatalf("stored target %q, %v, want %q", stored, err, target)
			}
			if tc.alias {
				sub := filepath.Join(dir, "real", "sub")
				if err := os.MkdirAll(sub, 0o755); err != nil {
					t.Fatal(err)
				}
				makeLink(sub, filepath.Join(dir, "alias"))
			}

			// Mirror the full volume-rooted suffix under the link directory.
			// This is the unrelated path the old resolution would overwrite.
			wrong := filepath.Join(linkDir, target[1:])
			if tc.sibling {
				if err := os.MkdirAll(filepath.Dir(wrong), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(wrong, []byte("unrelated"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := os.Stat(link); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("expected a dangling link, got %v", err)
			}

			to := link
			if tc.relative {
				t.Chdir(dir)
				to = filepath.Join("links", "link")
			}
			if tc.want == "" {
				if _, err := resolveMissingTarget(to); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("resolveMissingTarget: %v, want an error wrapping os.ErrNotExist", err)
				}
			}

			r := newRunner(t)
			const contents = "downloaded contents"
			r.f.files["/tmp/x"] = []byte(contents)
			res := r.run("file", "read", "--to", to, r.f.sb, "/tmp/x")
			if tc.want == "" {
				if res.code != ExitError {
					t.Fatalf("read through missing directory: %+v", res)
				}
				if entries := mustReadDir(t, filepath.Join(dir, "sub")); len(entries) != 0 {
					t.Fatalf("failed download changed the target directory: %v", entries)
				}
			} else {
				if res.code != 0 {
					t.Fatalf("read --to: %+v", res)
				}
				if b, err := os.ReadFile(filepath.Join(dir, tc.want)); err != nil || string(b) != contents {
					t.Fatalf("target content %q, %v", b, err)
				}
				if !tc.alias {
					if b, err := os.ReadFile(link); err != nil || string(b) != contents {
						t.Fatalf("read through link: %q, %v", b, err)
					}
				}
			}
			if tc.sibling {
				if b, err := os.ReadFile(wrong); err != nil || string(b) != "unrelated" {
					t.Fatalf("unrelated file content %q, %v", b, err)
				}
			} else if entries := mustReadDir(t, linkDir); !slices.Equal(entries, []string{"link"}) {
				t.Fatalf("unexpected link directory entries: %v", entries)
			}
			if tc.alias || tc.want == "" {
				cleaned := filepath.Join(volume, target)
				if _, err := os.Lstat(cleaned); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("expected the lexically cleaned path %q to stay absent, got %v", cleaned, err)
				}
			}
			for _, path := range links {
				if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink == 0 {
					t.Fatalf("expected %s to remain a symlink, got %v, %v", path, info, err)
				}
			}
			if err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
				if err == nil && strings.HasPrefix(entry.Name(), ".ownsand-") {
					t.Errorf("temporary file remains: %s", path)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFileReadDanglingSymlinkMissingDirectory(t *testing.T) {
	r := newRunner(t)
	r.stdin = "downloaded contents"
	if res := r.run("file", "write", r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("write: %+v", res)
	}
	dir := t.TempDir()
	link := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "missing", "target"), link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if res := r.run("file", "read", "--to", link, r.f.sb, "/tmp/x"); res.code == 0 {
		t.Fatalf("read --to a link into a missing directory succeeded: %+v", res)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the failed download replaced the symbolic link")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("temporary files left: %v", entries)
	}
}

func TestFileReadDanglingSymlinkDotDotAfterSymlink(t *testing.T) {
	r := newRunner(t)
	r.stdin = "downloaded contents"
	if res := r.run("file", "write", r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("write: %+v", res)
	}
	// alias -> real/sub and link -> alias/../out.txt: the kernel resolves
	// alias first and applies ".." to real/sub, so the target of link is
	// real/out.txt. A lexical clean would pick the unrelated path "out.txt"
	// beside link.
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "real", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("real", "sub"), filepath.Join(dir, "alias")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	link := filepath.Join(dir, "link")
	// Build the target without filepath.Join, which would clean it.
	if err := os.Symlink("alias"+string(filepath.Separator)+".."+string(filepath.Separator)+"out.txt", link); err != nil {
		t.Fatal(err)
	}
	if res := r.run("file", "read", "--to", link, r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("read --to: %+v", res)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "real", "out.txt")); err != nil || string(b) != "downloaded contents" {
		t.Fatalf("target content %q %v", b, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "out.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the download created the lexically cleaned path: %v", err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the download replaced the symbolic link")
	}
	for _, d := range []string{dir, filepath.Join(dir, "real")} {
		for _, e := range mustReadDir(t, d) {
			if strings.HasSuffix(e, ".tmp") {
				t.Fatalf("temporary file left in %s: %s", d, e)
			}
		}
	}
}

func TestFileReadDanglingSymlinkDotDotAfterMissingDirectory(t *testing.T) {
	r := newRunner(t)
	r.stdin = "downloaded contents"
	if res := r.run("file", "write", r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("write: %+v", res)
	}
	// missing does not exist, so the kernel fails the lookup of
	// missing/../out.txt. A lexical clean would turn it into out.txt beside
	// the link and create that file. Windows path handling cleans the path
	// that way, so the CLI must reject the missing directory itself.
	dir := t.TempDir()
	link := filepath.Join(dir, "link")
	// Build the target without filepath.Join, which would clean it.
	if err := os.Symlink("missing"+string(filepath.Separator)+".."+string(filepath.Separator)+"out.txt", link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if _, err := resolveMissingTarget(link); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("resolve a link through a missing directory: %v, want an error that wraps os.ErrNotExist", err)
	}
	if res := r.run("file", "read", "--to", link, r.f.sb, "/tmp/x"); res.code == 0 {
		t.Fatalf("read --to a link through a missing directory succeeded: %+v", res)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the failed download replaced the symbolic link")
	}
	if entries := mustReadDir(t, dir); len(entries) != 1 {
		t.Fatalf("the failed download changed the directory: %v", entries)
	}
}

func mustReadDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestFileReadSymlinkLoop(t *testing.T) {
	r := newRunner(t)
	r.stdin = "downloaded contents"
	if res := r.run("file", "write", r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("write: %+v", res)
	}
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	if err := os.Symlink(b, a); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if err := os.Symlink(a, b); err != nil {
		t.Fatal(err)
	}
	if res := r.run("file", "read", "--to", a, r.f.sb, "/tmp/x"); res.code == 0 {
		t.Fatalf("read --to a link loop succeeded: %+v", res)
	}
	if info, err := os.Lstat(a); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the failed download replaced the symbolic link")
	}
}

func TestListOutputAndColor(t *testing.T) {
	r := newRunner(t)
	res := r.run("api-key", "list")
	if res.code != 0 || !strings.Contains(res.stdout, "ci") || !strings.Contains(res.stderr, "--page-token next") {
		t.Fatalf("%+v", res)
	}
	res = r.run("sandbox", "get", "bad")
	if !strings.Contains(res.stderr, ansiRed) {
		t.Fatalf("color is on by default: %q", res.stderr)
	}
	res = r.run("--no-color", "sandbox", "get", "bad")
	if strings.Contains(res.stderr, "\x1b[") {
		t.Fatalf("--no-color: %q", res.stderr)
	}
	r.env[EnvNoColor] = "1"
	res = r.run("sandbox", "get", "bad")
	if strings.Contains(res.stderr, "\x1b[") {
		t.Fatalf("NO_COLOR: %q", res.stderr)
	}
	// An empty NO_COLOR counts as unset, so color stays on.
	r.env[EnvNoColor] = ""
	res = r.run("sandbox", "get", "bad")
	if !strings.Contains(res.stderr, ansiRed) {
		t.Fatalf("an empty NO_COLOR must keep color: %q", res.stderr)
	}
	// --no-color still wins over an empty NO_COLOR.
	res = r.run("--no-color", "sandbox", "get", "bad")
	if strings.Contains(res.stderr, "\x1b[") {
		t.Fatalf("--no-color with an empty NO_COLOR: %q", res.stderr)
	}
}

func TestListOutputWithOptionTerminator(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		wantCode int
		wantJSON bool
	}{
		{"root terminator before global flag", []string{"--", "org", "list", "--format", "json"}, ExitUsage, false},
		{"root terminator before command flag", []string{"--", "org", "list", "--page-size", "1"}, ExitUsage, false},
		{"root terminator before help flag", []string{"--", "org", "list", "--help"}, ExitUsage, false},
		{"literal second dash dash", []string{"--", "org", "list", "--"}, ExitUsage, false},
		{"command terminator", []string{"org", "list", "--", "--format", "json"}, ExitUsage, false},
		{"root terminator before command words", []string{"--", "org", "list"}, ExitOK, false},
		{"global flag before root terminator", []string{"--format", "json", "--", "org", "list"}, ExitOK, true},
		{"global flag after command words", []string{"org", "list", "--format", "json"}, ExitOK, true},
		{"dash dash as flag value", []string{"--org", "--", "org", "list", "--format", "json"}, ExitOK, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRunner(t)
			res := r.run(tc.args...)
			if res.code != tc.wantCode {
				t.Fatalf("%v: got %+v, want exit %d", tc.args, res, tc.wantCode)
			}
			calls := r.f.callNames()
			if tc.wantCode == ExitUsage {
				if res.stdout != "" || !strings.Contains(res.stderr, "usage: ownsand org list [flags]") || len(calls) != 0 {
					t.Fatalf("%v: got %+v and RPCs %v, want an org list usage error and no RPCs", tc.args, res, calls)
				}
				return
			}
			if !strings.Contains(res.stdout, "acme") || json.Valid([]byte(res.stdout)) != tc.wantJSON ||
				!slices.Equal(calls, []string{"ListOrganizations"}) {
				t.Fatalf("%v: got %+v and RPCs %v, want org list output (JSON=%t) from one ListOrganizations RPC", tc.args, res, calls, tc.wantJSON)
			}
		})
	}
}

func TestVerboseLogsNeverContainSecretsOrContent(t *testing.T) {
	r := newRunner(t)
	res := r.run("--verbose", "--no-color", "sandbox", "exec", r.f.sb, "--", "echo-verbose", "topsecret-arg")
	if res.code != ExitOK {
		t.Fatalf("%+v", res)
	}
	var payloadCount int
	var sawRPCLog bool
	for line := range strings.SplitAfterSeq(res.stderr, "\n") {
		if line == verboseStderrPayload {
			payloadCount++
			continue
		}
		sawRPCLog = sawRPCLog || strings.Contains(line, "ownsand rpc")
		for _, marker := range []string{"osk_testkey", "topsecret-arg", verboseStderrMarker} {
			if strings.Contains(line, marker) {
				t.Errorf("verbose log contains %q: %q", marker, line)
			}
		}
	}
	if payloadCount != 1 {
		t.Errorf("guest stderr payload occurred %d times, want 1: %q", payloadCount, res.stderr)
	}
	if !sawRPCLog {
		t.Errorf("missing verbose RPC diagnostic: %q", res.stderr)
	}
}

func TestExecExitStatusTable(t *testing.T) {
	code := func(v int64) *int64 { return &v }
	sig := func(v int32) *int32 { return &v }
	cases := []struct {
		res  *ownsand.ExecResult
		err  error
		want int
	}{
		{&ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: code(0)}, nil, 0},
		{&ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: code(-1)}, nil, 255},
		{&ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: code(3221225477)}, nil, 255},
		{&ownsand.ExecResult{Kind: ownsand.ExecResultExited, Signal: sig(200)}, nil, 255},
		{&ownsand.ExecResult{Kind: ownsand.ExecResultExited, Signal: sig(15), TimedOut: true}, nil, 124},
		{&ownsand.ExecResult{Kind: ownsand.ExecResultSandboxEnded, Incomplete: true}, nil, 255},
		{nil, io.ErrUnexpectedEOF, 255},
	}
	for i, c := range cases {
		if got := execExitStatus(c.res, c.err); got != c.want {
			t.Errorf("case %d: %d, want %d", i, got, c.want)
		}
	}
}

func TestExecArgumentForms(t *testing.T) {
	r := newRunner(t)
	// The override differs from OWNSAND_ORG, so an ignored --org is visible.
	overrideOrg := newID(t)
	for i, tc := range []struct {
		args       []string
		timeout    *durationpb.Duration
		env        map[string]string
		workingDir string
		org        string // Empty expects OWNSAND_ORG.
	}{
		{args: []string{"sandbox", "exec", r.f.sb, "--", "echo", "-n", "x"}},
		{
			args:    []string{"sandbox", "exec", "--timeout", "1m", r.f.sb, "echo", "-n", "x"},
			timeout: durationpb.New(time.Minute),
		},
		{
			args: []string{"sandbox", "exec", r.f.sb, "--env", "A=B", "echo", "-n", "x"},
			env:  map[string]string{"A": "B"},
		},
		{
			args:       []string{"--org", overrideOrg, "sandbox", "exec", r.f.sb, "--cwd", "/", "--", "echo", "-n", "x"},
			workingDir: "/",
			org:        overrideOrg,
		},
		{args: []string{"--", "sandbox", "exec", r.f.sb, "--", "echo", "-n", "x"}},
	} {
		res := r.run(tc.args...)
		if res.code != 0 || res.stdout != "-n x\n" {
			t.Errorf("%v: %+v", tc.args, res)
		}
		r.f.mu.Lock()
		count := len(r.f.execRequests)
		if count != i+1 {
			r.f.mu.Unlock()
			t.Fatalf("%v: got %d cumulative relay exec requests, want %d", tc.args, count, i+1)
		}
		req := r.f.execRequests[i]
		r.f.mu.Unlock()
		if got := req.GetSandboxId(); got != r.f.sb {
			t.Errorf("%v: relay sandbox ID = %q, want %q", tc.args, got, r.f.sb)
		}
		wantOrg := cmp.Or(tc.org, r.env[ownsand.EnvOrganization])
		if got := req.GetOrganizationId(); got != wantOrg {
			t.Errorf("%v: relay organization ID = %q, want %q", tc.args, got, wantOrg)
		}
		if got := req.GetTimeout(); !proto.Equal(got, tc.timeout) {
			t.Errorf("%v: relay timeout = %v, want %v", tc.args, got, tc.timeout)
		}
		if got := req.GetEnv(); !maps.Equal(got, tc.env) {
			t.Errorf("%v: relay environment = %v, want %v", tc.args, got, tc.env)
		}
		if got := req.GetWorkingDirectory(); got != tc.workingDir {
			t.Errorf("%v: relay working directory = %q, want %q", tc.args, got, tc.workingDir)
		}
	}
}

func TestLogtoScopesAlwaysIncludeRequiredScope(t *testing.T) {
	if got := logtoScopes(""); !slices.Equal(got, []string{RequiredLogtoScope}) {
		t.Fatalf("logtoScopes(\"\") = %v", got)
	}
	if got := logtoScopes(" extra:one  extra:two "); !slices.Equal(got, []string{RequiredLogtoScope, "extra:one", "extra:two"}) {
		t.Fatalf("logtoScopes(extra) = %v", got)
	}
}

// TestFileReadLongDestinationName checks that the staging file name does not
// depend on the destination name, so names at the filesystem limit work.
func TestFileReadLongDestinationName(t *testing.T) {
	probe := t.TempDir()
	if f, err := os.Create(filepath.Join(probe, strings.Repeat("p", 255))); err != nil {
		t.Skipf("the temporary directory cannot hold a 255-byte name: %v", err)
	} else {
		_ = f.Close()
	}
	r := newRunner(t)
	r.stdin = "sandbox bytes"
	if res := r.run("file", "write", r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("write: %+v", res)
	}
	names := map[string]string{
		"255":       strings.Repeat("a", 255),
		"234":       strings.Repeat("b", 234),
		"multibyte": strings.Repeat("é", 120), // 240 bytes
		"multi238":  strings.Repeat("é", 119), // 238 bytes
	}
	for label, name := range names {
		t.Run(label+"/new", func(t *testing.T) {
			dir := t.TempDir()
			to := filepath.Join(dir, name)
			if res := r.run("file", "read", "--to", to, r.f.sb, "/tmp/x"); res.code != 0 {
				t.Fatalf("read --to: %+v", res)
			}
			if b, _ := os.ReadFile(to); string(b) != "sandbox bytes" {
				t.Fatalf("content %q", b)
			}
			if entries, _ := os.ReadDir(dir); len(entries) != 1 {
				t.Fatalf("temporary files left: %v", entries)
			}
		})
		t.Run(label+"/existing", func(t *testing.T) {
			dir := t.TempDir()
			to := filepath.Join(dir, name)
			if err := os.WriteFile(to, []byte("previous"), 0o640); err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS != "windows" {
				if err := os.Chmod(to, 0o640); err != nil {
					t.Fatalf("set destination mode: %v", err)
				}
			}
			if res := r.run("file", "read", "--to", to, r.f.sb, "/missing"); res.code != ExitError {
				t.Fatalf("missing: %+v", res)
			}
			if b, _ := os.ReadFile(to); string(b) != "previous" {
				t.Fatalf("a failed read changed the destination: %q", b)
			}
			if res := r.run("file", "read", "--to", to, r.f.sb, "/tmp/x"); res.code != 0 {
				t.Fatalf("read --to: %+v", res)
			}
			if b, _ := os.ReadFile(to); string(b) != "sandbox bytes" {
				t.Fatalf("content %q", b)
			}
			if runtime.GOOS != "windows" {
				info, err := os.Stat(to)
				if err != nil {
					t.Fatalf("stat destination: %v", err)
				}
				if info.Mode().Perm() != 0o640 {
					t.Fatalf("mode %v", info.Mode().Perm())
				}
			}
			if entries, _ := os.ReadDir(dir); len(entries) != 1 {
				t.Fatalf("temporary files left: %v", entries)
			}
		})
	}
	t.Run("link to long target", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, strings.Repeat("t", 255))
		if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "link")
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlink: %v", err)
		}
		if res := r.run("file", "read", "--to", link, r.f.sb, "/tmp/x"); res.code != 0 {
			t.Fatalf("read --to: %+v", res)
		}
		if b, _ := os.ReadFile(target); string(b) != "sandbox bytes" {
			t.Fatalf("content %q", b)
		}
		if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatal("the download replaced the symbolic link")
		}
	})
	t.Run("name over the limit", func(t *testing.T) {
		// The operating systems report an over-limit name with different
		// errors (ENAMETOOLONG on Linux and macOS, ERROR_INVALID_NAME on
		// Windows), so expect the error that the platform reports when the
		// test creates such a file itself.
		over := strings.Repeat("a", 256)
		var want *os.PathError
		if f, err := os.Create(filepath.Join(probe, over)); err == nil {
			_ = f.Close()
			t.Skip("the temporary directory accepts a 256-byte name")
		} else if !errors.As(err, &want) {
			t.Fatalf("create an over-limit name: %v", err)
		}
		dir := t.TempDir()
		res := r.run("file", "read", "--to", filepath.Join(dir, over), r.f.sb, "/tmp/x")
		if res.code != ExitError || !strings.Contains(res.stderr, want.Err.Error()) {
			t.Fatalf("over limit: %+v, want an error that contains %q", res, want.Err.Error())
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Fatalf("files created: %v", entries)
		}
	})
}

// TestOutOfRangeInt32FlagsAreUsageErrors covers values that a 64-bit int flag
// would accept and the int32 request field would silently wrap (4294967297
// becomes 1). --vcpu-overcommit is covered by TestDeviceSetLimitsOvercommitFlag
// instead: its overflow is reported as an invalid percentage.
func TestOutOfRangeInt32FlagsAreUsageErrors(t *testing.T) {
	const wrapping = "4294967297"
	const firstOverflow = "2147483648"
	createBase := []string{"sandbox", "create", "--image", "linux", "--idle-ttl", "10m", "--max-ttl", "1h", "--memory", "512", "--disk", "5"}
	for _, c := range []struct {
		flag string
		args []string
	}{
		{"vcpu", append(slices.Clone(createBase), "--vcpu", wrapping)},
		{"vcpu", append(slices.Clone(createBase), "--vcpu", firstOverflow)},
		{"vcpu", []string{"device", "set-limits", "01900000-0000-7000-8000-000000000001", "--memory", "1", "--disk", "1", "--vcpu", wrapping}},
		{"page-size", []string{"org", "list", "--page-size", wrapping}},
		{"page-size", []string{"member", "list", "--page-size", firstOverflow}},
		{"page-size", []string{"member", "invitations", "--page-size", wrapping}},
		{"page-size", []string{"device", "list", "--page-size", wrapping}},
		{"page-size", []string{"enrollment-token", "list", "--page-size", wrapping}},
		{"page-size", []string{"api-key", "list", "--page-size", wrapping}},
		{"page-size", []string{"sandbox", "list", "--page-size", wrapping}},
		{"page-size", []string{"snapshot", "list", "--page-size", wrapping}},
		{"page-size", []string{"template", "list", "--page-size", wrapping}},
	} {
		r := newRunner(t)
		res := r.run(c.args...)
		if res.code != ExitUsage || !strings.Contains(res.stderr, "-"+c.flag) || !strings.Contains(res.stderr, "out of range") {
			t.Errorf("%v: %+v", c.args, res)
		}
		if calls := r.f.callNames(); len(calls) != 0 {
			t.Errorf("%v: sent %v for an out-of-range value", c.args, calls)
		}
	}
}

func TestInt32FlagBoundariesAreAccepted(t *testing.T) {
	r := newRunner(t)
	if res := r.run("org", "list", "--page-size", "2147483647"); res.code != 0 {
		t.Fatalf("largest page size: %+v", res)
	}
	// The SDK accepts any positive vCPU count and the fake server creates the
	// sandbox, so the command must succeed and send exactly one request whose
	// vCPU count is the largest int32 value, unwrapped.
	if res := r.run("sandbox", "create", "--image", "linux", "--idle-ttl", "10m", "--max-ttl", "1h", "--vcpu", "2147483647", "--memory", "512", "--disk", "5"); res.code != ExitOK {
		t.Fatalf("create with the largest vCPU: %+v", res)
	}
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	if len(r.f.listOrgPageSizes) != 1 || r.f.listOrgPageSizes[0] != 2147483647 {
		t.Fatalf("captured ListOrganizations page sizes %v, want exactly [2147483647]", r.f.listOrgPageSizes)
	}
	if len(r.f.creat) != 1 {
		t.Fatalf("captured %d CreateSandbox requests, want 1", len(r.f.creat))
	}
	if got := r.f.creat[0].GetResources().GetVcpuCount(); got != 2147483647 {
		t.Fatalf("vCPU count %d, want 2147483647", got)
	}
}

func TestParseDurationDayOverflow(t *testing.T) {
	const maxDays = 106751 // floor(MaxInt64 / 24h)
	if d, err := parseDuration("max-ttl", "7d"); err != nil || d != 7*24*time.Hour {
		t.Fatalf("7d: %v, %v", d, err)
	}
	if d, err := parseDuration("max-ttl", "106751d"); err != nil || d != maxDays*24*time.Hour || d <= 0 {
		t.Fatalf("largest day count: %v, %v", d, err)
	}
	for _, s := range []string{"106752d", "213504d", "9223372036854775807d", "-106752d", "-9223372036854775808d"} {
		if d, err := parseDuration("max-ttl", s); err == nil || !strings.Contains(err.Error(), "--max-ttl") {
			t.Errorf("%s: %v, %v", s, d, err)
		}
	}
	r := newRunner(t)
	res := r.run("sandbox", "create", "--image", "linux", "--idle-ttl", "10m", "--max-ttl", "213504d", "--vcpu", "1", "--memory", "512", "--disk", "5")
	if res.code != ExitUsage || !strings.Contains(res.stderr, "invalid duration") || len(r.f.callNames()) != 0 {
		t.Fatalf("%+v %v", res, r.f.callNames())
	}
}

// TestDeviceSetLimitsPrintsLargeIntegersInFull checks that text mode prints
// the largest int32 value in decimal form, and that JSON mode keeps it too.
func TestDeviceSetLimitsPrintsLargeIntegersInFull(t *testing.T) {
	r := newRunner(t)
	args := []string{"device", "set-limits", r.f.dev, "--vcpu", "2147483647", "--memory", "1", "--disk", "1", "--vcpu-overcommit", "100"}
	res := r.run(append(args, "--no-color")...)
	if res.code != ExitOK {
		t.Fatalf("%+v", res)
	}
	for _, want := range []string{"limits.vcpu_count: 2147483647\n", "effective_vcpu_limit: 2147483647\n"} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("stdout misses %q:\n%s", want, res.stdout)
		}
	}
	if strings.Contains(res.stdout, "e+") {
		t.Errorf("exponent form in stdout:\n%s", res.stdout)
	}
	res = r.run(append(args, "--format", "json")...)
	if res.code != ExitOK {
		t.Fatalf("%+v", res)
	}
	for _, want := range []string{`"vcpu_count":2147483647`, `"effective_vcpu_limit":2147483647`} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("JSON stdout misses %q:\n%s", want, res.stdout)
		}
	}
}
