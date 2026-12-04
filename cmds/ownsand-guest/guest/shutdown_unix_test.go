// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package guest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// gateWaitLimit bounds how long the gated command waits for its release file.
// A release that failed must not leave the child running until the test
// binary times out: the command gives up after this deadline on its own, which
// is shorter than the rig cleanup wait.
const gateWaitLimit = 20 * time.Second

// gateScript prints "ready", waits for the release file for at most
// gateWaitLimit and prints "done". The loop polls every 0.02 s.
var gateScript = fmt.Sprintf(`printf ready; i=0; while [ ! -e "$RELEASE" ] && [ "$i" -lt %d ]; do sleep 0.02; i=$((i+1)); done; printf done`, int(gateWaitLimit/(20*time.Millisecond)))

// gatedExec returns a request for a command that prints "ready", waits for
// the release file and prints "done", and a function that releases it.
func gatedExec(t *testing.T, rig *shutdownRig) (req *ownsandv1.ExecRequest, release func()) {
	t.Helper()
	// The rig joins execs before its state directory is removed.
	file := filepath.Join(rig.srv.cfg.StateDir, "release")
	return gatedExecAt(t, file, t.Errorf)
}

// gatedExecAt is gatedExec with an explicit release file and a function that
// reports a failed release.
func gatedExecAt(t *testing.T, file string, report func(format string, args ...any)) (req *ownsandv1.ExecRequest, release func()) {
	t.Helper()
	r := execReq(t, "/bin/sh", "-c", gateScript)
	r.Env = map[string]string{"RELEASE": file}
	release = func() {
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			report("release the gated exec: %v", err)
		}
	}
	// An exec that nobody released must not outlive the test.
	t.Cleanup(release)
	return r, release
}

func TestGatedExecReportsReleaseWriteError(t *testing.T) {
	t.Parallel()
	// The parent directory of the release file does not exist, so the write
	// fails and the child would never see the file.
	file := filepath.Join(t.TempDir(), "missing", "release")
	var reported []string
	_, release := gatedExecAt(t, file, func(format string, args ...any) {
		reported = append(reported, fmt.Sprintf(format, args...))
	})
	release()
	if len(reported) != 1 || !strings.Contains(reported[0], "no such file or directory") {
		t.Fatalf("reported %q, want one no such file or directory error", reported)
	}
}

func TestRunWaitsForOpenStreamAfterContextEnds(t *testing.T) {
	t.Parallel()
	rig := startShutdownRig(t)
	req, release := gatedExec(t, rig)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s := &stream{t: t, s: rig.client.Serve(ctx)}
	defer s.s.CloseRequest()
	s.send(1, req)
	if f := s.recv(); f.GetExecEvent().GetStarted() == nil {
		t.Fatalf("first frame %v", f)
	}

	rig.stop()
	rig.waitForShutdownWithOpenRequest(t, 500*time.Millisecond)

	release()
	evs := s.collectExec()
	if stdout, _ := outputs(evs); stdout != "readydone" {
		t.Fatalf("exec events %v", evs)
	}
	if err := requireExplicitSuccess(evs[len(evs)-1]); err != nil {
		t.Fatalf("exec events %v: %v", evs, err)
	}
	s.s.CloseRequest()
	select {
	case err := <-rig.result:
		if err != nil {
			t.Fatalf("Run returned %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after the stream ended")
	}
}

func TestRunClosesConnectionsAfterGrace(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the test replaces package-level variables (shutdownGrace)
	// that other tests read.
	setShutdownGrace(t, 600*time.Millisecond)
	rig := startShutdownRig(t)
	req, _ := gatedExec(t, rig) // Release at cleanup so the stream outlasts the grace.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s := &stream{t: t, s: rig.client.Serve(ctx)}
	defer s.s.CloseRequest()
	s.send(1, req)
	if f := s.recv(); f.GetExecEvent().GetStarted() == nil {
		t.Fatalf("first frame %v", f)
	}
	const ready = "ready"
	for stdout := ""; stdout != ready; {
		f := s.recv()
		chunk := f.GetExecEvent().GetStdout()
		if chunk == nil {
			t.Fatalf("expected stdout while waiting for %q, got %v", ready, f)
		}
		stdout += string(chunk.GetData())
		if !strings.HasPrefix(ready, stdout) {
			t.Fatalf("expected stdout %q, got %q", ready, stdout)
		}
	}

	start := time.Now()
	rig.stop()
	select {
	case err := <-rig.result:
		if err != nil {
			t.Fatalf("Run returned %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after the grace period")
	}
	if d := time.Since(start); d < 500*time.Millisecond {
		t.Fatalf("Run returned after %v, before the grace period ended", d)
	}

	// A pending HTTP/2 read can outlast the client context deadline.
	receiveErr := make(chan error, 1)
	go func() {
		_, err := s.s.Receive()
		receiveErr <- err
	}()
	select {
	case err := <-receiveErr:
		if ctxErr := ctx.Err(); ctxErr != nil {
			t.Fatalf("exec stream did not close before the client context ended: receive: %v, context: %v", err, ctxErr)
		}
		if err == nil || errors.Is(err, io.EOF) {
			t.Fatalf("expected an exec stream interruption after shutdown, got %v", err)
		}
		t.Logf("exec stream interrupted with the client context active: %v", err)
	case <-ctx.Done():
		t.Fatalf("exec stream did not close before the client context ended: %v", ctx.Err())
	}
}
