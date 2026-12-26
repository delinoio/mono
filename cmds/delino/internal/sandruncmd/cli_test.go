// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/cmds/delino/internal/signin/signintest"
	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

type fixture struct {
	t   *testing.T
	srv *sandruntest.Server
	org string
	// dir is the configuration directory of delino, and cfg the settings
	// directory of the SandRun commands in it.
	dir, cfg   string
	env        map[string]string
	wd         string
	httpClient *http.Client
}

// newFixture starts a fake sandrun-api and stores Logto tokens that the fake
// accepts, so commands run without a Logto tenant.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	srv := sandruntest.New()
	t.Cleanup(srv.Close)
	org := srv.AddOrganization("acme").GetOrganizationId()
	dir := t.TempDir()
	cfg := filepath.Join(dir, signin.SandRun.Name)
	if err := os.Mkdir(cfg, 0o700); err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, srv: srv, org: org, dir: dir, cfg: cfg, wd: t.TempDir(), env: map[string]string{
		EnvAPIURL: srv.URL, signin.EnvConfigDir: dir, EnvNoColor: "1",
	}}
	f.signIn(srv.AccessToken)
	return f
}

// signIn stores a sign-in whose access token is valid for one hour. An empty
// token stands for one that has to be refreshed.
func (f *fixture) signIn(accessToken string) {
	f.t.Helper()
	f.storeSignIn(f.dir, "session", accessToken)
}

func (f *fixture) storeSignIn(dir, session, accessToken string) {
	f.t.Helper()
	tokens := map[string]string{}
	if accessToken != "" {
		tokens[signin.SandRun.Resource] = accessToken
	}
	signintest.Store(f.t, dir, "https://logto.example.com", session, "refresh", []string{signin.SandRun.Resource}, tokens)
}

type result struct {
	code           int
	stdout, stderr string
}

func (f *fixture) run(stdin string, args ...string) result {
	f.t.Helper()
	return f.runContext(context.Background(), stdin, args...)
}

func (f *fixture) runContext(ctx context.Context, stdin string, args ...string) result {
	f.t.Helper()
	var out, errb bytes.Buffer
	code := Run(ctx, Env{
		Args: args, Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errb,
		LookupEnv:  func(k string) (string, bool) { v, ok := f.env[k]; return v, ok },
		Getwd:      func() (string, error) { return f.wd, nil },
		HTTPClient: f.httpClient,
	})
	return result{code: code, stdout: out.String(), stderr: errb.String()}
}

func (f *fixture) ok(stdin string, args ...string) result {
	f.t.Helper()
	r := f.run(stdin, args...)
	if r.code != 0 {
		f.t.Fatalf("sandrun %v exited %d: %s%s", args, r.code, r.stdout, r.stderr)
	}
	return r
}

func TestUsageErrors(t *testing.T) {
	f := newFixture(t)
	for _, args := range [][]string{
		{}, {"nope"}, {"org"}, {"org", "nope"}, {"--output", "yaml", "org", "list"},
		{"org", "create"}, {"org", "create", "a", "b"}, {"profile", "create", "--vcpu", "99999999999", "--name", "x"},
		{"profile", "create", "--name", "x", "--kind", "bad", "--os", "linux"}, {"session", "exec", "id"},
		{"session", "create", "linux", "--wait", "soon"}, {"mcp", "--pass-env", "BAD-NAME"},
	} {
		if r := f.run("", args...); r.code != ExitUsage {
			t.Errorf("sandrun %v exited %d, want 2: %s", args, r.code, r.stderr)
		}
	}
	if r := f.run("", "org", "list", "--org"); r.code != ExitUsage {
		t.Errorf("missing flag value exited %d", r.code)
	}
	if r := f.ok("", "help"); !strings.Contains(r.stdout, "session") || !strings.Contains(r.stdout, "org-settings") {
		t.Errorf("help: %s", r.stdout)
	}
	if r := f.ok("", "session", "exec", "--help"); !strings.Contains(r.stdout, "-timeout") {
		t.Errorf("subcommand help: %s", r.stdout)
	}
	// A command that needs an organization fails before any request.
	if r := f.run("", "member", "list"); r.code != ExitUsage || !strings.Contains(r.stderr, "delino sandrun org use") {
		t.Errorf("no organization: %d %s", r.code, r.stderr)
	}
}

