// SPDX-License-Identifier: Apache-2.0

package serve

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/go/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// driver is an agent whose prompts select the behavior.
type driver struct {
	request agent.RunRequest
	closed  atomic.Bool
	// closing delays Close.
	closing time.Duration
	account *byoav1.Account
	// page is the page of a login.
	page string
	// session is the ID of a new session, when it is not empty.
	session string
}

func (d *driver) Agent() byoav1.Agent { return byoav1.Agent_AGENT_CODEX }

func (d *driver) Status(context.Context) *byoav1.AgentStatus {
	return &byoav1.AgentStatus{Agent: d.Agent(), Version: "1.0.0", Account: proto.CloneOf(d.account)}
}

func (d *driver) Login(ctx context.Context, _ byoav1.LoginMethod, progress func(*byoav1.LoginProgress)) error {
	page := d.page
	if page == "" {
		page = "https://example.com"
	}
	progress(&byoav1.LoginProgress{Step: &byoav1.LoginProgress_Browser{Browser: &byoav1.BrowserLogin{Url: page}}})
	<-ctx.Done()
	if d.page == "late" {
		// The login completed at the same time.
		return nil
	}
	return ctx.Err()
}

func (d *driver) Logout(context.Context) error { return nil }

func (d *driver) Close() {
	time.Sleep(d.closing)
	d.closed.Store(true)
}

func (d *driver) Run(ctx context.Context, request agent.RunRequest, sink agent.Sink) (byoav1.RunOutcome, error) {
	d.request = request
	session := request.SessionID
	if session == "" {
		session = cmp.Or(d.session, "new")
	}
	sink.Started(session, "m")
	switch request.Prompt {
	case "private error":
		return 0, errors.New("private error in " + request.Directory)
	case "wait":
		<-ctx.Done()
		return 0, ctx.Err()
	case "ask":
		answer := make(chan string, 1)
		sink.Permission(&byoav1.PermissionRequest{ToolCall: &byoav1.ToolCall{ToolCallId: "t"}, Options: []*byoav1.PermissionOption{{OptionId: "ok"}}},
			func(option string) { answer <- option })
		sink.Message("1", <-answer)
	case "large":
		// JSON escapes each byte of these texts with six.
		text := strings.Repeat("\x01", 1<<20)
		request := &byoav1.PermissionRequest{
			ToolCall: &byoav1.ToolCall{ToolCallId: text, Title: text, Command: text, Output: text, Paths: []string{text}}, Reason: text,
		}
		for i := range 32 {
			request.Options = append(request.Options, &byoav1.PermissionOption{OptionId: strings.Repeat("\x01", 1023) + string(rune(i+1)), Label: text})
		}
		sink.Message(text, text)
		sink.Permission(request, func(string) {})
	}
	return byoav1.RunOutcome_RUN_OUTCOME_COMPLETED, nil
}

// client is the other side of the streams.
type client struct {
	t      *testing.T
	input  *io.PipeWriter
	output *bufio.Reader
	ended  chan error
	driver *driver
}

func connect(t *testing.T, policy Policy) *client {
	t.Helper()
	return connectWithLog(t, policy, slog.New(slog.DiscardHandler))
}

func connectWithLog(t *testing.T, policy Policy, log *slog.Logger) *client {
	t.Helper()
	inputReader, inputWriter := io.Pipe()
	outputReader, outputWriter := io.Pipe()
	c := &client{t: t, input: inputWriter, output: bufio.NewReader(outputReader), ended: make(chan error, 1), driver: &driver{}}
	go func() {
		err := Serve(context.Background(), Options{
			Drivers: []agent.Driver{c.driver}, Policy: policy, Log: log, Input: inputReader, Output: outputWriter,
		})
		_ = outputWriter.Close()
		c.ended <- err
	}()
	t.Cleanup(func() {
		_ = inputWriter.Close()
		_, _ = io.Copy(io.Discard, outputReader)
	})
	return c
}

func (c *client) send(lines ...string) {
	c.t.Helper()
	for _, line := range lines {
		if _, err := io.WriteString(c.input, line+"\n"); err != nil {
			c.t.Fatal(err)
		}
	}
}

