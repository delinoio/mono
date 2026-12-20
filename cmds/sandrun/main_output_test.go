// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/internal/credstore"
	"github.com/delinoio/mono/cmds/sandrun/internal/cli"
	"github.com/delinoio/mono/go/sandrun"
	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestClosedOutputPipeForHelpAndVersion(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"help", []string{"help"}, "Usage: sandrun"},
		{"global help flag", []string{"--help"}, "Usage: sandrun"},
		{"command help flag", []string{"session", "exec", "-h"}, "Usage: sandrun session exec"},
		{"version", []string{"version"}, cli.Version + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := sandRunCommand(t, "", tc.args...)
			out, err := cmd.Output()
			if err != nil || !strings.HasPrefix(string(out), tc.want) {
				t.Fatalf("writable stdout = %q, error = %v, want %q and exit 0", out, err, tc.want)
			}
			checkClosedOutputPipe(t, sandRunCommand(t, "", tc.args...), false, "")
		})
	}

	t.Run("no arguments", func(t *testing.T) {
		var stderr bytes.Buffer
		cmd := sandRunCommand(t, "")
		cmd.Stderr = &stderr
		checkNormalExit(t, cmd, cli.ExitUsage)
		if !strings.Contains(stderr.String(), "Usage: sandrun") {
			t.Fatalf("stderr = %q, want usage", stderr.String())
		}
	})
}

func TestClosedOutputPipeForGitHubInstallURL(t *testing.T) {
	srv := sandruntest.New()
	t.Cleanup(srv.Close)
	org := srv.AddOrganization("fixture-org").GetOrganizationId()
	cfg := t.TempDir()
	store := credstore.Store{Dir: cfg, Program: "sandrun"}
	creds := &credstore.Credentials{
		LogtoEndpoint: "https://logto.example.com", AppID: "app", Resource: cli.DefaultLogtoResource,
		RefreshToken: "refresh", AccessToken: srv.AccessToken, AccessTokenExpiry: time.Now().Add(time.Hour),
	}
	if err := store.Save(creds); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			cmd := sandRunCommand(t, srv.URL, "--org", org, "--output", format, "github", "install-url")
			cmd.Env = append(cmd.Env,
				cli.EnvAPIKey+"=",
				cli.EnvConfigDir+"="+cfg,
				cli.EnvLogtoEndpoint+"="+creds.LogtoEndpoint,
				cli.EnvLogtoAppID+"="+creds.AppID,
				cli.EnvLogtoResource+"="+creds.Resource,
			)
			checkClosedOutputPipe(t, cmd, false, "")
		})
	}
}

