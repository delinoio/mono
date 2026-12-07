// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// bodyDelayTransport delays the request body of the relay calls that carry
// the grant header, like a caller on a slow link: the headers go out at once
// and the first byte of the body follows after delay. A call that ends first
// unblocks the delayed read.
type bodyDelayTransport struct {
	base  http.RoundTripper
	delay time.Duration
	token string
	grant string
}

func (b bodyDelayTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	r.Header.Set(api.RelayGrantHeader, b.grant)
	if r.Body != nil {
		r.Body = &delayedBody{ReadCloser: r.Body, delay: b.delay, done: make(chan struct{})}
	}
	return b.base.RoundTrip(r)
}

type delayedBody struct {
	io.ReadCloser
	delay time.Duration
	once  sync.Once
	close sync.Once
	done  chan struct{}
}

func (d *delayedBody) Read(p []byte) (int, error) {
	var closed bool
	d.once.Do(func() {
		select {
		case <-time.After(d.delay):
		case <-d.done:
			closed = true
		}
	})
	if closed {
		return 0, io.ErrClosedPipe
	}
	return d.ReadCloser.Read(p)
}

func (d *delayedBody) Close() error {
	d.close.Do(func() { close(d.done) })
	return d.ReadCloser.Close()
}

// relayCase is one relay method with a way to authorize and call it.
type relayCase struct {
	name string
	// prepare authorizes the operation and returns the grant ID and a function
	// that runs the RPC through a client whose request body arrives after
	// delay. The invoke function returns the RPC result: the error of the
	// call, or of the response stream. Grant setup happens in prepare only, so
	// a fixture that measures the RPC starts its stopwatch after prepare.
	prepare func(t *testing.T, env *testenv.Env, org *testenv.Org, sandboxID string, delay time.Duration) (grantID string, invoke func(ctx context.Context) error)
}

// call authorizes the operation and runs the RPC untimed, for fixtures that do
// not measure the call.
func (rc relayCase) call(t *testing.T, env *testenv.Env, org *testenv.Org, sandboxID string, delay time.Duration) (string, error) {
	t.Helper()
	grant, invoke := rc.prepare(t, env, org, sandboxID, delay)
	return grant, invoke(context.Background())
}

func delayedRelay(env *testenv.Env, org *testenv.Org, grant string, delay time.Duration) ownsandv1connect.RelayServiceClient {
	httpClient := &http.Client{Transport: bodyDelayTransport{base: env.Server.Client().Transport, delay: delay, token: testenv.UserToken(org.Owner), grant: grant}}
	return ownsandv1connect.NewRelayServiceClient(httpClient, env.Server.URL)
}

func drain[T any](t *testing.T, stream *connect.ServerStreamForClient[T], err error) error {
	t.Helper()
	if err != nil {
		return err
	}
	for stream.Receive() {
	}
	return stream.Err()
}

