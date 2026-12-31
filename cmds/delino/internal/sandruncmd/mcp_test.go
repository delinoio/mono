// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/cmds/delino/internal/signin/signintest"
	"github.com/delinoio/mono/cmds/internal/credstore"
	"github.com/delinoio/mono/go/sandrun/sandruntest"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

const unknownTransferID = "00000000-0000-4000-8000-000000000002"

// TestMCPCommand checks sign-in guidance and wait validation through an
// in-memory transport. The server writes logs to standard error.
func TestMCPCommand(t *testing.T) { //nolint:paralleltest // Not parallel: replaces mcpTransport.
	f := newFixture(t)
	f.env[signin.EnvConfigDir] = t.TempDir() // no stored tokens
	ctx, cs := startMCPCommand(t, f)
	got := mcpCommandToolError(t, ctx, cs, "transfer_status", map[string]any{
		"transfer_id": unknownTransferID, "wait_seconds": 0,
	})
	if want := checkMCPCommandUnauthenticated(t, ctx, cs); got != want {
		t.Errorf("transfer_status without credential = %q, want %q", got, want)
	}
	got = mcpCommandToolError(t, ctx, cs, "transfer_status", map[string]any{
		"transfer_id": unknownTransferID, "wait_seconds": 51,
	})
	if !strings.HasPrefix(got, "invalid_argument:") || !strings.Contains(got, "wait_seconds") {
		t.Errorf("transfer_status with invalid wait = %q", got)
	}
}

func TestMCPCommandUnknownTransferWithCredential(t *testing.T) { //nolint:paralleltest // Not parallel: replaces mcpTransport.
	for _, name := range []string{"API key", "expired Logto access token"} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			if name == "API key" {
				f.env[signin.EnvConfigDir] = t.TempDir() // no stored tokens
				f.env[EnvAPIKey] = "synthetic-key"
			} else {
				f.signIn("")
			}
			f.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				t.Errorf("unexpected HTTP request: %s %s", r.Method, r.URL.Path)
				return nil, errors.New("unexpected HTTP request")
			})}
			ctx, cs := startMCPCommand(t, f)
			got := mcpCommandToolError(t, ctx, cs, "transfer_status", map[string]any{
				"transfer_id": unknownTransferID, "wait_seconds": 0,
			})
			want := "not_found: no transfer with this transfer_id is available in this server process. The process keeps only the 64 most recent sync or download outcomes, including failures"
			if got != want {
				t.Errorf("transfer_status = %q, want %q", got, want)
			}
		})
	}
}

// TestMCPCommandUnknownTransferWithInvalidCredentialFile checks that a
// credential file without a sign-in reports how to repair it.
func TestMCPCommandUnknownTransferWithInvalidCredentialFile(t *testing.T) { //nolint:paralleltest // Not parallel: replaces mcpTransport.
	for _, content := range []string{"{}", "null"} {
		t.Run(content, func(t *testing.T) {
			f := newFixture(t)
			if err := os.WriteFile(filepath.Join(f.dir, credstore.FileName), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			f.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				t.Errorf("unexpected HTTP request: %s %s", r.Method, r.URL.Path)
				return nil, errors.New("unexpected HTTP request")
			})}
			ctx, cs := startMCPCommand(t, f)
			got := mcpCommandToolError(t, ctx, cs, "transfer_status", map[string]any{
				"transfer_id": unknownTransferID, "wait_seconds": 0,
			})
			if want := "unauthenticated: the credential file is not valid; run 'delino logout' and 'delino login'"; got != want {
				t.Errorf("transfer_status = %q, want %q", got, want)
			}
		})
	}
}

