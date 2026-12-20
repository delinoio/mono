// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/eventlog"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/install"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/pins"
	"github.com/delinoio/mono/go/uuidv7"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

const testCredential = "test-credential-value"

// syncBuffer is a goroutine-safe stdout.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type harness struct {
	t        *testing.T
	stateDir string
	stdout   *syncBuffer
	agent    *fakeAgent
	launches []Launch
	cfg      Config
	cancel   context.CancelFunc
	done     chan ExitCode
}

type harnessOption func(*harness, *sandcrewv1.BridgeStartConfig)

func newHarness(t *testing.T, options ...harnessOption) *harness {
	t.Helper()
	stateDir := filepath.Join(t.TempDir(), ".sandcrew")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, stateDir: stateDir, stdout: &syncBuffer{}}
	start := &sandcrewv1.BridgeStartConfig{
		SessionId:      "0190f3c4-0000-7000-8000-000000000001",
		Vendor:         sandcrewv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE,
		CredentialKind: sandcrewv1.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CLAUDE_OAUTH_TOKEN,
		PermissionMode: sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE,
	}
	p, err := pins.Load()
	if err != nil {
		t.Fatal(err)
	}
	h.cfg = Config{
		StateDir:      stateDir,
		Environ:       []string{"PATH=/usr/bin", "SANDCREW_SESSION_ID=" + start.SessionId, "SANDCREW_VENDOR_CREDENTIAL=" + testCredential, "MY_SECRET=kept"},
		Stdout:        h.stdout,
		BridgeVersion: "1.2.3+abc",
		GuestOS:       sandcrewv1.GuestOs_GUEST_OS_LINUX,
		Target:        pins.TargetLinuxAMD64,
		Pins:          p,
		Install: func(context.Context, sandcrewv1.AgentVendor) (install.Result, error) {
			return install.Result{RuntimePath: "/agents/node/bin/node", AdapterEntry: "/agents/adapter/dist/index.js"}, nil
		},
		StartAgent: func(_ context.Context, launch Launch) (agent.Agent, error) {
			h.launches = append(h.launches, launch)
			return agent.NewACPAgent(h.agent, agent.ACPOptions{Handler: launch.Handler, ClientInfo: launch.ClientInfo, AuthMethodID: launch.AuthMethodID}), nil
		},
		PollInterval:         5 * time.Millisecond,
		FallbackPollInterval: 5 * time.Millisecond,
		CredentialInterval:   5 * time.Millisecond,
	}
	h.agent = newFakeAgent(t)
	for _, option := range options {
		option(h, start)
	}
	h.writeStart(start)
	return h
}

func (h *harness) writeStart(start *sandcrewv1.BridgeStartConfig) {
	data, err := protojson.Marshal(start)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.stateDir, StartFileName), data, 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) run() {
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.done = make(chan ExitCode, 1)
	go func() { h.done <- Run(ctx, h.cfg) }()
	h.t.Cleanup(func() {
		cancel()
		select {
		case <-h.done:
		case <-time.After(10 * time.Second):
			h.t.Error("the bridge did not stop")
		}
	})
}

func (h *harness) wait() ExitCode {
	h.t.Helper()
	select {
	case code := <-h.done:
		h.done <- code
		return code
	case <-time.After(10 * time.Second):
		h.t.Fatal("the bridge did not exit")
		return 0
	}
}

func (h *harness) stop() ExitCode {
	h.cancel()
	return h.wait()
}

// events parses every stdout line.
func (h *harness) events() []*sandcrewv1.BridgeEvent {
	h.t.Helper()
	var out []*sandcrewv1.BridgeEvent
	for _, line := range strings.Split(strings.TrimSuffix(h.stdout.String(), "\n"), "\n") {
		if line == "" {
			continue
		}
		event, err := eventlog.Decode([]byte(line))
		if err != nil {
			h.t.Fatalf("stdout line does not parse: %v: %s", err, line)
		}
		out = append(out, event)
	}
	return out
}

func kind(event *sandcrewv1.BridgeEvent) string { return eventKind(event) }

func kinds(events []*sandcrewv1.BridgeEvent) []string {
	out := make([]string, 0, len(events))
	for _, event := range events {
		out = append(out, kind(event))
	}
	return out
}

