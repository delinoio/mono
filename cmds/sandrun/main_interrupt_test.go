// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/sandrun"
	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// Run main in a subprocess so assertions can use the actual exit status.
const runSandRunMain = "SANDRUN_TEST_RUN_MAIN"

const (
	acknowledgeInterrupt   = "acknowledge-interrupt"
	consumeSecondInterrupt = "consume-second-interrupt"
	// acknowledgeIgnoredInterrupt runs the CLI with the SIGINT disposition the
	// parent inherited as ignored, without normalising it first.
	acknowledgeIgnoredInterrupt = "acknowledge-ignored-interrupt"
	// gateInterrupt and gateIgnoredInterrupt stop the CLI between the
	// cancellation by the first interrupt and the handoff to the restored
	// disposition, so a test can deliver the second interrupt in that window.
	// The child acknowledges the cancellation, then waits until the test closes
	// the gate. The ignored variant keeps the inherited SIG_IGN.
	gateInterrupt        = "gate-interrupt"
	gateIgnoredInterrupt = "gate-ignored-interrupt"
	// interruptAcknowledgmentFD receives the acknowledgments. interruptGateFD
	// is the read end of the gate pipe.
	interruptAcknowledgmentFD = 3
	interruptGateFD           = 4
)

func TestMain(m *testing.M) {
	mode := os.Getenv(runSandRunMain)
	switch mode {
	case "1":
		main()
	case acknowledgeInterrupt, consumeSecondInterrupt, acknowledgeIgnoredInterrupt, gateInterrupt, gateIgnoredInterrupt:
		ignoredMode := mode == acknowledgeIgnoredInterrupt || mode == gateIgnoredInterrupt
		if ignoredMode && !signal.Ignored(os.Interrupt) {
			fmt.Fprintln(os.Stderr, "SIGINT must be inherited as ignored")
			os.Exit(1)
		}
		if !ignoredMode && signal.Ignored(os.Interrupt) {
			// Go restores an inherited ignore when notification stops. Catch
			// SIGINT and re-exec so the kernel resets it to the default.
			signal.Notify(make(chan os.Signal, 1), os.Interrupt)
			err := syscall.Exec(os.Args[0], os.Args, os.Environ())
			fmt.Fprintln(os.Stderr, "re-exec with default SIGINT:", err)
			os.Exit(1)
		}
		ack := os.NewFile(interruptAcknowledgmentFD, "interrupt acknowledgment")
		if mode == gateInterrupt || mode == gateIgnoredInterrupt {
			gate := os.NewFile(interruptGateFD, "interrupt gate")
			os.Exit(runSandRun(func() {
				writeInterruptAcknowledgment(ack)
				// The test closes the write end to open the gate. The read
				// returns at EOF; any other result is also a release.
				_, _ = gate.Read(make([]byte, 1))
			}, func() {
				// Reaching the restoration means the second interrupt did not
				// end the CLI. Acknowledge so the test sees that and fails.
				defer ack.Close()
				writeInterruptAcknowledgment(ack)
			}))
		}
		os.Exit(runSandRun(nil, func() {
			defer ack.Close()
			if mode == consumeSecondInterrupt {
				// Catch the second signal before acknowledging the first. Restore
				// default handling again so only a third signal would end the CLI.
				interrupts := make(chan os.Signal, 1)
				signal.Notify(interrupts, os.Interrupt)
				writeInterruptAcknowledgment(ack)
				<-interrupts
				signal.Stop(interrupts)
			}
			writeInterruptAcknowledgment(ack)
		}))
	default:
		os.Exit(m.Run())
	}
}

func writeInterruptAcknowledgment(ack *os.File) {
	if _, err := ack.Write([]byte{1}); err != nil {
		fmt.Fprintln(os.Stderr, "write interrupt acknowledgment:", err)
		os.Exit(1)
	}
}