func (c *client) receive() *byoav1.ServerMessage {
	c.t.Helper()
	line, err := c.output.ReadBytes('\n')
	if err != nil {
		c.t.Fatal(err)
	}
	message := &byoav1.ServerMessage{}
	if err := protojson.Unmarshal(line, message); err != nil {
		c.t.Fatalf("%s: %v", line, err)
	}
	return message
}

func (c *client) expectError(id string, code byoav1.ErrorCode) {
	c.t.Helper()
	if got := c.receive(); got.GetRequestId() != id || got.GetError().GetCode() != code {
		c.t.Errorf("got %v, want %s for %q", got, code, id)
	}
}

func (c *client) hello() *client {
	c.t.Helper()
	c.send(`{"id":"h","hello":{"protocolVersion":{"major":1,"minor":9}}}`)
	if got := c.receive().GetHello(); got.GetProtocolVersion().GetMajor() != 1 || got.GetProtocolVersion().GetMinor() != 1 || got.GetByoaVersion() == "" {
		c.t.Fatalf("hello = %v", got)
	}
	return c
}

const (
	invalidRequest = byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST
	notFound       = byoav1.ErrorCode_ERROR_CODE_NOT_FOUND
	cancelled      = byoav1.ErrorCode_ERROR_CODE_CANCELLED
)

func TestProtocolErrors(t *testing.T) {
	t.Parallel()
	c := connect(t, Policy{})
	c.send(`{"id":"1","listAgents":{}}`)
	c.expectError("1", invalidRequest)
	c.send(`{"id":"2","hello":{"protocolVersion":{"major":2}}}`)
	c.expectError("2", byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_PROTOCOL)
	c.hello()
	c.send(`not JSON`)
	c.expectError("", invalidRequest)
	c.send(`{"listAgents":{}}`)
	c.expectError("", invalidRequest)
	c.send(`{"login":{"agent":[]},"id":"m"}`)
	c.expectError("m", invalidRequest)
	c.send(`{"id":7,"listAgents":{}}`)
	c.expectError("", invalidRequest)
	c.send("{\"id\":\"\xff\",\"listAgents\":{}}")
	c.expectError("", invalidRequest)
	c.send(`{"id":"3","futureRequest":{}}`)
	c.expectError("3", byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_REQUEST)
	c.send(`{"id":"4","cancel":{"targetId":"x"}}`)
	c.expectError("4", notFound)
	c.send(`{"id":"5","answerPermission":{"runId":"x"}}`)
	c.expectError("5", notFound)
	c.send(`{"id":"6","logout":{"agent":"AGENT_GROK"}}`)
	c.expectError("6", byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE)
	c.send(strings.Repeat("x", maximumLine+1))
	c.expectError("", invalidRequest)
	c.send("", `{"id":"7","listAgents":{}}`)
	if got := c.receive(); got.GetRequestId() != "7" || len(got.GetListAgents().GetAgents()) != 1 {
		t.Errorf("after a long line: %v", got)
	}
}

