// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/relay"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// readFileProcedure is the procedure that the admission tests call and that
// the server's rpc log records carry.
const readFileProcedure = "/delino.ownsand.v1.RelayService/ReadFile"

// relayAdmissionDeadlineMessage is the message of the deadline_exceeded error
// that relay admission returns when the RPC deadline passes before the
// stream opens (admissionContextError). An earlier database query that
// misses the same deadline returns deadline_exceeded with the generic message
// "request deadline exceeded", so the code alone cannot show that the
// deadline ended the device connection wait.
const relayAdmissionDeadlineMessage = "the request deadline passed before the relay stream opened"

// requireRelayAdmissionDeadline requires the deadline_exceeded error of the
// relay admission wait, and rejects the same code from another phase.
func requireRelayAdmissionDeadline(t *testing.T, err error, took time.Duration) {
	t.Helper()
	if testenv.Code(err) != connect.CodeDeadlineExceeded {
		t.Fatalf("deadline during the connection wait: %v after %v, want deadline_exceeded", err, took)
	}
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Message() != relayAdmissionDeadlineMessage {
		t.Fatalf("deadline_exceeded did not come from the relay connection wait: %v after %v, want the message %q", err, took, relayAdmissionDeadlineMessage)
	}
}

// timeoutTransport authenticates a relay call with the grant header and sends
// the Connect timeout header, so the server enforces the deadline itself
// while the client keeps waiting for the server's answer. The Connect client
// would otherwise end the call locally at its own deadline and hide the code
// that the server returns.
type timeoutTransport struct {
	base    http.RoundTripper
	token   string
	grant   string
	timeout time.Duration
}

func (tt timeoutTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+tt.token)
	r.Header.Set(api.RelayGrantHeader, tt.grant)
	if tt.timeout > 0 {
		r.Header.Set("Connect-Timeout-Ms", strconv.FormatInt(tt.timeout.Milliseconds(), 10))
	}
	return tt.base.RoundTrip(r)
}

// admissionCall authorizes a ReadFile call, waits grantSetupDelay to model a
// slow grant setup, and runs the call with the server-side deadline timeout
// (none when zero). ctx is the client context, which has no deadline of its
// own. The returned duration covers the call alone: the stopwatch starts after
// the grant is ready.
func admissionCall(ctx context.Context, t *testing.T, env *testenv.Env, org *testenv.Org, sandboxID string, timeout, grantSetupDelay time.Duration) (time.Duration, error) {
	t.Helper()
	grant := authorizeReadFile(t, org, sandboxID)
	time.Sleep(grantSetupDelay)
	start := time.Now()
	err := callReadFile(ctx, t, env, org, grant, timeout)
	return time.Since(start), err
}

type readGrant struct {
	id  string
	req *ownsandv1.ReadFileRequest
}

func authorizeReadFile(t *testing.T, org *testenv.Org, sandboxID string) readGrant {
	t.Helper()
	readID, _ := uuidv7.NewString()
	salt, _ := relaybinding.NewSalt()
	read := &ownsandv1.ReadFileRequest{OrganizationId: org.ID, SandboxId: sandboxID, ReadId: readID, Path: "/etc/hostname", BindingSalt: salt}
	id := authorize(t, org.OwnerClient, org.ID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_READ_FILE, readID, relaybinding.ReadFileDigest(read))
	return readGrant{id: id, req: read}
}

func callReadFile(ctx context.Context, t *testing.T, env *testenv.Env, org *testenv.Org, g readGrant, timeout time.Duration) error {
	httpClient := &http.Client{Transport: timeoutTransport{base: env.Server.Client().Transport, token: testenv.UserToken(org.Owner), grant: g.id, timeout: timeout}}
	client := ownsandv1connect.NewRelayServiceClient(httpClient, env.Server.URL)
	stream, err := client.ReadFile(ctx, connect.NewRequest(g.req))
	return drain(t, stream, err)
}

// rpcCodes returns the codes of the server's rpc log records of procedure.
func rpcCodes(env *testenv.Env, procedure string) []string {
	var out []string
	for _, line := range strings.Split(env.Logs.String(), "\n") {
		var rec struct {
			Msg       string `json:"msg"`
			Procedure string `json:"procedure"`
			Code      string `json:"code"`
		}
		if json.Unmarshal([]byte(line), &rec) == nil && rec.Msg == "rpc" && rec.Procedure == procedure {
			out = append(out, rec.Code)
		}
	}
	return out
}

// countRPCCode counts the rpc log records of procedure with code.
func countRPCCode(env *testenv.Env, procedure string, code connect.Code) int {
	n := 0
	for _, c := range rpcCodes(env, procedure) {
		if c == code.String() {
			n++
		}
	}
	return n
}