func TestRootTerminatorUsageAndHelp(t *testing.T) {
	const (
		execUsage   = "usage: delino sandrun session exec [flags] <session-id> -- <command> [arguments]"
		statusUsage = "usage: delino sandrun status [flags]"
	)
	f := newFixture(t)
	f.env[EnvOrganization] = f.org
	attempts := 0
	f.httpClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts++
		return nil, errors.New("unexpected HTTP request")
	})}
	for _, tc := range []struct {
		name, message string
		args          []string
	}{
		{"grouped help operand", execUsage, []string{"--", "session", "exec", "--help"}},
		{"command-level exec terminator", execUsage, []string{"session", "exec", "--", "--help"}},
		{"command-specific flag operand", execUsage, []string{"--", "session", "exec", "--cwd"}},
		{"single help operand", statusUsage, []string{"--", "status", "--help"}},
		{"command-level status terminator", statusUsage, []string{"status", "--", "--help"}},
		{"global flag operands", statusUsage, []string{"--", "status", "--output", "invalid"}},
		{"command-level global flag operands", statusUsage, []string{"status", "--", "--output", "invalid"}},
		{"literal value before root terminator", statusUsage, []string{"--org", "--", "--", "status", "--help"}},
		{"terminated long help token", `unknown command "--help"`, []string{"--", "--help"}},
		{"terminated short help token", `unknown command "-h"`, []string{"--", "-h"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := f.run("", tc.args...)
			wantStderr := "error: " + tc.message + "\nRun 'delino sandrun help' for usage.\n"
			if r.code != ExitUsage || r.stdout != "" || r.stderr != wantStderr {
				t.Errorf("exit = %d, stdout = %q, stderr = %q, want exit 2, empty stdout and stderr %q",
					r.code, r.stdout, r.stderr, wantStderr)
			}
		})
	}
	for _, args := range [][]string{
		{"session", "exec", "--help"},
		{"--org", "--", "session", "exec", "--help"},
		{"status", "--help"},
	} {
		r := f.run("", args...)
		if r.code != ExitOK || r.stderr != "" || !strings.Contains(r.stdout, "Flags:") {
			t.Errorf("sandrun %v: exit = %d, stdout = %q, stderr = %q, want successful command help", args, r.code, r.stdout, r.stderr)
		}
	}
	if attempts != 0 {
		t.Errorf("attempted %d HTTP requests, want none", attempts)
	}
}

func TestRootTerminatorKeepsGlobalOptions(t *testing.T) {
	f := newFixture(t)
	const procedure = sandrunv1connect.OrganizationServiceListOrganizationsProcedure
	for i, args := range [][]string{
		{"--output", "json", "--", "org", "list"},
		{"org", "list", "--output", "json"},
	} {
		r := f.ok("", args...)
		var list struct {
			Organizations []struct {
				ID string `json:"organization_id"`
			} `json:"organizations"`
		}
		if err := json.Unmarshal([]byte(r.stdout), &list); err != nil {
			t.Fatalf("sandrun %v: decode JSON output %q: %v", args, r.stdout, err)
		}
		if r.stderr != "" || len(list.Organizations) != 1 || list.Organizations[0].ID != f.org {
			t.Errorf("sandrun %v: stdout = %q, stderr = %q, want one organization and empty stderr", args, r.stdout, r.stderr)
		}
		if got := f.srv.Calls(procedure); got != i+1 {
			t.Errorf("sandrun %v: total list RPCs = %d, want %d", args, got, i+1)
		}
	}
}

