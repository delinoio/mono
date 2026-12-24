// SPDX-License-Identifier: Apache-2.0

// Package agenttest helps to test the drivers. A test starts its own test
// binary as a fake agent, so that the test covers the real process handling.
package agenttest

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/oss/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

const (
	scenarioVariable = "BYOA_TEST_SCENARIO"
	versionVariable  = "BYOA_TEST_VERSION"
	logVariable      = "BYOA_TEST_LOG"
)

// Timeout limits each wait of a test.
const Timeout = 20 * time.Second

// Object is a JSON object.
type Object = map[string]any

// Conn is the stdio of the fake agent.
type Conn struct {
	Scenario string

	mu sync.Mutex
	in *bufio.Scanner
}

// Main runs the fake agent when the process is one, and otherwise the tests.
// Call it from TestMain.
func Main(m *testing.M, fake func(*Conn)) {
	scenario := os.Getenv(scenarioVariable)
	if scenario == "" {
		os.Exit(m.Run())
	}
	if slices.Contains(os.Args[1:], "--version") {
		fmt.Printf("fake-agent v%s (test)\n", os.Getenv(versionVariable))
		os.Exit(0)
	}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(nil, 64<<20)
	c := &Conn{Scenario: scenario, in: in}
	c.Log("start " + strings.Join(os.Args[1:], " "))
	fake(c)
	c.Log("end")
	os.Exit(0)
}

// Read returns the next message. It returns false at the end of stdin.
func (c *Conn) Read() (Object, bool) {
	if !c.in.Scan() {
		return nil, false
	}
	message := Object{}
	if err := json.Unmarshal(c.in.Bytes(), &message); err != nil {
		panic(err)
	}
	return message, true
}

// Write sends a message.
func (c *Conn) Write(message Object) {
	line, err := json.Marshal(message)
	if err != nil {
		panic(err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	fmt.Printf("%s\n", line)
}

// Reply sends the result of a JSON-RPC request.
func (c *Conn) Reply(request Object, result any) {
	c.Write(Object{"jsonrpc": "2.0", "id": request["id"], "result": result})
}

// Fail sends the error of a JSON-RPC request.
func (c *Conn) Fail(request Object, code int, data any) {
	c.Write(Object{"jsonrpc": "2.0", "id": request["id"], "error": Object{"code": code, "message": "secret detail", "data": data}})
}

// Notify sends a JSON-RPC notification.
func (c *Conn) Notify(method string, params any) {
	c.Write(Object{"jsonrpc": "2.0", "method": method, "params": params})
}

// Log writes a line that the test reads with Agent.Log.
func (c *Conn) Log(text string) {
	file, err := os.OpenFile(os.Getenv(logVariable), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	defer file.Close()
	fmt.Fprintln(file, text)
}

// LogJSON writes a label and a value.
func (c *Conn) LogJSON(label string, value any) {
	raw, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	c.Log(label + " " + string(raw))
}

// Agent is the program of the fake agent.
type Agent struct {
	Path string
	log  string
}

// Install selects the scenario for every fake agent that the test starts.
func Install(t *testing.T, scenario, version string) *Agent {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Path: path, log: filepath.Join(t.TempDir(), "log")}
	t.Setenv(scenarioVariable, scenario)
	t.Setenv(versionVariable, version)
	t.Setenv(logVariable, a.log)
	return a
}

// Log returns the lines with the prefix, without it.
func (a *Agent) Log(t *testing.T, prefix string) []string {
	t.Helper()
	data, err := os.ReadFile(a.log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var lines []string
	for line := range strings.Lines(string(data)) {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), prefix); ok {
			lines = append(lines, strings.TrimSpace(rest))
		}
	}
	return lines
}

// Sink records the events of a run.
type Sink struct {
	// Answer selects the option of a permission request. Nil leaves each
	// request open until its context ends.
	Answer func(*byoav1.PermissionRequest) (string, bool)
	// OnEvent is called after each event.
	OnEvent func(event string)

	mu         sync.Mutex
	Events     []string
	ToolCalls  []*byoav1.ToolCall
	Permission []*byoav1.PermissionRequest
	// StartError is the result of Started.
	StartError error
}

func (s *Sink) add(event string) {
	s.mu.Lock()
	s.Events = append(s.Events, event)
	s.mu.Unlock()
	if s.OnEvent != nil {
		s.OnEvent(event)
	}
}

type sink struct{ *Sink }

// AsSink returns the agent.Sink that records into s.
func (s *Sink) AsSink() agent.Sink { return sink{s} }

func (s sink) Started(session, model string) error {
	s.add("started " + session + " " + model)
	return s.StartError
}

func (s sink) Message(id, text string)   { s.add("message " + id + " " + text) }
func (s sink) Reasoning(id, text string) { s.add("reasoning " + id + " " + text) }

func (s sink) ToolCall(call *byoav1.ToolCall) {
	s.mu.Lock()
	s.ToolCalls = append(s.ToolCalls, call)
	s.mu.Unlock()
	s.add("tool " + call.GetToolCallId() + " " + strings.TrimPrefix(call.GetStatus().String(), "TOOL_CALL_STATUS_"))
}

func (s sink) Permission(ctx context.Context, request *byoav1.PermissionRequest) (string, bool) {
	s.mu.Lock()
	s.Sink.Permission = append(s.Sink.Permission, request)
	s.mu.Unlock()
	s.add("permission " + request.GetToolCall().GetToolCallId())
	if s.Answer == nil {
		<-ctx.Done()
		s.add("permission closed")
		return "", false
	}
	return s.Answer(request)
}

// Choose answers each request with the option of the kind.
func Choose(kind byoav1.PermissionOptionKind) func(*byoav1.PermissionRequest) (string, bool) {
	return func(request *byoav1.PermissionRequest) (string, bool) {
		for _, option := range request.GetOptions() {
			if option.GetKind() == kind {
				return option.GetOptionId(), true
			}
		}
		return "", false
	}
}

// Code returns the error code of err.
func Code(err error) byoav1.ErrorCode {
	if err == nil {
		return byoav1.ErrorCode_ERROR_CODE_UNSPECIFIED
	}
	return agent.AsError(err).Code
}
