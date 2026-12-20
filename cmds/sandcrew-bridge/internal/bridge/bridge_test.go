// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/acp"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/eventlog"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/inbox"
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

func TestRunMissingStateDir(t *testing.T) {
	t.Parallel()

	t.Run("nil logger", func(t *testing.T) {
		if code := Run(context.Background(), Config{}); code != ExitUsage {
			t.Fatalf("Run returned %v, want %v", code, ExitUsage)
		}
	})

	t.Run("supplied logger", func(t *testing.T) {
		var logs bytes.Buffer
		cfg := Config{
			Logger: slog.New(slog.NewTextHandler(&logs, nil)),
			OpenEventLog: func(string) (eventlog.File, error) {
				t.Fatal("Run opened the event log without a state directory")
				return nil, nil
			},
		}
		if code := Run(context.Background(), cfg); code != ExitUsage {
			t.Fatalf("Run returned %v, want %v", code, ExitUsage)
		}
		got := logs.String()
		if strings.Count(got, "\n") != 1 ||
			!strings.Contains(got, `level=ERROR msg="bridge configuration failed" error="bridge: no state directory"`) {
			t.Fatalf("log output = %q, want one missing state directory error", got)
		}
	})
}

func TestDefaultInstallerFiltersSubprocessEnvironment(t *testing.T) { //nolint:paralleltest // The runtime lookup uses the process PATH.
	// Not parallel: The default runtime lookup reads the process PATH.
	if runtime.GOOS == "windows" {
		t.Skip("the fake Node executable is a POSIX shell script")
	}

	h := newHarness(t)
	runtimeDir := t.TempDir()
	node := filepath.Join(runtimeDir, "bin", "node")
	npm := filepath.Join(runtimeDir, "lib", "node_modules", "npm", "bin", "npm-cli.js")
	for _, path := range []string{node, npm} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(npm, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(runtimeDir, "probe")
	install := filepath.Join(runtimeDir, "install")
	// A successful `npm ci` must leave the pinned adapter entry script; the
	// installer rejects an installation without it. The fake runs in the
	// installation directory with only the
	// runtime directory on PATH, so the script uses an absolute mkdir.
	pinnedVendor, _ := h.cfg.Pins.Vendor(sandcrewv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE)
	adapterEntry := filepath.ToSlash(filepath.Join("node_modules", filepath.FromSlash(pinnedVendor.Adapter.Name), filepath.FromSlash(pinnedVendor.Adapter.Entry)))
	script := `#!/bin/sh
if [ "$1" = --version ]; then
  printf '%s\n' '` + h.cfg.Pins.Runtimes[pins.RuntimeNode].ReportedVersion + `'
  report=$FIXTURE_DIR/probe
elif [ "$2" = ci ]; then
  report=$FIXTURE_DIR/install
  /bin/mkdir -p '` + path.Dir(adapterEntry) + `' && : > '` + adapterEntry + `'
else
  exit 1
fi
if [ "${SANDCREW_VENDOR_CREDENTIAL+x}${sAnDcReW_private+x}${AnThRoPiC_ApI_KeY+x}${codex_home+x}" ]; then
  printf 'reserved name present\n' > "$report"
elif [ "$ORDINARY_SENTINEL" != kept ] || ! command -v node >/dev/null; then
  printf 'ordinary environment missing\n' > "$report"
else
  printf 'filtered\n' > "$report"
fi
`
	if err := os.WriteFile(node, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(node))
	t.Setenv("FIXTURE_DIR", runtimeDir)
	t.Setenv("SANDCREW_VENDOR_CREDENTIAL", testCredential)
	t.Setenv("sAnDcReW_private", "stand-in")
	t.Setenv("AnThRoPiC_ApI_KeY", "stand-in")
	t.Setenv("codex_home", "stand-in")
	h.cfg.Environ = append(h.cfg.Environ[1:],
		"PATH="+filepath.Dir(node),
		"FIXTURE_DIR="+runtimeDir,
		"ORDINARY_SENTINEL=kept",
		"sAnDcReW_private=stand-in",
		"AnThRoPiC_ApI_KeY=stand-in",
		"codex_home=stand-in",
	)
	h.cfg.Install = nil
	h.run()
	h.waitIdle()
	for _, report := range []string{probe, install} {
		data, err := os.ReadFile(report)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != "filtered\n" {
			t.Errorf("%s: %s", filepath.Base(report), data)
		}
	}
}

func TestStartWritesHelloFirstAndAppliesAutoApprove(t *testing.T) {
	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	events := h.events()

	hello := events[0].GetHello()
	if hello == nil {
		t.Fatalf("first event is %s, want hello", kind(events[0]))
	}
	pinned, _ := h.cfg.Pins.Vendor(sandcrewv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE)
	want := &sandcrewv1.BridgeHello{
		BridgeVersion:   "1.2.3+abc",
		ProtocolVersion: &sandcrewv1.ProtocolVersion{Major: 1, Minor: 0},
		Vendor:          sandcrewv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE,
		AgentVersion:    pinned.Agent.Version,
		AdapterVersion:  pinned.Adapter.Version,
		GuestOs:         sandcrewv1.GuestOs_GUEST_OS_LINUX,
	}
	if !proto.Equal(hello, want) {
		t.Fatalf("hello = %v, want %v", hello, want)
	}
	// The Claude fake advertises "default" and the start permission mode
	// switches it to "bypassPermissions", so both modes are published in order.
	wantKinds := []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "mode_changed", "session_state"}
	if got := kinds(events[:idle+1]); !slices.Equal(got, wantKinds) {
		t.Fatalf("start events %v, want %v", got, wantKinds)
	}
	if events[1].GetSessionState().GetState() != sandcrewv1.AgentActivity_AGENT_ACTIVITY_STARTING {
		t.Fatalf("second event %v, want STARTING", events[1])
	}
	ready := events[2].GetAgentReady()
	if !ready.GetAgentCapabilities().GetLoadSession() || !ready.GetAgentCapabilities().GetResumeSession() || ready.GetAgentSessionId() != "fake-session" || ready.GetAgentReportedVersion() != "9.9.9" {
		t.Fatalf("agent_ready = %v", ready)
	}
	options := events[3].GetConfigOptions().GetOptions()
	if len(options) != 2 || options[0].GetCurrentValueId() != "sonnet" || len(options[0].GetValues()) != 2 ||
		options[1].GetCategory() != sandcrewv1.ConfigOptionCategory_CONFIG_OPTION_CATEGORY_SPEED || options[1].GetCurrentValueId() != "false" {
		t.Fatalf("config_options = %v", options)
	}
	advertised := events[4].GetModeChanged()
	if advertised.GetCurrentModeId() != "default" || len(advertised.GetAvailableModes()) != 3 {
		t.Fatalf("advertised mode_changed = %v", advertised)
	}
	mode := events[5].GetModeChanged()
	if mode.GetCurrentModeId() != "bypassPermissions" || mode.GetPermissionMode() != sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE || len(mode.GetAvailableModes()) != 3 {
		t.Fatalf("mode_changed = %v", mode)
	}
	methods, authIDs, setModes, _, _ := h.agent.snapshot()
	if !slices.Equal(methods[:2], []string{"initialize", "session/new"}) || len(authIDs) != 0 || !slices.Equal(setModes, []string{"bypassPermissions"}) {
		t.Fatalf("agent calls %v, auth %v, modes %v", methods, authIDs, setModes)
	}

	// The agent environment: no SANDCREW_* names, the credential under the
	// vendor name, session secrets unchanged, IS_SANDBOX for the
	// bypassPermissions mode of root guests.
	launch := h.launches[0]
	if launch.Name != "/agents/node/bin/node" || !slices.Equal(launch.Args, []string{"/agents/adapter/dist/index.js"}) || launch.Dir != filepath.Dir(h.stateDir) {
		t.Fatalf("launch = %+v", launch)
	}
	for _, entry := range launch.Env {
		if strings.HasPrefix(entry, "SANDCREW_") {
			t.Fatalf("agent environment contains %s", entry)
		}
	}
	for _, entry := range []string{"CLAUDE_CODE_OAUTH_TOKEN=" + testCredential, "MY_SECRET=kept", "IS_SANDBOX=1"} {
		if !slices.Contains(launch.Env, entry) {
			t.Fatalf("agent environment lacks %s: %v", entry, launch.Env)
		}
	}
	if strings.Contains(h.stdout.String(), testCredential) {
		t.Fatal("stdout contains the credential")
	}
	h.checkLog()
}

func TestNormalizesEveryUpdateKind(t *testing.T) {
	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	id := h.write(prompt("all-updates"))
	end := h.waitKind(idle, "turn_ended")
	h.waitState(end, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	events := h.events()[idle+1:]
	want := []string{
		"input_accepted", "user_message_chunk", "session_state",
		"user_message_chunk", "agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update", "plan",
		"mode_changed", "config_options", "unknown_update", "bridge_error", "bridge_error", "turn_ended", "session_state",
	}
	if got := kinds(events); !slices.Equal(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	if events[0].GetInputAccepted().GetInputId() != id || events[1].GetUserMessageChunk().GetContent().GetText() != "all-updates" ||
		events[2].GetSessionState().GetState() != sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING {
		t.Fatalf("turn start %v", events[:3])
	}
	if events[3].GetUserMessageChunk().GetContent().GetText() != "replayed" || events[4].GetAgentMessageChunk().GetContent().GetText() != "hello" {
		t.Fatalf("chunks %v %v", events[3], events[4])
	}
	link := events[5].GetAgentThoughtChunk().GetContent().GetResourceLink()
	if link.GetUri() != "file:///w/a.go" || link.GetName() != "a.go" || link.GetSize() != 12 {
		t.Fatalf("resource link %v", link)
	}
	call := events[6].GetToolCall()
	if call.GetToolCallId() != "call-1" || call.GetKind() != sandcrewv1.ToolKind_TOOL_KIND_EDIT || call.GetStatus() != sandcrewv1.ToolCallStatus_TOOL_CALL_STATUS_PENDING ||
		call.GetRawInput() != `{"file":"a.go"}` || len(call.GetLocations()) != 1 || call.GetLocations()[0].GetLine() != 3 || len(call.GetContent()) != 4 {
		t.Fatalf("tool call %v", call)
	}
	diff := call.GetContent()[0].GetDiff()
	if diff.GetPath() != "/w/a.go" || diff.GetOldText() != "a" || diff.GetNewText() != "b" || call.GetContent()[1].GetDiff().OldText != nil {
		t.Fatalf("diffs %v", call.GetContent())
	}
	if call.GetContent()[2].GetTerminal().GetTerminalId() != "term-1" || !strings.Contains(call.GetContent()[3].GetBlock().GetUnsupported(), `"type":"image"`) {
		t.Fatalf("terminal and image content %v", call.GetContent())
	}
	update := events[7].GetToolCallUpdate()
	if update.GetToolCallId() != "call-1" || update.GetStatus() != sandcrewv1.ToolCallStatus_TOOL_CALL_STATUS_COMPLETED || update.RawOutput == nil ||
		update.GetRawOutput() != `{"ok":true}` || update.Title != nil || update.Kind != nil || update.Content != nil {
		t.Fatalf("tool call update %v", update)
	}
	entry := events[8].GetPlan().GetEntries()[0]
	if entry.GetContent() != "Step" || entry.GetPriority() != sandcrewv1.PlanEntryPriority_PLAN_ENTRY_PRIORITY_HIGH || entry.GetStatus() != sandcrewv1.PlanEntryStatus_PLAN_ENTRY_STATUS_IN_PROGRESS {
		t.Fatalf("plan %v", entry)
	}
	if events[9].GetModeChanged().GetCurrentModeId() != "plan" || events[9].GetModeChanged().GetPermissionMode() != sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE {
		t.Fatalf("mode_changed %v", events[9])
	}
	unknown := events[11].GetUnknownUpdate()
	if unknown.GetSessionUpdate() != "available_commands_update" || !strings.Contains(unknown.GetRawJson(), `"availableCommands"`) {
		t.Fatalf("unknown_update %v", unknown)
	}
	for _, e := range events[12:14] {
		if e.GetBridgeError().GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
			t.Fatalf("bridge_error %v, want ACP_PROTOCOL_ERROR", e)
		}
	}
	if events[14].GetTurnEnded().GetStopReason() != sandcrewv1.StopReason_STOP_REASON_END_TURN {
		t.Fatalf("turn_ended %v", events[14])
	}
	if files := inboxFiles(t, h.stateDir); len(files) != 0 {
		t.Fatalf("inbox files remain: %v", files)
	}
	h.checkLog()
}

func TestPromptResultRequiresStopReason(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		prompt string
		reason sandcrewv1.StopReason
	}{
		{"null result", sandcrewv1.StopReason_STOP_REASON_UNSPECIFIED},
		{"missing stop reason", sandcrewv1.StopReason_STOP_REASON_UNSPECIFIED},
		{"null stop reason", sandcrewv1.StopReason_STOP_REASON_UNSPECIFIED},
		{"empty stop reason", sandcrewv1.StopReason_STOP_REASON_UNSPECIFIED},
		{"valid stop reason", sandcrewv1.StopReason_STOP_REASON_END_TURN},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.run()
			idle := h.waitIdle()
			h.write(prompt(tc.prompt))
			working := h.waitState(idle+1, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
			end := h.waitKind(working+1, "turn_ended")
			nextIdle := h.waitState(end+1, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
			events := h.events()
			want := []string{"turn_ended", "session_state"}
			if tc.reason == sandcrewv1.StopReason_STOP_REASON_UNSPECIFIED {
				want = append([]string{"bridge_error"}, want...)
			}
			if got := kinds(events[working+1 : nextIdle+1]); !slices.Equal(got, want) {
				t.Fatalf("events after WORKING = %v, want %v", got, want)
			}
			if tc.reason == sandcrewv1.StopReason_STOP_REASON_UNSPECIFIED {
				diagnostic := events[working+1].GetBridgeError()
				if diagnostic.GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR ||
					diagnostic.GetMessage() != "session/prompt failed: the request failed" {
					t.Fatalf("unexpected bridge error: %v", diagnostic)
				}
			}
			if got := events[end].GetTurnEnded().GetStopReason(); got != tc.reason {
				t.Fatalf("stop reason = %s, want %s", got, tc.reason)
			}
			h.checkLog()
		})
	}
}

func TestPromptDuringTurnIsQueued(t *testing.T) {
	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	first := h.write(prompt("wait"))
	h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	second := h.write(prompt("second"))
	accepted := h.waitAccepted(idle, second)
	// The queued prompt is not sent before the first turn ends.
	time.Sleep(30 * time.Millisecond)
	for _, e := range h.events()[accepted:] {
		if e.GetUserMessageChunk().GetContent().GetText() == "second" {
			t.Fatal("the queued prompt was sent during the turn")
		}
	}
	close(h.agent.release)
	firstEnd := h.waitKind(accepted, "turn_ended")
	secondChunk := h.waitFor(firstEnd, "second prompt", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetUserMessageChunk().GetContent().GetText() == "second"
	})
	h.waitFor(secondChunk, "second answer", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetAgentMessageChunk().GetContent().GetText() == "echo: second"
	})
	secondEnd := h.waitKind(secondChunk, "turn_ended")
	h.waitState(secondEnd, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	// Between the turns the bridge stays WORKING: no IDLE before the
	// second turn starts.
	for _, e := range h.events()[firstEnd:secondChunk] {
		if e.GetSessionState().GetState() == sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE {
			t.Fatal("IDLE between a turn and a queued prompt")
		}
	}
	h.waitAccepted(0, first)
	h.checkLog()
}