func relayCases() []relayCase {
	return []relayCase{
		{"Exec", func(t *testing.T, env *testenv.Env, org *testenv.Org, sandboxID string, delay time.Duration) (string, func(context.Context) error) {
			req := newExec(org.ID, sandboxID)
			grant, err := authorizeExec(t, org.OwnerClient, req)
			if err != nil {
				t.Fatal(err)
			}
			return grant.GetGrantId(), func(ctx context.Context) error {
				stream, err := delayedRelay(env, org, grant.GetGrantId(), delay).Exec(ctx, connect.NewRequest(req))
				return drain(t, stream, err)
			}
		}},
		{"AttachExec", func(t *testing.T, env *testenv.Env, org *testenv.Org, sandboxID string, delay time.Duration) (string, func(context.Context) error) {
			req := newExec(org.ID, sandboxID)
			grant, err := authorizeExec(t, org.OwnerClient, req)
			if err != nil {
				t.Fatal(err)
			}
			return grant.GetGrantId(), func(ctx context.Context) error {
				stream, err := delayedRelay(env, org, grant.GetGrantId(), delay).AttachExec(ctx,
					connect.NewRequest(&ownsandv1.AttachExecRequest{OrganizationId: org.ID, SandboxId: sandboxID, ExecId: req.GetExecId()}))
				return drain(t, stream, err)
			}
		}},
		{"ReadFile", func(t *testing.T, env *testenv.Env, org *testenv.Org, sandboxID string, delay time.Duration) (string, func(context.Context) error) {
			readID, _ := uuidv7.NewString()
			salt, _ := relaybinding.NewSalt()
			read := &ownsandv1.ReadFileRequest{OrganizationId: org.ID, SandboxId: sandboxID, ReadId: readID, Path: "/etc/hostname", BindingSalt: salt}
			grant := authorize(t, org.OwnerClient, org.ID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_READ_FILE, readID, relaybinding.ReadFileDigest(read))
			return grant, func(ctx context.Context) error {
				stream, err := delayedRelay(env, org, grant, delay).ReadFile(ctx, connect.NewRequest(read))
				return drain(t, stream, err)
			}
		}},
		{"WriteFile", func(t *testing.T, env *testenv.Env, org *testenv.Org, sandboxID string, delay time.Duration) (string, func(context.Context) error) {
			writeID, _ := uuidv7.NewString()
			salt, _ := relaybinding.NewSalt()
			write := &ownsandv1.WriteFileRequest{OrganizationId: org.ID, SandboxId: sandboxID, WriteId: writeID, Path: "/tmp/x", BindingSalt: salt, Data: []byte("chunk")}
			grant := authorize(t, org.OwnerClient, org.ID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, writeID, relaybinding.WriteFileDigest(write))
			return grant, func(ctx context.Context) error {
				_, err := delayedRelay(env, org, grant, delay).WriteFile(ctx, connect.NewRequest(write))
				return err
			}
		}},
	}
}

// serveRelay answers every request like an agent that completes it at once.
func serveRelay(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
	switch {
	case f.GetExecRequest() != nil:
		serveExec(s, f)
	case f.GetExecAttachRequest() != nil:
		s.Send(&ownsandv1.RequestAccepted{})
		s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}}}})
	case f.GetFileReadRequest() != nil:
		s.Send(&ownsandv1.RequestAccepted{})
		s.Send(&ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_End{End: &ownsandv1.FileReadEnd{SizeBytes: 0}}})
	case f.GetFileWriteChunk() != nil:
		w := f.GetFileWriteChunk()
		s.Send(&ownsandv1.WriteFileResponse{WriteId: w.GetWriteId(), Offset: w.GetOffset(), Length: int64(len(w.GetData()))})
	}
}

// streamOf returns the stream_id that the control plane allocated for grant.
// A missing stream open fails t, so pass the handle of the calling subtest.
func streamOf(t testing.TB, r *testenv.FakeRelay, grant string) uint64 {
	t.Helper()
	return r.WaitFrameT(t, "stream open of the grant", func(f *ownsandv1.DataFrame) bool {
		return f.GetRelayStreamOpen().GetGrantId() == grant
	}).GetStreamId()
}