func TestRequestIDLimit(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	policy, err := NewPolicy([]string{directory}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := connect(t, policy).hello()
	longest := strings.Repeat("\x01", maximumID)
	for _, id := range []string{longest + "x", strings.Repeat("x", maximumLine-20)} {
		c.send(startRun(id, "", "ASK", "", ""))
		c.expectError("", invalidRequest)
	}
	// Each line of the largest run with the longest ID keeps the line limit.
	c.send(startRun(longest, directory, "ASK", "large", ""))
	asked := false
	for {
		line, err := c.output.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		message := &byoav1.ServerMessage{}
		if err := protojson.Unmarshal(line, message); err != nil {
			t.Fatal(err)
		}
		if len(line)-1 > maximumLine || message.GetRequestId() != longest {
			t.Errorf("a line has %d bytes, request ID %q", len(line)-1, message.GetRequestId())
		}
		asked = asked || message.GetRunEvent().GetPermissionRequest() != nil
		if message.GetRun() != nil {
			break
		}
	}
	if !asked {
		t.Error("the run asked no permission")
	}
}

func TestLoginExcludesSecondLogin(t *testing.T) {
	t.Parallel()
	c := connect(t, Policy{}).hello()
	c.send(`{"id":"1","login":{"agent":"AGENT_CODEX","method":"LOGIN_METHOD_BROWSER"}}`)
	if got := c.receive(); got.GetRequestId() != "1" || got.GetLoginProgress().GetBrowser().GetUrl() == "" {
		t.Fatalf("progress = %v", got)
	}
	c.send(`{"id":"2","login":{"agent":"AGENT_CODEX"}}`)
	c.expectError("2", byoav1.ErrorCode_ERROR_CODE_LOGIN_IN_PROGRESS)
	// An answer with the ID of the active login would end it for the client.
	c.send(`{"id":"1","listAgents":{}}`)
	c.expectError("", invalidRequest)
	c.send(`{"id":"1","cancel":{"targetId":"1"}}`)
	c.expectError("", invalidRequest)
	c.send(`{"id":"3","cancel":{"targetId":"1"}}`)
	// The answer to the cancellation and the end of its target have no order.
	answered, ended := false, false
	for range 2 {
		got := c.receive()
		answered = answered || got.GetRequestId() == "3" && got.GetCancel() != nil
		ended = ended || got.GetRequestId() == "1" && got.GetError().GetCode() == cancelled
	}
	if !answered || !ended {
		t.Fatalf("answered = %v, ended = %v", answered, ended)
	}
	c.send(`{"id":"4","logout":{"agent":"AGENT_CODEX"}}`)
	if got := c.receive(); got.GetLogout().GetStatus().GetVersion() != "1.0.0" {
		t.Fatalf("logout = %v", got)
	}
}

type finalLogGate struct {
	slog.Handler
	entered  chan struct{}
	released chan struct{}
	paused   atomic.Bool
	started  atomic.Int32
}

func (*finalLogGate) Enabled(context.Context, slog.Level) bool { return true }

func (g *finalLogGate) Handle(_ context.Context, record slog.Record) error {
	var id string
	record.Attrs(func(attr slog.Attr) bool {
		if attr.Key == "request_id" {
			id = attr.Value.String()
		}
		return true
	})
	if id != "1" {
		return nil
	}
	switch record.Message {
	case "request_started":
		g.started.Add(1)
	case "request_completed", "request_failed":
		if g.paused.CompareAndSwap(false, true) {
			close(g.entered)
			<-g.released
		}
	}
	return nil
}

func TestRequestIDReservedUntilFinalMessage(t *testing.T) {
	t.Parallel()
	const list = `{"id":"1","listAgents":{}}`
	for _, tc := range []struct {
		name     string
		useLogin bool
	}{{"response", false}, {"error", true}} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				gate := &finalLogGate{Handler: slog.DiscardHandler, entered: make(chan struct{}), released: make(chan struct{})}
				c := connectWithLog(t, Policy{}, slog.New(gate))
				release := sync.OnceFunc(func() { close(gate.released) })
				t.Cleanup(release)
				c.hello()
				expectList := func(id string) {
					t.Helper()
					if got := c.receive(); got.GetRequestId() != id || got.GetListAgents() == nil {
						t.Errorf("list agents for %q: %v", id, got)
					}
				}
				if tc.useLogin {
					c.send(`{"id":"1","login":{"agent":"AGENT_CODEX"}}`)
					if got := c.receive(); got.GetRequestId() != "1" || got.GetLoginProgress() == nil {
						t.Fatalf("login progress = %v", got)
					}
					c.send(`{"id":"2","listAgents":{}}`)
					expectList("2")
					c.send(`{"id":"stop","cancel":{"targetId":"1"}}`)
					if got := c.receive(); got.GetRequestId() != "stop" || got.GetCancel() == nil {
						t.Fatalf("cancel = %v", got)
					}
				} else {
					c.send(list)
				}
				<-gate.entered
				c.send(list)
				c.expectError("", invalidRequest)
				c.send(`{"id":"cancel","cancel":{"targetId":"1"}}`, `{"id":"answer","answerPermission":{"runId":"1"}}`)
				c.expectError("cancel", notFound)
				c.expectError("answer", notFound)
				c.send(`{"id":"3","listAgents":{}}`)
				expectList("3")
				if got := gate.started.Load(); got != 1 {
					t.Errorf("requests started with ID 1 = %d, want 1", got)
				}
				release()
				if tc.useLogin {
					c.expectError("1", cancelled)
				} else {
					expectList("1")
				}
				c.send(list)
				expectList("1")
				_ = c.input.Close()
				if line, err := c.output.ReadBytes('\n'); err != io.EOF || len(line) != 0 {
					t.Errorf("after the final message: %q, %v", line, err)
				}
			})
		})
	}
}