// A tool call that leaves during a token request does not stop the request,
// and the server exits only after the rotated refresh token is stored.
func TestMCPShutdownStoresTheRefreshedSignIn(t *testing.T) { //nolint:paralleltest // Not parallel: replaces mcpTransport.
	f := newFixture(t)
	l := signintest.NewLogto(t)
	l.SetAccessToken(f.srv.AccessToken)
	l.SignIn(t, f.dir, nil)
	started, release := make(chan struct{}), make(chan struct{})
	l.Hold(func(string) { close(started); <-release })
	ctx, cs, exit := startMCPCommandExit(t, f)
	go func() {
		_, _ = cs.CallTool(ctx, operationParams("list_sessions", map[string]any{}))
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("the tool call sent no token request")
	}
	go func() { _ = cs.Close() }()
	select {
	case <-exit.done:
		t.Fatal("the server exited before the token request ended")
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	select {
	case <-exit.done:
	case <-ctx.Done():
		t.Fatal("the server did not exit")
	}
	l.Hold(nil)
	f.ok("", "org", "list")
	if n := l.Refreshes(signin.SandRun.Resource); n != 1 || l.Revoked() {
		t.Fatalf("refreshes %d, revoked %v; want 1 and false", n, l.Revoked())
	}
}

func TestMCPCommandPicksUpLoginAfterStart(t *testing.T) { //nolint:paralleltest // Not parallel: replaces mcpTransport.
	f := newFixture(t)
	f.env[signin.EnvConfigDir] = t.TempDir()
	ctx, cs := startMCPCommand(t, f)
	checkMCPCommandUnauthenticated(t, ctx, cs)

	f.storeSignIn(f.env[signin.EnvConfigDir], "session", f.srv.AccessToken)
	const listProcedure = sandrunv1connect.DevSessionServiceListDevSessionsProcedure
	listsBefore := f.srv.Calls(listProcedure)
	var calls sync.WaitGroup
	for range 4 {
		calls.Go(func() {
			res, err := cs.CallTool(ctx, operationParams("list_sessions", map[string]any{}))
			if err != nil {
				t.Errorf("call list_sessions after login: %v", err)
			} else if res.IsError {
				t.Errorf("list_sessions returned an error after login: %s", mcpResultText(res))
			}
		})
	}
	calls.Wait()
	if got := f.srv.Calls(listProcedure) - listsBefore; got != 4 {
		t.Errorf("list procedure calls after login = %d, want 4 (one per tool call)", got)
	}
	if f.srv.LastCredential() != sandruntest.CredentialAccessToken {
		t.Error("the stored Logto access token was not used")
	}
}

// A new sign-in replaces the client of the running server for the next call.
func TestMCPCommandReloadsReplacedLogtoSession(t *testing.T) { //nolint:paralleltest // Not parallel: replaces mcpTransport.
	f := newFixture(t)
	f.storeSignIn(f.dir, "original", "rejected-access")
	ctx, cs := startMCPCommand(t, f)
	mcpCommandToolError(t, ctx, cs, "list_sessions", map[string]any{})
	f.storeSignIn(f.dir, "replacement", f.srv.AccessToken)
	checkMCPListSessions(t, ctx, cs, f, sandruntest.CredentialAccessToken)
}

func TestMCPCommandAPIKeyTakesPrecedenceOverLogtoSession(t *testing.T) { //nolint:paralleltest // Not parallel: replaces mcpTransport.
	f := newFixture(t)
	f.env[EnvAPIKey] = f.srv.APIKey
	ctx, cs := startMCPCommand(t, f)
	// The stored Logto session is still valid here, so only the credential kind
	// observed right after this call proves the API key won.
	checkMCPListSessions(t, ctx, cs, f, sandruntest.CredentialAPIKey)
	if err := os.WriteFile(filepath.Join(f.dir, credstore.FileName), []byte("invalid credential file"), 0o600); err != nil {
		t.Fatal(err)
	}
	checkMCPListSessions(t, ctx, cs, f, sandruntest.CredentialAPIKey)
}

// checkMCPListSessions calls list_sessions and checks the credential kind that
// the fake endpoint saw for this call, before the caller changes the fixture.
func checkMCPListSessions(t *testing.T, ctx context.Context, cs *mcp.ClientSession, f *fixture, want sandruntest.CredentialKind) {
	t.Helper()
	res, err := cs.CallTool(ctx, operationParams("list_sessions", map[string]any{}))
	if err != nil {
		t.Fatalf("call list_sessions: %v", err)
	}
	if res.IsError {
		t.Fatalf("list_sessions returned a tool error: %s", mcpResultText(res))
	}
	if got := f.srv.LastCredential(); got != want {
		t.Fatalf("list_sessions used credential kind %v, want %v", got, want)
	}
}

// mcpResultText formats the first text item of a tool result for a fixture
// diagnostic. It formats the whole result when the content is empty or not
// text, so a malformed result reports a failure and does not panic.
func mcpResultText(res *mcp.CallToolResult) string {
	if len(res.Content) > 0 {
		if text, ok := res.Content[0].(*mcp.TextContent); ok {
			return text.Text
		}
	}
	return fmt.Sprintf("%+v", res)
}

func startMCPCommand(t *testing.T, f *fixture) (context.Context, *mcp.ClientSession) {
	t.Helper()
	ctx, cs, _ := startMCPCommandExit(t, f)
	return ctx, cs
}

// mcpExit reports how a delino mcp command that a test started ended.
type mcpExit struct {
	// done closes when the command returned.
	done chan struct{}
	// code is the exit status; read it after done closed.
	code int
}

// startMCPCommandExit starts delino mcp like startMCPCommand and also returns
// the exit report, for tests that end the client session and observe the exit.
func startMCPCommandExit(t *testing.T, f *fixture) (context.Context, *mcp.ClientSession, *mcpExit) {
	t.Helper()
	return startMCPWithFlags(t, f, "--org", f.org, "--pass-env", "NPM_TOKEN")
}

func startMCPWithFlags(t *testing.T, f *fixture, flags ...string) (context.Context, *mcp.ClientSession, *mcpExit) {
	t.Helper()
	serverT, clientT := mcp.NewInMemoryTransports()
	old := mcpTransport
	mcpTransport = func(Env) mcp.Transport { return serverT }
	t.Cleanup(func() { mcpTransport = old })

	var out, errb bytes.Buffer
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	exit := &mcpExit{done: make(chan struct{})}
	t.Cleanup(func() {
		cancel()
		select {
		case <-exit.done:
			if exit.code != 0 {
				t.Fatalf("delino mcp exited %d: %s", exit.code, errb.String())
			}
		case <-time.After(5 * time.Second):
			t.Fatal("delino mcp did not stop")
		}
		if out.Len() != 0 {
			t.Fatalf("delino mcp wrote to standard output: %q", out.String())
		}
		if !strings.Contains(errb.String(), "delino mcp serves") {
			t.Fatalf("logs = %q", errb.String())
		}
	})
	go func() {
		exit.code = RunMCP(ctx, Env{
			Args: append([]string{"mcp"}, flags...), Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errb,
			LookupEnv:  func(k string) (string, bool) { v, ok := f.env[k]; return v, ok },
			HTTPClient: f.httpClient,
			Getwd:      func() (string, error) { return f.wd, nil },
		})
		close(exit.done)
	}()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return ctx, cs, exit
}

func checkMCPCommandUnauthenticated(t *testing.T, ctx context.Context, cs *mcp.ClientSession) string {
	t.Helper()
	text := mcpCommandToolError(t, ctx, cs, "list_sessions", map[string]any{})
	if !strings.HasPrefix(text, "unauthenticated:") || !strings.Contains(text, "delino login") || !strings.Contains(text, EnvAPIKey) {
		t.Fatalf("list_sessions without credential = %q", text)
	}
	return text
}

func mcpCommandToolError(t *testing.T, ctx context.Context, cs *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	res, err := cs.CallTool(ctx, operationParams(name, args))
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	if !res.IsError || len(res.Content) != 1 {
		t.Fatalf("%s result = %+v, want one tool error", name, res)
	}
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("%s error content has type %T, want *mcp.TextContent", name, res.Content[0])
	}
	return text.Text
}