func sandRunCommand(t *testing.T, serverURL string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(),
		runSandRunMain+"=1",
		"SANDRUN_API_URL="+serverURL,
		"SANDRUN_API_KEY="+sandruntest.DefaultAPIKey,
		"SANDRUN_CONFIG_DIR="+t.TempDir(),
		"NO_COLOR=1",
	)
	return cmd
}

func startSandRun(t *testing.T, cmd *exec.Cmd) <-chan struct{} {
	t.Helper()
	if err := cmd.Start(); err != nil {
		t.Fatalf("start sandrun: %v", err)
	}
	ended := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(ended)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-ended
	})
	return ended
}

func TestFirstInterruptCancelsMCPTransfer(t *testing.T) {
	started, canceled := make(chan struct{}), make(chan struct{})
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != sandrunv1connect.DevSessionServiceGetDevSessionProcedure {
			http.NotFound(w, r)
			return
		}
		close(started)
		select {
		case <-r.Context().Done():
			close(canceled)
		case <-t.Context().Done():
		}
	}))
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(srv.Close)

	cmd := sandRunCommand(t, srv.URL, "mcp", "--org", "fixture-org")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close() })
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	ended := startSandRun(t, cmd)
	_, err = fmt.Fprintln(stdin, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"download","arguments":{"session_id":"fixture-session","guest_path":"file","local_path":"fixture","wait_seconds":4}}}`)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ended:
		t.Fatalf("SandRun exited before starting the transfer: %v", cmd.ProcessState)
	case <-time.After(10 * time.Second):
		t.Fatal("SandRun did not start the transfer")
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	// Keep stdin open and require cancellation and exit before the tool timer.
	deadline, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	select {
	case <-canceled:
	case <-deadline.Done():
		t.Fatal("the transfer RPC was not canceled after SIGINT")
	}
	select {
	case <-ended:
		if !cmd.ProcessState.Success() {
			t.Fatalf("SandRun exited with %v, want exit 0", cmd.ProcessState)
		}
	case <-deadline.Done():
		t.Fatal("SandRun did not exit after SIGINT")
	}
	var initialized struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Result  struct {
			ProtocolVersion string `json:"protocolVersion"`
		} `json:"result"`
	}
	if err := json.Unmarshal(bytes.SplitN(stdout.Bytes(), []byte("\n"), 2)[0], &initialized); err != nil ||
		initialized.JSONRPC != "2.0" || initialized.ID != 1 || initialized.Result.ProtocolVersion == "" {
		t.Fatalf("MCP stdout = %q, want a JSON-RPC initialize result: %v", stdout.String(), err)
	}
}

// TestFirstInterruptEndsMCPWithBlockedStdout keeps the read end of stdout open
// without reading it, so a response write blocks on the full pipe.
func TestFirstInterruptEndsMCPWithBlockedStdout(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	cmd := sandRunCommand(t, srv.URL, "mcp", "--org", "fixture-org")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close() })
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = readEnd.Close() })
	cmd.Stdout = writeEnd
	ended := startSandRun(t, cmd)
	// The child holds its own copy; only the read end stays open here.
	_ = writeEnd.Close()

	var requests strings.Builder
	requests.WriteString(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}` + "\n")
	requests.WriteString(`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n")
	// The tool list responses exceed any pipe buffer (64 KiB on Linux, up to
	// 64 KiB on macOS) many times over.
	for i := 2; i < 500; i++ {
		fmt.Fprintf(&requests, `{"jsonrpc":"2.0","id":%d,"method":"tools/list"}`+"\n", i)
	}
	// The requests are small enough to fit in the stdin pipe, so the write
	// normally returns at once. A failure means the child stopped reading.
	stdinWritten := make(chan error, 1)
	go func() {
		_, err := stdin.Write([]byte(requests.String()))
		stdinWritten <- err
	}()
	// Interrupt only after a response write is pending on a full stdout pipe.
	err = awaitBlockedPipe(readEnd, blockedStdoutTimeout, func() error {
		select {
		case <-ended:
			return fmt.Errorf("SandRun exited before the interrupt: %v", cmd.ProcessState)
		case err := <-stdinWritten:
			if err != nil {
				return fmt.Errorf("write the requests to SandRun stdin: %w", err)
			}
			return nil
		default:
			return nil
		}
	})
	if err != nil {
		t.Fatalf("stdout was not blocked before the interrupt: %v", err)
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
		if !cmd.ProcessState.Success() {
			t.Fatalf("SandRun exited with %v, want exit 0", cmd.ProcessState)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SandRun did not exit after SIGINT with a blocked stdout")
	}
}

// TestInputEOFEndsMCPWithBlockedStdout closes the input of a server whose
// response write is blocked on a full pipe that the client keeps open without
// reading. The server must stop the blocked write, cancel the active transfer
// and exit with status 0 without an interrupt.
func TestInputEOFEndsMCPWithBlockedStdout(t *testing.T) {
	started, canceled := make(chan struct{}), make(chan struct{})
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != sandrunv1connect.DevSessionServiceGetDevSessionProcedure {
			http.NotFound(w, r)
			return
		}
		close(started)
		select {
		case <-r.Context().Done():
			close(canceled)
		case <-t.Context().Done():
		}
	}))
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(srv.Close)

	cmd := sandRunCommand(t, srv.URL, "mcp", "--org", "fixture-org")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close() })
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = readEnd.Close() })
	cmd.Stdout = writeEnd
	ended := startSandRun(t, cmd)
	// The child holds its own copy; only the read end stays open here.
	_ = writeEnd.Close()

	var requests strings.Builder
	requests.WriteString(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}` + "\n")
	requests.WriteString(`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n")
	requests.WriteString(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"download","arguments":{"session_id":"fixture-session","guest_path":"file","local_path":"fixture","wait_seconds":1}}}` + "\n")
	// The tool list responses exceed any pipe buffer many times over.
	for i := 3; i < 500; i++ {
		fmt.Fprintf(&requests, `{"jsonrpc":"2.0","id":%d,"method":"tools/list"}`+"\n", i)
	}
	// Write from a goroutine: the server stops reading while its writes block.
	go func() {
		_, _ = stdin.Write([]byte(requests.String()))
		_ = stdin.Close()
	}()
	select {
	case <-started:
	case <-ended:
		t.Fatalf("SandRun exited before starting the transfer: %v", cmd.ProcessState)
	case <-time.After(10 * time.Second):
		t.Fatal("SandRun did not start the transfer")
	}
	// The input is closed and nothing reads stdout. Without the fix the
	// process stays alive until the test ends.
	deadline, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	select {
	case <-canceled:
	case <-deadline.Done():
		t.Fatal("the transfer RPC was not canceled after the input ended")
	}
	select {
	case <-ended:
		if !cmd.ProcessState.Success() {
			t.Fatalf("SandRun exited with %v, want exit 0", cmd.ProcessState)
		}
	case <-deadline.Done():
		t.Fatal("SandRun did not exit after its input ended with a blocked stdout")
	}
}