func TestAcceptedCancellationEndsAsCancelled(t *testing.T) {
	t.Parallel()
	c := connect(t, Policy{}).hello()
	c.driver.page = "late"
	c.send(`{"id":"1","login":{"agent":"AGENT_CODEX"}}`)
	c.receive()
	c.send(`{"id":"2","cancel":{"targetId":"1"}}`)
	for range 2 {
		if got := c.receive(); got.GetRequestId() == "1" && got.GetError().GetCode() != cancelled {
			t.Errorf("login = %v", got)
		}
	}
}

func TestTextOfAgentsFitsInMessages(t *testing.T) {
	t.Parallel()
	c := connect(t, Policy{}).hello()
	c.driver.account = &byoav1.Account{DisplayName: "a\xffb", PlanName: "x" + strings.Repeat("ä", maximumLine)}
	c.send(`{"id":"1","listAgents":{}}`)
	account := c.receive().GetListAgents().GetAgents()[0].GetAccount()
	if account.GetDisplayName() != "ab" || account.GetPlanName() != "x"+strings.Repeat("ä", maximumText/2-1) {
		t.Errorf("account = %q, %d bytes", account.GetDisplayName(), len(account.GetPlanName()))
	}
	for _, page := range []string{strings.Repeat("x", maximumLine), "https://example.com/\xff"} {
		c.driver.page = page
		c.send(`{"id":"2","login":{"agent":"AGENT_CODEX"}}`)
		c.expectError("2", byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED)
	}
}

func TestLogHoldsNoPrivateText(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	policy, err := NewPolicy([]string{directory}, false)
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	input := `{"id":"h","hello":{"protocolVersion":{"major":1},"clientName":"` + strings.Repeat("n", 2*maximumText) + `"}}` + "\n" +
		startRun("1", directory, "ASK", "private error", "") + "\n"
	reader, writer := io.Pipe()
	output := bufio.NewReader(reader)
	inputReader, inputWriter := io.Pipe()
	ended := make(chan error, 1)
	go func() {
		ended <- Serve(t.Context(), Options{
			Drivers: []agent.Driver{&driver{}}, Policy: policy, Log: slog.New(slog.NewJSONHandler(&log, nil)), Input: inputReader, Output: writer,
		})
	}()
	if _, err := io.WriteString(inputWriter, input); err != nil {
		t.Fatal(err)
	}
	// hello, the started event and the final message.
	for range 3 {
		if _, err := output.ReadBytes('\n'); err != nil {
			t.Fatal(err)
		}
	}
	_ = inputWriter.Close()
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	text := log.String()
	for _, private := range []string{"private", directory, strings.Repeat("n", maximumText+1)} {
		if strings.Contains(text, private) {
			t.Errorf("the log holds %.40q", private)
		}
	}
	if !strings.Contains(text, `"request":"start_run","agent":"AGENT_CODEX"`) || !strings.Contains(text, `"error_type":"*errors.errorString"`) {
		t.Errorf("log:\n%s", text)
	}
}

func startRun(id, directory, mode, prompt, session string) string {
	message := &byoav1.ClientMessage{Id: id, Request: &byoav1.ClientMessage_StartRun{StartRun: &byoav1.StartRunRequest{
		Agent: byoav1.Agent_AGENT_CODEX, Prompt: prompt, WorkingDirectory: directory, SessionId: session,
		PermissionMode: byoav1.PermissionMode(byoav1.PermissionMode_value["PERMISSION_MODE_"+mode]),
	}}}
	line, _ := protojson.Marshal(message)
	return string(line)
}

