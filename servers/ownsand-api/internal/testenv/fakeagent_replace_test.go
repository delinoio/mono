// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
)

func TestChannelReadinessIgnoresReplacingChannel(t *testing.T) {
	t.Parallel()
	const device = "dev-1"
	h := hub.New()
	registered := watchRegistrations(h, device)
	defer registered.stop()
	if registered.first() != nil {
		t.Fatal("a device without a channel reported an own channel")
	}
	// A channel of another device is never the own channel.
	h.Register(context.Background(), "dev-other", "org-1")
	if registered.first() != nil {
		t.Fatal("the channel of another device became the own channel")
	}

	// Ordinary initial connect: pending until reconciled, then ready.
	first := h.Register(context.Background(), device, "org-1")
	if got := registered.first(); got != first {
		t.Fatalf("own channel = %v, want the first registered channel", got)
	}
	if got := channelReadiness(h, device, first); got != channelPending {
		t.Fatalf("unreconciled channel = %v, want pending", got)
	}
	first.SetReconciled()
	if got := channelReadiness(h, device, first); got != channelReady {
		t.Fatalf("reconciled channel = %v, want ready", got)
	}

	// First replacement: the displaced channel is never ready, even while the
	// replacement is not reconciled yet.
	second := h.Register(context.Background(), device, "org-1")
	if got := channelReadiness(h, device, first); got != channelReplaced {
		t.Fatalf("displaced channel before replacement reconciled = %v, want replaced", got)
	}
	if got := channelReadiness(h, device, second); got != channelPending {
		t.Fatalf("single replacement before reconcile = %v, want pending", got)
	}
	second.SetReconciled()
	if got := channelReadiness(h, device, second); got != channelReady {
		t.Fatalf("single replacement = %v, want ready", got)
	}
	// The live replacement must not make the displaced channel ready.
	if got := channelReadiness(h, device, first); got != channelReplaced {
		t.Fatalf("displaced channel while replacement is live = %v, want replaced", got)
	}

	// The own channel stays the first registered channel when replacements
	// register later, so a replacement never takes its place.
	if got := registered.first(); got != first {
		t.Fatalf("own channel after a replacement = %v, want the first registered channel", got)
	}

	// Two consecutive replacements: the first pin stays replaced until, and
	// after, the second is live.
	third := h.Register(context.Background(), device, "org-1")
	if got := channelReadiness(h, device, first); got != channelReplaced {
		t.Fatalf("first channel before second replacement is live = %v, want replaced", got)
	}
	third.SetReconciled()
	if got := channelReadiness(h, device, first); got != channelReplaced {
		t.Fatalf("first channel after second replacement is live = %v, want replaced", got)
	}
	if got := channelReadiness(h, device, third); got != channelReady {
		t.Fatalf("second replacement = %v, want ready", got)
	}
}

func TestChannelReadinessClosedChannelIsReplaced(t *testing.T) {
	t.Parallel()
	h := hub.New()
	c := h.Register(context.Background(), "dev-1", "org-1")
	c.SetReconciled()
	c.Close(context.Canceled)
	if got := channelReadiness(h, "dev-1", c); got != channelReplaced {
		t.Fatalf("closed channel = %v, want replaced", got)
	}
}