type argumentCaptureExec struct {
	sandrunv1connect.UnimplementedDevSessionServiceHandler
	requests chan *sandrunv1.ExecDevSessionRequest
}

func (h argumentCaptureExec) ExecDevSession(ctx context.Context, req *connect.Request[sandrunv1.ExecDevSessionRequest], stream *connect.ServerStream[sandrunv1.ExecDevSessionResponse]) error {
	select {
	case h.requests <- req.Msg:
	case <-ctx.Done():
		return ctx.Err()
	}
	started := &sandrunv1.DevSessionExecStarted{ExecId: req.Msg.GetExecId()}
	if err := stream.Send(&sandrunv1.ExecDevSessionResponse{Event: &sandrunv1.DevSessionExecEvent{
		Event: &sandrunv1.DevSessionExecEvent_Started{Started: started},
	}}); err != nil {
		return err
	}
	return stream.Send(&sandrunv1.ExecDevSessionResponse{Event: &sandrunv1.DevSessionExecEvent{
		Event: &sandrunv1.DevSessionExecEvent_Exited{
			Exited: &sandrunv1.DevSessionExecExited{Status: &sandrunv1.DevSessionExecExited_ExitCode{}},
		},
	}})
}

func TestRootTerminatorExecGuestArguments(t *testing.T) {
	const sessionID = "019abcde-1234-7abc-8def-012345abcdef"
	f := newFixture(t)
	requests := make(chan *sandrunv1.ExecDevSessionRequest, 1)
	_, handler := sandrunv1connect.NewDevSessionServiceHandler(argumentCaptureExec{requests: requests})
	srv := httptest.NewUnstartedServer(handler)
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(srv.Close)
	f.env[EnvAPIURL] = srv.URL
	f.env[EnvOrganization] = f.org

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for _, tc := range []struct {
		args []string
		cwd  string
	}{
		{args: []string{"--", "session", "exec", sessionID, "--", "printf", "--help"}},
		{args: []string{"session", "exec", sessionID, "--cwd", "/guest", "--", "printf", "--help"}, cwd: "/guest"},
	} {
		r := f.runContext(ctx, "", tc.args...)
		if r.code != ExitOK || r.stdout != "" || r.stderr != "" {
			t.Fatalf("sandrun %v: exit = %d, stdout = %q, stderr = %q, want success with no output",
				tc.args, r.code, r.stdout, r.stderr)
		}
		select {
		case req := <-requests:
			if req.GetDevSessionId() != sessionID || req.GetWorkingDirectory() != tc.cwd ||
				!slices.Equal(req.GetCommand(), []string{"printf", "--help"}) {
				t.Errorf("sandrun %v: session ID = %q, guest cwd = %q, guest argv = %q",
					tc.args, req.GetDevSessionId(), req.GetWorkingDirectory(), req.GetCommand())
			}
		default:
			t.Fatalf("sandrun %v: no exec RPC", tc.args)
		}
	}
}