// waitFor waits until an event after index from matches match and returns
// its index.
func (h *harness) waitFor(from int, what string, match func(*sandcrewv1.BridgeEvent) bool) int {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		events := h.events()
		for i := from; i < len(events); i++ {
			if match(events[i]) {
				return i
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	h.t.Fatalf("no %s event; events: %v", what, kinds(h.events()))
	return -1
}

func (h *harness) waitKind(from int, k string) int {
	h.t.Helper()
	return h.waitFor(from, k, func(e *sandcrewv1.BridgeEvent) bool { return kind(e) == k })
}

func (h *harness) waitState(from int, state sandcrewv1.AgentActivity) int {
	h.t.Helper()
	return h.waitFor(from, state.String(), func(e *sandcrewv1.BridgeEvent) bool { return e.GetSessionState().GetState() == state })
}

func (h *harness) waitIdle() int {
	h.t.Helper()
	return h.waitState(0, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
}

// write writes an input file the way WriteDevSessionFile does: a temporary
// name and a rename.
func (h *harness) write(input *sandcrewv1.BridgeInput) string {
	h.t.Helper()
	if input.InputId == "" {
		id, err := uuidv7.NewString()
		if err != nil {
			h.t.Fatal(err)
		}
		input.InputId = id
	}
	data, err := protojson.Marshal(input)
	if err != nil {
		h.t.Fatal(err)
	}
	h.writeRaw(input.InputId+".json", data)
	return input.InputId
}

func (h *harness) writeRaw(name string, data []byte) {
	h.t.Helper()
	dir := filepath.Join(h.stateDir, InboxDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		h.t.Fatal(err)
	}
	tmp := filepath.Join(h.stateDir, "tmp-"+name)
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		h.t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		h.t.Fatal(err)
	}
}

func prompt(text string) *sandcrewv1.BridgeInput {
	return &sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_Prompt{Prompt: &sandcrewv1.PromptInput{Text: text}}}
}

func (h *harness) waitAccepted(from int, id string) int {
	h.t.Helper()
	return h.waitFor(from, "input_accepted "+id, func(e *sandcrewv1.BridgeEvent) bool { return e.GetInputAccepted().GetInputId() == id })
}

func (h *harness) waitRejected(from int, id string, reason sandcrewv1.InputRejectionReason) int {
	h.t.Helper()
	i := h.waitFor(from, "input_rejected "+id, func(e *sandcrewv1.BridgeEvent) bool { return e.GetInputRejected().GetInputId() == id })
	if got := h.events()[i].GetInputRejected().GetReason(); got != reason {
		h.t.Fatalf("input %s rejected with %s, want %s", id, got, reason)
	}
	return i
}

// checkLog compares the event log with stdout: the same lines in the same
// order, without credential_update, with consecutive sequence numbers and
// log end offsets that match the byte offsets.
//
// The bridge can still be running and writing events. It appends each
// event to the log and then writes it to stdout, so a read between the two
// writes sees one more line in the log. checkLog compares until the two
// outputs match; a missing, extra or reordered line does not go away and
// fails the test at the deadline.
func (h *harness) checkLog() {
	h.t.Helper()
	var stdoutLogged, logLines []string
	deadline := time.Now().Add(5 * time.Second)
	for {
		stdoutLogged, logLines = h.loggedLines()
		if slices.Equal(stdoutLogged, logLines) {
			break
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("stdout and event log differ:\nstdout: %q\nlog:    %q", stdoutLogged, logLines)
		}
		time.Sleep(2 * time.Millisecond)
	}
	offset := 0
	for i, line := range logLines {
		offset += len(line)
		event, err := eventlog.Decode([]byte(line))
		if err != nil {
			h.t.Fatal(err)
		}
		if event.GetSequence() != uint64(i+1) {
			h.t.Fatalf("line %d has sequence %d", i, event.GetSequence())
		}
		if event.GetLogEndOffset() != uint64(offset) {
			h.t.Fatalf("line %d has log end offset %d, want %d", i, event.GetLogEndOffset(), offset)
		}
		if event.GetTime() == nil {
			h.t.Fatalf("line %d has no time", i)
		}
	}
}

// loggedLines returns the stdout lines without credential_update and the
// event log lines.
func (h *harness) loggedLines() (stdoutLogged, logLines []string) {
	h.t.Helper()
	data, err := os.ReadFile(filepath.Join(h.stateDir, EventsFileName))
	if err != nil {
		h.t.Fatal(err)
	}
	stdoutLogged = loggedStdoutLines(h.t, h.stdout.String())
	logLines = strings.SplitAfter(string(data), "\n")
	logLines = slices.DeleteFunc(logLines, func(s string) bool { return s == "" })
	return stdoutLogged, logLines
}

// loggedStdoutLines returns the stdout lines that the bridge also writes to
// the event log: every line except the ones that carry a credential_update
// event. It decodes each line and checks the event's oneof case, so a line
// whose text only contains the string "credentialUpdate" stays in the result.
func loggedStdoutLines(t testing.TB, stdout string) []string {
	t.Helper()
	var out []string
	for _, line := range strings.SplitAfter(stdout, "\n") {
		if line == "" {
			continue
		}
		event, err := eventlog.Decode([]byte(line))
		if err != nil {
			t.Fatalf("stdout line does not parse: %v: %s", err, line)
		}
		if event.GetCredentialUpdate() != nil {
			continue
		}
		out = append(out, line)
	}
	return out
}

func TestLoggedStdoutLines(t *testing.T) {
	t.Parallel()

	const (
		transcript = `{"sequence":"1","agentMessageChunk":{"content":{"text":"credentialUpdate"}}}` + "\n"
		credential = `{"sequence":"2","credentialUpdate":{"kind":"VENDOR_CREDENTIAL_KIND_UNSPECIFIED","revision":"3"}}` + "\n"
		plain      = `{"sequence":"3","agentMessageChunk":{"content":{"text":"hello"}}}` + "\n"
	)
	tests := []struct {
		name   string
		stdout string
		want   []string
	}{
		{"transcript text with the literal is kept", transcript, []string{transcript}},
		{"credential update is excluded", credential, nil},
		{"only the credential update is dropped", transcript + credential + plain, []string{transcript, plain}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := loggedStdoutLines(t, tt.stdout)
			if !slices.Equal(got, tt.want) {
				t.Fatalf("loggedStdoutLines = %q, want %q", got, tt.want)
			}
		})
	}

	// A real mismatch between stdout and the log is still visible: the
	// filtered stdout differs from a log that lacks the transcript line.
	got := loggedStdoutLines(t, transcript+credential+plain)
	if slices.Equal(got, []string{plain}) {
		t.Fatal("the transcript line was dropped from the compared stdout")
	}
}

func inboxFiles(t *testing.T, stateDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(stateDir, InboxDirName))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}