// A hook replacement made after the agent observed a command does not change
// how that command is answered; a retry uses the replacement. The window
// between the receipt and the answer is a goroutine start, so the test
// repeats the sequence to make an unfixed read loop fail reliably.
func TestFakeAgentCommandUsesHookSetAtReceipt(t *testing.T) {
	t.Parallel()

	toAgent := make(chan *ownsandv1.AgentCommand)
	// handlerDone ends when the handler, the only receiver of toAgent, returns.
	handlerDone := make(chan struct{})
	results := make(chan *ownsandv1.AgentCommandResult, 4)
	handler := connect.NewBidiStreamHandler(ownsandv1connect.AgentServiceChannelProcedure,
		func(ctx context.Context, stream *connect.BidiStream[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse]) error {
			defer close(handlerDone)
			// The first envelope is the stream marker.
			if _, err := stream.Receive(); err != nil {
				return nil //nolint:nilerr // the client ending the stream is the expected end.
			}
			go func() {
				for {
					req, err := stream.Receive()
					if err != nil {
						return
					}
					if r := req.GetEnvelope().GetCommandResult(); r != nil {
						results <- r
					}
				}
			}()
			for {
				select {
				case cmd := <-toAgent:
					if err := stream.Send(&ownsandv1.ChannelResponse{Envelope: &ownsandv1.AgentEnvelope{
						Message: &ownsandv1.AgentEnvelope_Command{Command: cmd},
					}}); err != nil {
						return nil //nolint:nilerr // the client ending the stream is the expected end.
					}
				case <-ctx.Done():
					return nil
				}
			}
		})
	server := httptest.NewUnstartedServer(handler)
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	client := ownsandv1connect.NewAgentServiceClient(server.Client(), server.URL)

	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	t.Cleanup(a.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	next := newAgentStream(ctx, cancel, client.Channel(ctx))
	if err := next.stream.Send(&ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{
		Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: &ownsandv1.Heartbeat{Sequence: 1}},
	}}); err != nil {
		t.Fatalf("sending the stream marker: %v", err)
	}
	a.publishChannel(next)
	go a.readChannel(next)

	oldHook := func(_ *FakeAgent, _ *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		return &ownsandv1.AgentCommandResult{Error: &ownsandv1.ErrorDetail{}}
	}
	newHook := func(_ *FakeAgent, _ *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		return &ownsandv1.AgentCommandResult{}
	}
	wait := func(id string) *ownsandv1.AgentCommandResult {
		t.Helper()
		select {
		case r := <-results:
			if r.GetCommandId() != id {
				t.Fatalf("result for command %q, want %q", r.GetCommandId(), id)
			}
			return r
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for the result of %q", id)
			return nil
		}
	}

	for i := range 200 {
		a.SetOnCommand(oldHook)
		first := fmt.Sprintf("first-%d", i)
		sendCommand(t, ctx, toAgent, handlerDone, &ownsandv1.AgentCommand{CommandId: first})
		a.WaitFor(first, func(env *ownsandv1.AgentEnvelope) bool { return env.GetCommand().GetCommandId() == first })
		a.SetOnCommand(newHook)
		if wait(first).GetError() == nil {
			t.Fatalf("iteration %d: the first command used the replacement hook, want the hook set at receipt", i)
		}

		retry := fmt.Sprintf("retry-%d", i)
		sendCommand(t, ctx, toAgent, handlerDone, &ownsandv1.AgentCommand{CommandId: retry})
		if wait(retry).GetError() != nil {
			t.Fatalf("iteration %d: the retry used the old hook, want the replacement", i)
		}
	}
}

// sendCommand hands cmd to the handler that owns the other end of toAgent. The
// channel is unbuffered and its only receiver is the handler, so a handler that
// has returned, or a context that has ended, would leave the send blocked until
// the package watchdog. Both end the test at once, naming the command.
func sendCommand(tb testing.TB, ctx context.Context, toAgent chan<- *ownsandv1.AgentCommand, handlerDone <-chan struct{}, cmd *ownsandv1.AgentCommand) {
	tb.Helper()
	select {
	case toAgent <- cmd:
	case <-handlerDone:
		tb.Fatalf("command %q: the handler exited before receiving it", cmd.GetCommandId())
	case <-ctx.Done():
		tb.Fatalf("command %q: the stream context ended before the handler received it: %v", cmd.GetCommandId(), ctx.Err())
	}
}

// A command send ends the test with the command ID when the handler has exited
// or the context has ended, instead of blocking until the package watchdog.
func TestSendCommandFailsWhenNoHandlerCanReceive(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		id   string
		want string
		stop func(cancel context.CancelFunc, handlerDone chan struct{})
	}{
		{"handler exited", "first-7", `command "first-7": the handler exited`, func(_ context.CancelFunc, done chan struct{}) { close(done) }},
		{"context ended", "retry-7", `command "retry-7": the stream context ended`, func(cancel context.CancelFunc, _ chan struct{}) { cancel() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			toAgent := make(chan *ownsandv1.AgentCommand)
			handlerDone := make(chan struct{})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			tc.stop(cancel, handlerDone)
			rec := &recordingTB{}
			runOwned(func() {
				sendCommand(rec, ctx, toAgent, handlerDone, &ownsandv1.AgentCommand{CommandId: tc.id})
			})
			failures := rec.failures()
			if len(failures) != 1 || !strings.Contains(failures[0], tc.want) {
				t.Fatalf("failures = %v, want one containing %q", failures, tc.want)
			}
		})
	}
}