// TestMCPOutputFlag checks that delino mcp does not offer JSON output in its
// help, rejects an effective JSON format before it serves, and keeps accepting
// the text spellings.
func TestMCPOutputFlag(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.env[EnvNoColor] = "1"

	for _, flagName := range []string{"-h", "--help"} {
		t.Run("help "+flagName, func(t *testing.T) {
			r := f.runMCP("", "mcp", flagName)
			if r.code != ExitOK || r.stderr != "" {
				t.Fatalf("exit = %d, stderr = %q, want exit %d and empty stderr", r.code, r.stderr, ExitOK)
			}
			if !strings.HasPrefix(r.stdout, "Usage: delino mcp [flags]\n") {
				t.Errorf("stdout = %q, want the mcp usage", r.stdout)
			}
			if strings.Contains(r.stdout, "text or json") {
				t.Errorf("mcp help offers json: %q", r.stdout)
			}
			if !strings.Contains(r.stdout, "json is not supported") {
				t.Errorf("mcp help does not say json is unsupported: %q", r.stdout)
			}
		})
	}

	// An inherited root json must not show up as the default of the flag.
	for _, args := range [][]string{
		{"--output", "json", "mcp", "--help"},
		{"--output=json", "mcp", "-h"},
		{"mcp", "--help"},
	} {
		t.Run("help default "+strings.Join(args, " "), func(t *testing.T) {
			r := f.runMCP("", args...)
			if r.code != ExitOK || r.stderr != "" {
				t.Fatalf("exit = %d, stderr = %q, want exit %d and empty stderr", r.code, r.stderr, ExitOK)
			}
			if strings.Contains(r.stdout, `(default "json")`) {
				t.Errorf("mcp help shows json as the default: %q", r.stdout)
			}
			if !strings.Contains(r.stdout, `(default "text")`) {
				t.Errorf("mcp help does not show the text default: %q", r.stdout)
			}
		})
	}

	const jsonError = "error: delino mcp does not support --output json: standard output carries only MCP messages\nRun 'delino mcp --help' for usage.\n"
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "json before mcp", args: []string{"--output", "json", "mcp", "--org", f.org}},
		{name: "json after mcp", args: []string{"mcp", "--org", f.org, "--output", "json"}},
		{name: "json equals form", args: []string{"mcp", "--org", f.org, "--output=json"}},
		{name: "json after text on the root", args: []string{"--output", "text", "mcp", "--org", f.org, "--output", "json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := f.runMCP("", tc.args...)
			if r.code != ExitUsage || r.stdout != "" || r.stderr != jsonError {
				t.Errorf("exit = %d, stdout = %q, stderr = %q, want exit %d, empty stdout, and stderr %q", r.code, r.stdout, r.stderr, ExitUsage, jsonError)
			}
		})
	}

	// Each accepted spelling starts the server, which stops at the end of the
	// empty standard input and leaves standard output empty.
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "omitted", args: []string{"mcp", "--org", f.org}},
		{name: "text", args: []string{"mcp", "--org", f.org, "--output", "text"}},
		{name: "table alias", args: []string{"mcp", "--org", f.org, "--output", "table"}},
		{name: "empty value", args: []string{"mcp", "--org", f.org, "--output="}},
		{name: "root table alias", args: []string{"--output", "table", "mcp", "--org", f.org}},
		{name: "command text overrides root json", args: []string{"--output", "json", "mcp", "--org", f.org, "--output", "text"}},
	} {
		t.Run("accepts "+tc.name, func(t *testing.T) {
			r := f.runMCP("", tc.args...)
			if r.code != ExitOK || r.stdout != "" || !strings.Contains(r.stderr, "delino mcp serves") {
				t.Errorf("exit = %d, stdout = %q, stderr = %q, want exit %d, empty stdout, and the serving log", r.code, r.stdout, r.stderr, ExitOK)
			}
		})
	}
}