func TestAutoApproveAnswersAndRecordsPermissionRequests(t *testing.T) {
	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	h.write(prompt("permission"))
	request := h.waitKind(idle, "permission_request")
	response := h.waitKind(request, "permission_response")
	h.waitKind(response, "turn_ended")
	events := h.events()
	req := events[request].GetPermissionRequest()
	if req.GetToolCallId() != "call-2" || len(req.GetOptions()) != 3 || req.GetToolCall().GetTitle() != "Run ls" ||
		req.GetOptions()[0].GetKind() != sandcrewv1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE {
		t.Fatalf("permission_request %v", req)
	}
	if !uuidv7.Valid(req.GetPermissionRequestId()) {
		t.Fatalf("permission request ID %q is no UUID v7", req.GetPermissionRequestId())
	}
	resp := events[response].GetPermissionResponse()
	want := &sandcrewv1.PermissionResponse{
		PermissionRequestId: req.GetPermissionRequestId(),
		Outcome:             sandcrewv1.PermissionOutcome_PERMISSION_OUTCOME_SELECTED,
		OptionId:            "once",
		AutoApproved:        true,
	}
	if !proto.Equal(resp, want) {
		t.Fatalf("permission_response %v, want %v", resp, want)
	}
	for _, e := range events[request:response] {
		if e.GetSessionState().GetState() == sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION {
			t.Fatal("an auto-approved request waited for permission")
		}
	}
	_, _, _, _, permissions := h.agent.snapshot()
	if fmt.Sprint(permissions) != "[map[outcome:map[optionId:once outcome:selected]]]" {
		t.Fatalf("agent received %v", permissions)
	}
	h.checkLog()
}

// A permission request without a valid tool call or without options gets the
// JSON-RPC error invalid params and one ACP_PROTOCOL_ERROR. It starts no
// pending request and publishes no permission event, so the turn does not wait
// on a request that nobody can answer. A valid request after it works as usual.
func TestMalformedPermissionRequestsAreRejectedWithoutPendingState(t *testing.T) {
	for name, mode := range map[string]harnessOption{"auto-approve": nil, "ask": askMode} {
		t.Run(name, func(t *testing.T) {
			var options []harnessOption
			if mode != nil {
				options = append(options, mode)
			}
			h := newHarness(t, options...)
			h.run()
			idle := h.waitIdle()
			h.write(prompt("malformed permission requests"))
			// The valid request of the fake agent waits in ASK mode.
			if name == "ask" {
				request := h.waitKind(idle, "permission_request")
				requestID := h.events()[request].GetPermissionRequest().GetPermissionRequestId()
				h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_PermissionAnswer{PermissionAnswer: &sandcrewv1.PermissionAnswerInput{
					PermissionRequestId: requestID, OptionId: "once",
				}}})
			}
			h.waitKind(idle, "turn_ended")
			h.waitIdle()
			events := h.events()[idle:]
			requests, protocolErrors := 0, 0
			for _, event := range events {
				if event.GetPermissionRequest() != nil {
					requests++
					if got := event.GetPermissionRequest().GetToolCallId(); got != "call-3" {
						t.Fatalf("permission_request for tool call %q, want call-3", got)
					}
				}
				if event.GetBridgeError().GetKind() == sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
					protocolErrors++
				}
			}
			const malformed = 8
			if requests != 1 || protocolErrors != malformed {
				t.Fatalf("%d permission_request events and %d protocol errors, want 1 and %d: %v", requests, protocolErrors, malformed, kinds(events))
			}
			codes := h.agent.requestErrors()
			if len(codes) != malformed {
				t.Fatalf("the agent received %d error responses, want %d: %v", len(codes), malformed, codes)
			}
			for _, code := range codes {
				if code != acp.CodeInvalidParams {
					t.Fatalf("error codes %v, want only %d", codes, acp.CodeInvalidParams)
				}
			}
			_, _, _, _, permissions := h.agent.snapshot()
			if fmt.Sprint(permissions) != "[map[outcome:map[optionId:once outcome:selected]]]" {
				t.Fatalf("agent received %v", permissions)
			}
			h.checkLog()
		})
	}
}

func askMode(_ *harness, start *sandcrewv1.BridgeStartConfig) {
	start.PermissionMode = sandcrewv1.PermissionMode_PERMISSION_MODE_ASK
}

func TestAskModeForwardsPermissionRequests(t *testing.T) {
	h := newHarness(t, askMode)
	h.run()
	idle := h.waitIdle()
	if mode := h.events()[idle-1].GetModeChanged(); mode.GetCurrentModeId() != "default" || mode.GetPermissionMode() != sandcrewv1.PermissionMode_PERMISSION_MODE_ASK {
		t.Fatalf("start mode_changed %v", mode)
	}
	if _, _, setModes, _, _ := h.agent.snapshot(); len(setModes) != 0 {
		t.Fatalf("the agent already was in its asking mode, but got set_mode %v", setModes)
	}
	h.write(prompt("permission"))
	request := h.waitKind(idle, "permission_request")
	waiting := h.waitState(request, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION)
	requestID := h.events()[request].GetPermissionRequest().GetPermissionRequestId()

	answer := func(requestID, optionID string) string {
		return h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_PermissionAnswer{PermissionAnswer: &sandcrewv1.PermissionAnswerInput{
			PermissionRequestId: requestID, OptionId: optionID,
		}}})
	}
	h.waitRejected(waiting, answer("", "once"), sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED)
	h.waitRejected(waiting, answer(requestID, ""), sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED)
	h.waitRejected(waiting, answer("0190f3c4-0000-7000-8000-00000000dead", "once"), sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_UNKNOWN_PERMISSION_REQUEST)
	h.waitRejected(waiting, answer(requestID, "missing"), sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_UNKNOWN_OPTION)
	accepted := h.waitAccepted(waiting, answer(requestID, "reject"))
	response := h.waitKind(accepted, "permission_response")
	if resp := h.events()[response].GetPermissionResponse(); resp.GetAutoApproved() || resp.GetOptionId() != "reject" || resp.GetPermissionRequestId() != requestID {
		t.Fatalf("permission_response %v", resp)
	}
	working := h.waitState(response, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	end := h.waitKind(working, "turn_ended")
	h.waitState(end, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	_, _, _, _, permissions := h.agent.snapshot()
	if fmt.Sprint(permissions) != "[map[outcome:map[optionId:reject outcome:selected]]]" {
		t.Fatalf("agent received %v", permissions)
	}

	// Switching to AUTO_APPROVE answers a pending request.
	h.write(prompt("permission"))
	request = h.waitKind(end+1, "permission_request")
	h.waitState(request, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION)
	h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_SetMode{SetMode: &sandcrewv1.SetModeInput{
		Target: &sandcrewv1.SetModeInput_PermissionMode{PermissionMode: sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE},
	}}})
	response = h.waitKind(request, "permission_response")
	if resp := h.events()[response].GetPermissionResponse(); !resp.GetAutoApproved() || resp.GetOptionId() != "once" {
		t.Fatalf("permission_response after the switch %v", resp)
	}
	h.waitFor(response, "AUTO_APPROVE mode_changed", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetModeChanged().GetPermissionMode() == sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE && e.GetModeChanged().GetCurrentModeId() == "bypassPermissions"
	})
	h.waitKind(response, "turn_ended")
	h.checkLog()
}

func TestCancelTurn(t *testing.T) {
	h := newHarness(t, askMode)
	h.run()
	idle := h.waitIdle()
	cancelInput := func() string {
		return h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_CancelTurn{CancelTurn: &sandcrewv1.CancelTurnInput{}}})
	}
	h.waitRejected(idle, cancelInput(), sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_NO_ACTIVE_TURN)

	// A blocked turn with a queued prompt.
	h.write(prompt("block"))
	working := h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	queued := h.write(prompt("dropped"))
	h.waitAccepted(working, queued)
	accepted := h.waitAccepted(working, cancelInput())
	h.agent.waitCancelled(t)
	end := h.waitKind(accepted, "turn_ended")
	if reason := h.events()[end].GetTurnEnded().GetStopReason(); reason != sandcrewv1.StopReason_STOP_REASON_CANCELLED {
		t.Fatalf("stop reason %s", reason)
	}
	idle = h.waitState(end, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	time.Sleep(30 * time.Millisecond)
	for _, e := range h.events()[accepted:] {
		if e.GetUserMessageChunk().GetContent().GetText() == "dropped" {
			t.Fatal("a queued prompt ran after cancel_turn")
		}
	}

	// A pending ASK-mode permission request is answered with cancelled.
	h.write(prompt("permission"))
	request := h.waitKind(idle, "permission_request")
	h.waitState(request, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION)
	accepted = h.waitAccepted(request, cancelInput())
	response := h.waitKind(accepted, "permission_response")
	if resp := h.events()[response].GetPermissionResponse(); resp.GetOutcome() != sandcrewv1.PermissionOutcome_PERMISSION_OUTCOME_CANCELLED || resp.GetOptionId() != "" {
		t.Fatalf("permission_response %v", resp)
	}
	end = h.waitKind(response, "turn_ended")
	if reason := h.events()[end].GetTurnEnded().GetStopReason(); reason != sandcrewv1.StopReason_STOP_REASON_CANCELLED {
		t.Fatalf("stop reason %s", reason)
	}
	_, _, _, _, permissions := h.agent.snapshot()
	if fmt.Sprint(permissions) != "[map[outcome:map[outcome:cancelled]]]" {
		t.Fatalf("agent received %v", permissions)
	}
	h.checkLog()
}

// TestDuplicateCancelTurnEndsOnlyTheActivePrompt checks the fake ACP agent:
// a repeated session/cancel ends the active prompt once and does not leak into
// the next prompt.
func TestDuplicateCancelTurnEndsOnlyTheActivePrompt(t *testing.T) {
	h := newHarness(t, askMode)
	h.run()
	idle := h.waitIdle()
	cancelInput := func() string {
		return h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_CancelTurn{CancelTurn: &sandcrewv1.CancelTurnInput{}}})
	}
	countMethods := func(method string) int {
		methods, _, _, _, _ := h.agent.snapshot()
		return len(slices.DeleteFunc(slices.Clone(methods), func(m string) bool { return m != method }))
	}

	h.write(prompt("block"))
	working := h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	// Write both cancels before the turn can end, so one scan handles them. The
	// bridge may forward the second one or reject it as NO_ACTIVE_TURN once
	// the first one ended the turn; the fake must handle both outcomes.
	first, second := cancelInput(), cancelInput()
	h.waitAccepted(working, first)
	h.waitFor(working, "outcome of "+second, func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetInputAccepted().GetInputId() == second || e.GetInputRejected().GetInputId() == second
	})
	h.agent.waitCancelled(t)
	end := h.waitKind(working, "turn_ended")
	if reason := h.events()[end].GetTurnEnded().GetStopReason(); reason != sandcrewv1.StopReason_STOP_REASON_CANCELLED {
		t.Fatalf("stop reason %s", reason)
	}
	idle = h.waitState(end, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)

	// The next prompt stays pending: the earlier cancels must not end it.
	h.write(prompt("block"))
	working = h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	time.Sleep(100 * time.Millisecond)
	for _, e := range h.events()[working:] {
		if e.GetTurnEnded() != nil {
			t.Fatalf("the second prompt ended without its own cancel: %v", e)
		}
	}
	cancelsBefore := countMethods("session/cancel")
	accepted := h.waitAccepted(working, cancelInput())
	end = h.waitKind(accepted, "turn_ended")
	if reason := h.events()[end].GetTurnEnded().GetStopReason(); reason != sandcrewv1.StopReason_STOP_REASON_CANCELLED {
		t.Fatalf("stop reason %s", reason)
	}
	if got := countMethods("session/cancel"); got <= cancelsBefore {
		t.Fatalf("the second prompt ended without a new session/cancel (%d, was %d)", got, cancelsBefore)
	}
	h.checkLog()
}

// slowPrompt delays the start of each prompt, like a goroutine that the
// scheduler runs late.
type slowPrompt struct{ agent.Agent }

func (s slowPrompt) Prompt(ctx context.Context, text string, sent func(), complete func(string, error)) {
	go func() {
		time.Sleep(50 * time.Millisecond)
		s.Agent.Prompt(ctx, text, sent, complete)
	}()
}

func TestCancelInTheSameScanFollowsThePrompt(t *testing.T) {
	h := newHarness(t)
	start := h.cfg.StartAgent
	h.cfg.StartAgent = func(ctx context.Context, launch Launch) (agent.Agent, error) {
		a, err := start(ctx, launch)
		if err != nil {
			return nil, err
		}
		return slowPrompt{a}, nil
	}
	// Both files wait in the inbox, so one scan handles them.
	h.write(prompt("block"))
	h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_CancelTurn{CancelTurn: &sandcrewv1.CancelTurnInput{}}})
	h.run()
	end := h.waitKind(0, "turn_ended")
	if reason := h.events()[end].GetTurnEnded().GetStopReason(); reason != sandcrewv1.StopReason_STOP_REASON_CANCELLED {
		t.Fatalf("stop reason %s", reason)
	}
	methods, _, _, _, _ := h.agent.snapshot()
	promptAt, cancelAt := slices.Index(methods, "session/prompt"), slices.Index(methods, "session/cancel")
	if promptAt < 0 || cancelAt < promptAt {
		t.Fatalf("agent methods %v: session/cancel must follow session/prompt", methods)
	}
	h.waitState(end, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	h.checkLog()
}