// A live receiver still gets the command and the send does not fail.
func TestSendCommandDeliversToLiveHandler(t *testing.T) {
	t.Parallel()
	toAgent := make(chan *ownsandv1.AgentCommand)
	rec := &recordingTB{}
	go runOwned(func() {
		sendCommand(rec, context.Background(), toAgent, make(chan struct{}), &ownsandv1.AgentCommand{CommandId: "first-1"})
	})
	select {
	case cmd := <-toAgent:
		if cmd.GetCommandId() != "first-1" {
			t.Fatalf("received command %q, want first-1", cmd.GetCommandId())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a live receiver did not get the command")
	}
	if failures := rec.failures(); len(failures) != 0 {
		t.Fatalf("a delivered command recorded failures: %v", failures)
	}
}

// connectTB is the test handle of a fake agent whose failures a test records
// instead of failing on: a failed check ends the calling goroutine, like a
// test body, and cleanups still run on the real test.
type connectTB struct {
	*recordingTB
	real testing.TB
}

func (b connectTB) Cleanup(fn func()) { b.real.Cleanup(fn) }
func (b connectTB) Errorf(format string, args ...any) {
	b.real.Errorf(format, args...)
}

// readinessHold keeps one worker goroutine inside the beforeReadiness hook of
// a fake agent until released. The hold is released at most once whoever calls
// release, and finish releases it and joins the worker, so a test that ends
// before its deliberate release does not leave the worker blocked.
type readinessHold struct {
	reached chan struct{}
	gate    chan struct{}
	done    chan struct{}
	once    sync.Once
	// joinTimeout bounds how long finish waits for the worker to end.
	joinTimeout time.Duration
}

func newReadinessHold() *readinessHold {
	return &readinessHold{
		reached:     make(chan struct{}),
		gate:        make(chan struct{}),
		done:        make(chan struct{}),
		joinTimeout: 20 * time.Second,
	}
}

// hook is the beforeReadiness hook: it reports that the worker arrived, then
// holds it until release.
func (h *readinessHold) hook() {
	close(h.reached)
	<-h.gate
}

// start runs fn, which reaches hook, on the worker goroutine.
func (h *readinessHold) start(fn func()) {
	go func() {
		defer close(h.done)
		fn()
	}()
}

// release lets the held worker continue. It is safe to call more than once.
func (h *readinessHold) release() { h.once.Do(func() { close(h.gate) }) }

// finish releases the hold and waits, bounded, until the worker ended. It is
// the cleanup of the test that owns the hold: it runs whether the test body
// returned or failed early, before the deliberate release.
func (h *readinessHold) finish(tb testing.TB) {
	tb.Helper()
	h.release()
	select {
	case <-h.done:
	case <-time.After(h.joinTimeout):
		tb.Errorf("the held worker did not end after release")
	}
}

// A Connect that a second agent of the same device replaced after the
// acknowledgement and before the readiness check ends as replaced, and the
// second agent is ready. The hold keeps the first Connect in that interval
// deterministically.
func TestConnectReplacedBeforeReadinessIsNotReady(t *testing.T) {
	t.Parallel()
	env := New(t)
	org := env.NewOrg("alice")
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	h := env.App.Service.Hub

	rec := &recordingTB{}
	first := env.NewFakeAgentT(connectTB{recordingTB: rec, real: t}, dev)
	hold := newReadinessHold()
	first.beforeReadiness = hold.hook
	// Registered before the worker starts and after the cleanup of the first
	// agent, so it runs first: a failed check below still releases the worker
	// and observes its end before the agent closes.
	t.Cleanup(func() { hold.finish(t) })
	hold.start(first.Connect)
	select {
	case <-hold.reached:
	case <-time.After(20 * time.Second):
		t.Fatal("the first Connect did not reach the readiness check")
	}

	// The second fake connection of the device reconciles and replaces the
	// first channel while the first Connect is held.
	second := env.NewFakeAgent(dev)
	second.Connect()
	live := h.Live(dev.ID)
	if live == nil {
		t.Fatal("the second connection is not live after its Connect")
	}

	hold.release()
	select {
	case <-hold.done:
	case <-time.After(20 * time.Second):
		t.Fatal("the first Connect did not end after release")
	}
	failures := rec.failures()
	if len(failures) != 1 || !strings.Contains(failures[0], "channel replaced before ready") {
		t.Fatalf("first Connect failures = %v, want %q", failures, "channel replaced before ready")
	}
	if got := h.Live(dev.ID); got != live {
		t.Fatalf("live channel after the first Connect ended = %v, want the second connection's channel %v", got, live)
	}
}

// modelTB models the test handle of a test body that fails early: a failed
// check ends the calling goroutine, errors are recorded, and cleanups run
// last-in first-out when the body ended, like testing.T does.
type modelTB struct {
	*recordingTB
	mu       sync.Mutex
	cleanups []func()
	errors   []string
}

func (b *modelTB) Cleanup(fn func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cleanups = append(b.cleanups, fn)
}

func (b *modelTB) Errorf(format string, args ...any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.errors = append(b.errors, fmt.Sprintf(format, args...))
}

func (b *modelTB) runCleanups() {
	b.mu.Lock()
	cleanups := b.cleanups
	b.cleanups = nil
	b.mu.Unlock()
	for i := len(cleanups) - 1; i >= 0; i-- {
		cleanups[i]()
	}
}

func (b *modelTB) errorMessages() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.errors...)
}