func TestClosedOutputPipeForSession(t *testing.T) {
	srv := sandruntest.New()
	t.Cleanup(srv.Close)
	org := srv.AddOrganization("fixture-org").GetOrganizationId()
	profile := srv.AddDevSessionProfile(org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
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
	runExec := func(t *testing.T, script string) string {
		t.Helper()
		reqs := len(srv.ExecRequests())
		cmd := sandRunCommand(t, srv.URL, "--org", org, "session", "exec", session, "--", "sh", "-c", script)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("prepare attach: %v, output %q", err, out)
		}
		requests := srv.ExecRequests()
		if len(requests) != reqs+1 {
			t.Fatalf("exec added %d requests, want 1", len(requests)-reqs)
		}
		return requests[reqs].GetExecId()
	}

	for _, tc := range []struct {
		name, format, script string
		closeStderr          bool
		// wantStdout is what the CLI must still write to the open standard
		// output before the closed standard error ends it. Requiring it proves
		// the command ran; an early RPC rejection also exits 1 with no output.
		wantStdout string
	}{
		{name: "stdout", format: "text", script: "printf out"},
		{name: "stderr", format: "text", script: closedStderrScript, closeStderr: true, wantStdout: closedStderrMarker},
		{name: "json", format: "json", script: "printf out; printf err >&2"},
	} {
		t.Run("exec/"+tc.name, func(t *testing.T) {
			cmd := sandRunCommand(t, srv.URL, "--org", org, "--output", tc.format, "session", "exec", session, "--", "sh", "-c", tc.script)
			checkClosedOutputPipe(t, cmd, tc.closeStderr, tc.wantStdout)
		})
		t.Run("attach/"+tc.name, func(t *testing.T) {
			execID := runExec(t, tc.script)
			cmd := sandRunCommand(t, srv.URL, "--org", org, "--output", tc.format, "session", "attach", session, execID)
			checkClosedOutputPipe(t, cmd, tc.closeStderr, tc.wantStdout)
		})
	}

	t.Run("attach/terminal JSON", func(t *testing.T) {
		silentExecID := runExec(t, ":")
		args := []string{"--org", org, "--output", "json", "session", "attach", session, silentExecID}
		out, err := sandRunCommand(t, srv.URL, args...).Output()
		if err != nil || bytes.Count(out, []byte("\n")) != 1 || !bytes.Contains(out, []byte(`"event":"exited"`)) {
			t.Fatalf("silent attach wrote %q, error = %v, want one terminal JSON event", out, err)
		}
		checkClosedOutputPipe(t, sandRunCommand(t, srv.URL, args...), false, "")
	})
}

// closedStderrMarker is written to standard output before the script writes to
// the closed standard error.
const closedStderrMarker = "marker"

// closedStderrScript writes the marker, waits so the fixture reads it from the
// separate standard output pipe before the standard error write, and then
// writes to the closed standard error. Without the wait, a live exec can see
// the standard error frame first and end before it writes the marker.
const closedStderrScript = "printf " + closedStderrMarker + "; sleep 0.3; printf err >&2"

func checkClosedOutputPipe(t *testing.T, cmd *exec.Cmd, closeStderr bool, wantStdout string) {
	t.Helper()
	if err := closedOutputPipeError(cmd, closeStderr, wantStdout); err != nil {
		t.Fatal(err)
	}
}

// closedOutputPipeError runs cmd with one closed output pipe and returns why
// its behavior differs from a clean exit 1 after the failed write. When
// closeStderr is set, the open standard output must hold exactly wantStdout.
func closedOutputPipeError(cmd *exec.Cmd, closeStderr bool, wantStdout string) error {
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer writer.Close()
	// Close the reader before starting the CLI so the first write fails.
	if err := reader.Close(); err != nil {
		return err
	}

	var captured bytes.Buffer
	if closeStderr {
		cmd.Stdout, cmd.Stderr = &captured, writer
	} else {
		cmd.Stdout, cmd.Stderr = writer, &captured
	}
	if err := runNormalExit(cmd, cli.ExitError); err != nil {
		return err
	}
	if closeStderr {
		if captured.String() != wantStdout {
			return fmt.Errorf("stdout = %q, want %q", captured.String(), wantStdout)
		}
	} else {
		want := fmt.Sprintf("error: write %s: %s\n", os.Stdout.Name(), syscall.EPIPE)
		if captured.String() != want {
			return fmt.Errorf("stderr = %q, want only %q", captured.String(), want)
		}
	}
	return nil
}

func checkNormalExit(t *testing.T, cmd *exec.Cmd, want int) {
	t.Helper()
	if err := runNormalExit(cmd, want); err != nil {
		t.Fatal(err)
	}
}

func runNormalExit(cmd *exec.Cmd, want int) error {
	var exit *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != want {
		return fmt.Errorf("%v exited with %v, want normal exit %d (stdout %v, stderr %v)",
			cmd.Args[1:], err, want, cmd.Stdout, cmd.Stderr)
	}
	return nil
}

