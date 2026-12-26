// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestRelayProtocolAbortKeepsGrantOfRunningExec checks that a second request
// frame on a stream ends the stream but does not complete the grant: the exec
// still runs, so the grant is released only after the exec ends.
func TestRelayProtocolAbortKeepsGrantOfRunningExec(t *testing.T) {
	t.Parallel()
	gate := filepath.Join(t.TempDir(), "release")
	e := newRelayEnv(t, Timing{}, RelayLimits{})
	req := e.execReq("/bin/sh", "-c", `until [ -f "$1" ]; do sleep 0.05; done; echo done`, "sh", gate)
	g := e.execGrant(req)
	rc := e.conn()
	e.openOK(rc, 1, g.GetGrantId())
	rc.send(datapath.MustNewFrame(1, e.sandbox, req))
	if f := rc.nextOn(1); f.GetKind() != ownsandv1.DataFrameKind_DATA_FRAME_KIND_REQUEST_ACCEPTED {
		t.Fatalf("expected the accepted notice, got %v", f)
	}
	if f := rc.nextOn(1); f.GetExecEvent().GetStarted() == nil {
		t.Fatalf("expected the exec start, got %v", f)
	}
	rc.send(datapath.MustNewFrame(1, e.sandbox, req))
	if f := rc.nextOn(1); f.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT {
		t.Fatalf("second request: got %v, want invalid_argument", f)
	}
	// The abort ended the stream under relay.mu before the error frame left,
	// so this sweep sees the state that the abort left.
	e.dp.relay.sweep(time.Now())
	if e.ch.released(g.GetGrantId()) {
		t.Fatal("the grant was released while the exec still ran")
	}
	if e.d.ExecEnded(req.GetExecId()) {
		t.Fatal("the exec ended before the gate opened")
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "grant release after the exec ended", func() bool { return e.ch.released(g.GetGrantId()) })
	if !e.d.ExecEnded(req.GetExecId()) {
		t.Fatal("the grant was released before the exec ended")
	}
}

// TestRelayWindowOverflowAbortDoesNotReleaseGrant checks that a first request
// frame over the receive window does not complete the grant of an operation
// that never started. The idle release still applies.
func TestRelayWindowOverflowAbortDoesNotReleaseGrant(t *testing.T) {
	t.Parallel()
	e := newRelayEnv(t, Timing{}, RelayLimits{})
	req := e.execReq("/bin/echo", "hi")
	g := e.execGrant(req)
	rc := e.conn()
	e.openOK(rc, 1, g.GetGrantId())
	// A frame never exceeds the smallest window, so take all of the stream's
	// receive credit first.
	r := e.dp.relay
	r.mu.Lock()
	err := r.conn.streams[1].recv.Receive(r.limits.StreamReceiveWindow)
	r.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	rc.send(datapath.MustNewFrame(1, e.sandbox, req))
	if f := rc.nextOn(1); f.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED {
		t.Fatalf("request over the window: got %v, want resource_exhausted", f)
	}
	r.sweep(time.Now())
	if e.ch.released(g.GetGrantId()) {
		t.Fatal("the abort released the grant")
	}
	r.sweep(time.Now().Add(e.dp.timing.GrantIdle + time.Second))
	if !e.ch.released(g.GetGrantId()) {
		t.Fatal("the grant was not released at its idle time")
	}
}
