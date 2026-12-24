// SPDX-License-Identifier: Apache-2.0

package serve

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/delinoio/mono/oss/byoa/agent"
	"github.com/delinoio/mono/oss/byoa/engine"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// echoDriver sends the prompt as a message. The prompt "wait" waits for the
// cancellation.
type echoDriver struct{ closed chan struct{} }

func (d *echoDriver) Agent() byoav1.Agent { return byoav1.Agent_AGENT_CODEX }
func (d *echoDriver) Status(context.Context) *byoav1.AgentStatus {
	return &byoav1.AgentStatus{Agent: byoav1.Agent_AGENT_CODEX}
}
func (d *echoDriver) Login(_ context.Context, _ byoav1.LoginMethod, progress func(*byoav1.LoginProgress)) error {
	progress(&byoav1.LoginProgress{Step: &byoav1.LoginProgress_Browser{Browser: &byoav1.BrowserLogin{Url: "https://example.com"}}})
	return &agent.Error{Code: byoav1.ErrorCode_ERROR_CODE_USAGE_LIMIT_REACHED, Message: "limit", RetryTime: time.Unix(60, 0)}
}
func (d *echoDriver) Logout(context.Context) error { return fmt.Errorf("a defect with /secret/path") }
func (d *echoDriver) Close()                       { close(d.closed) }
func (d *echoDriver) Run(ctx context.Context, request agent.RunRequest, sink agent.Sink) (byoav1.RunOutcome, error) {
	if err := sink.Started("s-"+request.Prompt, ""); err != nil {
		return 0, err
	}
	if request.Prompt == "wait" {
		<-ctx.Done()
		return 0, ctx.Err()
	}
	sink.Message("1", request.Prompt)
	return byoav1.RunOutcome_RUN_OUTCOME_COMPLETED, nil
}

type client struct {
	t      *testing.T
	in     *io.PipeWriter
	out    *bufio.Reader
	ended  chan error
	driver *echoDriver
	dir    string
}

func connect(t *testing.T) *client {
	t.Helper()
	dir := t.TempDir()
	driver := &echoDriver{closed: make(chan struct{})}
	logger := slog.New(slog.DiscardHandler)
	e, err := engine.New(engine.Policy{AllowedDirectories: []string{dir}}, []agent.Driver{driver}, logger)
	if err != nil {
		t.Fatal(err)
	}
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	c := &client{t: t, in: inWriter, out: bufio.NewReaderSize(outReader, MaxLineSize), ended: make(chan error, 1), driver: driver, dir: dir}
	go func() {
		c.ended <- Serve(t.Context(), Config{Engine: e, Version: "1.2.3", Logger: logger}, inReader, outWriter)
	}()
	t.Cleanup(func() { _ = inWriter.Close(); _ = outReader.Close() })
	return c
}

func (c *client) send(line string) {
	c.t.Helper()
	if _, err := io.WriteString(c.in, line+"\n"); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) read() *byoav1.ServerMessage {
	c.t.Helper()
	line, err := c.out.ReadString('\n')
	if err != nil {
		c.t.Fatal(err)
	}
	message := &byoav1.ServerMessage{}
	if err := protojson.Unmarshal([]byte(line), message); err != nil {
		c.t.Fatalf("%v: %s", err, line)
	}
	return message
}

func (c *client) wantError(id string, code byoav1.ErrorCode) *byoav1.Error {
	c.t.Helper()
	message := c.read()
	if message.GetRequestId() != id || message.GetError().GetCode() != code {
		c.t.Fatalf("got %v, want the error %v for %q", message, code, id)
	}
	return message.GetError()
}

func (c *client) hello() {
	c.t.Helper()
	c.send(`{"id":"hello","hello":{"protocolVersion":{"major":1,"minor":7},"futureField":1}}`)
	if got := c.read(); got.GetRequestId() != "hello" || got.GetHello().GetByoaVersion() != "1.2.3" || got.GetHello().GetProtocolVersion().GetMajor() != 1 {
		c.t.Fatalf("unexpected greeting %v", got)
	}
}

func (c *client) run(id, prompt string) string {
	return fmt.Sprintf(`{"id":%q,"startRun":{"agent":"AGENT_CODEX","prompt":%q,"workingDirectory":%q,"permissionMode":"PERMISSION_MODE_ASK"}}`, id, prompt, c.dir)
}