// waitRPCCode requires a new rpc log record of procedure with code before
// deadline. The server logs a rejected call after attempting to reply.
func waitRPCCode(t *testing.T, env *testenv.Env, procedure string, code connect.Code, before int, deadline time.Time) {
	t.Helper()
	for time.Now().Before(deadline) {
		if countRPCCode(env, procedure, code) > before && time.Now().Before(deadline) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no new rpc log record of %s with code %s before the observation deadline; codes: %v", procedure, code, rpcCodes(env, procedure))
}

// TestRelayAdmissionDeviceConnectionWait checks the wait for the agent relay
// connection: a server-side deadline that passes during the wait ends the
// call with deadline_exceeded, a cancellation ends it with canceled, and the
// expiry of the connection wait itself, or a device without any relay
// connection, keeps unavailable.
func TestRelayAdmissionDeviceConnectionWait(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the cancellation case inspects process-wide goroutine
	// stacks to observe the one active ReadFile RPC.
	const connWait = 700 * time.Millisecond
	env := testenv.New(t, func(o *app.Options) {
		o.RelayTiming = &api.RelayTiming{Rotation: 3 * time.Second, Keepalive: 200 * time.Millisecond, Acceptance: time.Second,
			RequestDeadline: 5 * time.Second, GrantAck: time.Second, Signaling: 2 * time.Second, ConnWait: connWait}
	})
	org, _, sandboxID := runningSandbox(t, env)
	// The agent has no relay connection.

	t.Run("deadline", func(t *testing.T) {
		before := countRPCCode(env, readFileProcedure, connect.CodeDeadlineExceeded)
		took, err := admissionCall(context.Background(), t, env, org, sandboxID, 150*time.Millisecond, 0)
		requireRelayAdmissionDeadline(t, err, took)
		if took >= connWait {
			t.Fatalf("the call ended after %v, want about the 150 ms server deadline, before the %v connection wait", took, connWait)
		}
		waitRPCCode(t, env, readFileProcedure, connect.CodeDeadlineExceeded, before, time.Now().Add(10*time.Second))
	})
	t.Run("deadline with slow grant setup", func(t *testing.T) {
		// A grant setup longer than the connection wait must not change the
		// measured call: the stopwatch starts after the grant is ready.
		took, err := admissionCall(context.Background(), t, env, org, sandboxID, 150*time.Millisecond, 2*connWait)
		requireRelayAdmissionDeadline(t, err, took)
		if took >= connWait {
			t.Fatalf("deadline after a slow grant setup: the call ended after %v, want before the %v connection wait", took, connWait)
		}
	})
	t.Run("cancel", func(t *testing.T) {
		before := countRPCCode(env, readFileProcedure, connect.CodeCanceled)
		grant := authorizeReadFile(t, org, sandboxID)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		done := make(chan error, 1)
		// Start the observation deadline before the RPC can start its
		// connection timer. A server that waits out that timer fails here.
		deadline := time.Now().Add(connWait)
		go func() { done <- callReadFile(ctx, t, env, org, grant, 0) }()
		if !waitRelayAdmission(relayAdmissionConnection, deadline) {
			t.Fatal("ReadFile did not enter the relay connection wait")
		}
		cancel()

		select {
		case err := <-done:
			if testenv.Code(err) != connect.CodeCanceled {
				t.Fatalf("cancellation during the connection wait: %v, want canceled", err)
			}
		case <-time.After(time.Until(deadline)):
			t.Fatal("the client did not return before the connection wait expired")
		}
		waitRPCCode(t, env, readFileProcedure, connect.CodeCanceled, before, deadline)
		t.Log("the client returned and the server recorded canceled before the connection wait expired")
	})
	t.Run("connection wait expires", func(t *testing.T) {
		// The server deadline is far beyond the connection wait.
		took, err := admissionCall(context.Background(), t, env, org, sandboxID, time.Minute, 0)
		if testenv.Code(err) != connect.CodeUnavailable {
			t.Fatalf("expired connection wait: %v after %v, want unavailable", err, took)
		}
		if took < connWait/2 || took > 5*time.Second {
			t.Fatalf("the call ended after %v, want about the %v connection wait", took, connWait)
		}
	})
	t.Run("connection wait expires with slow grant setup", func(t *testing.T) {
		took, err := admissionCall(context.Background(), t, env, org, sandboxID, time.Minute, 2*connWait)
		if testenv.Code(err) != connect.CodeUnavailable || took < connWait/2 || took > connWait*3/2+time.Second {
			t.Fatalf("expired connection wait after a slow grant setup: %v after %v, want unavailable after about %v", err, took, connWait)
		}
	})
	t.Run("no deadline", func(t *testing.T) {
		// The call has no server deadline and no client deadline, so only the
		// registry connection timer ends it. A test-side watchdog bounds the
		// call, so a timer that stops firing fails here with a local message
		// and not at the package alarm.
		const (
			watchdog        = 5 * time.Second
			cleanupInterval = 5 * time.Second
		)
		grant := authorizeReadFile(t, org, sandboxID)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		// The buffer lets the call deliver its result after the watchdog.
		done := make(chan error, 1)
		timer := time.NewTimer(watchdog)
		defer timer.Stop()
		go func() { done <- callReadFile(ctx, t, env, org, grant, 0) }()

		select {
		case err := <-done:
			if testenv.Code(err) != connect.CodeUnavailable {
				t.Fatalf("expired connection wait without a deadline: %v, want unavailable", err)
			}
		case <-timer.C:
			// Cancel the request and wait a separate bounded interval, so the
			// fixture does not leave the call running. The cancellation result
			// is not the unavailable assertion.
			cancel()
			select {
			case err := <-done:
				t.Fatalf("fixture timeout: the call without a deadline was still pending after %v, so the connection wait did not expire; it ended after cancellation with %v", watchdog, err)
			case <-time.After(cleanupInterval):
				t.Fatalf("fixture timeout: the call without a deadline was still pending after %v and did not end within %v after cancellation", watchdog, cleanupInterval)
			}
		}
	})
}

type relayAdmissionWait string

const (
	relayAdmissionConnection relayAdmissionWait = "device connection"
	relayAdmissionQueue      relayAdmissionWait = "outbound queue"
	relayAdmissionGate       relayAdmissionWait = "open gate"
)

// waitRelayAdmission observes the server goroutine of the one active
// ReadFile RPC. A direct Open by the fixture's holder has no DataPlane.open
// frame. The top frame identifies which select blocks the RPC.
func waitRelayAdmission(want relayAdmissionWait, deadline time.Time) bool {
	const relayPkg = "github.com/delinoio/mono/servers/ownsand-api/internal/relay."
	const openFrame = relayPkg + "(*Conn).Open("
	for time.Now().Before(deadline) {
		for _, trace := range strings.Split(goroutineStacks(), "\n\n") {
			header, frames, _ := strings.Cut(trace, "\n")
			if !strings.Contains(header, "[select") || !strings.Contains(frames, "(*DataPlane).open(") {
				continue
			}
			if want == relayAdmissionConnection && strings.HasPrefix(frames, relayPkg+"(*Registry).Wait(") ||
				want == relayAdmissionGate && strings.HasPrefix(frames, openFrame) ||
				want == relayAdmissionQueue && strings.HasPrefix(frames, relayPkg+"(*Conn).enqueueFrame(") && strings.Contains(frames, openFrame) {
				return true
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

// TestRelayAdmissionStreamOpenWait checks the Connect status of a ReadFile
// waiting for queue capacity or for another open to release the gate.
func TestRelayAdmissionStreamOpenWait(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the test reads the stacks of every goroutine in the
	// process, so goroutines of a parallel test would change its result.
	const (
		waitWithin     = 2 * time.Second
		serverDeadline = 3 * time.Second
	)
	env := testenv.New(t, func(o *app.Options) {
		o.RelayTiming = &api.RelayTiming{Rotation: 3 * time.Second, Keepalive: 200 * time.Millisecond, Acceptance: time.Second,
			RequestDeadline: 5 * time.Second, GrantAck: time.Second, Signaling: 2 * time.Second}
	})
	org, _, sandboxID := runningSandbox(t, env)
	ctx := t.Context()

	// The connection has no writer. Once full, the outbound queue stays full.
	probe := authorizeReadFile(t, org, sandboxID)
	g := env.App.Plane.Grants.Get(probe.id)
	if g == nil {
		t.Fatal("the probe grant is not admittable")
	}
	limits := relay.DefaultLimits()
	limits.MaxStreamsPerConn = 4096
	conn := relay.NewConn(ctx, g.DeviceID, g.ChannelGen, limits)
	t.Cleanup(func() { conn.Close(fmt.Errorf("test ended")) })
	if err := env.App.Plane.Relays.Register(conn, nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 1024; i++ {
		fillCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, err := conn.Open(fillCtx, fmt.Sprintf("filler-%d", i), sandboxID)
		cancel()
		if err != nil {
			t.Fatalf("fill the outbound queue, open %d: %v", i, err)
		}
	}
	fillerCount := conn.StreamCount()

	// startGrantCall starts the ReadFile RPC of an authorized grant. The
	// grant setup is outside this call, so a caller that measures the RPC
	// takes its start time right before startGrantCall.
	startGrantCall := func(t *testing.T, grant readGrant, timeout time.Duration) (context.CancelFunc, <-chan error) {
		t.Helper()
		clientCtx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			defer close(done)
			done <- callReadFile(clientCtx, t, env, org, grant, timeout)
		}()
		t.Cleanup(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(waitWithin):
				t.Error("ReadFile did not exit after cleanup canceled its context")
			}
		})
		return cancel, done
	}
	startCall := func(t *testing.T, timeout time.Duration) (context.CancelFunc, <-chan error) {
		t.Helper()
		return startGrantCall(t, authorizeReadFile(t, org, sandboxID), timeout)
	}
	requireCode := func(t *testing.T, done <-chan error, want connect.Code) {
		t.Helper()
		select {
		case err := <-done:
			if testenv.Code(err) != want {
				t.Fatalf("ReadFile returned %v, want %s", err, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("ReadFile did not return, want %s", want)
		}
	}
	requireWait := func(t *testing.T, want relayAdmissionWait) {
		t.Helper()
		if !waitRelayAdmission(want, time.Now().Add(waitWithin)) {
			t.Fatalf("ReadFile did not reach the %s wait within %v", want, waitWithin)
		}
		if want == relayAdmissionGate {
			if got := conn.StreamCount(); got != fillerCount+1 {
				t.Fatalf("stream count while ReadFile waits at the open gate = %d, want %d with the holder active", got, fillerCount+1)
			}
		}
	}
	expect := func(t *testing.T, want relayAdmissionWait, activeStreams int) {
		t.Helper()
		checkStreams := func(t *testing.T) {
			t.Helper()
			if got := conn.StreamCount(); got != activeStreams {
				t.Fatalf("open streams after rejected admission = %d, want %d", got, activeStreams)
			}
		}
		t.Run("deadline", func(t *testing.T) {
			before := countRPCCode(env, readFileProcedure, connect.CodeDeadlineExceeded)
			// The stopwatch starts after the grant is ready, so a slow grant
			// setup does not consume the slack of the bound below.
			grant := authorizeReadFile(t, org, sandboxID)
			start := time.Now()
			_, done := startGrantCall(t, grant, serverDeadline)
			requireWait(t, want)
			requireCode(t, done, connect.CodeDeadlineExceeded)
			if took := time.Since(start); took > serverDeadline+waitWithin {
				t.Fatalf("the call ended after %v, want about the %v server deadline", took, serverDeadline)
			}
			waitRPCCode(t, env, readFileProcedure, connect.CodeDeadlineExceeded, before, time.Now().Add(10*time.Second))
			checkStreams(t)
		})
		t.Run("cancel", func(t *testing.T) {
			before := countRPCCode(env, readFileProcedure, connect.CodeCanceled)
			cancel, done := startCall(t, 0)
			requireWait(t, want)
			if want == relayAdmissionQueue {
				// With no holder, a queue wait must fail the gate observation
				// even though the RPC will return the same cancellation code.
				const controlWithin = 100 * time.Millisecond
				if waitRelayAdmission(relayAdmissionGate, time.Now().Add(controlWithin)) {
					t.Fatal("the queue wait satisfied the open gate observation without a holder")
				}
				t.Logf("the open gate observation rejected the queue wait after %v", controlWithin)
			}
			cancel()
			requireCode(t, done, connect.CodeCanceled)
			waitRPCCode(t, env, readFileProcedure, connect.CodeCanceled, before, time.Now().Add(10*time.Second))
			checkStreams(t)
		})
	}

	t.Run("queue full", func(t *testing.T) {
		expect(t, relayAdmissionQueue, fillerCount)
	})
	t.Run("open order held", func(t *testing.T) {
		holderCtx, stopHolder := context.WithCancel(t.Context())
		holderDone := make(chan struct{})
		t.Cleanup(func() {
			stopHolder()
			select {
			case <-holderDone:
			case <-time.After(waitWithin):
				t.Error("the open gate holder did not exit after cleanup canceled its context")
			}
		})
		go func() {
			defer close(holderDone)
			_, _ = conn.Open(holderCtx, "holder", sandboxID)
		}()

		// Open reserves its stream after acquiring the gate and before
		// enqueueing. The full queue keeps the holder from releasing the gate.
		deadline := time.Now().Add(waitWithin)
		for conn.StreamCount() != fillerCount+1 {
			if time.Now().After(deadline) {
				t.Fatalf("stream count while starting the open gate holder = %d, want %d within %v", conn.StreamCount(), fillerCount+1, waitWithin)
			}
			time.Sleep(5 * time.Millisecond)
		}
		expect(t, relayAdmissionGate, fillerCount+1)
		t.Run("close", func(t *testing.T) {
			// The client has no deadline, and the server deadline is longer
			// than the wait for the RPC to reach the gate and return.
			_, done := startCall(t, time.Minute)
			requireWait(t, relayAdmissionGate)
			conn.Close(fmt.Errorf("the agent relay connection closed in the test"))
			requireCode(t, done, connect.CodeUnavailable)
		})
	})
}
