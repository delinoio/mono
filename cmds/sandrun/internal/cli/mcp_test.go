// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/delinoio/mono/cmds/internal/credstore"
	"github.com/delinoio/mono/go/sandrun/sandruntest"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

const unknownTransferID = "00000000-0000-4000-8000-000000000002"

// TestMCPCommand checks sign-in guidance and wait validation through an
// in-memory transport. The server writes logs to standard error.
func TestMCPCommand(t *testing.T) {
	f := newFixture(t)
	f.env[EnvConfigDir] = t.TempDir() // no stored tokens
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

func TestMCPCommandUnknownTransferWithCredential(t *testing.T) {
	for _, name := range []string{"API key", "expired Logto access token"} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			if name == "API key" {
				f.env[EnvConfigDir] = t.TempDir() // no stored tokens
				f.env[EnvAPIKey] = "synthetic-key"
			} else {
				st := credstore.Store{Dir: f.cfg, Program: "sandrun"}
				creds, err := st.Load()
				if err != nil {
					t.Fatal(err)
				}
				creds.AccessTokenExpiry = time.Now().Add(-time.Hour)
				if err := st.Save(creds); err != nil {
					t.Fatal(err)
				}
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

// TestMCPCommandUnknownTransferWithEmptyCredentialRecord checks that a stored
// JSON object with no credential values gives the sign-in guidance, like a
// missing file, and that a top-level null keeps its invalid-file error.
func TestMCPCommandUnknownTransferWithEmptyCredentialRecord(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		wantSignIn    bool
	}{
		{name: "empty object", content: "{}", wantSignIn: true},
		{name: "empty object with whitespace", content: " {\n}\n", wantSignIn: true},
		{name: "null", content: "null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			cfg := t.TempDir()
			f.env[EnvConfigDir] = cfg
			if err := os.WriteFile((credstore.Store{Dir: cfg, Program: "sandrun"}).Path(), []byte(tc.content), 0o600); err != nil {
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
			if tc.wantSignIn {
				if want := checkMCPCommandUnauthenticated(t, ctx, cs); got != want {
					t.Errorf("transfer_status = %q, want %q", got, want)
				}
				return
			}
			if want := "unauthenticated: credstore: the credential file is not valid; run sandrun logout and sandrun login"; got != want {
				t.Errorf("transfer_status = %q, want %q", got, want)
			}
		})
	}
}

func TestMCPCommandPicksUpLoginAfterStart(t *testing.T) {
	f := newFixture(t)
	creds, err := (credstore.Store{Dir: f.cfg, Program: "sandrun"}).Load()
	if err != nil {
		t.Fatal(err)
	}
	f.env[EnvConfigDir] = t.TempDir()
	ctx, cs := startMCPCommand(t, f)
	checkMCPCommandUnauthenticated(t, ctx, cs)

	st := credstore.Store{Dir: f.env[EnvConfigDir], Program: "sandrun"}
	if err := st.Save(creds); err != nil {
		t.Fatal(err)
	}
	const listProcedure = sandrunv1connect.DevSessionServiceListDevSessionsProcedure
	listsBefore := f.srv.Calls(listProcedure)
	var calls sync.WaitGroup
	for range 4 {
		calls.Go(func() {
			res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_sessions", Arguments: map[string]any{}})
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

func TestMCPCommandReloadsReplacedLogtoSession(t *testing.T) {
	f := newFixture(t)
	refreshStarted := make(chan struct{}, 1)
	releaseRefresh := make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseRefresh) })
	issuer := newRotationFixture(t, func(_ *rotationFixture, _ string, attempt int) string {
		if attempt == 1 {
			refreshStarted <- struct{}{}
			<-releaseRefresh
		}
		return tokenResponse("superseded-access", "superseded-refresh", 3600)
	})
	f.env[EnvConfigDir] = issuer.store.Dir
	ctx, cs := startMCPCommand(t, f)
	defer release()

	params := &mcp.CallToolParams{Name: "list_sessions", Arguments: map[string]any{}}
	type callResult struct {
		result *mcp.CallToolResult
		err    error
	}
	oldCall := make(chan callResult, 1)
	go func() {
		result, err := cs.CallTool(ctx, params)
		oldCall <- callResult{result, err}
	}()
	select {
	case <-refreshStarted:
	case <-ctx.Done():
		t.Fatal("the original session did not start a refresh")
	}

	if err := issuer.save("replacement", "new-refresh", f.srv.AccessToken, time.Hour); err != nil {
		t.Fatal(err)
	}
	checkMCPListSessions(t, ctx, cs, f, sandruntest.CredentialAccessToken)
	release()
	old := <-oldCall
	if old.err != nil {
		t.Fatalf("call list_sessions with the original session: %v", old.err)
	}
	if !old.result.IsError || len(old.result.Content) != 1 {
		t.Fatalf("original call = %+v, want a session replacement error", old.result)
	}
	if msg, ok := old.result.Content[0].(*mcp.TextContent); !ok || !strings.Contains(msg.Text, "stored credentials were replaced") {
		t.Fatalf("original call returned %v, want a session replacement error", old.result.Content[0])
	}
	checkMCPListSessions(t, ctx, cs, f, sandruntest.CredentialAccessToken)
	issuer.assertCalls("rt-0")
	stored, err := issuer.store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if stored.SessionID != "replacement" || stored.RefreshToken != "new-refresh" || stored.AccessToken != f.srv.AccessToken {
		t.Error("the original refresh modified the replacement session")
	}
}

func TestMCPCommandAPIKeyTakesPrecedenceOverLogtoSession(t *testing.T) {
	f := newFixture(t)
	f.env[EnvAPIKey] = f.srv.APIKey
	ctx, cs := startMCPCommand(t, f)
	// The stored Logto session is still valid here, so only the credential kind
	// observed right after this call proves the API key won.
	checkMCPListSessions(t, ctx, cs, f, sandruntest.CredentialAPIKey)
	st := credstore.Store{Dir: f.cfg, Program: "sandrun"}
	if err := os.WriteFile(st.Path(), []byte("invalid credential file"), 0o600); err != nil {
		t.Fatal(err)
	}
	checkMCPListSessions(t, ctx, cs, f, sandruntest.CredentialAPIKey)
}

// checkMCPListSessions calls list_sessions and checks the credential kind that
// the fake endpoint saw for this call, before the caller changes the fixture.
func checkMCPListSessions(t *testing.T, ctx context.Context, cs *mcp.ClientSession, f *fixture, want sandruntest.CredentialKind) {
	t.Helper()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_sessions", Arguments: map[string]any{}})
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

func TestMCPResultText(t *testing.T) {
	for _, tc := range []struct {
		name string
		res  *mcp.CallToolResult
		want string
	}{
		{"text", &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "boom"}}}, "boom"},
		{"no content", &mcp.CallToolResult{IsError: true}, "IsError:true"},
		{"nontext content", &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.ImageContent{}}}, "IsError:true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := mcpResultText(tc.res); !strings.Contains(got, tc.want) {
				t.Errorf("mcpResultText = %q, want it to contain %q", got, tc.want)
			}
		})
	}
}