// closableInput is an injected input whose blocked Read returns once Close is
// called, like a pipe or a connection.
type closableInput struct {
	entered   chan struct{}
	enterOnce sync.Once
	closed    chan struct{}
	closeOnce sync.Once
	readDone  chan struct{}
}

func newClosableInput() *closableInput {
	return &closableInput{entered: make(chan struct{}), closed: make(chan struct{}), readDone: make(chan struct{})}
}

func (c *closableInput) Read([]byte) (int, error) {
	c.enterOnce.Do(func() { close(c.entered) })
	<-c.closed
	close(c.readDone)
	return 0, io.ErrClosedPipe
}

func (c *closableInput) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return nil
}

// TestMCPShutdownClosesDeclaredInput checks that cancelling delino mcp
// releases a blocked read of an injected input when the embedder declared the
// input closable in Env.StdinCloser, and that the CLI does not close an input
// that the embedder did not declare, even when its type has a Close method.
func TestMCPShutdownClosesDeclaredInput(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		declared bool
	}{
		{name: "declared closer releases the blocked read", declared: true},
		{name: "undeclared input stays open", declared: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			in := newClosableInput()
			t.Cleanup(func() { in.Close() })

			env := Env{
				Args: []string{"mcp", "--org", f.org}, Stdin: in, Stdout: io.Discard, Stderr: io.Discard,
				LookupEnv:  func(k string) (string, bool) { v, ok := f.env[k]; return v, ok },
				HTTPClient: f.httpClient,
				Getwd:      func() (string, error) { return f.wd, nil },
			}
			if tc.declared {
				env.StdinCloser = in
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan int, 1)
			go func() { done <- RunMCP(ctx, env) }()

			select {
			case <-in.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("the decoder did not start reading the input")
			}
			cancel()
			select {
			case code := <-done:
				if code != ExitOK {
					t.Fatalf("delino mcp exited %d, want %d", code, ExitOK)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("delino mcp did not stop")
			}

			if tc.declared {
				select {
				case <-in.readDone:
				case <-time.After(5 * time.Second):
					t.Fatal("the blocked read was not released after shutdown")
				}
				return
			}
			select {
			case <-in.closed:
				t.Fatal("the CLI closed an input that the embedder did not declare closable")
			case <-time.After(100 * time.Millisecond):
			}
		})
	}
}