func TestModeAndConfigOptionChanges(t *testing.T) {
	h := newHarness(t)
	h.agent.incompleteReplyMode = "acceptEdits"
	h.agent.modes = append(h.agent.modes, "acceptEdits")
	h.run()
	idle := h.waitIdle()
	setMode := func(modeID string) string {
		return h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_SetMode{SetMode: &sandcrewv1.SetModeInput{
			Target: &sandcrewv1.SetModeInput_ModeId{ModeId: modeID},
		}}})
	}
	setOption := func(configID, valueID string) string {
		return h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_SetConfigOption{SetConfigOption: &sandcrewv1.SetConfigOptionInput{
			ConfigOptionId: configID, ValueId: valueID,
		}}})
	}

	accepted := h.waitAccepted(idle, setMode("acceptEdits"))
	protocolError := h.waitFor(accepted, "ACP_PROTOCOL_ERROR", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetBridgeError().GetKind() == sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR
	})

	nextAccepted := h.waitAccepted(protocolError, setMode("plan"))
	for _, e := range h.events()[accepted:nextAccepted] {
		if e.GetModeChanged() != nil {
			t.Fatalf("mode_changed after an incomplete response: %v", e)
		}
	}
	accepted = nextAccepted
	changed := h.waitKind(accepted, "mode_changed")
	if mode := h.events()[changed].GetModeChanged(); mode.GetCurrentModeId() != "plan" || mode.GetPermissionMode() != sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE {
		t.Fatalf("mode_changed %v", mode)
	}

	accepted = h.waitAccepted(changed, setMode("nope"))
	rejected := h.waitKind(accepted, "bridge_error")
	if e := h.events()[rejected].GetBridgeError(); e.GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_OPTION_REJECTED || !strings.Contains(e.GetMessage(), `"nope"`) {
		t.Fatalf("bridge_error %v", e)
	}

	accepted = h.waitAccepted(rejected, h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_SetMode{SetMode: &sandcrewv1.SetModeInput{
		Target: &sandcrewv1.SetModeInput_PermissionMode{PermissionMode: sandcrewv1.PermissionMode_PERMISSION_MODE_ASK},
	}}}))
	changed = h.waitKind(accepted, "mode_changed")
	if mode := h.events()[changed].GetModeChanged(); mode.GetCurrentModeId() != "default" || mode.GetPermissionMode() != sandcrewv1.PermissionMode_PERMISSION_MODE_ASK {
		t.Fatalf("mode_changed after ASK %v", mode)
	}

	accepted = h.waitAccepted(changed, setOption("model", "opus"))
	options := h.waitKind(accepted, "config_options")
	if got := h.events()[options].GetConfigOptions().GetOptions()[0].GetCurrentValueId(); got != "opus" {
		t.Fatalf("model after set %q", got)
	}
	accepted = h.waitAccepted(options, setOption("model", "gpt"))
	rejected = h.waitKind(accepted, "bridge_error")
	if kind := h.events()[rejected].GetBridgeError().GetKind(); kind != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_OPTION_REJECTED {
		t.Fatalf("bridge_error %s", kind)
	}
	accepted = h.waitAccepted(rejected, setOption("fast", "true"))
	options = h.waitKind(accepted, "config_options")
	if got := h.events()[options].GetConfigOptions().GetOptions()[1].GetCurrentValueId(); got != "true" {
		t.Fatalf("fast after set %q", got)
	}
	_, _, setModes, setOptions, _ := h.agent.snapshot()
	if !slices.Equal(setModes, []string{"bypassPermissions", "acceptEdits", "plan", "nope", "default"}) {
		t.Fatalf("set_mode calls %v", setModes)
	}
	if last := setOptions[len(setOptions)-1]; last["type"] != "boolean" || last["value"] != true {
		t.Fatalf("boolean set_config_option %v", last)
	}
	h.checkLog()
}

func TestPlanUpdatesRejectMalformedEntries(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	h.agent.update(map[string]any{
		"sessionUpdate": "plan",
		"entries":       []any{map[string]any{"content": "First step", "priority": "high", "status": "in_progress"}},
	})
	initial := h.waitKind(idle+1, "plan")

	h.agent.update(map[string]any{"sessionUpdate": "plan"})
	h.agent.update(map[string]any{"sessionUpdate": "plan", "entries": nil})
	h.agent.update(map[string]any{"sessionUpdate": "plan", "entries": map[string]any{}})
	h.agent.update(map[string]any{"sessionUpdate": "plan", "entries": []any{nil}})
	h.agent.update(map[string]any{
		"sessionUpdate": "plan",
		"entries":       []any{map[string]any{"content": "Mixed step", "priority": "low", "status": "pending"}, nil},
	})
	// An entry that omits or nulls content, priority or status is incomplete.
	h.agent.update(map[string]any{"sessionUpdate": "plan", "entries": []any{map[string]any{"priority": "low", "status": "pending"}}})
	h.agent.update(map[string]any{"sessionUpdate": "plan", "entries": []any{map[string]any{"content": "No priority", "priority": nil, "status": "pending"}}})
	h.agent.update(map[string]any{
		"sessionUpdate": "plan",
		"entries": []any{
			map[string]any{"content": "Complete step", "priority": "low", "status": "pending"},
			map[string]any{"content": "No status", "priority": "low"},
		},
	})
	h.agent.update(map[string]any{"sessionUpdate": "plan", "entries": []any{}})
	h.agent.update(map[string]any{
		"sessionUpdate": "plan",
		"entries":       []any{map[string]any{"content": "Next step", "priority": "medium", "status": "pending"}},
	})
	last := h.waitFor(initial+1, "next plan", func(e *sandcrewv1.BridgeEvent) bool {
		entries := e.GetPlan().GetEntries()
		return len(entries) == 1 && entries[0].GetContent() == "Next step"
	})

	events := h.events()[initial : last+1]
	wantKinds := []string{"plan", "bridge_error", "bridge_error", "bridge_error", "bridge_error", "bridge_error", "bridge_error", "bridge_error", "bridge_error", "plan", "plan"}
	if got := kinds(events); !slices.Equal(got, wantKinds) {
		t.Fatalf("plan update events %v, want %v", got, wantKinds)
	}
	if entries := events[0].GetPlan().GetEntries(); len(entries) != 1 || entries[0].GetContent() != "First step" {
		t.Fatalf("initial plan entries %v, want First step", entries)
	}
	for _, event := range events[1:9] {
		if got := event.GetBridgeError().GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
			t.Fatalf("bridge error kind %s, want ACP_PROTOCOL_ERROR", got)
		}
	}
	if entries := events[9].GetPlan().GetEntries(); len(entries) != 0 {
		t.Fatalf("plan entries after empty update %v, want none", entries)
	}
	h.checkLog()
}

func TestToolCallUpdatesRejectMalformedLocations(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	h.agent.update(map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "t1", "title": "Edit",
		"locations": []any{map[string]any{"path": "/w/a.go", "line": 3}},
	})
	initial := h.waitKind(idle+1, "tool_call")

	h.agent.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t2", "title": "Edit", "locations": []any{nil}})
	h.agent.update(map[string]any{
		"sessionUpdate": "tool_call_update", "toolCallId": "t1",
		"locations": []any{map[string]any{"path": "/w/b.go"}, nil},
	})
	h.agent.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t1", "locations": []any{map[string]any{"line": 4}}})
	h.agent.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t1", "locations": []any{map[string]any{"path": nil}}})
	h.agent.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "after"}})
	last := h.waitFor(initial+1, "message after malformed locations", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetAgentMessageChunk().GetContent().GetText() == "after"
	})

	events := h.events()[initial : last+1]
	wantKinds := []string{"tool_call", "bridge_error", "bridge_error", "bridge_error", "bridge_error", "agent_message_chunk"}
	if got := kinds(events); !slices.Equal(got, wantKinds) {
		t.Fatalf("tool call location events %v, want %v", got, wantKinds)
	}
	if locations := events[0].GetToolCall().GetLocations(); len(locations) != 1 || locations[0].GetPath() != "/w/a.go" || locations[0].GetLine() != 3 {
		t.Fatalf("tool call locations %v, want /w/a.go:3 kept", locations)
	}
	for _, event := range events[1:5] {
		if got := event.GetBridgeError().GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
			t.Fatalf("bridge error kind %s, want ACP_PROTOCOL_ERROR", got)
		}
	}
	h.checkLog()
}

func TestChunkUpdatesRejectMissingContentType(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	h.agent.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"text": "no type"}})
	h.agent.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": nil, "text": "null type"}})
	h.agent.update(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "", "text": "empty type"}})
	h.agent.update(map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "t1",
		"title":         "nested",
		"content":       []any{map[string]any{"type": "content", "content": map[string]any{"type": "", "text": "nested"}}},
	})
	h.agent.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "image", "data": "AA==", "mimeType": "image/png"}})
	last := h.waitFor(idle+1, "image control", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetAgentMessageChunk().GetContent().GetUnsupported() != ""
	})

	events := h.events()[idle+1 : last+1]
	wantKinds := []string{"bridge_error", "bridge_error", "bridge_error", "bridge_error", "agent_message_chunk"}
	if got := kinds(events); !slices.Equal(got, wantKinds) {
		t.Fatalf("chunk update events %v, want %v", got, wantKinds)
	}
	for _, event := range events[:4] {
		if got := event.GetBridgeError().GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
			t.Fatalf("bridge error kind %s, want ACP_PROTOCOL_ERROR", got)
		}
	}
	h.checkLog()
}

func TestResourceLinkUpdatesRejectMissingURIAndName(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	h.agent.update(map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "t1",
		"title":         "kept",
		"content":       []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "kept"}}},
	})
	h.agent.update(map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "t1",
		"content":       []any{map[string]any{"type": "content", "content": map[string]any{"type": "resource_link", "name": "no uri"}}},
	})
	h.agent.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "resource_link", "uri": "file:///w/a.go", "name": nil}})
	h.agent.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "after"}})
	last := h.waitFor(idle+1, "text control", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetAgentMessageChunk().GetContent().GetText() == "after"
	})

	events := h.events()[idle+1 : last+1]
	wantKinds := []string{"tool_call", "bridge_error", "bridge_error", "agent_message_chunk"}
	if got := kinds(events); !slices.Equal(got, wantKinds) {
		t.Fatalf("resource link update events %v, want %v", got, wantKinds)
	}
	for _, event := range events[1:3] {
		if got := event.GetBridgeError().GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
			t.Fatalf("bridge error kind %s, want ACP_PROTOCOL_ERROR", got)
		}
	}
	h.checkLog()
}

func TestToolCallUpdatesRejectMissingTerminalID(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	h.agent.update(map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "tool-1",
		"title":         "terminal",
		"content":       []any{map[string]any{"type": "terminal", "terminalId": "term-1"}},
	})
	for _, content := range []any{
		[]any{map[string]any{"type": "terminal"}},
		[]any{map[string]any{"type": "terminal", "terminalId": nil}},
		[]any{map[string]any{"type": "terminal", "terminalId": 42}},
		[]any{map[string]any{"type": "terminal", "terminalId": "term-2"}, map[string]any{"type": "terminal", "terminalId": nil}},
	} {
		h.agent.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tool-2", "title": "terminal", "content": content})
		h.agent.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tool-1", "content": content})
	}
	h.agent.update(map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "tool-1",
		"content":       []any{map[string]any{"type": "terminal", "terminalId": "term-3"}},
	})
	last := h.waitKind(idle+1, "tool_call_update")

	events := h.events()[idle+1 : last+1]
	wantKinds := []string{"tool_call"}
	for range 8 {
		wantKinds = append(wantKinds, "bridge_error")
	}
	wantKinds = append(wantKinds, "tool_call_update")
	if got := kinds(events); !slices.Equal(got, wantKinds) {
		t.Fatalf("terminal update events %v, want %v", got, wantKinds)
	}
	if got := events[0].GetToolCall().GetContent()[0].GetTerminal().GetTerminalId(); got != "term-1" {
		t.Fatalf("initial terminal id %q, want term-1", got)
	}
	for _, event := range events[1:9] {
		if got := event.GetBridgeError().GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
			t.Fatalf("bridge error kind %s, want ACP_PROTOCOL_ERROR", got)
		}
	}
	if got := events[9].GetToolCallUpdate().GetContent().GetItems()[0].GetTerminal().GetTerminalId(); got != "term-3" {
		t.Fatalf("final terminal id %q, want term-3", got)
	}
	h.checkLog()
}

func TestConfigOptionUpdatesPreserveOptionsWhenMalformed(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.run()
	last := h.waitIdle()
	// Each update is invalid in one way: an option carries a valid id and
	// name, and a select option a valid currentValue and options array unless
	// that field is under test. wantErr is the diagnostic of the branch that
	// rejects it.
	optionUpdate := func(options ...any) map[string]any {
		return map[string]any{"sessionUpdate": "config_option_update", "configOptions": options}
	}
	for _, tc := range []struct {
		update  map[string]any
		wantErr string
	}{
		{map[string]any{"sessionUpdate": "config_option_update"}, "config_option_update requires a configOptions array"},
		{map[string]any{"sessionUpdate": "config_option_update", "configOptions": nil}, "config_option_update requires a configOptions array"},
		{map[string]any{"sessionUpdate": "config_option_update", "configOptions": map[string]any{}}, "config_option_update: json: cannot unmarshal object"},
		{optionUpdate(map[string]any{"id": "fast", "name": "Fast", "type": "boolean"}), "boolean config option fast without currentValue"},
		{optionUpdate(map[string]any{"id": "fast", "name": "Fast", "type": "boolean", "currentValue": nil}), "boolean config option fast without currentValue"},
		{optionUpdate(map[string]any{"id": "fast", "name": "Fast", "type": "boolean", "currentValue": "true"}), "config option fast value: json: cannot unmarshal string"},
		{optionUpdate(map[string]any{"id": "model", "name": "Model", "type": "select", "options": []any{}}), "select config option model without currentValue"},
		{optionUpdate(map[string]any{"id": "model", "name": "Model", "type": "select", "currentValue": nil, "options": []any{}}), "select config option model without currentValue"},
		{optionUpdate(map[string]any{"id": "model", "name": "Model", "type": "select", "currentValue": true, "options": []any{}}), "config option model value: json: cannot unmarshal bool"},
		// A missing name is a separate failure from the typed values.
		{optionUpdate(map[string]any{"id": "fast", "type": "boolean", "currentValue": true}), "config option fast without name"},
	} {
		update := tc.update
		h.agent.update(update)
		failed := h.waitKind(last+1, "bridge_error")
		events := h.events()
		if got := kinds(events[last+1 : failed+1]); !slices.Equal(got, []string{"bridge_error"}) {
			t.Fatalf("events after %v: %v", update, got)
		}
		if got := events[failed].GetBridgeError().GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
			t.Fatalf("error kind after %v: %s", update, got)
		}
		if got := events[failed].GetBridgeError().GetMessage(); !strings.Contains(got, tc.wantErr) {
			t.Fatalf("error message after %v = %q, want it to contain %q", update, got, tc.wantErr)
		}

		input := h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_SetConfigOption{SetConfigOption: &sandcrewv1.SetConfigOptionInput{
			ConfigOptionId: "fast", ValueId: "true",
		}}})
		accepted := h.waitAccepted(failed+1, input)
		last = h.waitKind(accepted+1, "config_options")
		_, _, _, setOptions, _ := h.agent.snapshot()
		if request := setOptions[len(setOptions)-1]; request["type"] != "boolean" || request["value"] != true {
			t.Fatalf("set_config_option after %v: %v", update, request)
		}
	}

	h.agent.update(map[string]any{"sessionUpdate": "config_option_update", "configOptions": []any{}})
	cleared := h.waitKind(last+1, "config_options")
	if got := h.events()[cleared].GetConfigOptions().GetOptions(); len(got) != 0 {
		t.Fatalf("options after empty update: %v", got)
	}

	h.agent.update(map[string]any{"sessionUpdate": "config_option_update", "configOptions": h.agent.configOptions()})
	restored := h.waitKind(cleared+1, "config_options")
	options := h.events()[restored].GetConfigOptions().GetOptions()
	if len(options) != 2 || options[1].GetConfigOptionId() != "fast" || options[1].GetCurrentValueId() != "true" {
		t.Fatalf("options after valid update: %v", options)
	}
	h.checkLog()
}