// TestRelayBodyDeadline checks that the request deadline counts from the
// stream allocation at the request gate and covers the request body upload:
// a body that arrives after the deadline ends the call with deadline_exceeded,
// and the agent sees a stream open and a stream close but no request frame.
func TestRelayBodyDeadline(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, func(o *app.Options) {
		o.RelayTiming = &api.RelayTiming{Rotation: 3 * time.Second, Keepalive: 200 * time.Millisecond, Acceptance: time.Second,
			RequestDeadline: 600 * time.Millisecond, GrantAck: time.Second, Signaling: 2 * time.Second}
	})
	org, agent, sandboxID := runningSandbox(t, env)
	r := agent.ConnectRelay(serveRelay)
	r.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })
	stop := keepAlive(r)
	defer stop()

	for _, tc := range relayCases() {
		t.Run(tc.name+"/stalled upload", func(t *testing.T) {
			// Authorize first and start the stopwatch after the grant setup, so
			// that the measured time covers the upload call alone. The call and
			// the stream drain share one client-side backstop, so a server that
			// never ends the call fails this subtest instead of waiting for the
			// package timeout.
			grant, invoke := tc.prepare(t, env, org, sandboxID, 5*time.Second)
			took, err := runBackstopped(t.Context(), uploadBackstop, invoke)
			if errors.Is(err, errServerDidNotEndCall) {
				t.Fatalf("stalled upload: %v after %v", err, took)
			}
			if testenv.Code(err) != connect.CodeDeadlineExceeded {
				t.Fatalf("stalled upload: %v after %v, want deadline_exceeded", err, took)
			}
			if took > 3*time.Second {
				t.Fatalf("stalled upload ended after %v, want about the 600 ms request deadline", took)
			}
			id := streamOf(t, r, grant)
			r.WaitFrameT(t, "stream close", func(f *ownsandv1.DataFrame) bool { return f.GetStreamId() == id && f.GetRelayStreamClose() != nil })
			for _, f := range r.Frames() {
				if f.GetStreamId() == id && datapath.IsRequestKind(f.GetKind()) {
					t.Fatalf("the agent received a request frame %v of the stream %d", f.GetKind(), id)
				}
			}
			// One record must carry the grant and the code together: the
			// earlier cases of this test leave deadline_exceeded records of
			// their own grants in the same log.
			waitRelayRPC(t, env, grant, connect.CodeDeadlineExceeded)
		})
		t.Run(tc.name+"/slow upload within the budget", func(t *testing.T) {
			grant, invoke := tc.prepare(t, env, org, sandboxID, 200*time.Millisecond)
			took, err := runBackstopped(t.Context(), uploadBackstop, invoke)
			// A backstop expiry is an error too and reports errServerDidNotEndCall.
			if err != nil {
				t.Fatalf("slow upload: %v after %v", err, took)
			}
			id := streamOf(t, r, grant)
			if got := countRequestFrames(r, id); got != 1 {
				t.Fatalf("request frames of stream %d = %d, want 1", id, got)
			}
		})
	}
}

func TestRelayGateLogsStalledUpload(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, func(o *app.Options) {
		o.RelayTiming.RequestDeadline = 3 * time.Second
	})
	org, agent, sandboxID := runningSandbox(t, env)
	relay := agent.ConnectRelay(serveRelay)
	relay.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })
	stop := keepAlive(relay)
	defer stop()

	for _, tc := range []struct {
		name    string
		timeout time.Duration
		cancel  bool
		want    connect.Code
	}{
		{name: "caller deadline", timeout: time.Second, want: connect.CodeDeadlineExceeded},
		{name: "caller cancellation", cancel: true, want: connect.CodeCanceled},
		{name: "upload deadline", want: connect.CodeDeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Use a unary RPC so Connect reads the body before it enters
			// the interceptor and the gate must write the fallback log.
			const procedure = ownsandv1connect.RelayServiceWriteFileProcedure
			writeID, _ := uuidv7.NewString()
			salt, _ := relaybinding.NewSalt()
			write := &ownsandv1.WriteFileRequest{OrganizationId: org.ID, SandboxId: sandboxID, WriteId: writeID, Path: "/tmp/x", BindingSalt: salt, Data: []byte("chunk")}
			grant := authorize(t, org.OwnerClient, org.ID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, writeID, relaybinding.WriteFileDigest(write))
			before := countRPCCode(env, procedure, tc.want)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			body, upload := io.Pipe()
			defer upload.Close()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, env.Server.URL+procedure, body)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/proto")
			req.Header.Set("Connect-Protocol-Version", "1")
			client := &http.Client{Transport: timeoutTransport{
				base: env.Server.Client().Transport, token: testenv.UserToken(org.Owner), grant: grant, timeout: tc.timeout,
			}}
			done := make(chan struct{})
			go func() {
				defer close(done)
				if resp, err := client.Do(req); err == nil {
					_ = resp.Body.Close()
				}
			}()
			defer func() {
				cancel()
				_ = upload.Close()
				<-done
			}()

			// Hold the upload open until the relay closes its stream. For
			// the caller deadline case only the server sets an RPC timer.
			id := streamOf(t, relay, grant)
			if tc.cancel {
				cancel()
			}
			relay.WaitFrameT(t, "stream close", func(f *ownsandv1.DataFrame) bool {
				return f.GetStreamId() == id && f.GetRelayStreamClose() != nil
			})
			if n := countRequestFrames(relay, id); n != 0 {
				t.Fatalf("received %d request frames for the stalled upload, want 0", n)
			}
			waitRPCCode(t, env, procedure, tc.want, before, time.Now().Add(5*time.Second))
			waitRelayRPC(t, env, grant, tc.want)
			t.Logf("relay stream opened and closed without a request frame; both log records report %s", tc.want)
		})
	}
}