func TestReportedSessionIDContinuesTheSession(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	policy, err := NewPolicy([]string{directory}, false)
	if err != nil {
		t.Fatal(err)
	}
	// run returns the session ID that byoa reports.
	run := func(c *client, id, session string) (reported string) {
		t.Helper()
		c.send(startRun(id, directory, "ASK", "go", session))
		for {
			message := c.receive()
			switch {
			case message.GetRunEvent().GetStarted() != nil:
				reported = message.GetRunEvent().GetStarted().GetSessionId()
			case message.GetRun() != nil:
				return reported
			default:
				t.Fatalf("message = %v", message)
			}
		}
	}
	for _, test := range []struct{ length, reported int }{{256, 256}, {257, 257}, {1024, 1024}, {1025, 0}} {
		c := connect(t, policy).hello()
		c.driver.session = "a" + strings.Repeat("x", test.length-1)
		reported := run(c, "1", "")
		if len(reported) != test.reported || reported != "" && reported != c.driver.session {
			t.Fatalf("%d bytes: reported %d bytes", test.length, len(reported))
		}
		if reported == "" {
			continue
		}
		run(c, "2", reported)
		if got := c.driver.request.SessionID; got != reported {
			t.Errorf("%d bytes: the driver got %d bytes", test.length, len(got))
		}
	}
}

func TestMalformedSessionAndModel(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	policy, err := NewPolicy([]string{directory}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := connect(t, policy).hello()
	long := strings.Repeat("x", 256)
	model := protojson.Format(&byoav1.ClientMessage{Id: "model", Request: &byoav1.ClientMessage_StartRun{StartRun: &byoav1.StartRunRequest{
		Agent: byoav1.Agent_AGENT_CODEX, Prompt: "go", WorkingDirectory: directory, Model: "a" + long,
		PermissionMode: byoav1.PermissionMode_PERMISSION_MODE_ASK,
	}}})
	for _, test := range []struct{ id, line, want string }{
		{"dash", startRun("dash", directory, "ASK", "go", "-"+long), "the session ID is malformed"},
		{"space", startRun("space", directory, "ASK", "go", "abcd efghi"), "the session ID is malformed"},
		{"above", startRun("above", directory, "ASK", "go", strings.Repeat("x", 1025)), "the session ID is malformed"},
		{"model", strings.ReplaceAll(model, "\n", ""), "the model name is malformed"},
	} {
		c.send(test.line)
		got := c.receive()
		if got.GetRequestId() != test.id || got.GetError().GetCode() != invalidRequest || got.GetError().GetMessage() != test.want {
			t.Errorf("%s: %v", test.id, got)
		}
	}
	if c.driver.request.Prompt != "" {
		t.Error("the driver ran a rejected request")
	}
}

func TestRunPolicy(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	permitted, outside := filepath.Join(root, "work"), filepath.Join(root, "work-other")
	inside := filepath.Join(permitted, "a")
	for _, directory := range []string{inside, outside} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(permitted, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skip("symbolic links are not available")
	}
	policy, err := NewPolicy([]string{permitted}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := connect(t, policy).hello()
	denied := byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED
	for _, test := range []struct {
		directory, mode, prompt, session string
		want                             byoav1.ErrorCode
	}{
		{outside, "ASK", "x", "", denied},
		{link, "ASK", "x", "", denied},
		{root, "ASK", "x", "", denied},
		{inside + "/../..", "ASK", "x", "", denied},
		{"relative", "ASK", "x", "", invalidRequest},
		{filepath.Join(inside, "missing"), "ASK", "x", "", invalidRequest},
		{inside, "UNSPECIFIED", "x", "", invalidRequest},
		{inside, "ASK", " ", "", invalidRequest},
		{inside, "ASK", "x", "--flag", invalidRequest},
		{inside, "AUTO_APPROVE", "x", "", byoav1.ErrorCode_ERROR_CODE_AUTO_APPROVE_NOT_ALLOWED},
	} {
		c.send(startRun("r", test.directory, test.mode, test.prompt, test.session))
		c.expectError("r", test.want)
	}
	c.send(startRun("r", inside, "ASK", "x", ""))
	if got := c.receive().GetRunEvent(); got.GetStarted().GetSessionId() != "new" || got.GetSequence() != 1 {
		t.Fatalf("event = %v", got)
	}
	if got := c.receive(); got.GetRun().GetOutcome() != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
		t.Fatalf("result = %v", got)
	}
	resolved, _ := filepath.EvalSymlinks(inside)
	if c.driver.request.Directory != resolved || c.driver.request.AutoApprove {
		t.Errorf("request = %+v", c.driver.request)
	}
}

func TestNoPermittedDirectoryPermitsNoRun(t *testing.T) {
	t.Parallel()
	c := connect(t, Policy{}).hello()
	c.send(startRun("r", t.TempDir(), "ASK", "x", ""))
	c.expectError("r", byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED)
	c.send(startRun("r", "relative", "ASK", "x", ""))
	c.expectError("r", invalidRequest)
}

func TestRunPolicyPermittedDirectoryWithTrailingSeparator(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	permitted := filepath.Join(root, "work")
	child := filepath.Join(permitted, "child")
	sibling := filepath.Join(root, "work-other")
	for _, path := range []string{child, sibling} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	policy, err := NewPolicy([]string{permitted + string(filepath.Separator)}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := connect(t, policy).hello()
	c.send(startRun("sibling", sibling, "ASK", "x", ""))
	c.expectError("sibling", byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED)
	c.send(startRun("child", child, "ASK", "x", ""))
	if got := c.receive().GetRunEvent().GetStarted(); got == nil {
		t.Fatal("did not start a run in the permitted child directory")
	}
	if got := c.receive().GetRun().GetOutcome(); got != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
		t.Fatalf("outcome = %v, want completed", got)
	}
}

func TestEmptyPolicySkipsDirectoryResolution(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "missing")
	_, err := (Policy{}).requestDirectory(path, func(string) (resolvedDirectory, error) {
		t.Fatal("empty policy called the resolver")
		return resolvedDirectory{}, nil
	})
	if got := agent.ProtoError(err).GetCode(); got != byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED {
		t.Errorf("got %v, want DIRECTORY_NOT_ALLOWED", got)
	}
}