func TestRejectedPermissionModeSwitchKeepsTheMode(t *testing.T) {
	h := newHarness(t)
	h.agent.rejectModes = []string{"default"}
	h.run()
	idle := h.waitIdle()
	id := h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_SetMode{SetMode: &sandcrewv1.SetModeInput{
		Target: &sandcrewv1.SetModeInput_PermissionMode{PermissionMode: sandcrewv1.PermissionMode_PERMISSION_MODE_ASK},
	}}})
	accepted := h.waitAccepted(idle, id)
	rejected := h.waitKind(accepted, "bridge_error")
	if kind := h.events()[rejected].GetBridgeError().GetKind(); kind != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_OPTION_REJECTED {
		t.Fatalf("bridge_error %s", kind)
	}
	// The agent stays in bypassPermissions, so the session stays in
	// AUTO_APPROVE: a permission request is answered by the bridge.
	h.write(prompt("permission"))
	h.waitKind(rejected, "permission_response")
	for _, e := range h.events()[accepted:] {
		if e.GetModeChanged() != nil {
			t.Fatalf("mode_changed after a rejected switch: %v", e)
		}
	}
	if got := h.events()[h.waitKind(rejected, "permission_response")].GetPermissionResponse(); !got.GetAutoApproved() {
		t.Fatalf("permission_response %v", got)
	}
	h.waitState(h.waitKind(rejected, "turn_ended"), sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	h.checkLog()
}

// When the advertised mode already is the vendor mode of the start permission
// mode, the bridge switches nothing and publishes that mode once.
func TestStartPublishesMatchingAdvertisedModeOnce(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		permission sandcrewv1.PermissionMode
		advertised string
	}{
		{"auto approve", sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE, "bypassPermissions"},
		{"ask", sandcrewv1.PermissionMode_PERMISSION_MODE_ASK, "default"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t, func(_ *harness, start *sandcrewv1.BridgeStartConfig) { start.PermissionMode = tt.permission })
			h.agent.currentMode = tt.advertised
			h.run()
			idle := h.waitIdle()
			events := h.events()
			want := []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "session_state"}
			if got := kinds(events[:idle+1]); !slices.Equal(got, want) {
				t.Fatalf("start events %v, want %v", got, want)
			}
			mode := events[4].GetModeChanged()
			if mode.GetCurrentModeId() != tt.advertised || mode.GetPermissionMode() != tt.permission || len(mode.GetAvailableModes()) != 3 {
				t.Fatalf("mode_changed = %v", mode)
			}
			if _, _, setModes, _, _ := h.agent.snapshot(); len(setModes) != 0 {
				t.Fatalf("set_mode calls %v, want none", setModes)
			}
			h.checkLog()
		})
	}
}

func TestStartConfigModeAndOptions(t *testing.T) {
	h := newHarness(t, func(_ *harness, start *sandcrewv1.BridgeStartConfig) {
		start.ModeId = "plan"
		start.ConfigOptions = []*sandcrewv1.ConfigOptionSelection{
			{ConfigOptionId: "model", ValueId: "opus"},
			{ConfigOptionId: "model", ValueId: "unknown-model"},
		}
	})
	h.run()
	idle := h.waitIdle()
	got := kinds(h.events()[:idle+1])
	want := []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "mode_changed", "mode_changed", "config_options", "bridge_error", "session_state"}
	if !slices.Equal(got, want) {
		t.Fatalf("start events %v, want %v", got, want)
	}
	events := h.events()
	if events[4].GetModeChanged().GetCurrentModeId() != "default" || events[5].GetModeChanged().GetCurrentModeId() != "bypassPermissions" ||
		events[6].GetModeChanged().GetCurrentModeId() != "plan" || events[7].GetConfigOptions().GetOptions()[0].GetCurrentValueId() != "opus" ||
		events[8].GetBridgeError().GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_OPTION_REJECTED {
		t.Fatalf("start configuration events %v", events[4:9])
	}
}

func TestBridgeAnswersPermissionsWhenTheAgentHasNoModes(t *testing.T) {
	h := newHarness(t)
	h.agent.withoutModes = true
	h.run()
	idle := h.waitIdle()
	// Without session modes and without a MODE option, the bridge answers
	// permission requests itself.
	if mode := h.events()[idle-1].GetModeChanged(); mode.GetCurrentModeId() != "" || mode.GetPermissionMode() != sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE {
		t.Fatalf("mode_changed %v", mode)
	}
	if _, _, setModes, _, _ := h.agent.snapshot(); len(setModes) != 0 {
		t.Fatalf("set_mode without modes: %v", setModes)
	}

	h.write(prompt("permission"))
	request := h.waitKind(idle, "permission_request")
	response := h.waitKind(request, "permission_response")
	h.waitKind(response, "turn_ended")
	events := h.events()
	want := &sandcrewv1.PermissionResponse{
		PermissionRequestId: events[request].GetPermissionRequest().GetPermissionRequestId(),
		Outcome:             sandcrewv1.PermissionOutcome_PERMISSION_OUTCOME_SELECTED,
		OptionId:            "once",
		AutoApproved:        true,
	}
	if resp := events[response].GetPermissionResponse(); !proto.Equal(resp, want) {
		t.Fatalf("permission_response %v, want %v", resp, want)
	}
	_, _, _, _, permissions := h.agent.snapshot()
	if fmt.Sprint(permissions) != "[map[outcome:map[optionId:once outcome:selected]]]" {
		t.Fatalf("agent received %v", permissions)
	}
	h.checkLog()
}

func TestInputsAreDeliveredAtMostOnce(t *testing.T) {
	h := newHarness(t)
	var logs syncBuffer
	h.cfg.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	h.run()
	idle := h.waitIdle()

	const marker = "synthetic-inbox-parse-marker"
	malformed, _ := uuidv7.NewString()
	h.writeRaw(malformed+".json", []byte(`{"prompt":"`+marker+`"}`))
	h.waitRejected(idle, malformed, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED)
	diagnostics := logs.String()
	if strings.Contains(diagnostics, marker) || !strings.Contains(diagnostics, malformed) ||
		!strings.Contains(diagnostics, "malformed inbox file: invalid protobuf JSON") {
		t.Fatal("expected a fixed parse diagnostic with the input ID and without the malformed token")
	}

	large, _ := uuidv7.NewString()
	h.writeRaw(large+".json", bytes.Repeat([]byte(" "), 1<<20+1))
	h.waitRejected(idle, large, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED)

	unsupported := h.write(&sandcrewv1.BridgeInput{})
	h.waitRejected(idle, unsupported, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_UNSUPPORTED)

	mismatched, _ := uuidv7.NewString()
	other, _ := uuidv7.NewString()
	data, _ := protojson.Marshal(&sandcrewv1.BridgeInput{InputId: other, Input: &sandcrewv1.BridgeInput_Prompt{Prompt: &sandcrewv1.PromptInput{Text: "x"}}})
	h.writeRaw(mismatched+".json", data)
	h.waitRejected(idle, mismatched, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED)

	empty := h.write(prompt(""))
	h.waitRejected(idle, empty, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED)

	// Other names are ignored and stay.
	h.writeRaw("notes.txt", []byte("x"))
	h.writeRaw("not-a-uuid.json", []byte("{}"))

	input := prompt("once")
	id := h.write(input)
	end := h.waitKind(h.waitAccepted(idle, id), "turn_ended")
	h.waitState(end, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	before := len(h.events())
	// A repeated write of the same input is deleted without an event.
	h.write(input)
	deadline := time.Now().Add(5 * time.Second)
	for slices.Contains(inboxFiles(t, h.stateDir), id+".json") {
		if time.Now().After(deadline) {
			t.Fatal("the repeated input was not deleted")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if after := len(h.events()); after != before {
		t.Fatalf("a repeated input wrote %v", kinds(h.events()[before:]))
	}
	files := inboxFiles(t, h.stateDir)
	slices.Sort(files)
	if !slices.Equal(files, []string{"not-a-uuid.json", "notes.txt"}) {
		t.Fatalf("inbox files %v", files)
	}
	h.checkLog()
}

func TestInboxReadFailureRetriesInOrder(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("file mode bits do not control read access on Windows")
	}

	h := newHarness(t)
	var logs syncBuffer
	h.cfg.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	first := prompt("first after retry")
	first.InputId = "0190f3c4-0000-7000-8000-000000000001"
	second := prompt("second after retry")
	second.InputId = "0190f3c4-0000-7000-8000-000000000002"
	h.write(second)
	h.write(first)
	path := filepath.Join(h.stateDir, InboxDirName, first.InputId+".json")
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path); !errors.Is(err, os.ErrPermission) {
		t.Skipf("test needs a file mode that denies read access, got %v", err)
	}

	h.run()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(logs.String(), "inbox read failed; will retry") {
		if time.Now().After(deadline) {
			t.Fatal("the bridge did not report the inbox read failure")
		}
		time.Sleep(2 * time.Millisecond)
	}
	for _, e := range h.events() {
		if e.GetInputAccepted() != nil || e.GetInputRejected() != nil {
			t.Fatalf("the blocked scan recorded a terminal input event: %v", e)
		}
	}
	if files := inboxFiles(t, h.stateDir); !slices.Equal(files, []string{first.InputId + ".json", second.InputId + ".json"}) {
		t.Fatalf("blocked inbox files = %v, want both files", files)
	}
	h.checkLog()

	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	accepted := h.waitAccepted(h.waitAccepted(0, first.InputId)+1, second.InputId)
	reply := h.waitFor(accepted, "second prompt reply", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetAgentMessageChunk().GetContent().GetText() == "echo: second after retry"
	})
	h.waitState(h.waitKind(reply, "turn_ended"), sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	if code := h.stop(); code != ExitAgentExited {
		t.Fatalf("bridge exit code %d, want %d", code, ExitAgentExited)
	}
	var ids, prompts []string
	for _, e := range h.events() {
		if id := e.GetInputAccepted().GetInputId(); id != "" {
			ids = append(ids, id)
		}
		if e.GetInputRejected() != nil {
			t.Fatalf("the bridge rejected an input after recovery: %v", e)
		}
		if chunk := e.GetUserMessageChunk(); chunk != nil {
			prompts = append(prompts, chunk.GetContent().GetText())
		}
	}
	if !slices.Equal(ids, []string{first.InputId, second.InputId}) ||
		!slices.Equal(prompts, []string{"first after retry", "second after retry"}) {
		t.Fatalf("accepted IDs = %v, applied prompts = %v, want both once in input order", ids, prompts)
	}
	if files := inboxFiles(t, h.stateDir); len(files) != 0 {
		t.Fatalf("inbox files after recovery = %v, want none", files)
	}
	h.checkLog()
}

func TestShutdownStopsAdmissionDuringInboxScan(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.agent.currentMode = "bypassPermissions"
	h.agent.holdMethod = "session/set_mode"
	h.agent.methodHeld = make(chan struct{})
	mode := h.write(&sandcrewv1.BridgeInput{
		InputId: "0190f3c4-0000-7000-8000-000000000001",
		Input:   &sandcrewv1.BridgeInput_SetMode{SetMode: &sandcrewv1.SetModeInput{Target: &sandcrewv1.SetModeInput_ModeId{ModeId: "plan"}}},
	})
	pending := prompt("pending at shutdown")
	pending.InputId = "0190f3c4-0000-7000-8000-000000000002"
	h.write(pending)

	h.run()
	select {
	case <-h.agent.methodHeld:
	case <-time.After(5 * time.Second):
		t.Fatal("the mode call did not reach the adapter")
	}
	h.waitAccepted(0, mode)
	if code := h.stop(); code != ExitAgentExited {
		t.Fatalf("bridge exit code %d, want %d", code, ExitAgentExited)
	}
	for _, e := range h.events() {
		if e.GetInputAccepted().GetInputId() == pending.InputId || e.GetInputRejected().GetInputId() == pending.InputId {
			t.Fatalf("the pending prompt got a terminal event during shutdown: %v", e)
		}
	}
	methods, _, _, _, _ := h.agent.snapshot()
	if slices.Contains(methods, "session/prompt") {
		t.Fatalf("the pending prompt reached the adapter during shutdown: %v", methods)
	}
	if files := inboxFiles(t, h.stateDir); !slices.Equal(files, []string{pending.InputId + ".json"}) {
		t.Fatalf("inbox files = %v, want only the unhandled prompt", files)
	}
	h.checkLog()
}

func TestInputsAreHandledInInputIDOrder(t *testing.T) {
	h := newHarness(t)
	// Write the files before the bridge starts, newest ID first.
	var ids []string
	for range 3 {
		id, _ := uuidv7.NewString()
		ids = append(ids, id)
		time.Sleep(2 * time.Millisecond)
	}
	for i := len(ids) - 1; i >= 0; i-- {
		in := prompt(fmt.Sprintf("p%d", i))
		in.InputId = ids[i]
		h.write(in)
	}
	h.run()
	h.waitIdle()
	for i := range ids {
		h.waitAccepted(0, ids[i])
	}
	var accepted []string
	for _, e := range h.events() {
		if id := e.GetInputAccepted().GetInputId(); id != "" {
			accepted = append(accepted, id)
		}
	}
	if !slices.Equal(accepted, ids) {
		t.Fatalf("accepted order %v, want %v", accepted, ids)
	}
}

// awaitInitialInboxScan writes a malformed sentinel input before the bridge
// starts and waits for its rejection. Only the initial scan can handle the
// sentinel, because polling is disabled. The scan lists the inbox before it
// applies any file, so an input written after the rejection is not part of
// that scan: only a notification can deliver it.
func awaitInitialInboxScan(h *harness) int {
	h.t.Helper()
	sentinel, err := uuidv7.NewString()
	if err != nil {
		h.t.Fatal(err)
	}
	h.writeRaw(sentinel+".json", []byte("{"))
	h.run()
	h.waitIdle()
	return h.waitRejected(0, sentinel, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED)
}

func TestInboxNotificationsDeliverInputs(t *testing.T) {
	h := newHarness(t)
	// Without notifications the bridge would not read the inbox again
	// after its first read.
	h.cfg.PollInterval = time.Hour
	h.cfg.FallbackPollInterval = time.Hour
	scanned := awaitInitialInboxScan(h)
	id := h.write(prompt("notified"))
	accepted := h.waitAccepted(scanned, id)
	answer := h.waitFor(accepted, "answer", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetAgentMessageChunk().GetContent().GetText() == "echo: notified"
	})
	h.waitState(h.waitKind(answer, "turn_ended"), sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	h.checkLog()
}

func TestInboxRecoversAfterTheWatchedDirectoryIsReplaced(t *testing.T) {
	// Workaround scope: Windows only. The directory watch there follows the
	// renamed directory and reports no event, so only the regular scan
	// finds the input in the new directory (see
	// inbox.skipWhereRenamingTheWatchedDirectoryIsSilent). Remove the skip
	// when fsnotify reports the rename of a watched directory on Windows.
	if runtime.GOOS == "windows" {
		t.Skip("Windows keeps the directory watch after a rename and reports no event")
	}
	h := newHarness(t)
	var logs syncBuffer
	h.cfg.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	// Neither the fallback scan nor the initial scan can deliver the
	// input: only the recovery after the loss of the watch does.
	h.cfg.PollInterval = 20 * time.Millisecond
	h.cfg.FallbackPollInterval = time.Hour
	scanned := awaitInitialInboxScan(h)
	inboxDir := filepath.Join(h.stateDir, InboxDirName)
	if err := os.Rename(inboxDir, filepath.Join(h.stateDir, "inbox-replaced")); err != nil {
		t.Fatal(err)
	}
	// writeRaw creates the new inbox directory.
	id := h.write(prompt("after the replacement"))
	accepted := h.waitAccepted(scanned, id)
	// A file written after the recovery reaches the bridge as well.
	second := h.write(prompt("second"))
	h.waitAccepted(accepted, second)
	h.waitFor(accepted, "answer", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetAgentMessageChunk().GetContent().GetText() == "echo: after the replacement"
	})
	if !strings.Contains(logs.String(), "inbox notifications were lost") {
		t.Errorf("no warning for the lost watch in the log:\n%s", logs.String())
	}
	h.checkLog()
}