func startMCPCommand(t *testing.T, f *fixture) (context.Context, *mcp.ClientSession) {
	t.Helper()
	ctx, cs, _ := startMCPCommandExit(t, f)
	return ctx, cs
}

// mcpExit reports how a sandrun mcp command that a test started ended.
type mcpExit struct {
	// done closes when the command returned.
	done chan struct{}
	// code is the exit status; read it after done closed.
	code int
}

// startMCPCommandExit starts sandrun mcp like startMCPCommand and also returns
// the exit report, for tests that end the client session and observe the exit.
func startMCPCommandExit(t *testing.T, f *fixture) (context.Context, *mcp.ClientSession, *mcpExit) {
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
				t.Fatalf("sandrun mcp exited %d: %s", exit.code, errb.String())
			}
		case <-time.After(5 * time.Second):
			t.Fatal("sandrun mcp did not stop")
		}
		if out.Len() != 0 {
			t.Fatalf("sandrun mcp wrote to standard output: %q", out.String())
		}
		if !strings.Contains(errb.String(), "sandrun mcp serves") {
			t.Fatalf("logs = %q", errb.String())
		}
	})
	go func() {
		exit.code = Run(ctx, Env{
			Args: []string{"mcp", "--org", f.org, "--pass-env", "NPM_TOKEN"}, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errb,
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
	if !strings.HasPrefix(text, "unauthenticated:") || !strings.Contains(text, "sandrun login") || !strings.Contains(text, EnvAPIKey) {
		t.Fatalf("list_sessions without credential = %q", text)
	}
	return text
}

func mcpCommandToolError(t *testing.T, ctx context.Context, cs *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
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

// TestMCPOutputFlag checks that sandrun mcp does not offer JSON output in its
// help, rejects an effective JSON format before it serves, and keeps accepting
// the text spellings.
func TestMCPOutputFlag(t *testing.T) {
	f := newFixture(t)
	f.env[EnvNoColor] = "1"

	for _, flagName := range []string{"-h", "--help"} {
		t.Run("help "+flagName, func(t *testing.T) {
			r := f.run("", "mcp", flagName)
			if r.code != ExitOK || r.stderr != "" {
				t.Fatalf("exit = %d, stderr = %q, want exit %d and empty stderr", r.code, r.stderr, ExitOK)
			}
			if !strings.HasPrefix(r.stdout, "Usage: sandrun mcp [flags]\n") {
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
			r := f.run("", args...)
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

	const jsonError = "error: sandrun mcp does not support --output json: standard output carries only MCP messages\nRun 'sandrun help' for usage.\n"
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
			r := f.run("", tc.args...)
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
			r := f.run("", tc.args...)
			if r.code != ExitOK || r.stdout != "" || !strings.Contains(r.stderr, "sandrun mcp serves") {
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

// TestMCPShutdownClosesDeclaredInput checks that cancelling sandrun mcp
// releases a blocked read of an injected input when the embedder declared the
// input closable in Env.StdinCloser, and that the CLI does not close an input
// that the embedder did not declare, even when its type has a Close method.
func TestMCPShutdownClosesDeclaredInput(t *testing.T) {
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
			go func() { done <- Run(ctx, env) }()

			select {
			case <-in.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("the decoder did not start reading the input")
			}
			cancel()
			select {
			case code := <-done:
				if code != ExitOK {
					t.Fatalf("sandrun mcp exited %d, want %d", code, ExitOK)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("sandrun mcp did not stop")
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