func TestRunDirectoryAuthorizesCanonicalPath(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	permitted := filepath.Join(root, "work")
	alias := filepath.Join(permitted, "alias")
	policy := Policy{directories: []permittedDirectory{{configured: permitted, resolved: permitted}}}
	for _, test := range []struct {
		canonical string
		err       error
		want      byoav1.ErrorCode
	}{
		{filepath.Join(permitted, "child"), nil, byoav1.ErrorCode_ERROR_CODE_UNSPECIFIED},
		{filepath.Join(root, "wor\u212a"), nil, byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED},
		{filepath.Join(permitted, "child"), errors.New("could not resolve directory"), invalidRequest},
	} {
		path, err := policy.requestDirectory(alias, func(string) (resolvedDirectory, error) {
			return resolvedDirectory{canonical: test.canonical, driverPath: alias}, test.err
		})
		if test.want == byoav1.ErrorCode_ERROR_CODE_UNSPECIFIED {
			if err != nil || path != alias {
				t.Errorf("got (%q, %v), want (%q, nil)", path, err, alias)
			}
		} else if path != "" || agent.ProtoError(err).GetCode() != test.want {
			t.Errorf("got (%q, %v), want (%q, %v)", path, err, "", test.want)
		}
	}
}

func TestRunPolicyReturnsSameErrorForPathsOutsidePolicy(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	permitted := filepath.Join(root, "work")
	if err := os.Mkdir(permitted, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	policy, err := NewPolicy([]string{permitted}, false)
	if err != nil {
		t.Fatal(err)
	}
	for name, policy := range map[string]Policy{"empty": {}, "one directory": policy} {
		t.Run(name, func(t *testing.T) {
			c := connect(t, policy).hello()
			c.send(startRun("r", root, "ASK", "x", ""))
			denied := c.receive()
			if got := denied.GetError().GetCode(); got != byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED {
				t.Fatalf("directory: got %v, want DIRECTORY_NOT_ALLOWED", got)
			}
			for _, path := range []string{file, filepath.Join(root, "missing")} {
				c.send(startRun("r", path, "ASK", "x", ""))
				if got := c.receive(); !proto.Equal(got, denied) {
					t.Errorf("%s: got %v, want %v", filepath.Base(path), got, denied)
				}
			}
		})
	}
}

func TestRunPolicyAcceptsSymlinkAlias(t *testing.T) {
	t.Parallel()
	// A temporary directory can have a symlinked ancestor. Use the resolved
	// target to test the path stored in the policy alongside the configured link.
	permitted, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	configured := filepath.Join(root, "configured")
	alias := filepath.Join(root, "alias")
	for _, link := range []string{configured, alias} {
		if err := os.Symlink(permitted, link); err != nil {
			t.Skip("symbolic links are not available")
		}
	}
	policy, err := NewPolicy([]string{configured}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := connect(t, policy).hello()
	for id, path := range map[string]string{"resolved": permitted, "configured": configured} {
		c.send(startRun(id, filepath.Join(path, "missing"), "ASK", "x", ""))
		c.expectError(id, invalidRequest)
	}
	c.send(startRun("outside-alias", filepath.Join(alias, "missing"), "ASK", "x", ""))
	c.expectError("outside-alias", byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED)
	c.send(startRun("r", alias, "ASK", "x", ""))
	if got := c.receive().GetRunEvent(); got.GetStarted() == nil {
		t.Fatalf("event = %v, want run start", got)
	}
	if got := c.receive().GetRun().GetOutcome(); got != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
		t.Fatalf("outcome = %v, want completed", got)
	}
}

func TestRunAnswerAndSessions(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	policy, err := NewPolicy([]string{directory}, true)
	if err != nil {
		t.Fatal(err)
	}
	c := connect(t, policy).hello()
	c.send(startRun("1", directory, "ASK", "ask", ""))
	c.receive()
	request := c.receive().GetRunEvent().GetPermissionRequest()
	c.send(startRun("2", directory, "ASK", "x", "new"))
	c.expectError("2", invalidRequest)
	answer := &byoav1.ClientMessage{Id: "3", Request: &byoav1.ClientMessage_AnswerPermission{AnswerPermission: &byoav1.AnswerPermissionRequest{
		RunId: "1", PermissionRequestId: request.GetPermissionRequestId(), OptionId: "ok",
	}}}
	line, _ := protojson.Marshal(answer)
	c.send(string(line))
	seen := map[string]bool{}
	for range 4 {
		switch got := c.receive(); {
		case got.GetAnswerPermission() != nil:
			seen["answer"] = true
		case got.GetRunEvent().GetPermissionResolved().GetOptionId() == "ok":
			seen["resolved"] = true
		case got.GetRunEvent().GetMessageChunk().GetText() == "ok":
			seen["message"] = true
		case got.GetRun() != nil:
			seen["run"] = true
		}
	}
	if len(seen) != 4 {
		t.Fatalf("messages = %v", seen)
	}
	c.send(startRun("4", directory, "AUTO_APPROVE", "x", "new"))
	c.receive()
	if got := c.receive(); got.GetRun() == nil || !c.driver.request.AutoApprove {
		t.Fatalf("the session is free again: %v", got)
	}
}

func TestCodexPersistentRulesFollowHostPolicy(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	policy, err := NewPolicy([]string{directory}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		policy Policy
		want   bool
	}{
		{"disabled", policy, false},
		{"enabled", policy.WithCodexPersistentRules(), true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			c := connect(t, test.policy).hello()
			// Unknown protocol fields cannot override host policy.
			line := strings.Replace(startRun("r", directory, "ASK", "x", ""), `"prompt":`, `"allowCodexPersistentRules":true,"prompt":`, 1)
			c.send(line)
			if got := c.receive().GetRunEvent(); got.GetStarted() == nil {
				t.Fatalf("event = %v, want run start", got)
			}
			if got := c.receive().GetRun().GetOutcome(); got != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
				t.Fatalf("outcome = %v, want completed", got)
			}
			if got := c.driver.request.AllowCodexPersistentRules; got != test.want {
				t.Errorf("driver opt-in = %v, want %v", got, test.want)
			}
		})
	}
}