func TestInboxWithoutNotificationsMissesInputsAfterTheInitialScan(t *testing.T) {
	h := newHarness(t)
	h.cfg.PollInterval = time.Hour
	h.cfg.FallbackPollInterval = time.Hour
	h.cfg.NotifyInbox = func(*inbox.Inbox) (*inbox.Notifier, error) {
		return nil, errors.New("notifications are not available")
	}
	scanned := awaitInitialInboxScan(h)
	id := h.write(prompt("missed"))
	time.Sleep(200 * time.Millisecond)
	for _, e := range h.events()[scanned:] {
		if e.GetInputAccepted().GetInputId() == id {
			t.Fatalf("the input was handled without notifications or polling: %v", e)
		}
	}
	if !slices.Contains(inboxFiles(t, h.stateDir), id+".json") {
		t.Fatal("the input file was removed without notifications or polling")
	}
}

func TestRestartContinuesTheLog(t *testing.T) {
	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	input := prompt("first")
	id := h.write(input)
	end := h.waitKind(h.waitAccepted(idle, id), "turn_ended")
	h.waitState(end, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	if code := h.stop(); code != ExitAgentExited {
		t.Fatalf("exit code %d", code)
	}
	last := h.events()[len(h.events())-1]
	if last.GetAgentExited().GetSignal() != "terminated" {
		t.Fatalf("last event %v, want agent_exited", last)
	}
	h.checkLog()

	// A new bridge process on the same state directory.
	h2 := &harness{t: t, stateDir: h.stateDir, stdout: &syncBuffer{}, cfg: h.cfg}
	h2.agent = newFakeAgent(t)
	h2.cfg.Stdout = h2.stdout
	h2.cfg.StartAgent = func(_ context.Context, launch Launch) (agent.Agent, error) {
		return agent.NewACPAgent(h2.agent, agent.ACPOptions{Handler: launch.Handler}), nil
	}
	h2.write(input)
	h2.run()
	h2.waitIdle()
	first := h2.events()[0]
	if first.GetHello() == nil || first.GetSequence() != last.GetSequence()+1 {
		t.Fatalf("first event after restart %v, want hello with sequence %d", first, last.GetSequence()+1)
	}
	deadline := time.Now().Add(5 * time.Second)
	for slices.Contains(inboxFiles(t, h.stateDir), id+".json") {
		if time.Now().After(deadline) {
			t.Fatal("the repeated input was not deleted")
		}
		time.Sleep(2 * time.Millisecond)
	}
	for _, e := range h2.events() {
		if e.GetInputAccepted() != nil || e.GetInputRejected() != nil {
			t.Fatalf("the restarted bridge handled a logged input again: %v", e)
		}
	}
	data, _ := os.ReadFile(filepath.Join(h.stateDir, EventsFileName))
	if !strings.HasSuffix(string(data), h2.stdout.String()) || !strings.HasPrefix(string(data), h.stdout.String()) {
		t.Fatal("the restarted bridge did not append to the log")
	}
}

func TestClosedAgentStdoutStopsPromptAdmission(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.agent.killDelay = 100 * time.Millisecond
	h.run()
	idle := h.waitIdle()
	h.write(prompt("close stdout"))
	h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	queued := h.write(prompt("queued before stdout closed"))
	accepted := h.waitAccepted(idle, queued)
	close(h.agent.release)

	// The pending prompt returns when the ACP reader observes EOF,
	// before the agent has had time to complete its stop.
	h.waitKind(accepted, "turn_ended")
	laterID := h.write(prompt("after stdout closed"))

	if code := h.wait(); code != ExitAgentExited {
		t.Fatalf("bridge exit code %d, want %d", code, ExitAgentExited)
	}
	events := h.events()
	// The transport error comes from the watcher's own timer and turn_ended
	// from the pending prompt callback, so either may come first. Require
	// exactly one of each after the accepted prompt, both before the
	// terminal agent_exited.
	var turnEnds, failures int
	for _, e := range events[accepted:] {
		if e.GetTurnEnded() != nil {
			turnEnds++
		}
		if e.GetBridgeError().GetKind() == sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
			failures++
		}
	}
	if turnEnds != 1 || failures != 1 {
		t.Fatalf("expected one ended turn and one protocol error after the accepted prompt: %v", kinds(events))
	}
	exited := len(events) - 1
	if events[exited].GetAgentExited() == nil || events[exited].GetAgentExited().GetSignal() != "killed" {
		t.Fatalf("expected the agent to stop and agent_exited to be last: %v", kinds(events))
	}
	for _, e := range events {
		if e.GetInputAccepted().GetInputId() == laterID {
			t.Fatal("the bridge accepted a prompt after stdout closed")
		}
		if e.GetUserMessageChunk().GetContent().GetText() == "queued before stdout closed" {
			t.Fatal("the bridge started a queued turn after stdout closed")
		}
	}
	if !slices.Contains(inboxFiles(t, h.stateDir), laterID+".json") {
		t.Fatal("the bridge removed the unaccepted prompt")
	}
	h.checkLog()
}

func TestClosedAgentStdinStopsPromptAdmission(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.agent.killDelay = 100 * time.Millisecond
	h.run()
	idle := h.waitIdle()
	h.write(prompt("close stdin"))
	h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	queued := h.write(prompt("queued before stdin closed"))
	h.waitAccepted(idle, queued)
	close(h.agent.release)

	h.waitFor(idle, "ACP transport error", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetBridgeError().GetKind() == sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR
	})
	laterID := h.write(prompt("after stdin write failed"))
	if code := h.wait(); code != ExitAgentExited {
		t.Fatalf("bridge exit code %d, want %d", code, ExitAgentExited)
	}
	events := h.events()
	var failures, exits, turnEnds int
	for _, e := range events {
		if e.GetBridgeError().GetKind() == sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
			failures++
		}
		if e.GetAgentExited() != nil {
			exits++
		}
		if e.GetTurnEnded() != nil {
			turnEnds++
		}
		if e.GetInputAccepted().GetInputId() == laterID {
			t.Fatal("the bridge accepted a prompt after the write failed")
		}
		if e.GetUserMessageChunk().GetContent().GetText() == "queued before stdin closed" {
			t.Fatal("the bridge started a queued turn after the write failed")
		}
	}
	if failures != 1 || exits != 1 || turnEnds != 1 || events[len(events)-1].GetAgentExited().GetSignal() != "killed" {
		t.Fatalf("expected one protocol error, one ended turn, and one terminal exit: %v", kinds(events))
	}
	if files := inboxFiles(t, h.stateDir); !slices.Equal(files, []string{laterID + ".json"}) {
		t.Fatalf("inbox files = %v, want only the unaccepted prompt", files)
	}
	h.checkLog()
}

func TestAgentExitEndsTheBridge(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	h.write(prompt("exit"))
	if code := h.wait(); code != ExitAgentExited {
		t.Fatalf("exit code %d", code)
	}
	final := h.waitFor(idle, "final update", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetAgentMessageChunk().GetContent().GetText() == "final update"
	})
	exited := h.waitKind(final+1, "agent_exited")
	for _, event := range h.events() {
		if event.GetBridgeError() != nil {
			t.Fatalf("ordinary exit emitted a bridge error: %v", event.GetBridgeError())
		}
	}
	if code := h.events()[exited].GetAgentExited().GetExitCode(); code != 7 {
		t.Fatalf("agent exit code %d", code)
	}
	if got := h.events()[exited].GetAgentExited(); got.ExitCodeUnsigned == nil || got.GetExitCodeUnsigned() != 7 {
		t.Fatalf("agent exit code unsigned = %v, want 7", got)
	}
	if exited != len(h.events())-1 {
		t.Fatalf("agent_exited is not the last event: %v", kinds(h.events()))
	}
	h.checkLog()
}

type heldGroupShutdown struct {
	agent.Process
	started chan struct{}
	done    <-chan struct{}
}

func (p heldGroupShutdown) Kill() <-chan struct{} {
	p.Process.Kill()
	close(p.started)
	return p.done
}

func TestBridgeWaitsForGroupShutdownAfterAdapterExit(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	started, done := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(done) })
	defer release()
	h.cfg.StartAgent = func(_ context.Context, launch Launch) (agent.Agent, error) {
		process := heldGroupShutdown{Process: h.agent, started: started, done: done}
		return agent.NewACPAgent(process, agent.ACPOptions{Handler: launch.Handler}), nil
	}
	h.run()
	idle := h.waitIdle()
	h.write(prompt("exit"))
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("group shutdown did not start after adapter exit")
	}
	select {
	case code := <-h.done:
		h.done <- code
		t.Fatal("the bridge returned before group shutdown completed")
	case <-time.After(50 * time.Millisecond):
	}
	for _, event := range h.events()[idle:] {
		if event.GetAgentExited() != nil {
			t.Fatal("the bridge reported the adapter exit before group shutdown completed")
		}
	}

	release()
	if code := h.wait(); code != ExitAgentExited {
		t.Fatalf("bridge exit code = %d, want %d", code, ExitAgentExited)
	}
	events := h.events()
	if exit := events[len(events)-1].GetAgentExited(); exit == nil || exit.GetExitCode() != 7 {
		t.Fatalf("expected final agent_exited with adapter exit code 7: %v", kinds(events))
	}
	h.checkLog()
}

type observedAdapterExit struct {
	agent.Process
	exited chan struct{}
}

func (p observedAdapterExit) Wait() agent.Exit {
	exit := p.Process.Wait()
	close(p.exited)
	return exit
}

type heldPromptResult struct {
	agent.Agent
	ready   chan struct{}
	release <-chan struct{}
	onStop  func()
}

func (a heldPromptResult) Prompt(ctx context.Context, text string, sent func(), complete func(string, error)) {
	a.Agent.Prompt(ctx, text, sent, func(reason string, err error) {
		close(a.ready)
		<-a.release
		complete(reason, err)
	})
}

func (a heldPromptResult) Stop() {
	a.onStop()
	a.Agent.Stop()
}

func TestBridgeRecordsPromptResultOnAdapterExit(t *testing.T) {
	t.Parallel()

	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("adapter fixture needs sh")
	}
	const adapter = `
IFS= read -r line || exit 1
echo '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
IFS= read -r line || exit 1
echo '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"fixture"}}'
IFS= read -r line || exit 1
if [ -n "$2" ]; then
  while [ ! -f "$2" ]; do sleep 0.01; done
fi
case "$1" in
  success) echo '{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}' ;;
  error) echo '{"jsonrpc":"2.0","id":3,"error":{"code":-32603,"message":"fixture"}}' ;;
esac
exit 7
`
	for _, tc := range []struct {
		name, reply string
		queued      bool
		stopBridge  bool
		want        sandcrewv1.StopReason
	}{
		{"success", "success", false, false, sandcrewv1.StopReason_STOP_REASON_END_TURN},
		{"RPC error", "error", false, false, sandcrewv1.StopReason_STOP_REASON_UNSPECIFIED},
		{"no reply", "", false, false, sandcrewv1.StopReason_STOP_REASON_UNSPECIFIED},
		{"queued follow-up", "success", true, false, sandcrewv1.StopReason_STOP_REASON_END_TURN},
		{"bridge stops before result delivery", "success", true, true, sandcrewv1.StopReason_STOP_REASON_END_TURN},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			exited, ready := make(chan struct{}), make(chan struct{})
			released, stopped := make(chan struct{}), make(chan struct{})
			started := make(chan agent.Agent, 1)
			release := sync.OnceFunc(func() { close(released) })
			defer release()
			gate := ""
			if tc.queued {
				gate = filepath.Join(h.stateDir, "reply-gate")
			}
			h.cfg.StartAgent = func(_ context.Context, launch Launch) (agent.Agent, error) {
				process, err := agent.ExecProcess(sh, []string{"-c", adapter, "adapter", tc.reply, filepath.ToSlash(gate)}, launch.Dir, launch.Env, launch.Stderr)
				if err != nil {
					return nil, err
				}
				a := agent.NewACPAgent(observedAdapterExit{process, exited}, agent.ACPOptions{Handler: launch.Handler})
				started <- a
				return heldPromptResult{a, ready, released, sync.OnceFunc(func() { close(stopped) })}, nil
			}
			wait := func(ch <-chan struct{}, what string) {
				t.Helper()
				select {
				case <-ch:
				case <-time.After(5 * time.Second):
					t.Fatalf("timed out waiting for %s", what)
				}
			}
			h.run()
			idle := h.waitIdle()
			h.write(prompt("first"))
			h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
			if tc.queued {
				id := h.write(prompt("second"))
				h.waitAccepted(idle, id)
				if err := os.WriteFile(gate, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			wait(ready, "prompt result")
			wait(exited, "adapter exit")
			exitedAt := time.Now()
			a := <-started
			for !a.InputClosed() {
				if time.Since(exitedAt) >= time.Second {
					t.Fatal("the agent did not close input after exit")
				}
				time.Sleep(time.Millisecond)
			}
			if tc.stopBridge {
				// Force loop to enter stopAndReportExit while completion is
				// held, so only agentExited can consume the prompt result.
				h.cancel()
				wait(stopped, "bridge shutdown")
			}
			release()
			if code := h.wait(); code != ExitAgentExited {
				t.Fatalf("bridge exit code = %d, want %d", code, ExitAgentExited)
			}
			if elapsed := time.Since(exitedAt); elapsed > 4*time.Second {
				t.Fatalf("bridge took %s to settle the prompt after the adapter exited", elapsed)
			}
			events := h.events()
			want := []string{"input_accepted", "user_message_chunk", "session_state", "turn_ended", "agent_exited"}
			if tc.queued {
				want = slices.Insert(want, 3, "input_accepted")
			}
			if tc.reply == "error" {
				want = slices.Insert(want, 3, "bridge_error")
			}
			if got := kinds(events[idle+1:]); !slices.Equal(got, want) {
				t.Fatalf("events = %v, want %v", got, want)
			}
			if tc.reply == "error" {
				if got := events[idle+4].GetBridgeError().GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
					t.Fatalf("bridge error = %s, want ACP_PROTOCOL_ERROR", got)
				}
			}
			if got := events[len(events)-2].GetTurnEnded().GetStopReason(); got != tc.want {
				t.Fatalf("stop reason = %s, want %s", got, tc.want)
			}
			if got := events[len(events)-1].GetAgentExited().GetExitCode(); got != 7 {
				t.Fatalf("adapter exit code = %d, want 7", got)
			}
			h.checkLog()
			t.Logf("stdout and events.jsonl match: %v, stop reason %s, exit latency %s", want, tc.want, time.Since(exitedAt))
		})
	}
}

