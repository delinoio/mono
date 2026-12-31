// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/bridge"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/install"
	acp "github.com/delinoio/mono/go/byoa/acp/wire"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

func TestUsageErrors(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{nil, {"serve"}, {"run"}, {"run", "--state-dir"}, {"run", "--state-dir", filepath.Join(t.TempDir(), "missing")}} {
		var stdout, stderr bytes.Buffer
		if code := run(context.Background(), args, &stdout, &stderr); code != bridge.ExitUsage {
			t.Fatalf("run(%q) = %d, want %d", args, code, bridge.ExitUsage)
		}
		if stdout.Len() != 0 {
			t.Fatalf("run(%q) wrote events: %s", args, stdout.String())
		}
	}
}

func TestVersion(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"version"}, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "protocol 1.4") {
		t.Fatalf("version: %d %q", code, stdout.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("version wrote stderr: %q", stderr.String())
	}
}

// version takes no arguments: an unknown option or an operand is a usage
// error that prints usage on stderr and nothing on stdout.
func TestVersionRejectsExtraArguments(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"version", "--x"}, {"version", "extra"}} {
		var stdout, stderr bytes.Buffer
		if code := run(context.Background(), args, &stdout, &stderr); code != bridge.ExitUsage {
			t.Fatalf("run(%q) = %d, want %d", args, code, bridge.ExitUsage)
		}
		if stdout.Len() != 0 {
			t.Fatalf("run(%q) wrote stdout: %q", args, stdout.String())
		}
		if stderr.String() != usage {
			t.Fatalf("run(%q) stderr = %q, want usage", args, stderr.String())
		}
	}
}

// A state directory whose Git exclusion cannot be written is unusable, so the
// bridge writes no file into it and no event.
func TestRunWithoutGitExclusionWritesNothing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".gitignore"), 0o700); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"run", "--state-dir", dir}, &stdout, &stderr); code != bridge.ExitUsage {
		t.Fatalf("exit code %d, stderr %s", code, stderr.String())
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), "Git exclusion") {
		t.Fatalf("stdout %q, stderr %q", stdout.String(), stderr.String())
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("state directory %v %v", entries, err)
	}
}

// A state directory without start.json fails the start with exit code 2,
// after hello and a bridge_error on stdout, and writes bridge.log and the Git
// exclusion.
func TestRunWithoutStartConfig(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"run", "--state-dir", dir}, &stdout, &stderr); code != bridge.ExitStartFailed {
		t.Fatalf("exit code %d, stderr %s", code, stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], `"hello"`) || !strings.Contains(lines[2], "AGENT_START_FAILED") {
		t.Fatalf("stdout %q", lines)
	}
	if !strings.Contains(stderr.String(), `"msg":"start failed"`) {
		t.Fatalf("stderr %q", stderr.String())
	}
	if data, err := os.ReadFile(filepath.Join(dir, "bridge.log")); err != nil || !bytes.Equal(data, stderr.Bytes()) {
		t.Fatalf("bridge.log %q %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, ".gitignore")); err != nil || string(data) != "*\n" {
		t.Fatalf(".gitignore %q %v", data, err)
	}
}

type failingLogSink struct{}

func (failingLogSink) Write([]byte) (int, error) {
	return 0, io.ErrClosedPipe
}

func TestRunWritesLogFileWhenStderrFails(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if code := run(context.Background(), []string{"run", "--state-dir", dir}, io.Discard, failingLogSink{}); code != bridge.ExitStartFailed {
		t.Fatalf("exit code %d, want %d", code, bridge.ExitStartFailed)
	}
	data, err := os.ReadFile(filepath.Join(dir, "bridge.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range []string{`"msg":"start failed"`, `"msg":"bridge exiting"`} {
		if !bytes.Contains(data, []byte(record)) {
			t.Errorf("bridge.log missing %s: %s", record, data)
		}
	}
}

func TestLogWritersWriteStderrWhenFileFails(t *testing.T) {
	t.Parallel()
	var stderr bytes.Buffer
	w := logWriters{stderr: &stderr, file: failingLogSink{}}
	record := `{"msg":"start failed"}` + "\n"
	if n, err := w.Write([]byte(record)); n != 0 || err == nil {
		t.Fatalf("Write = (%d, %v), want 0 and a write error", n, err)
	}
	if stderr.String() != record {
		t.Fatalf("stderr = %q, want %q", stderr.String(), record)
	}
}

func TestRunWritesStderrWhenLogFileCannotOpen(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "bridge.log"), 0o700); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := run(context.Background(), []string{"run", "--state-dir", dir}, io.Discard, &stderr); code != bridge.ExitStartFailed {
		t.Fatalf("exit code %d, want %d", code, bridge.ExitStartFailed)
	}
	for _, message := range []string{"sandcrew-bridge: bridge.log:", `"msg":"start failed"`} {
		if !strings.Contains(stderr.String(), message) {
			t.Errorf("stderr missing %q: %s", message, stderr.String())
		}
	}
}

// blockedWriter records each write and then waits for release, like a full
// stderr pipe that nobody reads.
type blockedWriter struct {
	release chan struct{}
	started chan struct{}

	once    sync.Once
	mu      sync.Mutex
	records []string
}

func newBlockedWriter(t *testing.T) *blockedWriter {
	w := &blockedWriter{release: make(chan struct{}), started: make(chan struct{})}
	t.Cleanup(func() { close(w.release) })
	return w
}

func (w *blockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.records = append(w.records, string(p))
	w.mu.Unlock()
	w.once.Do(func() { close(w.started) })
	<-w.release
	return len(p), nil
}