func TestEndOfInputStopsEverything(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	policy, err := NewPolicy([]string{directory}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := connect(t, policy).hello()
	c.send(startRun("1", directory, "ASK", "wait", ""))
	c.receive()
	_ = c.input.Close()
	c.expectError("1", cancelled)
	select {
	case err := <-c.ended:
		if err != nil || !c.driver.closed.Load() {
			t.Fatalf("error = %v, closed = %v", err, c.driver.closed.Load())
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the server did not stop")
	}
}

func TestOverdueStop(t *testing.T) {
	t.Parallel()
	for closing, want := range map[time.Duration]bool{time.Second: false, time.Hour: true} {
		synctest.Test(t, func(t *testing.T) {
			var overdue atomic.Bool
			started := time.Now()
			if err := Serve(t.Context(), Options{
				Drivers: []agent.Driver{&driver{closing: closing}}, Log: slog.New(slog.DiscardHandler),
				Input: strings.NewReader(""), Output: io.Discard,
				Overdue: func() {
					overdue.Store(true)
					if elapsed := time.Since(started); elapsed != StopLimit {
						t.Errorf("overdue after %v", elapsed)
					}
				},
			}); err != nil {
				t.Fatal(err)
			}
			if overdue.Load() != want {
				t.Errorf("a stop of %v: overdue = %v", closing, overdue.Load())
			}
		})
	}
}

// blockedLog is a log without a reader.
type blockedLog struct {
	slog.Handler
	released chan struct{}
}

func (l blockedLog) Enabled(context.Context, slog.Level) bool { return true }

func (l blockedLog) Handle(context.Context, slog.Record) error {
	<-l.released
	return nil
}

func TestBlockedLogDoesNotHideAnOverdueStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		released := make(chan struct{})
		started := time.Now()
		if err := Serve(t.Context(), Options{
			Drivers: []agent.Driver{&driver{}}, Log: slog.New(blockedLog{released: released}), Input: strings.NewReader("x\n"), Output: io.Discard,
			Overdue: func() { close(released) },
		}); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(started); elapsed < StopLimit || elapsed > StopLimit+10*time.Second {
			t.Errorf("stopped after %v", elapsed)
		}
	})
}