func TestStopDuringAdapterInstall(t *testing.T) {
	t.Parallel()

	for _, cached := range []bool{false, true} {
		name := "canceled install"
		if cached {
			name = "cached success"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			installing := make(chan struct{})
			h.cfg.Install = func(ctx context.Context, _ sandcrewv1.AgentVendor) (install.Result, error) {
				close(installing)
				<-ctx.Done()
				if cached {
					return install.Result{RuntimePath: "cached runtime"}, nil
				}
				return install.Result{}, ctx.Err()
			}
			h.run()
			select {
			case <-installing:
			case <-time.After(5 * time.Second):
				t.Fatal("the bridge did not enter the installer")
			}
			if code := h.stop(); code != ExitAgentExited || len(h.launches) != 0 {
				t.Fatalf("exit code = %d, adapter launches = %d, want 0 and 0", code, len(h.launches))
			}
			if got := kinds(h.events()); !slices.Equal(got, []string{"hello", "session_state"}) {
				t.Fatalf("events during pre-launch stop: %v", got)
			}
			h.checkLog()
		})
	}
}

func TestAdapterInstallFailureStillFailsStartup(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.cfg.Install = func(context.Context, sandcrewv1.AgentVendor) (install.Result, error) {
		return install.Result{}, errors.New("installer failed")
	}
	h.run()
	if code := h.wait(); code != ExitStartFailed || len(h.launches) != 0 {
		t.Fatalf("exit code = %d, adapter launches = %d, want %d and 0", code, len(h.launches), ExitStartFailed)
	}
	events := h.events()
	if got := kinds(events); !slices.Equal(got, []string{"hello", "session_state", "bridge_error"}) {
		t.Fatalf("events after install failure: %v", got)
	}
	if got := events[2].GetBridgeError().GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED {
		t.Fatalf("error kind = %s, want AGENT_INSTALL_FAILED", got)
	}
	h.checkLog()
}

func TestStopDuringStartupRPC(t *testing.T) {
	t.Parallel()

	for _, method := range []string{acp.MethodInitialize, acp.MethodAuthenticate, acp.MethodSessionNew} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t, func(_ *harness, start *sandcrewv1.BridgeStartConfig) {
				start.Vendor = sandcrewv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX
				start.CredentialKind = sandcrewv1.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_API_KEY
			})
			h.agent.holdMethod = method
			h.agent.methodHeld = make(chan struct{})
			h.agent.killDelay = 10 * time.Millisecond
			h.run()
			select {
			case <-h.agent.methodHeld:
			case <-time.After(5 * time.Second):
				t.Fatalf("the agent did not receive %s", method)
			}
			if code := h.stop(); code != ExitAgentExited {
				t.Fatalf("exit code %d, want %d", code, ExitAgentExited)
			}
			select {
			case <-h.agent.exited:
			default:
				t.Fatal("Run returned before the agent process ended")
			}
			events := h.events()
			if got := kinds(events); !slices.Equal(got, []string{"hello", "session_state", "agent_exited"}) {
				t.Fatalf("events %v", got)
			}
			if signal := events[2].GetAgentExited().GetSignal(); signal != "killed" {
				t.Fatalf("agent_exited signal %q, want killed", signal)
			}
			h.checkLog()
		})
	}
}

// TestStopDuringStartOptionChange stops the bridge while the adapter holds
// the reply to a start configuration call. The canceled call is no rejection
// by the agent: the bridge takes the normal stop path with no OPTION_REJECTED
// and no IDLE.
func TestStopDuringStartOptionChange(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		method string
		setup  func(h *harness, start *sandcrewv1.BridgeStartConfig)
		want   []string
	}{
		{
			name:   "vendor mode of the permission mode",
			method: acp.MethodSessionSetMode,
			// AUTO_APPROVE switches the fake from "default" to the vendor
			// auto-approve mode with session/set_mode, after the bridge
			// published the advertised "default" mode.
			setup: func(*harness, *sandcrewv1.BridgeStartConfig) {},
			want:  []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "agent_exited"},
		},
		{
			name:   "requested mode",
			method: acp.MethodSessionSetMode,
			setup: func(_ *harness, start *sandcrewv1.BridgeStartConfig) {
				// ASK keeps the initial mode, so only the requested mode switches.
				start.PermissionMode = sandcrewv1.PermissionMode_PERMISSION_MODE_ASK
				start.ModeId = "plan"
			},
			want: []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "agent_exited"},
		},
		{
			name:   "requested mode through the mode option",
			method: acp.MethodSessionSetConfig,
			setup: func(h *harness, start *sandcrewv1.BridgeStartConfig) {
				h.agent.withoutModes = true
				h.agent.modeOption = "quiet"
				start.PermissionMode = sandcrewv1.PermissionMode_PERMISSION_MODE_ASK
				start.ModeId = "quick"
			},
			want: []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "agent_exited"},
		},
		{
			name:   "configuration option",
			method: acp.MethodSessionSetConfig,
			setup: func(_ *harness, start *sandcrewv1.BridgeStartConfig) {
				start.PermissionMode = sandcrewv1.PermissionMode_PERMISSION_MODE_ASK
				start.ConfigOptions = []*sandcrewv1.ConfigOptionSelection{{ConfigOptionId: "model", ValueId: "opus"}}
			},
			want: []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "agent_exited"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t, func(h *harness, start *sandcrewv1.BridgeStartConfig) { tt.setup(h, start) })
			h.agent.holdMethod = tt.method
			h.agent.methodHeld = make(chan struct{})
			h.agent.killDelay = 10 * time.Millisecond
			h.run()
			select {
			case <-h.agent.methodHeld:
			case <-time.After(5 * time.Second):
				t.Fatalf("the agent did not receive %s", tt.method)
			}
			if code := h.stop(); code != ExitAgentExited {
				t.Fatalf("exit code %d, want %d", code, ExitAgentExited)
			}
			select {
			case <-h.agent.exited:
			default:
				t.Fatal("Run returned before the agent process ended")
			}
			events := h.events()
			if got := kinds(events); !slices.Equal(got, tt.want) {
				t.Fatalf("events %v, want %v", got, tt.want)
			}
			if signal := events[len(events)-1].GetAgentExited().GetSignal(); signal != "killed" {
				t.Fatalf("agent_exited signal %q, want killed", signal)
			}
			h.checkLog()
		})
	}
}

// TestCanceledByStop checks which option change errors count as a bridge
// stop: only a cancellation while the Run context is canceled.
func TestCanceledByStop(t *testing.T) {
	t.Parallel()

	live, liveCancel := context.WithCancel(context.Background())
	// Cleanup runs after the parallel subtests; a defer would cancel live first.
	t.Cleanup(liveCancel)
	stopped, stop := context.WithCancel(context.Background())
	stop()
	adapterError := errors.New("adapter rejected")
	tests := []struct {
		name string
		ctx  context.Context
		err  error
		want bool
	}{
		{"cancellation by a stop", stopped, fmt.Errorf("call: %w", context.Canceled), true},
		{"cancellation without a stop", live, context.Canceled, false},
		{"call deadline", live, context.DeadlineExceeded, false},
		{"call deadline during a stop", stopped, context.DeadlineExceeded, false},
		{"adapter rejection during a stop", stopped, adapterError, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			b := &Bridge{ctx: tt.ctx}
			if got := b.canceledByStop(tt.err); got != tt.want {
				t.Fatalf("canceledByStop(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

// exitCallbackBarrier holds the unsupported-method callback until after EOF.
type exitCallbackBarrier struct {
	agent.Handler
	protocolStarted chan struct{}
	releaseProtocol <-chan struct{}
	protocolDone    chan struct{}
	permissionDone  chan acp.PermissionOutcome
	releaseWait     <-chan struct{}
}

type heldPermissionWait struct {
	context.Context
	release <-chan struct{}
}

func (c heldPermissionWait) Done() <-chan struct{} {
	// Hold the callback at its select until the ACP context is canceled
	// and the test has let turn cleanup or a user answer settle the request.
	done := c.Context.Done()
	<-done
	<-c.release
	return done
}

func (h exitCallbackBarrier) ProtocolError(err error) {
	close(h.protocolStarted)
	<-h.releaseProtocol
	h.Handler.ProtocolError(err)
	close(h.protocolDone)
}

func (h exitCallbackBarrier) RequestPermission(ctx context.Context, request acp.RequestPermissionRequest) (acp.PermissionOutcome, error) {
	if h.releaseWait != nil {
		ctx = heldPermissionWait{Context: ctx, release: h.releaseWait}
	}
	outcome, err := h.Handler.RequestPermission(ctx, request)
	h.permissionDone <- outcome
	return outcome, err
}

func TestBridgeSettlesACPCallbacksOnAdapterExit(t *testing.T) {
	t.Parallel()

	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("adapter fixture needs sh")
	}
	const adapter = `
IFS= read -r line || exit 1
echo '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
IFS= read -r line || exit 1
echo '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"fixture"}}'
IFS= read -r line || exit 1
if [ "$1" != clean ]; then
  echo '{"jsonrpc":"2.0","id":"ask","method":"session/request_permission","params":{"toolCall":{"toolCallId":"fixture"},"options":[{"optionId":"once","name":"Allow once","kind":"allow_once"}]}}'
  echo '{"jsonrpc":"2.0","id":"unsupported","method":"fixture/unsupported"}'
  while [ ! -f "$2" ]; do sleep 0.01; done
fi
exit 7
`

	for _, name := range []string{"buffered", "deadline", "turn-first", "answered", "clean"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t, askMode)
			started := make(chan struct{})
			released := make(chan struct{})
			protocolDone := make(chan struct{})
			permissionDone := make(chan acp.PermissionOutcome, 1)
			release := sync.OnceFunc(func() { close(released) })
			promptReady, promptReleased := make(chan struct{}), make(chan struct{})
			releasePrompt := sync.OnceFunc(func() { close(promptReleased) })
			waitReleased := make(chan struct{})
			releaseWait := sync.OnceFunc(func() { close(waitReleased) })
			defer release()
			defer releasePrompt()
			defer releaseWait()
			exitGate := filepath.Join(h.stateDir, "exit-gate")
			h.cfg.StartAgent = func(ctx context.Context, launch Launch) (agent.Agent, error) {
				launch.Name = sh
				launch.Args = []string{"-c", adapter, "adapter", name, filepath.ToSlash(exitGate)}
				handler := exitCallbackBarrier{
					Handler: launch.Handler, protocolStarted: started,
					releaseProtocol: released, protocolDone: protocolDone, permissionDone: permissionDone,
				}
				if name == "turn-first" || name == "answered" {
					handler.releaseWait = waitReleased
				}
				launch.Handler = handler
				a, err := startProcessAgent(ctx, launch)
				if err != nil {
					return nil, err
				}
				if name == "buffered" || name == "deadline" {
					a = heldPromptResult{Agent: a, ready: promptReady, release: promptReleased, onStop: func() {}}
				}
				return a, nil
			}
			h.run()
			idle := h.waitIdle()
			startedAt := time.Now()
			h.write(prompt("exit"))
			wantOutcome := acp.PermissionOutcome{Outcome: acp.OutcomeCancelled}
			wantResponse := &sandcrewv1.PermissionResponse{Outcome: sandcrewv1.PermissionOutcome_PERMISSION_OUTCOME_CANCELLED}
			if name != "clean" {
				select {
				case <-started:
				case <-time.After(5 * time.Second):
					t.Fatal("the unsupported-method callback did not start")
				}
				request := h.waitKind(idle, "permission_request")
				waiting := h.waitState(request, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION)
				wantResponse.PermissionRequestId = h.events()[request].GetPermissionRequest().GetPermissionRequestId()
				if name == "answered" {
					wantOutcome = acp.PermissionOutcome{Outcome: acp.OutcomeSelected, OptionID: "once"}
					wantResponse.Outcome = sandcrewv1.PermissionOutcome_PERMISSION_OUTCOME_SELECTED
					wantResponse.OptionId = wantOutcome.OptionID
					h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_PermissionAnswer{PermissionAnswer: &sandcrewv1.PermissionAnswerInput{
						PermissionRequestId: wantResponse.PermissionRequestId, OptionId: wantResponse.OptionId,
					}}})
					h.waitKind(waiting, "permission_response")
				}
				if err := os.WriteFile(exitGate, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				if name == "turn-first" || name == "answered" {
					h.waitKind(waiting, "turn_ended")
					releaseWait()
				}
				select {
				case outcome := <-permissionDone:
					if outcome != wantOutcome {
						t.Fatalf("permission callback outcome = %+v, want %+v", outcome, wantOutcome)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("permission callback did not settle after adapter EOF")
				}
				releasePrompt()
			}
			if name == "buffered" {
				// The reader has canceled the ASK wait. The bridge must
				// still wait for the accepted unsupported-method callback.
				select {
				case code := <-h.done:
					h.done <- code
					t.Fatal("the bridge exited while the protocol callback was still held")
				case <-time.After(50 * time.Millisecond):
				}
			}
			if name != "deadline" {
				release()
			}
			if code := h.wait(); code != ExitAgentExited {
				t.Fatalf("bridge exit code %d", code)
			}
			if name == "deadline" {
				release()
				select {
				case <-protocolDone:
				case <-time.After(5 * time.Second):
					t.Fatal("the delayed protocol callback did not return")
				}
			}
			events := h.events()
			if got := events[len(events)-1].GetAgentExited(); got == nil || got.GetExitCode() != 7 {
				t.Fatalf("expected a final agent_exited with exit code 7: %v", kinds(events))
			}
			exits, requests, responses, protocolErrors := 0, 0, 0, 0
			turnEnded := false
			for _, event := range events[idle:] {
				switch {
				case event.GetAgentExited() != nil:
					exits++
				case event.GetPermissionRequest().GetToolCallId() == "fixture":
					requests++
				case event.GetPermissionResponse() != nil:
					responses++
					if response := event.GetPermissionResponse(); turnEnded || !proto.Equal(response, wantResponse) {
						t.Fatalf("permission_response = %v, want %v before turn_ended: %v", response, wantResponse, kinds(events))
					}
				case event.GetTurnEnded() != nil:
					turnEnded = true
				case event.GetBridgeError().GetKind() == sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR &&
					strings.Contains(event.GetBridgeError().GetMessage(), "fixture/unsupported"):
					protocolErrors++
				}
			}
			wantRequests, wantErrors := 0, 0
			if name != "clean" {
				wantRequests = 1
			}
			if name != "clean" && name != "deadline" {
				wantErrors = 1
			}
			if !turnEnded || exits != 1 || requests != wantRequests || responses != wantRequests || protocolErrors != wantErrors {
				t.Fatalf("unexpected events: %v", kinds(events))
			}
			h.checkLog()
			t.Logf("bridge completed in %s with matching stdout and disk event order: %v", time.Since(startedAt), kinds(events[idle:]))
		})
	}
}

// heldPermissionStart holds a permission callback before the bridge sees it,
// so the callback can run after the turn of its request ended.
type heldPermissionStart struct {
	agent.Handler
	gate <-chan struct{}
	done chan<- acp.PermissionOutcome
}

func (h heldPermissionStart) RequestPermission(ctx context.Context, request acp.RequestPermissionRequest) (acp.PermissionOutcome, error) {
	<-h.gate
	outcome, err := h.Handler.RequestPermission(ctx, request)
	h.done <- outcome
	return outcome, err
}

// TestBridgeSettlesPermissionRequestOfEndedTurnWithoutEvents covers an
// accepted permission request whose handler runs after adapter EOF ended the
// turn. The request must resolve as cancelled and publish no permission or
// waiting event after turn_ended.
func TestBridgeSettlesPermissionRequestOfEndedTurnWithoutEvents(t *testing.T) {
	t.Parallel()

	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("adapter fixture needs sh")
	}
	const adapter = `
IFS= read -r line || exit 1
echo '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
IFS= read -r line || exit 1
echo '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"fixture"}}'
IFS= read -r line || exit 1
echo '{"jsonrpc":"2.0","id":"ask","method":"session/request_permission","params":{"toolCall":{"toolCallId":"fixture"},"options":[{"optionId":"once","name":"Allow once","kind":"allow_once"}]}}'
exit 7
`
	modes := map[string]harnessOption{
		"ask": askMode,
		"auto-approve": func(_ *harness, start *sandcrewv1.BridgeStartConfig) {
			start.PermissionMode = sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE
		},
	}
	for name, mode := range modes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t, mode)
			gate := make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			defer release()
			done := make(chan acp.PermissionOutcome, 1)
			h.cfg.StartAgent = func(ctx context.Context, launch Launch) (agent.Agent, error) {
				launch.Name = sh
				launch.Args = []string{"-c", adapter, "adapter"}
				launch.Handler = heldPermissionStart{Handler: launch.Handler, gate: gate, done: done}
				return startProcessAgent(ctx, launch)
			}
			h.run()
			idle := h.waitIdle()
			h.write(prompt("exit"))
			turnEnded := h.waitKind(idle, "turn_ended")
			select {
			case code := <-h.done:
				h.done <- code
				t.Fatal("the bridge exited while the accepted permission callback was held")
			case <-time.After(50 * time.Millisecond):
			}
			release()
			select {
			case outcome := <-done:
				if want := (acp.PermissionOutcome{Outcome: acp.OutcomeCancelled}); outcome != want {
					t.Fatalf("permission callback outcome = %+v, want %+v", outcome, want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the held permission callback did not settle")
			}
			if code := h.wait(); code != ExitAgentExited {
				t.Fatalf("bridge exit code %d", code)
			}
			events := h.events()
			if got := events[len(events)-1].GetAgentExited(); got == nil || got.GetExitCode() != 7 {
				t.Fatalf("expected a final agent_exited with exit code 7: %v", kinds(events))
			}
			for i, event := range events[turnEnded:] {
				if event.GetPermissionRequest() != nil || event.GetPermissionResponse() != nil ||
					event.GetSessionState().GetState() == sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION {
					t.Fatalf("permission activity at %d after turn_ended: %v", turnEnded+i, kinds(events))
				}
			}
			h.checkLog()
			t.Logf("event order: %v", kinds(events[idle:]))
		})
	}
}

