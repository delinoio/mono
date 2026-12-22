// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/accounts/accountstest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// relayWritePause stalls a WriteFile response after the real HTTP/2 writer
// accepts its payload bytes. It can stall either the payload write or the
// flush that follows it.
type relayWritePause struct {
	http.ResponseWriter
	partial       bool
	pauseFlush    bool
	beforePayload func()
	flushBytes    int64
	written       chan int64
	release       <-chan struct{}
}

func (w *relayWritePause) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *relayWritePause) Flush() {
	if w.flushBytes > 0 {
		w.written <- w.flushBytes
		w.flushBytes = 0
		<-w.release
	}
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

// Keep the HTTP/2 stream open while the barrier holds the writer. The real
// server's forced socket close ends the request before the barrier releases.
func (w *relayWritePause) SetWriteDeadline(time.Time) error { return nil }

func (w *relayWritePause) Write(p []byte) (int, error) {
	var msg ownsandv1.ConnectResponse
	if proto.Unmarshal(p, &msg) != nil || msg.GetFrame().GetFileWriteChunk() == nil {
		return w.ResponseWriter.Write(p)
	}
	if w.beforePayload != nil {
		w.beforePayload()
	}
	if w.partial {
		p = p[:len(p)/2]
	}
	n, err := w.ResponseWriter.Write(p)
	if w.pauseFlush {
		w.flushBytes = int64(n)
	} else {
		w.written <- int64(n)
		<-w.release
	}
	if w.partial && err == nil {
		err = io.ErrShortWrite
	}
	return n, err
}

type relayUsageDrain struct {
	err      error
	started  time.Time
	deadline time.Time
}

type relayUsageFlush struct {
	started  time.Time
	deadline time.Time
}

type observedRelayUsage struct {
	*app.App
	draining chan relayUsageDrain
	flushing chan relayUsageFlush
}

func (u observedRelayUsage) DrainUsage(ctx context.Context) error {
	probe, cancel := context.WithCancel(ctx)
	cancel()
	deadline, _ := ctx.Deadline()
	u.draining <- relayUsageDrain{u.App.DrainUsage(probe), time.Now(), deadline}
	return u.App.DrainUsage(ctx)
}

func (u observedRelayUsage) FlushUsageFinal(ctx context.Context) error {
	deadline, _ := ctx.Deadline()
	u.flushing <- relayUsageFlush{time.Now(), deadline}
	return u.App.FlushUsageFinal(ctx)
}

func TestRelayWriteUsageDuringShutdown(t *testing.T) {
	for _, tc := range []struct {
		name          string
		partial       bool
		timeout       bool
		reject        bool
		crossBoundary bool
		splitWrites   bool
	}{
		{name: "full_write"},
		{name: "partial_write", partial: true},
		{name: "full_write_flush_in_next_window", crossBoundary: true},
		{name: "partial_write_flush_in_next_window", partial: true, crossBoundary: true},
		{name: "envelope_and_payload_in_different_windows", splitWrites: true},
		{name: "drain_timeout", timeout: true},
		{name: "terminal_before_credit", reject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeAccounts := accountstest.New(t, time.Now)
			env := testenv.New(t, func(o *app.Options) { o.UsageClient = fakeAccounts.Client() })
			org, credential, write, grantID := authorizeShutdownWrite(t, env)
			writeWindow := billing.WindowStart(env.Clock.Now())
			nextWindow := writeWindow.Add(billing.WindowLength)
			advanceToNextWindow := func() {
				env.Clock.StepWall(nextWindow.Sub(env.Clock.Now()))
			}
			payloadWritten := make(chan int64, 1)
			release := make(chan struct{})
			releaseWriter := sync.OnceFunc(func() { close(release) })
			defer releaseWriter()
			callerDone := make(chan struct{})
			agentDone := make(chan struct{})
			relayContextDone := make(chan (<-chan struct{}), 1)
			handler := env.App.Handler()
			srv := newServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case ownsandv1connect.RelayServiceWriteFileProcedure:
					defer close(callerDone)
				case ownsandv1connect.RelayAgentServiceConnectProcedure:
					defer close(agentDone)
					relayContextDone <- r.Context().Done()
					pause := &relayWritePause{
						ResponseWriter: w, partial: tc.partial, pauseFlush: tc.crossBoundary || tc.splitWrites,
						written: payloadWritten, release: release,
					}
					if tc.splitWrites {
						pause.beforePayload = advanceToNextWindow
					}
					w = pause
				}
				handler.ServeHTTP(w, r)
			}), env.Logger)
			listener := shutdownTestListener(t)
			serverCtx, stop := context.WithCancel(t.Context())
			defer stop()
			usage := observedRelayUsage{env.App, make(chan relayUsageDrain, 1), make(chan relayUsageFlush, 1)}
			finished := make(chan error, 1)
			httpDraining := make(chan time.Time, 1)
			const httpDrainTimeout = 100 * time.Millisecond
			serverExited := make(chan struct{})
			go func() {
				defer close(serverExited)
				finished <- runServers(serverCtx, func() {}, srv, listener, env.Logger,
					httpDrainTimeout, func() {
						env.Stop()
						httpDraining <- time.Now()
					}, func() {}, usage, nil, nil)
			}()
			// Runs on every exit, including early t.Fatal, before the cleanup
			// that stops the app and closes the pool. Later defers (agent and
			// caller cancellation) run first and unblock the handlers.
			defer func() {
				releaseWriter()
				stop()
				joinShutdownServer(t, serverExited)
			}()

			var protocols http.Protocols
			protocols.SetUnencryptedHTTP2(true)
			client := &http.Client{Transport: &http.Transport{Protocols: &protocols}}
			defer client.CloseIdleConnections()
			url := "http://" + listener.Addr().String()
			agentCtx, cancelAgent := context.WithTimeout(t.Context(), usageFlushTimeout+5*time.Second)
			defer cancelAgent()
			// Keep the payload identifiable to relayWritePause.
			agent := ownsandv1connect.NewRelayAgentServiceClient(client, url,
				connect.WithAcceptCompression("gzip", nil, nil)).Connect(agentCtx)
			agent.RequestHeader().Set("Authorization", "Bearer "+credential)
			sendAgentFrame := func(f *ownsandv1.DataFrame) {
				t.Helper()
				if err := agent.Send(&ownsandv1.ConnectRequest{Frame: f}); err != nil {
					t.Fatal(err)
				}
			}
			sendAgentFrame(datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{}))
			if _, err := agent.Receive(); err != nil {
				t.Fatal(err)
			}
			agentClosed := waitForShutdownTest(t, relayContextDone)
			idleCtx, stopIdle := context.WithCancel(t.Context())
			stopIdle()
			if err := env.App.DrainUsage(idleCtx); err != nil {
				t.Fatalf("idle relay drain: %v", err)
			}

			callerCtx, cancelCaller := context.WithCancel(t.Context())
			defer cancelCaller()
			req := connect.NewRequest(write)
			req.Header().Set("Authorization", "Bearer "+org.APIKey)
			req.Header().Set(api.RelayGrantHeader, grantID)
			callerErr := make(chan error, 1)
			go func() {
				_, err := ownsandv1connect.NewRelayServiceClient(client, url).WriteFile(callerCtx, req)
				callerErr <- err
			}()
			open := receiveShutdownWriteOpen(t, agent)
			var want int64
			if tc.reject {
				sendAgentFrame(datapath.MustNewFrame(open.GetStreamId(), open.GetSandboxId(), &ownsandv1.SessionEnd{}))
			} else {
				sendAgentFrame(datapath.MustNewFrame(open.GetStreamId(), open.GetSandboxId(),
					&ownsandv1.RelayWindowUpdate{IncrementBytes: 8 << 20}))
				var written int64
				select {
				case written = <-payloadWritten:
				case err := <-callerErr:
					t.Fatalf("caller exited before the writer barrier: %v", err)
				case <-time.After(5 * time.Second):
					t.Fatal("WriteFile did not reach the HTTP/2 writer barrier")
				}
				if written <= 0 {
					t.Fatalf("HTTP/2 writer accepted %d payload bytes", written)
				}
				want = written + 5 // Connect envelope prefix.
				cancelCaller()
			}
			if err := waitForShutdownTest(t, callerErr); err == nil {
				t.Fatal("caller unexpectedly completed the write")
			}
			waitForShutdownTest(t, callerDone)
			stop()
			drain := waitForShutdownTest(t, usage.draining)
			waitForShutdownTest(t, agentClosed)

			if tc.reject {
				if drain.err != nil {
					t.Fatalf("rejected frame held the drain: %v", drain.err)
				}
			} else {
				// The hook sends the timestamp before HTTP shutdown starts, so it
				// is already buffered once usage drain and connection closure
				// were observed. A bare receive would hang until the package
				// timeout if shutdown skipped the send, so fail instead and let
				// the registered cleanup release the writer and join the server.
				var httpDrainStarted time.Time
				select {
				case httpDrainStarted = <-httpDraining:
				default:
					t.Fatal("missing HTTP drain timestamp after usage drain and connection closure were observed")
				}
				if elapsed := drain.started.Sub(httpDrainStarted); elapsed < httpDrainTimeout {
					t.Fatalf("active relay handler drained after %s, before the HTTP timeout", elapsed)
				}
				if !errors.Is(drain.err, api.ErrUsageDrainIncomplete) || !strings.Contains(drain.err.Error(), "1 still running") {
					t.Fatalf("after caller exit and forced HTTP close, drain state = %v, want one pending frame", drain.err)
				}
				select {
				case <-usage.flushing:
					t.Fatal("final flush started while the metered frame was still pending")
				default:
				}
			}
			if tc.crossBoundary {
				// All body writes have returned to the meter. Move the clock
				// across the boundary while Connect's final flush is blocked.
				advanceToNextWindow()
			}
			if !tc.timeout {
				releaseWriter()
			} else {
				want = 0
			}
			// Allow the real five-second drain timeout to expire in the timeout case.
			var shutdownErr error
			select {
			case shutdownErr = <-finished:
			case <-time.After(usageFlushTimeout + time.Second):
				t.Fatal("timed out waiting for usage shutdown")
			}
			if tc.timeout {
				if !errors.Is(shutdownErr, errUsageDrainIncomplete) || !strings.Contains(env.Logs.String(), "usage_drain_incomplete") {
					t.Fatalf("timed-out shutdown = %v, want logged incomplete drain", shutdownErr)
				}
			} else if shutdownErr != nil {
				t.Fatalf("shutdown: %v", shutdownErr)
			}
			flush := waitForShutdownTest(t, usage.flushing)
			if tc.timeout && (flush.started.Before(drain.deadline) || !flush.started.Before(flush.deadline)) {
				t.Fatal("final flush must start after the drain deadline and before the shared deadline")
			}
			gap := usageFlushTimeout - usageDrainTimeout
			if got := flush.deadline.Sub(drain.deadline); got < gap-time.Second || got > gap {
				t.Fatalf("final flush deadline is %s after the drain deadline", got)
			}
			wantEarlier, wantLater := want, int64(0)
			if tc.splitWrites {
				wantEarlier, wantLater = 5, want-5
			}
			var got, earlier, later int64
			if err := env.DB.Pool.QueryRow(t.Context(), `SELECT COALESCE(sum(quantity), 0)::bigint,
				COALESCE(sum(quantity) FILTER (WHERE window_start = $3), 0)::bigint,
				COALESCE(sum(quantity) FILTER (WHERE window_start = $4), 0)::bigint
				FROM usage_counters WHERE organization_id = $1 AND meter = $2`,
				org.ID, int16(ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS), writeWindow, nextWindow).
				Scan(&got, &earlier, &later); err != nil {
				t.Fatal(err)
			}
			if got != want || earlier != wantEarlier || later != wantLater {
				t.Fatalf("persisted relay egress = %d bytes total, %d earlier, %d later; want %d, %d, %d",
					got, earlier, later, want, wantEarlier, wantLater)
			}
			releaseWriter()
			waitForShutdownTest(t, agentDone)
			if tc.timeout {
				// The writer was blocked through the drain timeout, so its bytes
				// reach the meter only now, after FlushFinal closed the recorder.
				// They must be discarded: an ordinary flush finds nothing pending
				// and writes no new usage_counters row.
				if err := env.App.FlushUsage(t.Context()); err != nil {
					t.Fatalf("ordinary flush after the late write: %v", err)
				}
				if pending := env.App.Metering.Pending(); pending != 0 {
					t.Fatalf("late write left %d pending counters after final flush", pending)
				}
				var lateRows, lateQuantity int64
				if err := env.DB.Pool.QueryRow(t.Context(), `SELECT count(*)::bigint,
					COALESCE(sum(quantity), 0)::bigint
					FROM usage_counters WHERE organization_id = $1 AND meter = $2`,
					org.ID, int16(ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS)).
					Scan(&lateRows, &lateQuantity); err != nil {
					t.Fatal(err)
				}
				if lateRows != 0 || lateQuantity != 0 {
					t.Fatalf("late write persisted %d rows, %d bytes after final flush; want none", lateRows, lateQuantity)
				}
			}
			t.Logf("drain at HTTP close: %v, shutdown: %v, persisted relay egress: %d bytes in %v, %d in %v", drain.err, shutdownErr, earlier, writeWindow, later, nextWindow)
		})
	}
}