func TestUsageErrorColor(t *testing.T) {
	const (
		rootError   = "sandrun: flag provided but not defined: -unknown"
		subError    = "org list: flag provided but not defined: -unknown"
		formatError = `unknown output format "yaml" (want text or json)`
		rootBool    = `sandrun: invalid boolean value "invalid" for -no-color: parse error`
		subBool     = `org list: invalid boolean value "invalid" for -no-color: parse error`
		usageHint   = "\nRun 'delino sandrun help' for usage.\n"
	)
	for _, tc := range []struct {
		name    string
		args    []string
		noColor *string
		red     bool
		message string
	}{
		{name: "root flag error", args: []string{"--no-color", "--unknown"}, message: rootError},
		{name: "subcommand flag error", args: []string{"org", "list", "--no-color", "--unknown"}, message: subError},
		{name: "root format error", args: []string{"--no-color", "--output", "yaml", "org", "list"}, message: formatError},
		{name: "subcommand format error", args: []string{"org", "list", "--no-color", "--output", "yaml"}, message: formatError},
		{name: "root opt-out reaches subcommand", args: []string{"--no-color", "org", "list", "--unknown"}, message: subError},
		{name: "default red", args: []string{"org", "list", "--unknown"}, red: true, message: subError},
		{name: "NO_COLOR present", args: []string{"org", "list", "--unknown"}, noColor: new("1"), message: subError},
		{name: "NO_COLOR empty", args: []string{"org", "list", "--unknown"}, noColor: new(""), red: true, message: subError},
		{name: "NO_COLOR with false flag", args: []string{"org", "list", "--no-color=false", "--unknown"}, noColor: new("1"), message: subError},
		{name: "flag after first error", args: []string{"org", "list", "--unknown", "--no-color"}, red: true, message: subError},
		{name: "flag after terminator", args: []string{"org", "list", "--", "--no-color"}, red: true, message: "usage: delino sandrun org list [flags]"},
		{name: "root invalid boolean keeps opt-out", args: []string{"--no-color", "--no-color=invalid"}, message: rootBool},
		{name: "subcommand invalid boolean keeps opt-out", args: []string{"--no-color", "org", "list", "--no-color=invalid"}, message: subBool},
		{name: "invalid boolean keeps NO_COLOR", args: []string{"org", "list", "--no-color=invalid"}, noColor: new("1"), message: subBool},
		{name: "invalid boolean keeps explicit false", args: []string{"org", "list", "--no-color=false", "--no-color=invalid"}, red: true, message: subBool},
		{name: "invalid boolean without a prior value", args: []string{"org", "list", "--no-color=invalid"}, red: true, message: subBool},
		{name: "explicit false keeps color", args: []string{"org", "list", "--no-color=false", "--unknown"}, red: true, message: subError},
		{name: "subcommand reverses root opt-out", args: []string{"--no-color", "org", "list", "--no-color=false", "--unknown"}, red: true, message: subError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			if tc.noColor == nil {
				delete(f.env, EnvNoColor)
			} else {
				f.env[EnvNoColor] = *tc.noColor
			}
			attempts := 0
			f.httpClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				attempts++
				return nil, errors.New("unexpected HTTP request")
			})}

			prefix := "error:"
			if tc.red {
				prefix = "\x1b[31merror:\x1b[0m"
			}
			wantStderr := prefix + " " + tc.message + usageHint
			r := f.run("", tc.args...)
			if r.code != ExitUsage || r.stdout != "" || r.stderr != wantStderr {
				t.Errorf("exit = %d, stdout = %q, stderr = %q, want exit %d, empty stdout, and stderr %q",
					r.code, r.stdout, r.stderr, ExitUsage, wantStderr)
			}
			if attempts != 0 {
				t.Errorf("attempted %d HTTP requests, want none", attempts)
			}
		})
	}
}