func TestStartFailures(t *testing.T) {
	cases := []struct {
		name   string
		option harnessOption
		kind   sandcrewv1.BridgeErrorKind
	}{
		{"missing credential", func(h *harness, _ *sandcrewv1.BridgeStartConfig) {
			h.cfg.Environ = []string{"PATH=/usr/bin"}
		}, sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CREDENTIAL_MISSING},
		{"credential kind of another vendor", func(_ *harness, start *sandcrewv1.BridgeStartConfig) {
			start.CredentialKind = sandcrewv1.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CODEX_AUTH_JSON
		}, sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CREDENTIAL_MISSING},
		{"missing codex auth.json", func(_ *harness, start *sandcrewv1.BridgeStartConfig) {
			start.Vendor = sandcrewv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX
			start.CredentialKind = sandcrewv1.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CODEX_AUTH_JSON
		}, sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CREDENTIAL_MISSING},
		{"checksum mismatch", func(h *harness, _ *sandcrewv1.BridgeStartConfig) {
			h.cfg.Install = func(context.Context, sandcrewv1.AgentVendor) (install.Result, error) {
				return install.Result{}, &install.Error{Kind: sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CHECKSUM_MISMATCH, Err: errors.New("digest differs")}
			}
		}, sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CHECKSUM_MISMATCH},
		{"download failure", func(h *harness, _ *sandcrewv1.BridgeStartConfig) {
			h.cfg.Install = func(context.Context, sandcrewv1.AgentVendor) (install.Result, error) {
				return install.Result{}, &install.Error{Kind: sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED, Err: errors.New("HTTP status 503")}
			}
		}, sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED},
		{"process start failure", func(h *harness, _ *sandcrewv1.BridgeStartConfig) {
			h.cfg.StartAgent = func(context.Context, Launch) (agent.Agent, error) { return nil, errors.New("exec format error") }
		}, sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED},
		{"session/new failure", func(h *harness, _ *sandcrewv1.BridgeStartConfig) {
			h.agent.sessionNewError = "Authentication required"
			h.agent.killDelay = 100 * time.Millisecond
		}, sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED},
		{"unreadable start.json", nil, sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var options []harnessOption
			if tc.option != nil {
				options = append(options, tc.option)
			}
			var h *harness
			// Register this check first so it runs after the fixture cleanup.
			t.Cleanup(func() {
				if h == nil {
					return
				}
				select {
				case <-h.agent.scannerDone:
				case <-time.After(5 * time.Second):
					t.Error("the fake agent scanner did not stop after cleanup")
				}
			})
			h = newHarness(t, options...)
			if tc.option == nil {
				if err := os.WriteFile(filepath.Join(h.stateDir, StartFileName), []byte("{"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			h.run()
			if code := h.wait(); code != ExitStartFailed {
				t.Fatalf("exit code %d, want %d", code, ExitStartFailed)
			}
			// A started agent has ended when Run returns.
			if len(h.launches) > 0 {
				select {
				case <-h.agent.exited:
				default:
					t.Fatal("Run returned before the agent process ended")
				}
			}
			events := h.events()
			got := kinds(events)
			if !slices.Equal(got, []string{"hello", "session_state", "bridge_error"}) {
				t.Fatalf("events %v", got)
			}
			if k := events[2].GetBridgeError().GetKind(); k != tc.kind {
				t.Fatalf("bridge_error kind %s, want %s", k, tc.kind)
			}
			if strings.Contains(h.stdout.String(), testCredential) {
				t.Fatal("stdout contains the credential")
			}
			h.checkLog()
		})
	}
}

func TestStartupRPCErrorMessage(t *testing.T) {
	t.Parallel()

	crossesByteLimit := strings.Repeat("a", 199) + "한"
	truncated := strings.Repeat("한", 200)
	for _, tc := range []struct {
		name, message, want string
	}{
		{"short ASCII", "Authentication required", "Authentication required"},
		{"multibyte at byte boundary", crossesByteLimit, crossesByteLimit},
		{"over character limit", truncated + "글", truncated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.agent.sessionNewError = tc.message
			h.run()
			if code := h.wait(); code != ExitStartFailed {
				t.Fatalf("exit code %d, want %d", code, ExitStartFailed)
			}
			events := h.events()
			if got := kinds(events); !slices.Equal(got, []string{"hello", "session_state", "bridge_error"}) {
				t.Fatalf("events %v", got)
			}
			startError := events[2].GetBridgeError()
			if got := startError.GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED {
				t.Fatalf("bridge_error kind %s, want AGENT_START_FAILED", got)
			}
			want := "the agent did not start its session: JSON-RPC error -32000: " + tc.want
			if got := startError.GetMessage(); got != want {
				t.Fatalf("bridge_error message %q, want %q", got, want)
			}
			h.checkLog()
		})
	}
}

// failingFile fails every write after the first n lines.
type failingFile struct {
	mu     sync.Mutex
	file   *os.File
	writes int
	limit  int
}

func (f *failingFile) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.writes >= f.limit {
		return 0, errors.New("disk full")
	}
	f.writes++
	return f.file.Write(p)
}
func (f *failingFile) Sync() error  { return f.file.Sync() }
func (f *failingFile) Close() error { return f.file.Close() }

func TestInboxSetupFailure(t *testing.T) {
	t.Parallel()
	startupEvents := []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "mode_changed"}
	cases := []struct {
		name string
		fail bool
		code ExitCode
		kind sandcrewv1.BridgeErrorKind
	}{
		{"working event log", false, ExitStartFailed, sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED},
		{"failed event log", true, ExitEventLogFailed, sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_EVENT_LOG_WRITE_FAILED},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			if err := os.WriteFile(filepath.Join(h.stateDir, InboxDirName), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.fail {
				h.cfg.OpenEventLog = func(path string) (eventlog.File, error) {
					f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
					if err != nil {
						return nil, err
					}
					return &failingFile{file: f, limit: len(startupEvents)}, nil
				}
			}
			h.agent.killDelay = 100 * time.Millisecond
			h.run()
			if code := h.wait(); code != tc.code {
				t.Fatalf("exit code %d, want %d", code, tc.code)
			}
			select {
			case <-h.agent.exited:
			default:
				t.Fatal("Run returned before the agent process ended")
			}
			events := h.events()
			if got := kinds(events); !slices.Equal(got, append(slices.Clone(startupEvents), "bridge_error")) {
				t.Fatalf("events %v, want startup events followed by bridge_error", got)
			}
			if kind := events[len(startupEvents)].GetBridgeError().GetKind(); kind != tc.kind {
				t.Fatalf("bridge_error kind %s, want %s", kind, tc.kind)
			}
			if !tc.fail {
				h.checkLog()
			}
		})
	}
}