func TestGreetingIsFirst(t *testing.T) {
	c := connect(t)
	c.send(`{"id":"1","listAgents":{}}`)
	c.wantError("1", byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST)
	c.send(`{"id":"2","hello":{"protocolVersion":{"major":2}}}`)
	c.wantError("2", byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_PROTOCOL)
	c.send(`{"id":"3","listAgents":{}}`)
	c.wantError("3", byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST)
	c.hello()
	c.send(`{"id":"4","listAgents":{}}`)
	if got := c.read(); got.GetRequestId() != "4" || len(got.GetListAgents().GetAgents()) != 1 {
		t.Fatalf("unexpected answer %v", got)
	}
}

func TestInvalidLines(t *testing.T) {
	c := connect(t)
	c.hello()
	c.send(`not json`)
	c.wantError("", byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST)
	c.send(`{"id":"1","cancel":5}`)
	c.wantError("1", byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST)
	c.send(`{"listAgents":{}}`)
	c.wantError("", byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST)
	c.send(`{"id":"2","futureRequest":{}}`)
	c.wantError("2", byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_REQUEST)
	c.send(c.run("3", strings.Repeat("x", MaxLineSize)))
	c.wantError("", byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST)
	// The connection continues, also with a line of the maximum length.
	line := `{"id":"4","listAgents":{}`
	c.send(line + strings.Repeat(" ", MaxLineSize-len(line)-1) + "}")
	if got := c.read(); got.GetListAgents() == nil {
		t.Fatalf("unexpected answer %v", got)
	}
}

func TestRunAndCancel(t *testing.T) {
	c := connect(t)
	c.hello()
	c.send(c.run("a", "hello"))
	if got := c.read(); got.GetRequestId() != "a" || got.GetRunEvent().GetStarted().GetSessionId() != "s-hello" {
		t.Fatalf("unexpected event %v", got)
	}
	if got := c.read(); got.GetRunEvent().GetMessageChunk().GetText() != "hello" || got.GetRunEvent().GetSequence() != 2 {
		t.Fatalf("unexpected event %v", got)
	}
	if got := c.read(); got.GetRun().GetOutcome() != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
		t.Fatalf("unexpected end %v", got)
	}

	c.send(c.run("b", "wait"))
	c.read()
	// The same ID must not end the active run.
	c.send(`{"id":"b","listAgents":{}}`)
	c.wantError("", byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST)
	c.send(`{"id":"c","cancel":{"targetId":"b"}}`)
	ends := map[string]bool{}
	for range 2 {
		got := c.read()
		switch got.GetRequestId() {
		case "b":
			ends["run"] = got.GetError().GetCode() == byoav1.ErrorCode_ERROR_CODE_CANCELLED
		case "c":
			ends["cancel"] = got.GetCancel() != nil
		}
	}
	if !ends["run"] || !ends["cancel"] {
		t.Fatalf("ends %v", ends)
	}
	c.send(`{"id":"d","cancel":{"targetId":"b"}}`)
	c.wantError("d", byoav1.ErrorCode_ERROR_CODE_NOT_FOUND)
}

func TestErrorDetails(t *testing.T) {
	c := connect(t)
	c.hello()
	c.send(`{"id":"1","login":{"agent":"AGENT_CODEX","method":"LOGIN_METHOD_BROWSER"}}`)
	if got := c.read(); got.GetLoginProgress().GetBrowser().GetUrl() == "" {
		t.Fatalf("unexpected progress %v", got)
	}
	if got := c.wantError("1", byoav1.ErrorCode_ERROR_CODE_USAGE_LIMIT_REACHED); got.GetRetryTime().AsTime().Unix() != 60 {
		t.Errorf("retry time %v", got.GetRetryTime())
	}
	c.send(`{"id":"2","logout":{"agent":"AGENT_CODEX"}}`)
	if got := c.wantError("2", byoav1.ErrorCode_ERROR_CODE_INTERNAL); strings.Contains(got.GetMessage(), "secret") {
		t.Errorf("the error of a defect has its text: %q", got.GetMessage())
	}
}

func TestEndOfInputStopsTheAgents(t *testing.T) {
	c := connect(t)
	c.hello()
	c.send(c.run("a", "wait"))
	c.read()
	if err := c.in.Close(); err != nil {
		t.Fatal(err)
	}
	// The client reads nothing more, and byoa still ends.
	select {
	case err := <-c.ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("byoa still runs")
	}
	<-c.driver.closed
}