func TestStderrQueueKeepsOrderAndCopiesRecords(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	q := newStderrQueue(&out, 8)
	buffer := make([]byte, 2)
	for _, record := range []string{"a\n", "b\n", "c\n"} {
		copy(buffer, record)
		if n, err := q.Write(buffer); n != len(buffer) || err != nil {
			t.Fatalf("Write = (%d, %v)", n, err)
		}
	}
	q.Close(10 * time.Second)
	if out.String() != "a\nb\nc\n" {
		t.Fatalf("out %q", out.String())
	}
	if _, err := q.Write([]byte("late")); err == nil {
		t.Fatal("Write after Close succeeded")
	}
}

func TestStderrQueueDropsWhenFullAndClosesWhenBlocked(t *testing.T) {
	t.Parallel()
	out := newBlockedWriter(t)
	q := newStderrQueue(out, 2)
	write := func(record string) {
		t.Helper()
		if n, err := q.Write([]byte(record)); n != len(record) || err != nil {
			t.Fatalf("Write = (%d, %v)", n, err)
		}
	}
	write("in flight")
	<-out.started
	for _, record := range []string{"queued 1", "queued 2", "dropped"} {
		write(record)
	}
	started := time.Now()
	q.Close(20 * time.Millisecond)
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("Close took %v with a blocked writer", elapsed)
	}
	var queued []string
	for record := range q.records {
		queued = append(queued, string(record))
	}
	if !slices.Equal(queued, []string{"queued 1", "queued 2"}) {
		t.Fatalf("queued %q", queued)
	}
}

// idleAgent is a ready agent that runs until Stop.
type idleAgent struct {
	stopped chan struct{}
	once    sync.Once
}

func (a *idleAgent) Start(context.Context, string) (agent.Info, error) {
	return agent.Info{SessionID: "fake-session", AgentName: "fake-agent"}, nil
}
func (*idleAgent) Prompt(context.Context, string, func(bool), func(string, error)) {}
func (*idleAgent) Cancel(context.Context) error                                    { return nil }
func (*idleAgent) SetMode(context.Context, string) error                           { return nil }
func (*idleAgent) SetConfigOption(context.Context, string, any) ([]json.RawMessage, acp.Sequence, error) {
	return nil, 0, nil
}
func (*idleAgent) InputClosed() bool       { return false }
func (a *idleAgent) Done() <-chan struct{} { return a.stopped }
func (*idleAgent) Exit() agent.Exit        { return agent.Exit{Code: -1, Signal: "terminated"} }
func (a *idleAgent) Stop()                 { a.once.Do(func() { close(a.stopped) }) }

// TestRunStopsAgentWhateverStderrDoes cancels a bridge whose agent is ready.
// A stderr that takes no bytes must not delay the adapter stop, agent_exited,
// bridge.log or the return. The drained and closed stderr are the controls; a
// drained one receives exactly the records of bridge.log.
func TestRunStopsAgentWhateverStderrDoes(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"stalled", "drained", "closed"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			start := `{"sessionId":"0190f3c4-0000-7000-8000-000000000001","vendor":"AGENT_VENDOR_CLAUDE_CODE","credentialKind":"VENDOR_CREDENTIAL_KIND_CLAUDE_OAUTH_TOKEN"}`
			public, _, err := ed25519.GenerateKey(nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, bridge.StartFileName), []byte(start), 0o600); err != nil {
				t.Fatal(err)
			}
			var drained bytes.Buffer
			var stderr io.Writer = &drained
			switch mode {
			case "stalled":
				stderr = newBlockedWriter(t)
			case "closed":
				stderr = failingLogSink{}
			}
			fake := &idleAgent{stopped: make(chan struct{})}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan bridge.ExitCode, 1)
			go func() {
				done <- run(ctx, []string{"run", "--state-dir", dir}, io.Discard, stderr, func(config *bridge.Config) {
					config.Environ = []string{
						"SANDCREW_VENDOR_CREDENTIAL=test-credential",
						sandcrewv1.BridgeControlKeyEnv + "=" + base64.RawURLEncoding.EncodeToString(public),
						sandcrewv1.BridgeStartDigestEnv + "=" + sandcrewv1.BridgeStartDigest([]byte(start)),
					}
					config.Install = func(context.Context, sandcrewv1.AgentVendor) (install.Result, error) {
						return install.Result{}, nil
					}
					config.StartAgent = func(context.Context, bridge.Launch) (agent.Agent, error) {
						return fake, nil
					}
				})
			}()

			logPath := filepath.Join(dir, "bridge.log")
			deadline := time.Now().Add(10 * time.Second)
			for {
				data, _ := os.ReadFile(logPath)
				if bytes.Contains(data, []byte(`"msg":"agent session ready"`)) {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("the session did not become ready: %s", data)
				}
				time.Sleep(5 * time.Millisecond)
			}
			cancel()
			select {
			case code := <-done:
				if code != bridge.ExitAgentExited {
					t.Fatalf("exit code %d, want %d", code, bridge.ExitAgentExited)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("run did not return within 10s of the cancel")
			}
			select {
			case <-fake.stopped:
			default:
				t.Fatal("the agent was not stopped")
			}
			events, err := os.ReadFile(filepath.Join(dir, bridge.EventsFileName))
			if err != nil || !bytes.Contains(events, []byte(`"agentExited"`)) {
				t.Fatalf("events.jsonl has no agent_exited: %s %v", events, err)
			}
			log, err := os.ReadFile(logPath)
			if err != nil || !bytes.Contains(log, []byte(`"msg":"bridge exiting"`)) {
				t.Fatalf("bridge.log %s %v", log, err)
			}
			if mode == "drained" && !bytes.Equal(log, drained.Bytes()) {
				t.Fatalf("stderr %q differs from bridge.log %q", drained.String(), log)
			}
		})
	}
}