func TestBadUTF8InRawJSONKeepsTheSession(t *testing.T) {
	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	h.write(prompt("bad-utf8"))
	end := h.waitKind(idle, "turn_ended")
	h.waitState(end, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	events := h.events()[idle+1:]
	want := []string{
		"input_accepted", "user_message_chunk", "session_state",
		"tool_call", "tool_call_update", "agent_thought_chunk", "unknown_update", "agent_message_chunk",
		"turn_ended", "session_state",
	}
	if got := kinds(events); !slices.Equal(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	if got := events[3].GetToolCall().GetRawOutput(); got != "{\"out\":\"a\ufffdb\"}" {
		t.Fatalf("raw output %q", got)
	}
	if got := events[4].GetToolCallUpdate().GetRawInput(); got != "\"x\ufffdy\"" {
		t.Fatalf("raw input %q", got)
	}
	if !strings.Contains(events[5].GetAgentThoughtChunk().GetContent().GetUnsupported(), "\ufffd") ||
		!strings.Contains(events[6].GetUnknownUpdate().GetRawJson(), "\ufffd") {
		t.Fatalf("unsupported %v, unknown %v", events[5], events[6])
	}
	if events[7].GetAgentMessageChunk().GetContent().GetText() != "after" {
		t.Fatalf("after chunk %v", events[7])
	}
	if code := h.stop(); code == ExitEventLogFailed {
		t.Fatalf("exit code %d", code)
	}
}

func TestEventLogFailureStopsTheBridge(t *testing.T) {
	h := newHarness(t)
	var file *failingFile
	h.cfg.OpenEventLog = func(path string) (eventlog.File, error) {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		file = &failingFile{file: f, limit: 1 << 30}
		return file, nil
	}
	h.agent.killDelay = 100 * time.Millisecond
	h.run()
	idle := h.waitIdle()
	file.mu.Lock()
	file.limit = file.writes
	file.mu.Unlock()
	id := h.write(prompt("hello"))
	if code := h.wait(); code != ExitEventLogFailed {
		t.Fatalf("exit code %d, want %d", code, ExitEventLogFailed)
	}
	// The acceptance is not in the log, so the file stays for the next
	// bridge process.
	if files := inboxFiles(t, h.stateDir); !slices.Contains(files, id+".json") {
		t.Fatalf("inbox files %v, want the unlogged input %s", files, id)
	}
	events := h.events()
	last := events[len(events)-1]
	if last.GetBridgeError().GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_EVENT_LOG_WRITE_FAILED || last.GetSequence() != events[idle].GetSequence() {
		t.Fatalf("last event %v, want EVENT_LOG_WRITE_FAILED with the last logged sequence %d", last, events[idle].GetSequence())
	}
	// Run waits for the stop of the agent before it returns.
	select {
	case <-h.agent.exited:
	default:
		t.Fatal("Run returned before the agent process ended")
	}
}

// countingAgent counts the Start and Stop calls of the wrapped agent.
type countingAgent struct {
	agent.Agent
	starts atomic.Int32
	stops  atomic.Int32
}

func (a *countingAgent) Start(ctx context.Context, cwd string) (agent.Info, error) {
	a.starts.Add(1)
	return a.Agent.Start(ctx, cwd)
}

func (a *countingAgent) Stop() {
	a.stops.Add(1)
	a.Agent.Stop()
}

// TestEventLogFailureDuringAgentConstructionStopsTheAdapter covers a fatal
// append that happens while StartAgent runs, before the adapter is published.
func TestEventLogFailureDuringAgentConstructionStopsTheAdapter(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.cfg.OpenEventLog = func(path string) (eventlog.File, error) {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		// hello and session_state succeed; the next append fails.
		return &failingFile{file: f, limit: 2}, nil
	}
	var wrapped *countingAgent
	h.cfg.StartAgent = func(_ context.Context, launch Launch) (agent.Agent, error) {
		wrapped = &countingAgent{Agent: agent.NewACPAgent(h.agent, agent.ACPOptions{Handler: launch.Handler, ClientInfo: launch.ClientInfo, AuthMethodID: launch.AuthMethodID})}
		// The adapter's reader reports an event while it is being constructed.
		launch.Handler.ProtocolError(errors.New("early agent output"))
		return wrapped, nil
	}
	h.agent.killDelay = 100 * time.Millisecond
	h.run()
	if code := h.wait(); code != ExitEventLogFailed {
		t.Fatalf("exit code %d, want %d", code, ExitEventLogFailed)
	}
	if n := wrapped.starts.Load(); n != 0 {
		t.Fatalf("Start called %d times, want 0", n)
	}
	if n := wrapped.stops.Load(); n != 1 {
		t.Fatalf("Stop called %d times, want 1", n)
	}
	select {
	case <-wrapped.Done():
	default:
		t.Fatal("Run returned before the adapter ended")
	}
	failures := 0
	for _, e := range h.events() {
		if e.GetBridgeError().GetKind() == sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_EVENT_LOG_WRITE_FAILED {
			failures++
		}
	}
	if failures != 1 {
		t.Fatalf("%d EVENT_LOG_WRITE_FAILED events, want 1", failures)
	}
}

func codexAuthJSON(h *harness, start *sandcrewv1.BridgeStartConfig) {
	start.Vendor = sandcrewv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX
	start.CredentialKind = sandcrewv1.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CODEX_AUTH_JSON
	h.cfg.Environ = []string{"PATH=/usr/bin"}
	dir := filepath.Join(h.stateDir, "codex-home")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte(`{"tokens":"one"}`), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func TestCodexAuthJSONChangesProduceCredentialUpdates(t *testing.T) {
	h := newHarness(t, codexAuthJSON)
	var diagnostics syncBuffer
	h.cfg.Logger = slog.New(slog.NewJSONHandler(&diagnostics, nil))
	h.agent.modes = []string{"read-only", "workspace-write", "agent", "agent-full-access"}
	h.agent.currentMode = "agent"
	h.run()
	idle := h.waitIdle()
	if mode := h.events()[idle-1].GetModeChanged(); mode.GetCurrentModeId() != "agent-full-access" {
		t.Fatalf("codex auto-approve mode %v", mode)
	}
	launch := h.launches[0]
	if !slices.Contains(launch.Env, "CODEX_HOME="+filepath.Join(h.stateDir, "codex-home")) || launch.AuthMethodID != "" {
		t.Fatalf("codex launch %+v", launch)
	}
	authFile := filepath.Join(h.stateDir, "codex-home", "auth.json")
	waitForRevision := func(revision uint64) {
		t.Helper()
		h.waitFor(idle, fmt.Sprintf("credential_update %d", revision), func(e *sandcrewv1.BridgeEvent) bool {
			return e.GetCredentialUpdate().GetRevision() == revision
		})
	}
	if err := os.WriteFile(authFile, []byte(`{"tokens":"two"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	waitForRevision(1)
	// The same content with a new modification time is no change.
	now := time.Now().Add(time.Minute)
	if err := os.Chtimes(authFile, now, now); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	// Keep a partial write visible across multiple native poll ticks.
	const firstPart = `{"tokens":"synthetic-partial`
	const secondPart = `-complete"}`
	auth, err := os.OpenFile(authFile, os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer auth.Close()
	if _, err := auth.WriteString(firstPart); err != nil {
		t.Fatal(err)
	}
	time.Sleep(6 * h.cfg.CredentialInterval)
	for _, event := range h.events() {
		if event.GetCredentialUpdate().GetRevision() > 1 {
			t.Fatal("the bridge published a revision during the partial write")
		}
	}
	if _, err := auth.WriteString(secondPart); err != nil {
		t.Fatal(err)
	}
	if err := auth.Close(); err != nil {
		t.Fatal(err)
	}
	waitForRevision(2)
	time.Sleep(6 * h.cfg.CredentialInterval)
	var updates []*sandcrewv1.BridgeEvent
	for _, e := range h.events() {
		if e.GetCredentialUpdate() != nil {
			updates = append(updates, e)
		}
	}
	if len(updates) != 2 {
		t.Fatalf("credential updates %v, want 2", updates)
	}
	for _, e := range updates {
		if e.GetCredentialUpdate().GetKind() != sandcrewv1.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CODEX_AUTH_JSON || e.GetSequence() != h.events()[idle].GetSequence() {
			t.Fatalf("credential_update %v", e)
		}
	}
	if strings.Contains(diagnostics.String(), "synthetic-partial") {
		t.Fatal("bridge diagnostics contain auth.json content")
	}
	if strings.Contains(h.stdout.String(), "tokens") || strings.Contains(h.stdout.String(), "synthetic-partial") {
		t.Fatal("stdout contains auth.json content")
	}
	h.checkLog()
}

func TestCodexAuthJSONRefreshDuringStartIsReported(t *testing.T) {
	h := newHarness(t, codexAuthJSON)
	// The interval check does not run in this test.
	h.cfg.CredentialInterval = time.Hour
	authFile := filepath.Join(h.stateDir, "codex-home", "auth.json")
	h.agent.onSessionNew = func() {
		if err := os.WriteFile(authFile, []byte(`{"tokens":"refreshed"}`), 0o600); err != nil {
			t.Error(err)
		}
	}
	h.run()
	h.waitIdle()
	h.waitFor(0, "credential_update 1", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetCredentialUpdate().GetRevision() == 1
	})
	h.checkLog()
}

// credentialUpdates returns the revisions of the credential_update events on
// stdout and the index of agent_exited, or -1 when it is missing.
func credentialUpdates(events []*sandcrewv1.BridgeEvent) (revisions []uint64, exited int) {
	exited = -1
	for i, e := range events {
		if e.GetCredentialUpdate() != nil {
			revisions = append(revisions, e.GetCredentialUpdate().GetRevision())
		}
		if e.GetAgentExited() != nil {
			exited = i
		}
	}
	return revisions, exited
}

// TestCodexAuthJSONExitFlushesTheLastCredentialChange covers a refresh that
// finishes right before the adapter exits, inside the watcher's quiet period.
func TestCodexAuthJSONExitFlushesTheLastCredentialChange(t *testing.T) {
	t.Parallel()

	const refreshed = `{"tokens":"exit-flush-secret-two"}`
	const refreshedAgain = `{"tokens":"exit-flush-secret-three"}`
	tests := []struct {
		name string
		// before runs in the adapter right before it exits.
		before func(t *testing.T, h *harness, authFile string)
		// beforePrompt runs in the test before the exit prompt is written.
		beforePrompt func(t *testing.T, h *harness, idle int, authFile string)
		want         []uint64
		// flushed reports that the exit publishes the last revision of want.
		flushed bool
	}{
		{
			name: "change at exit",
			before: func(t *testing.T, _ *harness, authFile string) {
				writeAuth(t, authFile, refreshed)
			},
			want:    []uint64{1},
			flushed: true,
		},
		{
			name: "unchanged content",
			before: func(t *testing.T, _ *harness, authFile string) {
				writeAuth(t, authFile, `{"tokens":"one"}`)
			},
			want: nil,
		},
		{
			name:   "no write",
			before: func(*testing.T, *harness, string) {},
			want:   nil,
		},
		{
			name: "deleted file",
			before: func(t *testing.T, _ *harness, authFile string) {
				if err := os.Remove(authFile); err != nil {
					t.Error(err)
				}
			},
			want: nil,
		},
		{
			name: "already announced revision",
			beforePrompt: func(t *testing.T, h *harness, idle int, authFile string) {
				writeAuth(t, authFile, refreshed)
				h.waitFor(idle, "credential_update 1", func(e *sandcrewv1.BridgeEvent) bool {
					return e.GetCredentialUpdate().GetRevision() == 1
				})
				// Let the watcher finish, so the exit sees a quiet file.
				time.Sleep(100 * time.Millisecond)
			},
			before: func(t *testing.T, _ *harness, authFile string) {
				writeAuth(t, authFile, refreshed)
			},
			want: []uint64{1},
		},
		{
			name: "announced revision then a new change at exit",
			beforePrompt: func(t *testing.T, h *harness, idle int, authFile string) {
				writeAuth(t, authFile, refreshed)
				h.waitFor(idle, "credential_update 1", func(e *sandcrewv1.BridgeEvent) bool {
					return e.GetCredentialUpdate().GetRevision() == 1
				})
			},
			before: func(t *testing.T, _ *harness, authFile string) {
				writeAuth(t, authFile, refreshedAgain)
			},
			want:    []uint64{1, 2},
			flushed: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t, codexAuthJSON)
			// Only the notification path and the first check run, and the
			// quiet period (credwatch.Debounce) outlasts the adapter exit.
			h.cfg.CredentialInterval = time.Hour
			var diagnostics syncBuffer
			h.cfg.Logger = slog.New(slog.NewJSONHandler(&diagnostics, nil))
			authFile := filepath.Join(h.stateDir, "codex-home", "auth.json")
			if tt.before != nil {
				h.agent.beforeExit = func() { tt.before(t, h, authFile) }
			}
			h.run()
			idle := h.waitIdle()
			if tt.beforePrompt != nil {
				tt.beforePrompt(t, h, idle, authFile)
			}
			h.write(prompt("exit"))
			if code := h.wait(); code != ExitAgentExited {
				t.Fatalf("exit code %d", code)
			}
			events := h.events()
			revisions, exited := credentialUpdates(events)
			if !slices.Equal(revisions, tt.want) {
				t.Fatalf("credential_update revisions %v, want %v: %v", revisions, tt.want, kinds(events))
			}
			if exited != len(events)-1 {
				t.Fatalf("agent_exited is not the last event: %v", kinds(events))
			}
			if tt.flushed && events[exited-1].GetCredentialUpdate().GetRevision() != tt.want[len(tt.want)-1] {
				t.Fatalf("the last credential_update does not directly precede agent_exited: %v", kinds(events))
			}
			if out := h.stdout.String(); strings.Contains(out, "exit-flush-secret") || strings.Contains(diagnostics.String(), "exit-flush-secret") {
				t.Fatal("the bridge output contains auth.json content")
			}
			// checkLog fails when a credential_update entered the log.
			h.checkLog()
		})
	}
}

func writeAuth(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Error(err)
	}
}

func TestCodexAPIKeyAuthenticates(t *testing.T) {
	h := newHarness(t, func(h *harness, start *sandcrewv1.BridgeStartConfig) {
		start.Vendor = sandcrewv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX
		start.CredentialKind = sandcrewv1.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_API_KEY
	})
	h.run()
	h.waitIdle()
	_, authIDs, _, _, _ := h.agent.snapshot()
	if !slices.Equal(authIDs, []string{"api-key"}) {
		t.Fatalf("authenticate calls %v", authIDs)
	}
	if !slices.Contains(h.launches[0].Env, "CODEX_API_KEY="+testCredential) {
		t.Fatalf("codex environment %v", h.launches[0].Env)
	}
}

// Every BridgeEvent case except credential_update reaches the log in some
// test of this file; this test keeps the list of cases in sync with the
// schema, so a new case needs a mapping and a test.
func TestEveryEventCaseIsKnown(t *testing.T) {
	known := []string{
		"hello", "input_accepted", "input_rejected", "user_message_chunk", "agent_message_chunk", "agent_thought_chunk",
		"tool_call", "tool_call_update", "plan", "permission_request", "permission_response", "turn_ended", "mode_changed",
		"config_options", "session_state", "bridge_error", "agent_exited", "credential_update", "unknown_update", "agent_ready",
	}
	fields := (&sandcrewv1.BridgeEvent{}).ProtoReflect().Descriptor().Oneofs().ByName("event").Fields()
	var schema []string
	for i := 0; i < fields.Len(); i++ {
		schema = append(schema, string(fields.Get(i).Name()))
	}
	slices.Sort(schema)
	slices.Sort(known)
	if !slices.Equal(schema, known) {
		t.Fatalf("event cases %v, known %v", schema, known)
	}
}

func TestAgentReadyResumeCapabilityRequiresObject(t *testing.T) {
	t.Parallel()
	for name, value := range map[string]any{"true": true, "string": "yes", "array": []any{}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			h.agent.resumeCapability = value
			h.run()
			h.waitIdle()
			ready := h.events()[2].GetAgentReady()
			if ready == nil || ready.GetAgentCapabilities().GetResumeSession() || !ready.GetAgentCapabilities().GetLoadSession() {
				t.Fatalf("agent_ready = %v, want load_session without resume_session", ready)
			}
		})
	}
}

// A Windows process can end with an exit code above math.MaxInt32, for
// example 0xC0000005. The event keeps the wrapped legacy exit_code and
// carries the full code in exit_code_unsigned, also in the logged JSON.
func TestAgentExitWithAWindowsStatusCodeKeepsTheUnsignedCode(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.run()
	h.waitIdle()
	h.write(prompt("exit access violation"))
	if code := h.wait(); code != ExitAgentExited {
		t.Fatalf("bridge exit code %d, want %d", code, ExitAgentExited)
	}
	events := h.events()
	last := events[len(events)-1]
	exited := last.GetAgentExited()
	if exited == nil {
		t.Fatalf("last event is %s, want agent_exited", kind(last))
	}
	if exited.ExitCodeUnsigned == nil || exited.GetExitCodeUnsigned() != 3221225477 {
		t.Fatalf("exit_code_unsigned = %v, want 3221225477", exited)
	}
	if exited.GetExitCode() != -1073741819 {
		t.Fatalf("legacy exit_code = %d, want -1073741819", exited.GetExitCode())
	}
	// The logged line decodes to the same values.
	_, logLines := h.loggedLines()
	decoded, err := eventlog.Decode([]byte(logLines[len(logLines)-1]))
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded.GetAgentExited().GetExitCodeUnsigned(); got != 3221225477 {
		t.Fatalf("logged exit_code_unsigned = %d, want 3221225477", got)
	}
	if !strings.Contains(logLines[len(logLines)-1], `"exitCodeUnsigned":3221225477`) {
		t.Fatalf("logged line lacks exitCodeUnsigned: %s", logLines[len(logLines)-1])
	}
	h.checkLog()
}

func TestAgentExitedEvent(t *testing.T) {
	t.Parallel()

	unsigned := func(v uint32) *uint32 { return &v }
	tests := []struct {
		name         string
		exit         agent.Exit
		wantCode     int32
		wantSignal   string
		wantUnsigned *uint32
	}{
		{name: "zero", exit: agent.Exit{Code: 0}, wantCode: 0, wantUnsigned: unsigned(0)},
		{name: "small code", exit: agent.Exit{Code: 7}, wantCode: 7, wantUnsigned: unsigned(7)},
		{name: "largest signed code", exit: agent.Exit{Code: 2147483647}, wantCode: 2147483647, wantUnsigned: unsigned(2147483647)},
		{name: "smallest wrapped code", exit: agent.Exit{Code: 2147483648}, wantCode: -2147483648, wantUnsigned: unsigned(2147483648)},
		{name: "windows access violation", exit: agent.Exit{Code: 3221225477}, wantCode: -1073741819, wantUnsigned: unsigned(3221225477)},
		{name: "largest unsigned code", exit: agent.Exit{Code: 4294967295}, wantCode: -1, wantUnsigned: unsigned(4294967295)},
		{name: "signal", exit: agent.Exit{Code: -1, Signal: "terminated"}, wantSignal: "terminated"},
		{name: "negative code without a signal", exit: agent.Exit{Code: -1}, wantCode: -1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			event := agentExitedEvent(tc.exit)
			if tc.wantSignal != "" {
				if event.GetSignal() != tc.wantSignal || event.GetResult() == nil || event.ExitCodeUnsigned != nil {
					t.Fatalf("event = %v, want only signal %q", event, tc.wantSignal)
				}
				if _, isCode := event.GetResult().(*sandcrewv1.AgentExited_ExitCode); isCode {
					t.Fatalf("a signal exit sets exit_code: %v", event)
				}
				return
			}
			if _, isCode := event.GetResult().(*sandcrewv1.AgentExited_ExitCode); !isCode || event.GetExitCode() != tc.wantCode {
				t.Fatalf("exit_code = %v, want %d", event, tc.wantCode)
			}
			if tc.wantUnsigned == nil {
				if event.ExitCodeUnsigned != nil {
					t.Fatalf("exit_code_unsigned is set: %v", event)
				}
				return
			}
			if event.ExitCodeUnsigned == nil || event.GetExitCodeUnsigned() != *tc.wantUnsigned {
				t.Fatalf("exit_code_unsigned = %v, want %d", event, *tc.wantUnsigned)
			}
		})
	}
}