func TestCancellationIsAnError(t *testing.T) {
	t.Parallel()
	input, open := io.Pipe()
	defer open.Close()
	ctx, cancel := context.WithCancel(t.Context())
	d := &driver{}
	time.AfterFunc(10*time.Millisecond, cancel)
	err := Serve(ctx, Options{Drivers: []agent.Driver{d}, Log: slog.New(slog.DiscardHandler), Input: input, Output: io.Discard})
	if !errors.Is(err, context.Canceled) || !d.closed.Load() {
		t.Fatalf("error = %v, closed = %v", err, d.closed.Load())
	}
}

// blockedWriter is a client that never reads.
type blockedWriter struct{ released chan struct{} }

func (w blockedWriter) Write([]byte) (int, error) {
	<-w.released
	return 0, io.ErrClosedPipe
}

func TestBlockedClientDoesNotKeepTheServer(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	policy, err := NewPolicy([]string{directory}, false)
	if err != nil {
		t.Fatal(err)
	}
	// A run, more answers than the output queue holds, and the end of the input.
	// The second number also fills the input queue. The test uses the real time:
	// synctest does not advance its time while a request waits for a mutex.
	for _, lines := range []int{outputQueue + inputQueue/2, 2 * (outputQueue + inputQueue)} {
		writer := blockedWriter{released: make(chan struct{})}
		input := `{"id":"h","hello":{"protocolVersion":{"major":1}}}` + "\n" + startRun("1", directory, "ASK", "wait", "") + "\n" +
			strings.Repeat("x\n", lines)
		d := &driver{}
		ended := make(chan error, 1)
		go func() {
			ended <- Serve(t.Context(), Options{
				Drivers: []agent.Driver{d}, Policy: policy, Log: slog.New(slog.DiscardHandler),
				Input: strings.NewReader(input), Output: writer,
				limits: limits{input: 20 * time.Millisecond, abandon: 20 * time.Millisecond, flush: 20 * time.Millisecond},
			})
		}()
		select {
		case err := <-ended:
			if err != nil || !d.closed.Load() {
				t.Errorf("%d lines: error = %v, closed = %v", lines, err, d.closed.Load())
			}
		case <-time.After(30 * time.Second):
			t.Errorf("%d lines: the server did not stop", lines)
		}
		close(writer.released)
	}
}

func TestNewPolicyRejectsInvalidDirectories(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"relative", file, file + "-missing"} {
		if _, err := NewPolicy([]string{path}, false); err == nil {
			t.Errorf("%q must not be valid", path)
		}
	}
}