// Every command shows its operands in its help, and the usage error for
// missing or extra operands shows the same synopsis.
func TestOperandUsageMatchesHelp(t *testing.T) {
	synopses := map[string]string{
		"api-key revoke":                     "<api-key-id>",
		"github runner-groups":               "<installation-id>",
		"github set-runner-group":            "<installation-id> <github-runner-group-id>",
		"github unlink":                      "<installation-id>",
		"member remove":                      "<user-id>",
		"member revoke-invite":               "<invitation-id>",
		"member set-role":                    "<user-id>",
		"org create":                         "<name>",
		"org delete":                         "<organization-id>",
		"org use":                            "<organization-id>",
		"org-settings set-dev-session-limit": "<limit>",
		"profile delete":                     "<profile-id>",
		"profile get":                        "<profile-id>",
		"profile update":                     "<profile-id>",
		"request cancel":                     "<request-id>",
		"request get":                        "<request-id>",
		"runner delete":                      "<runner-id>",
		"runner get":                         "<runner-id>",
		"session attach":                     "<session-id> <exec-id>",
		"session create":                     "<profile-name>",
		"session delete":                     "<session-id>",
		"session download":                   "<session-id> <guest-path> <local-path>",
		"session exec":                       "<session-id> -- <command> [arguments]",
		"session get":                        "<session-id>",
		"session pause":                      "<session-id>",
		"session resume":                     "<session-id>",
		"session sync":                       "<session-id> [<local-dir>]",
		"session wait":                       "<session-id>",
	}
	var names []string
	for name := range singleCommands {
		names = append(names, name)
	}
	for group, subs := range commandTable {
		for sub := range subs {
			names = append(names, group+" "+sub)
		}
	}
	found := 0
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			synopsis, takesOperands := synopses[name]
			want := "delino sandrun " + name + " [flags]"
			if takesOperands {
				want += " " + synopsis
			}
			f := newFixture(t)
			args := strings.Fields(name)
			// "help --help" prints the root usage.
			if name != helpFlagSetName {
				for _, flagName := range []string{"--help", "-h"} {
					r := f.run("", append(args[:len(args):len(args)], flagName)...)
					if r.code != ExitOK || r.stderr != "" || !strings.HasPrefix(r.stdout, "Usage: "+want+"\n\n") {
						t.Errorf("sandrun %v %s: exit = %d, stderr = %q, stdout = %q, want the usage line %q",
							args, flagName, r.code, r.stderr, r.stdout, want)
					}
				}
			}
			if !takesOperands {
				return
			}
			// Run with no operand and with more operands than any command
			// takes. "session exec" passes extra operands to the guest.
			invalid := [][]string{args}
			if name != "session exec" {
				invalid = append(invalid, append(args[:len(args):len(args)], "a", "b", "c", "d"))
			}
			for _, a := range invalid {
				r := f.run("", a...)
				if r.code != ExitUsage || !strings.Contains(r.stderr, "usage: "+want+"\n") {
					t.Errorf("sandrun %v: exit = %d, stderr = %q, want exit %d and usage %q", a, r.code, r.stderr, ExitUsage, want)
				}
			}
		})
		if _, ok := synopses[name]; ok {
			found++
		}
	}
	if found != len(synopses) {
		t.Errorf("found %d of %d commands with operands in the command tables", found, len(synopses))
	}
}

func TestCredentialPrecedenceAndErrors(t *testing.T) {
	f := newFixture(t)
	f.ok("", "--org", f.org, "session", "list")
	if f.srv.LastCredential() != sandruntest.CredentialAccessToken {
		t.Fatal("the stored Logto token was not used")
	}
	f.env[EnvAPIKey] = f.srv.APIKey
	f.ok("", "--org", f.org, "session", "list")
	if f.srv.LastCredential() != sandruntest.CredentialAPIKey {
		t.Fatal("SANDRUN_API_KEY did not take precedence")
	}
	r := f.run("", "org", "list")
	if r.code != ExitError || !strings.Contains(r.stderr, "permission_denied") {
		t.Fatalf("org list with an API key = %d %s", r.code, r.stderr)
	}
	if strings.Contains(r.stderr, f.srv.APIKey) || strings.Contains(r.stdout, f.srv.APIKey) {
		t.Fatal("the API key was printed")
	}
	delete(f.env, EnvAPIKey)

	// Without stored tokens or an API key, the error says what to do.
	f.env[signin.EnvConfigDir] = t.TempDir()
	r = f.run("", "org", "list")
	if r.code != ExitError || !strings.Contains(r.stderr, "delino login") || !strings.Contains(r.stderr, EnvAPIKey) {
		t.Fatalf("no credential = %d %s", r.code, r.stderr)
	}
	f.env[signin.EnvConfigDir] = f.dir

	// A server error exits 1 with the Connect code.
	r = f.run("", "--org", f.org, "request", "get", "missing")
	if r.code != ExitError || !strings.Contains(r.stderr, "not_found") {
		t.Fatalf("server error = %d %s", r.code, r.stderr)
	}
	// A transport error exits 1 and reports its cause. The injected transport
	// fails the request deterministically, so no network connection is made.
	const transportMessage = "injected transport failure"
	var listOrganizationsRequests int
	f.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if !strings.HasSuffix(r.URL.Path, "/ListOrganizations") {
			t.Errorf("unexpected request %s", r.URL.Path)
			return nil, errors.New("unexpected request " + r.URL.Path)
		}
		listOrganizationsRequests++
		return nil, errors.New(transportMessage)
	})}
	r = f.run("", "org", "list")
	if r.code != ExitError || !strings.Contains(r.stderr, transportMessage) || r.stdout != "" {
		t.Fatalf("transport error = %d stdout=%q stderr=%q", r.code, r.stdout, r.stderr)
	}
	if listOrganizationsRequests != 1 {
		t.Fatalf("ListOrganizations requests = %d, want 1", listOrganizationsRequests)
	}
}