// relayRPCRecord is the part of a relay_rpc log record that the tests match.
type relayRPCRecord struct {
	Msg       string `json:"msg"`
	GrantID   string `json:"grant_id"`
	Code      string `json:"code"`
	Procedure string `json:"procedure"`
}

// relayRPCRecords parses every relay_rpc record of the server log, one record
// per log line.
func relayRPCRecords(env *testenv.Env) []relayRPCRecord {
	var out []relayRPCRecord
	for _, line := range strings.Split(env.Logs.String(), "\n") {
		var rec relayRPCRecord
		if json.Unmarshal([]byte(line), &rec) != nil || rec.Msg != "relay_rpc" {
			continue
		}
		out = append(out, rec)
	}
	return out
}

// relayRPCLines returns the relay_rpc log lines of the grant, for a failure
// message.
func relayRPCLines(env *testenv.Env, grant string) []string {
	var out []string
	for _, line := range strings.Split(env.Logs.String(), "\n") {
		var rec relayRPCRecord
		if json.Unmarshal([]byte(line), &rec) == nil && rec.Msg == "relay_rpc" && rec.GrantID == grant {
			out = append(out, line)
		}
	}
	return out
}

// waitRelayRPC waits, within 10 s, for one relay_rpc log record that carries
// both grant_id grant and the code. It fails with the relay_rpc records of the
// grant when no such record appears.
func waitRelayRPC(t *testing.T, env *testenv.Env, grant string, code connect.Code) {
	t.Helper()
	waitRelayRPCWithin(t, env, grant, code, 10*time.Second)
}