// A test that fails after the worker reached the hold and before its
// deliberate release still ends the worker: the cleanup releases the hold and
// joins the worker.
func TestReadinessHoldIsReleasedWhenTestFailsEarly(t *testing.T) {
	t.Parallel()
	tb := &modelTB{recordingTB: &recordingTB{}}
	hold := newReadinessHold()
	var workerPassedHold atomic.Bool
	runOwned(func() {
		tb.Cleanup(func() { hold.finish(tb) })
		hold.start(func() {
			hold.hook()
			workerPassedHold.Store(true)
		})
		<-hold.reached
		// The early failure, before the deliberate release.
		tb.Fatal("the second connection is not live after its Connect")
	})
	select {
	case <-hold.done:
		t.Fatal("the worker ended before the cleanup although the test had not released it")
	default:
	}
	tb.runCleanups()
	select {
	case <-hold.done:
	default:
		t.Fatal("the worker is still held after the cleanups of the failed test ran")
	}
	if !workerPassedHold.Load() {
		t.Fatal("the worker did not continue past the hold")
	}
	if errs := tb.errorMessages(); len(errs) != 0 {
		t.Fatalf("cleanup errors = %v, want none", errs)
	}
	if failures := tb.failures(); len(failures) != 1 {
		t.Fatalf("failures = %v, want the one early failure", failures)
	}
}

// release is idempotent: the deliberate release of the success path followed by
// the cleanup does not close the gate twice, and the success path still holds
// the worker until it releases.
func TestReadinessHoldHoldsUntilReleasedAndReleasesOnce(t *testing.T) {
	t.Parallel()
	hold := newReadinessHold()
	hold.start(hold.hook)
	select {
	case <-hold.reached:
	case <-time.After(10 * time.Second):
		t.Fatal("the worker did not reach the hold")
	}
	select {
	case <-hold.done:
		t.Fatal("the worker ended while held")
	case <-time.After(50 * time.Millisecond):
	}
	hold.release()
	hold.release()
	hold.finish(t)
	select {
	case <-hold.done:
	default:
		t.Fatal("the worker did not end after release")
	}
}

// A worker that does not end after release is reported by the cleanup instead
// of blocking the test forever.
func TestReadinessHoldReportsWorkerThatDoesNotEnd(t *testing.T) {
	t.Parallel()
	hold := newReadinessHold()
	hold.joinTimeout = 20 * time.Millisecond
	stuck := make(chan struct{})
	t.Cleanup(func() { close(stuck) })
	hold.start(func() { <-stuck })
	tb := &modelTB{recordingTB: &recordingTB{}}
	hold.finish(tb)
	errs := tb.errorMessages()
	if len(errs) != 1 || !strings.Contains(errs[0], "did not end after release") {
		t.Fatalf("errors = %v, want one naming the worker that did not end", errs)
	}
}