// TestClosedOutputPipeRejectsEarlyFailure proves that the closed-stderr check
// fails when the RPC is rejected before any output, which also exits 1 with
// empty standard output.
func TestClosedOutputPipeRejectsEarlyFailure(t *testing.T) {
	srv := sandruntest.New()
	t.Cleanup(srv.Close)
	org := srv.AddOrganization("fixture-org").GetOrganizationId()
	profile := srv.AddDevSessionProfile(org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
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
	script := closedStderrScript

	t.Run("exec", func(t *testing.T) {
		srv.Fail(sandrunv1connect.DevSessionServiceExecDevSessionProcedure,
			connect.NewError(connect.CodePermissionDenied, errors.New("denied")))
		cmd := sandRunCommand(t, srv.URL, "--org", org, "session", "exec", session, "--", "sh", "-c", script)
		if err := closedOutputPipeError(cmd, true, closedStderrMarker); err == nil {
			t.Fatal("check passed although exec was rejected before any output")
		}
	})

	t.Run("attach", func(t *testing.T) {
		reqs := len(srv.ExecRequests())
		prepare := sandRunCommand(t, srv.URL, "--org", org, "session", "exec", session, "--", "sh", "-c", script)
		if out, err := prepare.CombinedOutput(); err != nil {
			t.Fatalf("prepare attach: %v, output %q", err, out)
		}
		requests := srv.ExecRequests()
		if len(requests) != reqs+1 {
			t.Fatalf("exec added %d requests, want 1", len(requests)-reqs)
		}
		srv.Fail(sandrunv1connect.DevSessionServiceAttachDevSessionExecProcedure,
			connect.NewError(connect.CodePermissionDenied, errors.New("denied")))
		cmd := sandRunCommand(t, srv.URL, "--org", org, "session", "attach", session, requests[reqs].GetExecId())
		if err := closedOutputPipeError(cmd, true, closedStderrMarker); err == nil {
			t.Fatal("check passed although attach was rejected before any output")
		}
	})
}

// lockedBuffer is a bytes.Buffer that is safe for the stderr copy goroutine of
// os/exec to write while a test goroutine snapshots it. The MCP test reads the
// captured stderr in its timeout diagnostic while the child may still run, so
// an unsynchronized bytes.Buffer would be a data race.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestLockedBufferSnapshotsWhileWriting proves that a snapshot taken while a
// writer is still active is race-free and holds only complete writes.
func TestLockedBufferSnapshotsWhileWriting(t *testing.T) {
	t.Parallel()
	var buf lockedBuffer
	const line = "stderr line\n"
	const writes = 200
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < writes; i++ {
			if _, err := buf.Write([]byte(line)); err != nil {
				t.Errorf("write: %v", err)
				return
			}
		}
	}()
	for finished := false; !finished; {
		select {
		case <-done:
			finished = true
		default:
		}
		if snapshot := buf.String(); len(snapshot)%len(line) != 0 {
			t.Fatalf("snapshot has %d bytes, want a whole number of %d-byte lines", len(snapshot), len(line))
		}
	}
	if got, want := buf.String(), strings.Repeat(line, writes); got != want {
		t.Fatalf("final snapshot has %d bytes, want %d", len(got), len(want))
	}
}

func TestClosedOutputPipeForMCP(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	cmd := sandRunCommand(t, srv.URL, "mcp", "--org", "fixture-org")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	// Keep standard input open so only the failed response write can end MCP.
	t.Cleanup(func() { _ = stdin.Close() })
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	var stderr lockedBuffer
	cmd.Stdout, cmd.Stderr = writer, &stderr
	ended := startSandRun(t, cmd)
	if _, err := fmt.Fprintln(stdin, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatalf("SandRun did not exit after its output reader closed (stderr %q)", stderr.String())
	}
	// A SIGPIPE death reports a signal and no exit status.
	if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); !ok || !status.Exited() {
		t.Fatalf("SandRun ended with %v, want a normal exit status (stderr %q)", cmd.ProcessState, stderr.String())
	}
}