func receiveShutdownWriteOpen(t *testing.T, agent *connect.BidiStreamForClient[ownsandv1.ConnectRequest, ownsandv1.ConnectResponse]) *ownsandv1.DataFrame {
	t.Helper()
	for {
		msg, err := agent.Receive()
		if err != nil {
			t.Fatal(err)
		}
		if f := msg.GetFrame(); f.GetRelayStreamOpen() != nil {
			return f
		}
	}
}

// shutdownReadinessTimeout is the fixture's readiness deadline for a sandbox
// to reach the running state; shutdownReadinessInterval is the poll period.
const (
	shutdownReadinessTimeout  = 10 * time.Second
	shutdownReadinessInterval = 10 * time.Millisecond
)

// errReadinessTimeout reports that a readiness poll did not succeed before its
// deadline.
var errReadinessTimeout = errors.New("timed out waiting for readiness")

// pollUntilDeadline calls poll until it returns true or timeout elapses. Every
// call gets a context bounded by the same deadline, so a stalled call is
// cancelled when the deadline expires. A call that returns at or after the
// deadline counts as a failed poll even when it returns true, and no call
// starts once the deadline has passed or the context is done. The cutoff is
// exclusive: a result observed exactly at the deadline is rejected. The
// deadline is compared with the clock, not only with ctx.Err(), because the
// context's timer can run after the deadline has elapsed (or never run, when
// a parent advertises an earlier deadline without a timer). The shared
// testenv.Eventually only checks its deadline between calls, so it cannot bound
// a stalled call; this helper does not change its behavior for other callers.
func pollUntilDeadline(parent context.Context, timeout, interval time.Duration, poll func(ctx context.Context) bool) error {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	// The derived context always has a deadline. A parent can shorten it, so
	// read the effective deadline once and use it for the whole loop.
	deadline, _ := ctx.Deadline()
	// expired reports why the poll must stop, or nil while it may continue. An
	// observed parent error takes precedence over the fixture timeout.
	expired := func() error {
		if err := parent.Err(); err != nil {
			return err
		}
		if ctx.Err() != nil || !time.Now().Before(deadline) {
			return errReadinessTimeout
		}
		return nil
	}
	for {
		// Check before dispatch so that an expired or cancelled context, or a
		// retry that fires at the cutoff, starts no further call.
		if err := expired(); err != nil {
			return err
		}
		ok := poll(ctx)
		// Check again before using the result, so that a late true is rejected
		// even when ctx.Err() is still nil.
		if err := expired(); err != nil {
			return err
		}
		if ok {
			return nil
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}

func authorizeShutdownWrite(t *testing.T, env *testenv.Env) (*testenv.Org, string, *ownsandv1.WriteFileRequest, string) {
	t.Helper()
	ctx := t.Context()
	org := env.NewOrg("alice")
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	_, err := org.OwnerClient.Device.UpdateDeviceLimits(ctx, connect.NewRequest(&ownsandv1.UpdateDeviceLimitsRequest{
		OrganizationId: org.ID, DeviceId: dev.ID,
		Limits: &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 8192, DiskGib: 100, VcpuOvercommitPercent: 100},
	}))
	if err != nil {
		t.Fatal(err)
	}
	env.NewFakeAgent(dev).Connect()
	key, _ := uuidv7.NewString()
	created, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(&ownsandv1.CreateSandboxRequest{
		OrganizationId: org.ID, IdempotencyKey: key,
		Source:    &ownsandv1.SandboxSource{Source: &ownsandv1.SandboxSource_BaseImage{BaseImage: ownsandv1.BaseImage_BASE_IMAGE_LINUX}},
		Resources: &ownsandv1.Resources{VcpuCount: 2, MemoryMib: 1024, DiskGib: 10},
		IdleTtl:   durationpb.New(time.Hour), MaxTtl: durationpb.New(2 * time.Hour),
	}))
	if err != nil {
		t.Fatal(err)
	}
	sandboxID := created.Msg.GetSandbox().GetSandboxId()
	if err := pollUntilDeadline(ctx, shutdownReadinessTimeout, shutdownReadinessInterval, func(pollCtx context.Context) bool {
		got, err := org.OwnerClient.Sandbox.GetSandbox(pollCtx, connect.NewRequest(&ownsandv1.GetSandboxRequest{
			OrganizationId: org.ID, SandboxId: sandboxID,
		}))
		return err == nil && got.Msg.GetSandbox().GetState() == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
	}); err != nil {
		t.Fatalf("waiting for sandbox running: %v", err)
	}
	writeID, _ := uuidv7.NewString()
	salt, _ := relaybinding.NewSalt()
	write := &ownsandv1.WriteFileRequest{
		OrganizationId: org.ID, SandboxId: sandboxID, WriteId: writeID,
		Path: "/tmp/usage-test", BindingSalt: salt, Data: []byte("usage test payload"),
	}
	authID, _ := uuidv7.NewString()
	grant, err := env.Clients(org.APIKey).DataPath.AuthorizeRelay(ctx, connect.NewRequest(&ownsandv1.AuthorizeRelayRequest{
		OrganizationId: org.ID, SandboxId: sandboxID, OperationId: writeID, AuthorizationId: authID,
		OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, RequestDigest: relaybinding.WriteFileDigest(write),
	}))
	if err != nil {
		t.Fatal(err)
	}
	return org, env.SessionCredential(dev), write, grant.Msg.GetGrantId()
}