func TestFirstInterruptPrintsExecAttachCommand(t *testing.T) {
	for _, tc := range []struct {
		name   string
		output string
	}{
		{name: "explicit JSON", output: "json"},
		{name: "explicit text", output: "text"},
		{name: "environment defaults"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testExecAttachCommand(t, tc.output)
		})
	}
}

func testExecAttachCommand(t *testing.T, output string) {
	t.Helper()
	srv := sandruntest.New()
	t.Cleanup(srv.Close)
	org := srv.AddOrganization("exec-org").GetOrganizationId()
	workspace := t.TempDir()
	profile := srv.AddDevSessionProfile(org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, workspace)
	client, err := sandrun.New(sandrun.Options{BaseURL: srv.URL, APIKey: srv.APIKey})
	if err != nil {
		t.Fatal(err)
	}
	res, err := client.DevSessions().CreateDevSession(t.Context(), connect.NewRequest(&sandrunv1.CreateDevSessionRequest{
		OrganizationId: org, RunnerProfileId: profile.GetRunnerProfileId(),
	}))
	if err != nil {
		t.Fatal(err)
	}
	session := res.Msg.GetDevSession().GetDevSessionId()

	sandRunPath := filepath.Join(t.TempDir(), "sandrun")
	// A relative os.Args[0] would become a link target resolved against the
	// link's own directory and dangle, so link the absolute executable path.
	executablePath, err := os.Executable()
	if err != nil {
		if executablePath, err = filepath.Abs(os.Args[0]); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(executablePath, sandRunPath); err != nil {
		t.Fatal(err)
	}
	fallbackURL, fallbackOrg := srv.URL, org
	args := []string{"session", "exec", session}
	hintOptions := ""
	var fallbackCalls atomic.Int32
	if output != "" {
		fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fallbackCalls.Add(1)
			w.WriteHeader(http.StatusNotFound)
		}))
		t.Cleanup(fallback.Close)
		fallbackURL = fallback.URL
		fallbackOrg = srv.AddOrganization("fallback-org").GetOrganizationId()
		// Read options in both parse stages and keep the last output value.
		args = []string{"--api-url", srv.URL, "--output", "table", "session", "exec", session, "--org", org, "--output", output}
		hintOptions = fmt.Sprintf(" --org=%s --api-url=%s --output=%s", org, srv.URL, output)
	}
	const guestSecret = "guest-fixture-secret"
	const guest = `
		printf 'one\n\342\202'
		printf 'err1\n' >&2
		while [ ! -f stage2 ]; do sleep 0.02; done
		printf '\254two\n\342\202'
		printf 'err2\n' >&2
		while [ ! -f stage3 ]; do sleep 0.02; done
		printf '\254done\n'
		printf 'last\n' >&2
	`
	args = append(args, "--env", "FIXTURE_SECRET="+guestSecret, "--", "sh", "-c", guest)
	cmd := sandRunCommand(t, fallbackURL, args...)
	cmd.Path = sandRunPath
	cmd.Env = append(cmd.Env, "SANDRUN_ORG="+fallbackOrg, "PATH="+filepath.Dir(sandRunPath)+":"+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	resume := func(hint string) *exec.Cmd {
		// Replace sh so SIGINT is sent to SandRun itself.
		attach := exec.CommandContext(ctx, "sh", "-c", "exec "+hint)
		attach.Env = cmd.Env
		return attach
	}

	stdoutOne, stderrOne := "one\n\xe2\x82", "err1\n"
	stdoutTwo, stderrTwo := "\xactwo\n\xe2\x82", "err2\n"
	firstStdoutOffset, secondStdoutOffset := 6, 13
	if output == "json" {
		stdoutOne, stderrOne = `"data":"one\n"`, `"data":"err1\n"`
		stdoutTwo, stderrTwo = `"data":"€two\n"`, `"data":"err2\n"`
		firstStdoutOffset, secondStdoutOffset = 4, 11
	}
	first := interruptAfterExecOutput(t, cmd, output == "json", stdoutOne, stderrOne)
	reqs := srv.ExecRequests()
	if len(reqs) != 1 {
		t.Fatalf("got %d exec requests, want 1", len(reqs))
	}
	checkHint := func(hint string, stdoutOffset, stderrOffset int) {
		t.Helper()
		if strings.Contains(hint, srv.APIKey) || strings.Contains(hint, guestSecret) {
			t.Fatal("the resume command contains a credential")
		}
		want := fmt.Sprintf("sandrun session attach %s %s%s --stdout-offset %d --stderr-offset %d",
			session, reqs[0].GetExecId(), hintOptions, stdoutOffset, stderrOffset)
		if hint != want {
			t.Fatalf("resume command = %q, want %q", hint, want)
		}
	}
	checkHint(first, firstStdoutOffset, 5)
	if err := os.WriteFile(filepath.Join(workspace, "stage2"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	second := interruptAfterExecOutput(t, resume(first), output == "json", stdoutTwo, stderrTwo)
	checkHint(second, secondStdoutOffset, 10)
	if err := os.WriteFile(filepath.Join(workspace, "stage3"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	final := resume(second)
	var stderr bytes.Buffer
	final.Stderr = &stderr
	stdout, err := final.Output()
	if err != nil {
		t.Fatalf("complete resumed attach: %v, stderr %q", err, stderr.String())
	}
	if output == "json" {
		if !strings.Contains(string(stdout), `"data":"€done\n"`) || !strings.Contains(string(stdout), `"data":"last\n"`) ||
			strings.Contains(string(stdout), "two") || strings.Contains(string(stdout), "err2") || stderr.Len() != 0 {
			t.Fatalf("resumed JSON stdout = %q, stderr = %q", stdout, stderr.String())
		}
	} else if string(stdout) != "\xacdone\n" || stderr.String() != "last\n" {
		t.Fatalf("resumed text stdout = %q, stderr = %q", stdout, stderr.String())
	}
	if calls := srv.Calls(sandrunv1connect.DevSessionServiceAttachDevSessionExecProcedure); calls != 2 || fallbackCalls.Load() != 0 {
		t.Fatalf("API calls: attach = %d, fallback = %d, want 2 and 0", calls, fallbackCalls.Load())
	}
}

// acknowledgeSettle is the time that SandRun gets to acknowledge output that
// the test already reads, before the test sends SIGINT.
const acknowledgeSettle = 300 * time.Millisecond

func interruptAfterExecOutput(t *testing.T, cmd *exec.Cmd, jsonMode bool, stdoutText, stderrText string) string {
	t.Helper()
	stdout := newExecOutput(stdoutText)
	stderr := newExecOutput(stderrText)
	if jsonMode {
		stdout = newExecOutput(stdoutText, stderrText)
		stderr = newExecOutput()
	}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	ended := startSandRun(t, cmd)
	wait := func(ready <-chan struct{}) {
		t.Helper()
		select {
		case <-ready:
		case <-ended:
			t.Fatalf("SandRun exited before output: stdout %q, stderr %q", stdout.buf.String(), stderr.buf.String())
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for exec output")
		}
	}
	wait(stdout.ready)
	if !jsonMode {
		wait(stderr.ready)
	}
	// The output is visible on the pipe before SandRun acknowledges it. The
	// write runs in the cancelable writer's goroutine, and the resume offset
	// advances only after that goroutine reports the finished write. A SIGINT
	// in this gap leaves the write unacknowledged, and the resume command
	// reports an offset before the visible bytes. The acknowledgement has no
	// observable signal outside the process, so give the child a settle time
	// that is far longer than the goroutine hand-off, even on a loaded runner.
	time.Sleep(acknowledgeSettle)
	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
		if code := cmd.ProcessState.ExitCode(); code != 130 {
			t.Fatalf("SandRun exited with %d, want 130. Stderr: %s", code, stderr.buf.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("SandRun did not exit after SIGINT")
	}
	const detached = "interrupted. Detached from the output stream after the command started. Continue with: "
	_, hint, ok := strings.Cut(stderr.buf.String(), detached)
	if !ok {
		t.Fatalf("missing detachment diagnostic or resume command on stderr: %s", stderr.buf.String())
	}
	return strings.TrimSuffix(hint, "\n")
}

type execOutput struct {
	buf   bytes.Buffer
	want  []string
	ready chan struct{}
}

func newExecOutput(text ...string) *execOutput {
	return &execOutput{want: text, ready: make(chan struct{})}
}

func (o *execOutput) Write(p []byte) (int, error) {
	n, err := o.buf.Write(p)
	for _, text := range o.want {
		if !strings.Contains(o.buf.String(), text) {
			return n, err
		}
	}
	if len(o.want) != 0 {
		close(o.ready)
		o.want = nil
	}
	return n, err
}
