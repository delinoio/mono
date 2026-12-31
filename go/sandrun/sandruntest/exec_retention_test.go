// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// ageExec moves the completion time of an exec into the past, so that a test
// does not wait for the retention period.
func ageExec(t *testing.T, s *Server, execID string, age time.Duration) {
	t.Helper()
	s.guest.mu.Lock()
	p := s.guest.execs[execID]
	s.guest.mu.Unlock()
	if p == nil {
		t.Fatalf("the fake holds no exec %s", execID)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.final == nil {
		t.Fatalf("exec %s did not end", execID)
	}
	p.end = p.end.Add(-age)
}

func TestExecResultRetention(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the fake guest runs POSIX sh commands")
	}
	workspace := t.TempDir()
	s := New()
	t.Cleanup(s.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	client, ds := createExecTestSession(t, ctx, s, workspace)
	request := &sandrunv1.ExecDevSessionRequest{
		OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: streamTestExecID,
		Command: []string{"sh", "-c", "printf x >>runs; printf abc; printf xyz >&2; exit 3"},
	}
	exec, err := client.ExecDevSession(ctx, listTestRequest(request))
	receiveExecEvents(t, exec, err)

	attach := func() (*connect.ServerStreamForClient[sandrunv1.AttachDevSessionExecResponse], error) {
		return client.AttachDevSessionExec(ctx, listTestRequest(&sandrunv1.AttachDevSessionExecRequest{
			OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: streamTestExecID,
			StdoutOffset: 1, StderrOffset: 2,
		}))
	}

	ageExec(t, s, streamTestExecID, execRetention-time.Minute)
	replay, err := attach()
	events := receiveExecEvents(t, replay, err)
	requireStarted(t, events, 4)
	stdout, stderr := events[1].GetStdout(), events[2].GetStderr()
	if stdout.GetOffset() != 1 || string(stdout.GetData()) != "bc" ||
		stderr.GetOffset() != 2 || string(stderr.GetData()) != "z" || events[3].GetExited().GetExitCode() != 3 {
		t.Fatalf("attach within the retention = %v, want stdout bc at 1, stderr z at 2 and exit code 3", events)
	}

	ageExec(t, s, streamTestExecID, time.Minute)
	// The second call checks that the expired ID stays expired.
	for range 2 {
		expired, err := attach()
		requireExecStreamError(t, expired, err, connect.CodeNotFound, "exec not found")
	}
	again, err := client.ExecDevSession(ctx, listTestRequest(request))
	requireExecStreamError(t, again, err, connect.CodeNotFound, "the exec result is no longer kept; its outcome is unknown")
	runs, err := os.ReadFile(filepath.Join(workspace, "runs"))
	if err != nil {
		t.Fatal(err)
	}
	if string(runs) != "x" || len(s.ExecRequests()) != 1 {
		t.Fatalf("runs = %q with %d requests, want the command to run once", runs, len(s.ExecRequests()))
	}
}

// A retried ExecDevSession must not start the command again when it is the
// first call after the result expired.
func TestExecResultRetentionExpiredRetry(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the fake guest runs POSIX sh commands")
	}
	s := New()
	t.Cleanup(s.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	client, ds := createExecTestSession(t, ctx, s, t.TempDir())
	request := &sandrunv1.ExecDevSessionRequest{
		OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: streamTestExecID,
		Command: []string{"sh", "-c", "exit 0"},
	}
	exec, err := client.ExecDevSession(ctx, listTestRequest(request))
	receiveExecEvents(t, exec, err)

	ageExec(t, s, streamTestExecID, execRetention)
	again, err := client.ExecDevSession(ctx, listTestRequest(request))
	requireExecStreamError(t, again, err, connect.CodeNotFound, "the exec result is no longer kept; its outcome is unknown")
}

// The retention starts when the command ends, so a running exec never expires.
func TestExecResultRetentionKeepsRunningExec(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the fake guest runs POSIX sh commands")
	}
	workspace := t.TempDir()
	s := New()
	t.Cleanup(s.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	client, ds := createExecTestSession(t, ctx, s, workspace)
	exec, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
		OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: streamTestExecID,
		Command: []string{"sh", "-c", "while [ ! -e go ]; do sleep 0.01; done; printf late"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer exec.Close()
	if !exec.Receive() {
		t.Fatalf("no started event: %v", exec.Err())
	}
	attach, err := client.AttachDevSessionExec(ctx, listTestRequest(&sandrunv1.AttachDevSessionExecRequest{
		OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: streamTestExecID,
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer attach.Close()
	if !attach.Receive() {
		t.Fatalf("no started event on attach: %v", attach.Err())
	}
	if err := os.WriteFile(filepath.Join(workspace, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var events []*sandrunv1.DevSessionExecEvent
	for attach.Receive() {
		events = append(events, attach.Msg().GetEvent())
	}
	if err := attach.Err(); err != nil {
		t.Fatalf("attach stream failed: %v", err)
	}
	if len(events) != 2 || string(events[0].GetStdout().GetData()) != "late" || !hasExplicitZeroExitCode(events[1]) {
		t.Fatalf("attach to a running exec = %v, want stdout late and exit code 0", events)
	}
}