// waitRelayRPCWithin is waitRelayRPC with an explicit wait bound.
func waitRelayRPCWithin(t *testing.T, env *testenv.Env, grant string, code connect.Code, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		for _, rec := range relayRPCRecords(env) {
			if rec.GrantID == grant && rec.Code == code.String() {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %v waiting for one relay_rpc log record with grant_id %s and code %s; relay_rpc records of the grant:\n%s",
				within, grant, code, strings.Join(relayRPCLines(env, grant), "\n"))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func countRequestFrames(r *testenv.FakeRelay, id uint64) int {
	n := 0
	for _, f := range r.Frames() {
		if f.GetStreamId() == id && datapath.IsRequestKind(f.GetKind()) {
			n++
		}
	}
	return n
}

// uploadBackstop is the client-side limit of a timed upload call. It sits well
// above the one-second server deadline that the fixtures expect, so only a
// server that fails to end the call reaches it.
const uploadBackstop = 5 * time.Second

// errServerDidNotEndCall reports that the fixture's own backstop ended a call
// that the server deadline should have ended.
var errServerDidNotEndCall = errors.New("the server did not end the call before the client-side backstop")

// runBackstopped runs invoke under a client-side backstop derived from parent
// and times only the invoke call. A backstop expiry is reported as
// errServerDidNotEndCall, so it differs from a deadline_exceeded answer of the
// server.
func runBackstopped(parent context.Context, backstop time.Duration, invoke func(context.Context) error) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(parent, backstop)
	defer cancel()
	start := time.Now()
	err := invoke(ctx)
	took := time.Since(start)
	if ctx.Err() != nil && parent.Err() == nil {
		return took, fmt.Errorf("%w (%v): %v", errServerDidNotEndCall, backstop, err)
	}
	return took, err
}

// timedUpload authorizes the write case, waits grantSetupDelay to model a slow
// grant setup, and then measures the call alone. It returns the grant ID, the
// duration of the call, and its error.
func timedUpload(t *testing.T, write relayCase, env *testenv.Env, org *testenv.Org, sandboxID string, grantSetupDelay time.Duration) (string, time.Duration, error) {
	t.Helper()
	grant, invoke := write.prepare(t, env, org, sandboxID, 600*time.Millisecond)
	time.Sleep(grantSetupDelay)
	took, err := runBackstopped(t.Context(), uploadBackstop, invoke)
	return grant, took, err
}

// TestRelayBackstopReportsLocalFailure checks that a call that never ends is
// reported by the fixture's backstop, and not as a server answer.
func TestRelayBackstopReportsLocalFailure(t *testing.T) {
	t.Parallel()
	const backstop = 200 * time.Millisecond
	took, err := runBackstopped(t.Context(), backstop, func(ctx context.Context) error {
		<-ctx.Done() // A double that never ends the call by itself.
		return connect.NewError(connect.CodeDeadlineExceeded, ctx.Err())
	})
	if !errors.Is(err, errServerDidNotEndCall) {
		t.Fatalf("a call that never ends: %v, want the local backstop failure", err)
	}
	if took < backstop/2 || took > 2*time.Second {
		t.Fatalf("the backstop ended the call after %v, want about %v", took, backstop)
	}
	// A server answer before the backstop stays the call's own error.
	want := connect.NewError(connect.CodeDeadlineExceeded, errors.New("server deadline"))
	if _, err := runBackstopped(t.Context(), time.Minute, func(context.Context) error { return want }); !errors.Is(err, want) || errors.Is(err, errServerDidNotEndCall) {
		t.Fatalf("a server answer: %v, want the unchanged error", err)
	}
}

// TestRelayBudgetCoversUpload checks that WriteFile counts the upload against
// the same budget as the agent's result: a call whose upload takes part of the
// budget and whose agent never answers ends at the original absolute
// deadline, not one full deadline after the upload.
func TestRelayBudgetCoversUpload(t *testing.T) {
	t.Parallel()
	checkBudgetCoversUpload(t, 0)
}

// TestRelayBudgetCoversUploadSlowGrantSetup runs the same check with a grant
// setup that takes longer than the whole budget. The stopwatch starts after
// the grant is ready, so the measured interval must not change.
func TestRelayBudgetCoversUploadSlowGrantSetup(t *testing.T) {
	t.Parallel()
	checkBudgetCoversUpload(t, 1500*time.Millisecond)
}

func checkBudgetCoversUpload(t *testing.T, grantSetupDelay time.Duration) {
	t.Helper()
	env := testenv.New(t, func(o *app.Options) {
		o.RelayTiming = &api.RelayTiming{Rotation: 3 * time.Second, Keepalive: 200 * time.Millisecond, Acceptance: time.Second,
			RequestDeadline: time.Second, GrantAck: time.Second, Signaling: 2 * time.Second}
	})
	org, agent, sandboxID := runningSandbox(t, env)
	r := agent.ConnectRelay(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {}) // never answers
	r.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })
	stop := keepAlive(r)
	defer stop()

	write := relayCases()[3]
	grant, took, err := timedUpload(t, write, env, org, sandboxID, grantSetupDelay)
	if errors.Is(err, errServerDidNotEndCall) {
		t.Fatalf("write: %v after %v", err, took)
	}
	if testenv.Code(err) != connect.CodeDeadlineExceeded {
		t.Fatalf("write: %v after %v, want deadline_exceeded", err, took)
	}
	// The upload took 600 ms of the 1 s budget. A deadline that restarted
	// after the upload would end the call after about 1.6 s.
	if took < 900*time.Millisecond || took > 1400*time.Millisecond {
		t.Fatalf("write ended after %v, want about the 1 s budget counted from the stream allocation", took)
	}
	id := streamOf(t, r, grant)
	r.WaitFrame("stream close", func(f *ownsandv1.DataFrame) bool { return f.GetStreamId() == id && f.GetRelayStreamClose() != nil })

	// The call must have failed because the agent never answered, not because
	// the relay gave up before it forwarded the upload: the agent has to have
	// received the write chunk, and before the deadline closed the stream.
	chunkAt, closeAt := -1, -1
	for i, f := range r.Frames() {
		if f.GetStreamId() != id {
			continue
		}
		if f.GetFileWriteChunk() != nil && chunkAt < 0 {
			chunkAt = i
			chunk := f.GetFileWriteChunk()
			if chunk.GetWriteId() == "" || chunk.GetOffset() != 0 || string(chunk.GetData()) != "chunk" {
				t.Fatalf("the forwarded write chunk is %v, want the uploaded data %q at offset 0", chunk, "chunk")
			}
		}
		if f.GetRelayStreamClose() != nil && closeAt < 0 {
			closeAt = i
		}
	}
	if chunkAt < 0 {
		t.Fatalf("the agent never received the file write chunk of stream %d", id)
	}
	if closeAt < 0 || chunkAt > closeAt {
		t.Fatalf("the file write chunk (frame %d) did not arrive before the stream close (frame %d)", chunkAt, closeAt)
	}
	if n := countRequestFrames(r, id); n != 1 {
		t.Fatalf("the agent received %d request frames for stream %d, want exactly the write chunk", n, id)
	}
}