// stalledPollWatchdog bounds a stalled fake poll independently of the deadline
// under test. It is far longer than the timeouts the tests supply.
const stalledPollWatchdog = 5 * time.Second

// runStalledPoll gives run a fake poll that returns result only when its
// context is done, as a stalled call does. If the context is still not done
// after watchdog, the fake releases itself, cancels the parent that run
// received so that no later poll starts, and reports released. A helper that
// drops the deadline then fails its test instead of the package timeout.
func runStalledPoll(parent context.Context, watchdog time.Duration, result bool,
	run func(parent context.Context, poll func(ctx context.Context) bool) error,
) (released bool, err error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	err = run(ctx, func(pollCtx context.Context) bool {
		timer := time.NewTimer(watchdog)
		defer timer.Stop()
		select {
		case <-pollCtx.Done():
		case <-timer.C:
			released = true
			cancel()
		}
		return result
	})
	return released, err
}

func TestPollUntilDeadlineBoundsStalledPoll(t *testing.T) {
	t.Parallel()
	released, err := runStalledPoll(t.Context(), stalledPollWatchdog, false,
		func(parent context.Context, poll func(context.Context) bool) error {
			return pollUntilDeadline(parent, 50*time.Millisecond, time.Millisecond, poll)
		})
	if released {
		t.Fatalf("stalled poll was not bounded: its context was not done after %s", stalledPollWatchdog)
	}
	if !errors.Is(err, errReadinessTimeout) {
		t.Fatalf("err = %v, want errReadinessTimeout", err)
	}
}