func TestCredentialInput(t *testing.T) {
	f := newFixture(t)
	r := f.ok("ownsand-key-from-stdin\n", "--org", f.org, "ownsand", "link", "--ownsand-org", "os-org")
	if _, key := f.srv.OwnSandLink(f.org); key != "ownsand-key-from-stdin" {
		t.Fatalf("stdin key = %q", key)
	}
	if strings.Contains(r.stdout+r.stderr, "ownsand-key-from-stdin") {
		t.Fatal("the credential from stdin was printed")
	}
	file := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(file, []byte("ownsand-key-from-file\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r = f.ok("", "--org", f.org, "ownsand", "link", "--ownsand-org", "os-org", "--api-key-file", file)
	if _, key := f.srv.OwnSandLink(f.org); key != "ownsand-key-from-file" {
		t.Fatalf("file key = %q", key)
	}
	if strings.Contains(r.stdout+r.stderr, "ownsand-key-from-file") {
		t.Fatal("the credential was printed")
	}
	if r := f.run("", "--org", f.org, "ownsand", "link", "--ownsand-org", "os-org"); r.code != ExitUsage {
		t.Fatalf("empty stdin = %d", r.code)
	}
	// There is no flag that takes a credential value.
	if r := f.run("", "--org", f.org, "ownsand", "link", "--ownsand-org", "os-org", "--api-key", "k"); r.code != ExitUsage {
		t.Fatalf("--api-key accepted: %d", r.code)
	}
}

func TestOutputFormats(t *testing.T) {
	f := newFixture(t)
	r := f.ok("", "org", "list")
	if !strings.Contains(r.stdout, "NAME") && !strings.Contains(r.stdout, "name") || !strings.Contains(r.stdout, "acme") {
		t.Fatalf("table = %s", r.stdout)
	}
	r = f.ok("", "--output", "json", "org", "list")
	var list struct {
		Organizations []map[string]any `json:"organizations"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &list); err != nil || len(list.Organizations) != 1 || list.Organizations[0]["organization_id"] != f.org {
		t.Fatalf("json = %s %v", r.stdout, err)
	}

	// api-key create prints only the secret on stdout in text mode.
	r = f.ok("", "--org", f.org, "api-key", "create", "--name", "agent")
	secret := strings.TrimSpace(r.stdout)
	if !strings.HasPrefix(secret, "sandrun_") || strings.Contains(r.stdout, "agent") || !strings.Contains(r.stderr, "agent") {
		t.Fatalf("secret output: stdout %q stderr %q", r.stdout, r.stderr)
	}
	r = f.ok("", "--org", f.org, "--output", "json", "api-key", "create", "--name", "agent2")
	if err := checkAPIKeyCreateJSON(r.stdout, "agent2"); err != nil {
		t.Fatalf("api-key create --output json: %v (stdout %q)", err, r.stdout)
	}
	r = f.ok("", "--org", f.org, "api-key", "list")
	if strings.Contains(r.stdout, secret) {
		t.Fatal("api-key list printed a secret")
	}

	// Color is on by default and off with --no-color or NO_COLOR.
	delete(f.env, EnvNoColor)
	if r := f.run("", "nope"); !strings.Contains(r.stderr, "\x1b[") {
		t.Fatalf("no color by default: %q", r.stderr)
	}
	if r := f.run("", "--no-color", "nope"); strings.Contains(r.stderr, "\x1b[") {
		t.Fatalf("color with --no-color: %q", r.stderr)
	}
}

func TestListHeaderColorModes(t *testing.T) {
	for _, tc := range []struct {
		command   string
		header    string
		jsonField string
	}{
		{"request", "id  kind  state  priority  profile  queued\n", "requests"},
		{"runner", "id  kind  state  os  request  device\n", "runners"},
		{"session", "id  profile  os  state  label  queued\n", "dev_sessions"},
		{"profile", "id  name  kind  os  resources  priority  warm\n", "profiles"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			f := newFixture(t)
			f.env[EnvOrganization] = f.org
			delete(f.env, EnvNoColor)
			if got := f.ok("", tc.command, "list").stdout; got != strings.ToUpper(tc.header) {
				t.Errorf("default output = %q, want %q", got, strings.ToUpper(tc.header))
			}
			if got := f.ok("", "--no-color", tc.command, "list").stdout; got != tc.header {
				t.Errorf("--no-color output = %q, want %q", got, tc.header)
			}
			f.env[EnvNoColor] = ""
			if got := f.ok("", tc.command, "list").stdout; got != strings.ToUpper(tc.header) {
				t.Errorf("empty NO_COLOR output = %q, want %q", got, strings.ToUpper(tc.header))
			}
			f.env[EnvNoColor] = "1"
			if got := f.ok("", tc.command, "list").stdout; got != tc.header {
				t.Errorf("NO_COLOR output = %q, want %q", got, tc.header)
			}
			wantJSON := `{"` + tc.jsonField + `":[]}` + "\n"
			if got := f.ok("", "--output", "json", tc.command, "list").stdout; got != wantJSON {
				t.Errorf("JSON output = %q, want %q", got, wantJSON)
			}
		})
	}
}

func TestConcurrentSessionListHeaders(t *testing.T) {
	f := newFixture(t)
	f.env[EnvOrganization] = f.org
	delete(f.env, EnvNoColor)

	for range 16 {
		t.Run("session list", func(t *testing.T) {
			t.Parallel()
			r := f.run("", "session", "list")
			const want = "ID  PROFILE  OS  STATE  LABEL  QUEUED\n"
			if r.code != ExitOK || r.stdout != want || r.stderr != "" {
				t.Errorf("session list exited %d, stdout = %q, stderr = %q, want success with %q", r.code, r.stdout, r.stderr, want)
			}
		})
	}
}

func TestEmptyJSONLists(t *testing.T) {
	f := newFixture(t)
	r := f.ok("", "--output", "json", "--org", f.org, "api-key", "list")
	if r.stdout != "{\"api_keys\":[]}\n" || r.stderr != "" {
		t.Errorf("empty API key list: stdout = %q, stderr = %q", r.stdout, r.stderr)
	}

	f.ok("", "org", "delete", f.org)
	r = f.ok("", "--output", "json", "org", "list")
	if r.stdout != "{\"organizations\":[]}\n" || r.stderr != "" {
		t.Errorf("empty organization list: stdout = %q, stderr = %q", r.stdout, r.stderr)
	}
}

func TestJSONListIncludesAllPages(t *testing.T) {
	f := newFixture(t)
	handler := connect.NewUnaryHandler(sandrunv1connect.OrganizationServiceListOrganizationsProcedure,
		func(_ context.Context, req *connect.Request[sandrunv1.ListOrganizationsRequest]) (*connect.Response[sandrunv1.ListOrganizationsResponse], error) {
			switch req.Msg.GetPageToken() {
			case "":
				return connect.NewResponse(&sandrunv1.ListOrganizationsResponse{
					Organizations: []*sandrunv1.Organization{{OrganizationId: "first", CallerRole: sandrunv1.Role_ROLE_OWNER}},
					NextPageToken: "second-page",
				}), nil
			case "second-page":
				return connect.NewResponse(&sandrunv1.ListOrganizationsResponse{
					Organizations: []*sandrunv1.Organization{{OrganizationId: "second", Name: "Dev <team>"}},
				}), nil
			default:
				return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("unexpected page token"))
			}
		})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	f.env[EnvAPIURL] = srv.URL
	f.httpClient = srv.Client()

	r := f.ok("", "--output", "json", "org", "list")
	if r.stderr != "" || !strings.HasSuffix(r.stdout, "\n") || strings.Count(r.stdout, "\n") != 1 {
		t.Fatalf("want one JSON line: stdout = %q, stderr = %q", r.stdout, r.stderr)
	}
	var got map[string][]map[string]string
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		t.Fatalf("decode list JSON %q: %v", r.stdout, err)
	}
	want := map[string][]map[string]string{
		"organizations": {
			{"organization_id": "first", "caller_role": "ROLE_OWNER"},
			{"organization_id": "second", "name": "Dev <team>"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("organization list = %s, want %v", r.stdout, want)
	}
}

func TestRunEscapesConnectErrorMessage(t *testing.T) {
	f := newFixture(t)
	f.env[EnvOrganization] = f.org
	f.srv.Fail(sandrunv1connect.DevSessionServiceGetDevSessionProcedure,
		connect.NewError(connect.CodeInternal, errors.New("sample\x1b\nmessage\u2028")))
	r := f.run("", "session", "get", "sample")
	const want = "error: internal: sample\\x1b\\nmessage\\u2028\n"
	if r.code != ExitError || r.stderr != want {
		t.Fatalf("session get exit = %d, stderr = %q, want exit %d and %q", r.code, r.stderr, ExitError, want)
	}
}

// countingTransport fails every request and counts them, so a test can prove
// that a command sent nothing.
type countingTransport struct{ requests atomic.Int32 }

func (tr *countingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tr.requests.Add(1)
	if req.Body != nil {
		req.Body.Close()
	}
	return nil, errors.New("unexpected request: " + req.Method + " " + req.URL.String())
}

func (tr *countingTransport) assertNoRequests(t *testing.T) {
	t.Helper()
	if n := tr.requests.Load(); n != 0 {
		t.Fatalf("sent %d requests, want none", n)
	}
}

// The sign-in belongs to the top level of delino. The former commands name it.
func TestSignInCommandsMoved(t *testing.T) {
	f := newFixture(t)
	for _, name := range []string{"login", "logout"} {
		if r := f.run("", name); r.code != ExitUsage || !strings.Contains(r.stderr, "run 'delino "+name+"'") {
			t.Fatalf("%s: %+v", name, r)
		}
	}
}

// An API key needs no stored sign-in, and a canceled command that needs one
// sends no request.
func TestCommandSetupSendsNoRequest(t *testing.T) {
	f := newFixture(t)
	tr := &countingTransport{}
	f.httpClient = &http.Client{Transport: tr}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if r := f.runContext(ctx, "", "org", "list"); r.code != ExitError || !strings.Contains(r.stderr, context.Canceled.Error()) {
		t.Fatalf("canceled command: %+v", r)
	}
	f.env[signin.EnvConfigDir] = t.TempDir()
	if r := f.run("", "org", "list"); r.code != ExitError || r.stderr != "error: not signed in: run 'delino login' or set SANDRUN_API_KEY\n" {
		t.Fatalf("no sign-in: %+v", r)
	}
	tr.assertNoRequests(t)
}