// TestRelayGateRejectsBeforeBody checks that a caller with an invalid grant is
// rejected, and the rejection logged, before the request body arrives, and
// that no stream is allocated for it.
func TestRelayGateRejectsBeforeBody(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org, agent, sandboxID := runningSandbox(t, env)
	r := agent.ConnectRelay(serveRelay)
	r.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })
	deviceID := agent.Device.ID
	channel := env.App.Service.Hub.Get(deviceID)
	if channel == nil {
		t.Fatal("agent channel is missing")
	}
	conn := env.App.Plane.Relays.Get(deviceID, channel.Generation)
	if conn == nil {
		t.Fatal("agent relay connection is missing")
	}
	r.PauseReads()
	// This call is the only one that could allocate a stream on this
	// connection. The last ID also counts allocations that close early.
	lastID := conn.LastAllocatedStreamID()

	req := newExec(org.ID, sandboxID)
	const grantID = "01900000-0000-7000-8000-000000000000"
	start := time.Now()
	// The body would arrive after 30 s; the gate rejects the unknown grant
	// from the headers alone.
	stream, err := delayedRelay(env, org, grantID, 30*time.Second).Exec(context.Background(), connect.NewRequest(req))
	err = drain(t, stream, err)
	if testenv.Code(err) != connect.CodeUnavailable || errDetail(err).GetSessionEndReason() != ownsandv1.SessionEndReason_SESSION_END_REASON_GRANT_INVALID {
		t.Fatalf("unknown grant: %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("the rejection waited %v for the request body", took)
	}
	if got := conn.LastAllocatedStreamID(); got != lastID {
		t.Fatalf("rejected grant %s allocated a relay stream: last stream ID changed from %d to %d", grantID, lastID, got)
	}
	if !strings.Contains(env.Logs.String(), `"msg":"rpc"`) || !strings.Contains(env.Logs.String(), ownsandv1connect.RelayServiceExecProcedure) {
		t.Fatal("missing RPC log record of the rejected call")
	}
}

// TestRelayGateGrantMismatch checks that a request whose body does not match
// the grant is rejected after decoding and that its stream, opened by the gate,
// is closed.
func TestRelayGateGrantMismatch(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org, agent, sandboxID := runningSandbox(t, env)
	r := agent.ConnectRelay(serveRelay)
	r.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })

	req := newExec(org.ID, sandboxID)
	grant, err := authorizeExec(t, org.OwnerClient, req)
	if err != nil {
		t.Fatal(err)
	}
	other := newExec(org.ID, sandboxID) // another exec_id than the grant's
	stream, err := delayedRelay(env, org, grant.GetGrantId(), 0).Exec(context.Background(), connect.NewRequest(other))
	if err = drain(t, stream, err); testenv.Code(err) != connect.CodePermissionDenied {
		t.Fatalf("mismatch: %v", err)
	}
	id := streamOf(t, r, grant.GetGrantId())
	r.WaitFrame("stream close", func(f *ownsandv1.DataFrame) bool { return f.GetStreamId() == id && f.GetRelayStreamClose() != nil })
	if n := countRequestFrames(r, id); n != 0 {
		t.Fatalf("the agent received %d request frames of a mismatching call", n)
	}
}