func TestPollUntilDeadlineRejectsLateSuccess(t *testing.T) {
	t.Parallel()
	// The fake succeeds only after its deadline, so it must not be accepted.
	released, err := runStalledPoll(t.Context(), stalledPollWatchdog, true,
		func(parent context.Context, poll func(context.Context) bool) error {
			return pollUntilDeadline(parent, 30*time.Millisecond, time.Millisecond, poll)
		})
	if released {
		t.Fatalf("late poll was not bounded: its context was not done after %s", stalledPollWatchdog)
	}
	if !errors.Is(err, errReadinessTimeout) {
		t.Fatalf("err = %v, want errReadinessTimeout", err)
	}
}

// Failure control: a helper that gives its callback a context without a
// deadline must be released by the watchdog and must stop polling.
func TestPollUntilDeadlineFixtureReleasesDeadlineFreePoll(t *testing.T) {
	t.Parallel()
	calls := 0
	released, err := runStalledPoll(t.Context(), 50*time.Millisecond, false,
		func(parent context.Context, poll func(context.Context) bool) error {
			for parent.Err() == nil {
				calls++
				poll(context.WithoutCancel(parent))
			}
			return parent.Err()
		})
	if !released || calls != 1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("released = %t, calls = %d, err = %v, want true, 1 and context.Canceled", released, calls, err)
	}
}

func TestPollUntilDeadlineAcceptsSuccessBeforeDeadline(t *testing.T) {
	t.Parallel()
	calls := 0
	err := pollUntilDeadline(t.Context(), 5*time.Second, time.Millisecond, func(context.Context) bool {
		calls++
		return calls == 3
	})
	if err != nil || calls != 3 {
		t.Fatalf("err = %v, calls = %d, want nil and 3", err, calls)
	}
}