// TestMCPExitsZeroAfterAbandoningUnreadResponse ends the input while the only
// response is blocked on an output that the client does not read. Abandoning
// that response ends the session like any other disconnect.
func TestMCPExitsZeroAfterAbandoningUnreadResponse(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	stdin, input := io.Pipe()
	stdout := blockingWriter{entered: make(chan struct{}, 1), release: make(chan struct{})}
	// Let the abandoned goroutine finish after the test.
	t.Cleanup(func() { close(stdout.release) })
	var stderr bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- RunMCP(t.Context(), Env{
			Args: []string{"mcp", "--org", f.org}, Stdin: stdin, Stdout: stdout, Stderr: &stderr,
			LookupEnv:  func(k string) (string, bool) { v, ok := f.env[k]; return v, ok },
			HTTPClient: f.httpClient,
			Getwd:      func() (string, error) { return f.wd, nil },
		})
	}()
	if _, err := io.WriteString(input, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stdout.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not write a response")
	}
	if err := input.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != ExitOK {
			t.Fatalf("delino mcp exited %d, want %d: %s", code, ExitOK, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("delino mcp did not stop")
	}
}

func operationParams(name string, args any) *mcp.CallToolParams {
	raw, _ := json.Marshal(args)
	return &mcp.CallToolParams{Name: "execute", Arguments: map[string]string{"code": fmt.Sprintf("async () => call(%q, %s)", name, raw)}}
}

func (f *fixture) runMCP(stdin string, args ...string) result {
	return f.runWith(context.Background(), RunMCP, stdin, args...)
}

func TestMCPInstallRejectsCredentialsInOrigin(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, origin := range []string{"https://secret@example.org", "https://example.org?token=secret"} {
		r := f.runMCP("", "mcp", "install", "codex", "--dry-run", "--api-url", origin)
		if r.code != ExitUsage || !strings.Contains(r.stderr, "invalid base URL") || strings.Contains(r.stdout+r.stderr, "secret") {
			t.Error("expected an invalid origin diagnostic without the supplied credential")
		}
	}
}

func TestUnifiedMCP(t *testing.T) { //nolint:paralleltest // Not parallel: replaces mcpTransport.
	f := newFixture(t)
	if r := f.run("", "mcp", "--org", f.org); r.code != ExitUsage {
		t.Fatal("legacy SandRun server still available")
	}
	if r := f.runMCP("", "mcp", "--pass-env", "BAD-NAME"); r.code != ExitUsage || !strings.Contains(r.stderr, "environment variable name") {
		t.Fatal(r)
	}
	ctx, cs := startMCPCommand(t, f)
	list, err := cs.ListTools(ctx, nil)
	if err != nil || len(list.Tools) != 2 || list.Tools[0].Name != "search" || list.Tools[1].Name != "execute" || !list.Tools[0].Annotations.ReadOnlyHint || list.Tools[1].Annotations.ReadOnlyHint {
		t.Fatal(list, err)
	}
	for _, name := range []string{"list_sessions", "gateway_overview"} {
		if _, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name}); err == nil {
			t.Fatalf("direct call to %s was accepted", name)
		}
	}
	run := func(tool, code string, fail bool) string {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: map[string]string{"code": code}})
		if err != nil || res.IsError != fail {
			t.Fatalf("%s: %v, %+v", code, err, res)
		}
		return mcpResultText(res)
	}
	names := run("search", `async () => tools.map(t => t.name)`, false)
	if !strings.Contains(names, `"list_sessions"`) || !strings.Contains(names, `"gateway_overview"`) || strings.Contains(names, `"remove_account"`) {
		t.Fatal(names)
	}
	if schema := run("search", `() => tools.find(t => t.name === 'get_session').inputSchema`, false); !strings.Contains(schema, "session_id") {
		t.Fatal(schema)
	}
	if msg := run("execute", `() => call("gateway_overview", {invalid: true})`, true); strings.HasPrefix(msg, "invalid_argument:") {
		t.Fatalf("SandRun changed the Gateway diagnostic: %s", msg)
	}
	run("search", `() => call("list_sessions")`, true)
	run("execute", `() => call("remove_account",{name:"disabled"})`, true)
	got := run("execute", `async () => {
		const first = await call("list_sessions");
		const second = await call("list_profiles");
		return {total: first.sessions.length + second.profiles.length}
	}`, false)
	if got != `{"total":0}` {
		t.Fatal(got)
	}
}
