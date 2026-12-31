// SPDX-License-Identifier: FSL-1.1-ALv2

package hub

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func ack(seq uint64) *ownsandv1.AgentEnvelope {
	return &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_HeartbeatAck{HeartbeatAck: &ownsandv1.HeartbeatAck{Sequence: seq}}}
}

// saturatedSend sends on a full queue with a caller deadline that is well
// above the queue-full wait of the tests. A lost queue-full timeout then
// fails the test with its own diagnostic instead of a hang.
func saturatedSend(t *testing.T, conn *Conn, env *ownsandv1.AgentEnvelope) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := conn.Send(ctx, env)
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("send returned context.DeadlineExceeded: the queue-full wait did not release it")
	}
	return err
}

// TestSendClosesSaturatedChannel checks that a Send on a full queue that
// no writer drains fails after the queue-full wait and closes the channel
// with ErrQueueFull.
func TestSendClosesSaturatedChannel(t *testing.T) {
	t.Parallel()
	h := New()
	h.QueueFullWait = 50 * time.Millisecond
	conn := h.Register(context.Background(), "device", "org")
	for i := 0; i < outboundQueue; i++ {
		if err := conn.Send(context.Background(), ack(uint64(i))); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	start := time.Now()
	err := saturatedSend(t, conn, ack(outboundQueue))
	if !errors.Is(err, ErrQueueFull) {
		t.Fatalf("send on a full queue = %v, want ErrQueueFull", err)
	}
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("send on a full queue took %v, want about the queue-full wait", elapsed)
	}
	select {
	case <-conn.Done():
	default:
		t.Fatal("the saturated channel stayed open")
	}
	if cause := context.Cause(conn.Context()); !errors.Is(cause, ErrQueueFull) {
		t.Fatalf("close cause = %v, want ErrQueueFull", cause)
	}
	if err := conn.Send(context.Background(), ack(0)); !errors.Is(err, ErrChannelClosed) {
		t.Fatalf("send on the closed channel = %v, want ErrChannelClosed", err)
	}
}

// TestSendWaitsForADrainingWriter checks that a burst over the queue size
// succeeds in order while the writer drains, and does not close the channel.
func TestSendWaitsForADrainingWriter(t *testing.T) {
	t.Parallel()
	h := New()
	h.QueueFullWait = 5 * time.Second
	conn := h.Register(context.Background(), "device", "org")
	const total = outboundQueue*3 + 7
	got := make(chan uint64, total)
	done := make(chan struct{})
	t.Cleanup(func() {
		conn.Close(ErrChannelClosed)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("the outbound reader did not exit after the test")
		}
	})
	go func() {
		defer close(done)
		for {
			env, ok := conn.ReceiveOutbound()
			if !ok {
				return
			}
			time.Sleep(100 * time.Microsecond)
			got <- env.GetHeartbeatAck().GetSequence()
		}
	}()
	for i := 0; i < total; i++ {
		if err := conn.Send(context.Background(), ack(uint64(i))); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	for i := 0; i < total; i++ {
		select {
		case seq := <-got:
			if seq != uint64(i) {
				t.Fatalf("envelope %d has sequence %d", i, seq)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("envelope %d not written", i)
		}
	}
	select {
	case <-conn.Done():
		t.Fatalf("the channel closed: %v", context.Cause(conn.Context()))
	default:
	}
}

// TestSendStopsOnCallerContext checks that the caller's context still ends
// the wait without closing the channel.
func TestSendStopsOnCallerContext(t *testing.T) {
	t.Parallel()
	h := New()
	conn := h.Register(context.Background(), "device", "org")
	for i := 0; i < outboundQueue; i++ {
		if err := conn.Send(context.Background(), ack(uint64(i))); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := conn.Send(ctx, ack(0)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("send = %v, want the context error", err)
	}
	select {
	case <-conn.Done():
		t.Fatal("a caller timeout closed the channel")
	default:
	}
}

// TestSendRejectsEndedContextWithRoom checks that a Send whose context
// already ended returns the context error and queues nothing, also when the
// outbound queue has room, and leaves the channel open.
func TestSendRejectsEndedContextWithRoom(t *testing.T) {
	t.Parallel()
	h := New()
	conn := h.Register(context.Background(), "device", "org")
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := conn.Send(canceled, ack(1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("send with a canceled context = %v, want context.Canceled", err)
	}
	expired, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	if err := conn.Send(expired, ack(2)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("send with an expired context = %v, want context.DeadlineExceeded", err)
	}
	if n := conn.PendingOutbound(); n != 0 {
		t.Fatalf("queued envelopes = %d, want 0", n)
	}
	select {
	case <-conn.Done():
		t.Fatal("a caller context error closed the channel")
	default:
	}
	// The channel still accepts a Send with a live context.
	if err := conn.Send(context.Background(), ack(3)); err != nil {
		t.Fatalf("send after the rejected sends: %v", err)
	}
}

// gatedDoneContext holds the sender just before its full-queue select.
type gatedDoneContext struct {
	context.Context
	proceed <-chan struct{}
}

func (c gatedDoneContext) Done() <-chan struct{} {
	<-c.proceed
	return c.Context.Done()
}

func TestSendAdmissionAfterFullQueue(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		want error
	}{
		{"cancel while the full-queue wait is pending", context.Canceled},
		{"close before admission", ErrChannelClosed},
		{"cancel after admission", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := New()
				conn := h.Register(t.Context(), "device", "org")
				for i := range outboundQueue {
					if err := conn.Send(t.Context(), ack(uint64(i))); err != nil {
						t.Fatal(err)
					}
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				proceed := make(chan struct{})
				result := make(chan error, 1)
				go func() { result <- conn.Send(gatedDoneContext{ctx, proceed}, ack(outboundQueue)) }()
				synctest.Wait()
				// Free a slot while the producer is still evaluating its
				// select. The slot and cancellation can then both be ready.
				if tc.want == context.Canceled {
					cancel()
				}
				conn.ReceiveOutbound()
				if tc.want == ErrChannelClosed {
					conn.Close(ErrChannelClosed)
				}
				close(proceed)
				if err := <-result; !errors.Is(err, tc.want) {
					t.Fatalf("send = %v, want %v", err, tc.want)
				}
				cancel()
				if tc.want == ErrChannelClosed {
					if got := conn.PendingOutbound(); got != outboundQueue-1 {
						t.Fatalf("pending envelopes = %d, want %d", got, outboundQueue-1)
					}
					return
				}
				// An admitted envelope remains queued after cancellation.
				// A rejected send returns its slot to the next producer.
				if tc.want == context.Canceled {
					if ok, err := h.TrySend(conn.DeviceID, conn.Generation, ack(outboundQueue+1)); err != nil || !ok {
						t.Fatalf("TrySend after cancellation = %v, %v", ok, err)
					}
				}
				for i := 1; i < outboundQueue; i++ {
					env, ok := conn.ReceiveOutbound()
					if !ok || env.GetHeartbeatAck().GetSequence() != uint64(i) {
						t.Fatalf("envelope %d = %v, want the original queued envelope", i, env)
					}
				}
				wantSeq := uint64(outboundQueue)
				if tc.want == context.Canceled {
					wantSeq++
				}
				env, ok := conn.ReceiveOutbound()
				if !ok || env.GetHeartbeatAck().GetSequence() != wantSeq || conn.PendingOutbound() != 0 {
					t.Fatalf("last envelope = %v, want sequence %d and an empty queue", env, wantSeq)
				}
			})
		})
	}
}

// cancelAfterFirstErrContext reports no error on its first Err call and
// context.Canceled on every later call. Send checks the context once before
// it reserves a queue slot and once more inside publish, so this context ends
// exactly between the reservation and the publish.
type cancelAfterFirstErrContext struct {
	context.Context
	errCalls atomic.Int32
}

func (c *cancelAfterFirstErrContext) Err() error {
	if c.errCalls.Add(1) == 1 {
		return nil
	}
	return context.Canceled
}

// TestSendChecksContextAfterReservation checks that a Send whose context ends
// after it reserved a queue slot returns the context error, queues nothing
// and gives the slot back to the next producer.
func TestSendChecksContextAfterReservation(t *testing.T) {
	t.Parallel()
	h := New()
	conn := h.Register(t.Context(), "device", "org")
	// Fill all slots except one, so the fast path reserves the last slot.
	for i := range outboundQueue - 1 {
		if err := conn.Send(t.Context(), ack(uint64(i))); err != nil {
			t.Fatal(err)
		}
	}
	ctx := &cancelAfterFirstErrContext{Context: t.Context()}
	if err := conn.Send(ctx, ack(outboundQueue)); !errors.Is(err, context.Canceled) {
		t.Fatalf("send = %v, want context.Canceled", err)
	}
	if got := ctx.errCalls.Load(); got != 2 {
		t.Fatalf("context Err calls = %d, want 2 (before and after the reservation)", got)
	}
	if got := conn.PendingOutbound(); got != outboundQueue-1 {
		t.Fatalf("pending envelopes = %d, want %d", got, outboundQueue-1)
	}
	select {
	case <-conn.Done():
		t.Fatal("a caller context error closed the channel")
	default:
	}
	// The rejected send released its slot, so the next producer gets it.
	if ok, err := h.TrySend(conn.DeviceID, conn.Generation, ack(outboundQueue+1)); err != nil || !ok {
		t.Fatalf("TrySend after the rejected send = %v, %v", ok, err)
	}
	if got := conn.PendingOutbound(); got != outboundQueue {
		t.Fatalf("pending envelopes = %d, want %d", got, outboundQueue)
	}
}

// TestSendClosedChannelWinsOverEndedContext checks that the channel-closed
// result is unchanged when the caller's context also ended.
func TestSendClosedChannelWinsOverEndedContext(t *testing.T) {
	t.Parallel()
	h := New()
	conn := h.Register(context.Background(), "device", "org")
	conn.Close(errors.New("test close"))
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := conn.Send(canceled, ack(1)); !errors.Is(err, ErrChannelClosed) {
		t.Fatalf("send on a closed channel with a canceled context = %v, want ErrChannelClosed", err)
	}
}

// TestSendWithGuardedAdmissionGuardRejectsUnderHubLock checks that the guard
// runs under the hub lock immediately before the enqueue, that a guard error
// queues no envelope, returns the reserved slot and leaves the channel
// usable, and that a nil guard and a passing guard queue once.
func TestSendWithGuardedAdmissionGuardRejectsUnderHubLock(t *testing.T) {
	t.Parallel()
	h := New()
	conn := h.Register(context.Background(), "device", "org")
	for i := 0; i < outboundQueue-1; i++ {
		if err := conn.Send(context.Background(), ack(uint64(i))); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	errGuard := errors.New("guard rejected")
	var underHubLock bool
	err := h.SendWithGuardedAdmission(context.Background(), conn, ack(100), func(publish func(func() error) error) error {
		return publish(func() error {
			underHubLock = !h.mu.TryLock()
			return errGuard
		})
	})
	if !errors.Is(err, errGuard) {
		t.Fatalf("send with a rejecting guard = %v, want the guard error", err)
	}
	if !underHubLock {
		t.Fatal("the guard did not run under the hub lock")
	}
	if got := len(conn.out); got != outboundQueue-1 {
		t.Fatalf("queued envelopes after the rejection = %d, want %d", got, outboundQueue-1)
	}
	if got := len(conn.occupied); got != outboundQueue-1 {
		t.Fatalf("reserved slots after the rejection = %d, want %d", got, outboundQueue-1)
	}

	// The returned slot is reusable, with and without a passing guard.
	guardCalls := 0
	if err := h.SendWithGuardedAdmission(context.Background(), conn, ack(101), func(publish func(func() error) error) error {
		return publish(func() error { guardCalls++; return nil })
	}); err != nil {
		t.Fatalf("send with a passing guard after the rejection: %v", err)
	}
	if guardCalls != 1 || len(conn.out) != outboundQueue {
		t.Fatalf("guard calls = %d, queued = %d; want 1 and %d", guardCalls, len(conn.out), outboundQueue)
	}
	select {
	case <-conn.Done():
		t.Fatalf("the channel closed: %v", context.Cause(conn.Context()))
	default:
	}

	// SendWithAdmission has no guard and still publishes once.
	conn2 := h.Register(context.Background(), "device2", "org")
	if err := h.SendWithAdmission(context.Background(), conn2, ack(1), func(publish func() error) error { return publish() }); err != nil {
		t.Fatalf("send without a guard: %v", err)
	}
	if len(conn2.out) != 1 {
		t.Fatalf("queued envelopes without a guard = %d, want 1", len(conn2.out))
	}
}

// TestSaturatedCloseKeepsReplacement checks that the saturation close of an
// old channel leaves its replacement current.
func TestSaturatedCloseKeepsReplacement(t *testing.T) {
	t.Parallel()
	h := New()
	h.QueueFullWait = 20 * time.Millisecond
	old := h.Register(context.Background(), "device", "org")
	for i := 0; i < outboundQueue; i++ {
		if err := old.Send(context.Background(), ack(uint64(i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := saturatedSend(t, old, ack(outboundQueue)); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("send on a full queue = %v, want ErrQueueFull", err)
	}
	if cause := context.Cause(old.Context()); !errors.Is(cause, ErrQueueFull) {
		t.Fatalf("close cause before replacement = %v, want ErrQueueFull", cause)
	}

	replacement := h.Register(context.Background(), "device", "org")
	if h.Unregister(old) {
		t.Fatal("the old channel counted as current")
	}
	if h.Get("device") != replacement {
		t.Fatal("the replacement is not current")
	}
	select {
	case <-replacement.Done():
		t.Fatalf("the replacement closed: %v", context.Cause(replacement.Context()))
	default:
	}
	if cause := context.Cause(old.Context()); !errors.Is(cause, ErrQueueFull) {
		t.Fatalf("close cause after stale unregister = %v, want ErrQueueFull", cause)
	}
}

// ownershipLock is a stand-in for the lease's ownership lock: admit runs fn
// under the lock, like Lease.WhileHeld.
type ownershipLock struct {
	mu      sync.Mutex
	entered chan struct{}
}

func (o *ownershipLock) admit(fn func()) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	close(o.entered)
	fn()
	return true
}

// TestRegisterAdmittedWaitsForFenceOutsideOwnershipLock checks that an
// admission that waits for the device fence, which IfNoChannel holds across
// database I/O, does not hold the ownership lock while it waits, and that
// it registers the channel under the lock after the fence is free.
func TestRegisterAdmittedWaitsForFenceOutsideOwnershipLock(t *testing.T) {
	t.Parallel()
	h := New()
	own := &ownershipLock{entered: make(chan struct{})}

	inFn := make(chan struct{})
	releaseFn := make(chan struct{})
	fnDone := make(chan struct{})
	var registrarDone chan struct{}
	// Cleanup releases the fence before waiting for the workers that started.
	release := sync.OnceFunc(func() { close(releaseFn) })
	t.Cleanup(func() {
		release()
		for name, done := range map[string]chan struct{}{"fence holder": fnDone, "registrar": registrarDone} {
			if done == nil {
				continue
			}
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Errorf("the %s goroutine did not finish after the device fence was released", name)
			}
		}
	})
	go func() {
		defer close(fnDone)
		h.IfNoChannel("dev", func() {
			close(inFn)
			<-releaseFn
		})
	}()
	select {
	case <-inFn:
	case <-fnDone:
		t.Fatal("IfNoChannel returned before entering the fence callback")
	case <-time.After(10 * time.Second):
		t.Fatal("IfNoChannel did not enter the fence callback within 10 seconds")
	}

	registered := make(chan *Conn, 1)
	registrarDone = make(chan struct{})
	go func() {
		defer close(registrarDone)
		c, err := h.RegisterAdmitted(context.Background(), "dev", "org", own.admit)
		if err != nil {
			t.Errorf("register channel: %v", err)
		}
		registered <- c
	}()

	// The admission waits for the fence; the ownership lock stays free for
	// the lease renewal and the loss transition, and fn was not run.
	deadline := time.After(10 * time.Second)
	for {
		h.mu.Lock()
		refs := h.fences["dev"].refs
		h.mu.Unlock()
		if refs == 2 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("the admission did not wait for the device fence")
		case <-time.After(time.Millisecond):
		}
	}
	if !own.mu.TryLock() {
		t.Fatal("the ownership lock is held while the admission waits for the device fence")
	}
	own.mu.Unlock()
	select {
	case <-own.entered:
		t.Fatal("admit ran while the device fence was held")
	default:
	}
	if h.Get("dev") != nil {
		t.Fatal("a channel was registered while the device fence was held")
	}

	release()
	select {
	case c := <-registered:
		if c == nil || h.Get("dev") != c {
			t.Fatalf("the admission did not register its channel: %v", c)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the admission did not finish after the device fence was released")
	}
}

// TestRegisterAdmittedRefusedLeavesHubUnchanged checks that a refused
// admission registers nothing and releases the device fence.
func TestRegisterAdmittedRefusedLeavesHubUnchanged(t *testing.T) {
	t.Parallel()
	h := New()
	old := h.Register(context.Background(), "dev", "org")
	if c, err := h.RegisterAdmitted(context.Background(), "dev", "org", func(func()) bool { return false }); c != nil || err != nil {
		t.Fatalf("a refused admission returned channel %v, error %v", c, err)
	}
	if h.Get("dev") != old || old.Context().Err() != nil {
		t.Fatal("a refused admission changed the registered channel")
	}
	if len(h.fences) != 0 {
		t.Fatal("a refused admission kept the device fence")
	}
	if !h.IfNoChannel("other", func() {}) {
		t.Fatal("the fence of another device is blocked")
	}
}

func TestRegisterAdmittedCanceledBehindFenceKeepsCurrentChannel(t *testing.T) {
	t.Parallel()
	h := New()
	old := h.Register(t.Context(), "dev", "org")
	release := sync.OnceFunc(h.lockDevice("dev"))
	t.Cleanup(release)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type registration struct {
		conn     *Conn
		err      error
		admitted bool
	}
	result := make(chan registration, 1)
	go func() {
		var admitted bool
		c, err := h.RegisterAdmitted(ctx, "dev", "org", func(register func()) bool {
			admitted = true
			register()
			return true
		})
		result <- registration{c, err, admitted}
	}()
	deadline := time.After(5 * time.Second)
	for {
		h.mu.Lock()
		waiting := h.fences["dev"].refs == 2
		h.mu.Unlock()
		if waiting {
			break
		}
		select {
		case <-deadline:
			t.Fatal("the replacement did not wait for the device fence")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	release()
	select {
	case got := <-result:
		if got.admitted || got.conn != nil || !errors.Is(got.err, context.Canceled) {
			t.Fatalf("canceled registration reached lease admission: %t, channel: %v, error: %v", got.admitted, got.conn, got.err)
		}
	case <-deadline:
		t.Fatal("the canceled admission did not return")
	}
	if h.Get("dev") != old || old.Context().Err() != nil {
		t.Fatal("canceled admission changed the current channel")
	}
	current, err := h.RegisterAdmitted(t.Context(), "dev", "org", func(register func()) bool {
		register()
		return true
	})
	if err != nil || current == nil || h.Get("dev") != current || old.Context().Err() == nil {
		t.Fatalf("live admission failed to replace the current channel: %v", err)
	}
}

// TestReserveAfterTimeoutTakesFreedSlot checks that the decision after the
// queue-full wait takes a slot that the writer freed at the deadline and
// keeps the channel open.
func TestReserveAfterTimeoutTakesFreedSlot(t *testing.T) {
	t.Parallel()
	h := New()
	conn := h.Register(context.Background(), "device", "org")
	for i := 0; i < outboundQueue-1; i++ {
		if err := conn.Send(context.Background(), ack(uint64(i))); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	if err := conn.reserveAfterTimeout(context.Background()); err != nil {
		t.Fatalf("reserve with one free slot = %v, want nil", err)
	}
	if got := len(conn.occupied); got != outboundQueue {
		t.Fatalf("occupied slots = %d, want %d", got, outboundQueue)
	}
	select {
	case <-conn.Done():
		t.Fatal("a reserved slot closed the channel")
	default:
	}
}

// TestReserveAfterTimeoutClosesFullQueue checks that the decision closes the
// channel with ErrQueueFull when no slot is free.
func TestReserveAfterTimeoutClosesFullQueue(t *testing.T) {
	t.Parallel()
	h := New()
	conn := h.Register(context.Background(), "device", "org")
	for i := 0; i < outboundQueue; i++ {
		if err := conn.Send(context.Background(), ack(uint64(i))); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	if err := conn.reserveAfterTimeout(context.Background()); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("reserve on a full queue = %v, want ErrQueueFull", err)
	}
	if cause := context.Cause(conn.Context()); !errors.Is(cause, ErrQueueFull) {
		t.Fatalf("close cause = %v, want ErrQueueFull", cause)
	}
}

// TestReserveAfterTimeoutLeavesNoSlotOnEndedSend checks that a closed channel
// or an ended caller context wins over a free slot and takes no slot.
func TestReserveAfterTimeoutLeavesNoSlotOnEndedSend(t *testing.T) {
	t.Parallel()
	h := New()
	conn := h.Register(context.Background(), "device", "org")
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := conn.reserveAfterTimeout(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("reserve with a canceled context = %v, want context.Canceled", err)
	}
	conn.Close(errors.New("test close"))
	if err := conn.reserveAfterTimeout(context.Background()); !errors.Is(err, ErrChannelClosed) {
		t.Fatalf("reserve on a closed channel = %v, want ErrChannelClosed", err)
	}
	if got := len(conn.occupied); got != 0 {
		t.Fatalf("occupied slots = %d, want 0", got)
	}
	if n := conn.PendingOutbound(); n != 0 {
		t.Fatalf("queued envelopes = %d, want 0", n)
	}
}

// TestLockRejectsClosedChannelAndReleasesGate checks that a lock request on a
// closed channel with a live caller context and a free gate fails with
// ErrChannelClosed even when the gate case wins the select, and that the gate
// stays available afterwards.
func TestLockRejectsClosedChannelAndReleasesGate(t *testing.T) {
	t.Parallel()
	h := New()
	conn := h.Register(context.Background(), "device", "org")
	conn.Close(errors.New("closed"))
	locks := map[string]func(context.Context) (func(), error){
		"config":  conn.LockConfig,
		"updates": conn.LockUpdates,
	}
	for name, lock := range locks {
		// The select picks at random among ready cases, so repeat to reach
		// the gate case with high probability.
		for range 200 {
			unlock, err := lock(t.Context())
			if unlock != nil || !errors.Is(err, ErrChannelClosed) {
				t.Fatalf("%s lock on a closed channel = %v, %v; want ErrChannelClosed", name, unlock != nil, err)
			}
		}
	}
	// The gates must be free: a direct send succeeds without blocking.
	for name, gate := range map[string]chan struct{}{"config": conn.configLock, "updates": conn.updateLock} {
		select {
		case gate <- struct{}{}:
			<-gate
		default:
			t.Fatalf("%s gate was not released after the rejected lock", name)
		}
	}
}

// TestLockWaiterResumesOnClosureAfterRelease stages the closure and the
// release before a waiting caller resumes and expects ErrChannelClosed.
func TestLockWaiterResumesOnClosureAfterRelease(t *testing.T) {
	t.Parallel()
	h := New()
	conn := h.Register(context.Background(), "device", "org")
	unlock, err := conn.LockConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		u, err := conn.LockConfig(t.Context())
		if err == nil {
			u()
		}
		result <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for conn.ConfigLockWaiters() != 1 {
		if time.Now().After(deadline) {
			t.Fatal("the waiter did not reach the lock")
		}
		time.Sleep(time.Millisecond)
	}
	conn.Close(errors.New("closed"))
	unlock()
	select {
	case err := <-result:
		if !errors.Is(err, ErrChannelClosed) {
			t.Fatalf("waiter error = %v, want ErrChannelClosed", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the waiter did not return")
	}
}

// TestLockLiveChannelStillSerializes checks that a live channel still hands
// the lock to one holder at a time.
func TestLockLiveChannelStillSerializes(t *testing.T) {
	t.Parallel()
	h := New()
	conn := h.Register(context.Background(), "device", "org")
	unlock, err := conn.LockUpdates(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if u, err := conn.LockUpdates(ctx); err == nil {
		u()
		t.Fatal("second holder acquired the held lock")
	}
	unlock()
	u, err := conn.LockUpdates(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	u()
}

func TestWaitersRefuseDeliveryAfterTheirLimit(t *testing.T) {
	t.Parallel()
	w := NewWaiters[string, int]()

	expired := false
	ch := w.Register("in-time")
	w.LimitDelivery("in-time", func() bool { return expired })
	if !w.Deliver("in-time", 1) {
		t.Fatal("a delivery before the limit was refused")
	}
	// The limit applies to the delivery: a waiter that gives up later still
	// finds the accepted value.
	expired = true
	w.Cancel("in-time")
	select {
	case v := <-ch:
		if v != 1 {
			t.Fatalf("value = %d, want 1", v)
		}
	default:
		t.Fatal("the accepted value is not in the channel")
	}

	late := w.Register("late")
	w.LimitDelivery("late", func() bool { return expired })
	if w.Deliver("late", 2) {
		t.Fatal("a delivery after the limit was accepted")
	}
	expired = false
	if w.Deliver("late", 3) {
		t.Fatal("a refused waiter accepted a later value")
	}
	select {
	case v := <-late:
		t.Fatalf("the refused waiter received %d", v)
	default:
	}

	// A limit for a key without a waiter is ignored.
	w.LimitDelivery("gone", func() bool { return false })
	if w.Deliver("gone", 4) {
		t.Fatal("a delivery without a waiter was accepted")
	}
}

// TestSendIfGuardRunsAfterTheQueueWait checks that the guard of SendIf is
// evaluated after the send got its slot from a full queue, and that a refusal
// queues nothing, gives the slot back and keeps the channel open.
func TestSendIfGuardRunsAfterTheQueueWait(t *testing.T) {
	t.Parallel()
	h := New()
	h.QueueFullWait = 30 * time.Second
	conn := h.Register(t.Context(), "device", "org")
	for i := range outboundQueue {
		if err := conn.Send(t.Context(), ack(uint64(i))); err != nil {
			t.Fatal(err)
		}
	}
	var allowed atomic.Bool
	allowed.Store(true)
	var guardCalls atomic.Int32
	waiting := make(chan struct{})
	conn.SetQueueFullWaitHook(func() { close(waiting) })
	result := make(chan error, 1)
	go func() {
		result <- conn.SendIf(t.Context(), ack(outboundQueue), func() bool {
			guardCalls.Add(1)
			return allowed.Load()
		})
	}()
	<-waiting
	if got := guardCalls.Load(); got != 0 {
		t.Fatalf("guard calls while the send waits for room = %d, want 0", got)
	}
	// The authorization ends while the send waits; the writer then frees a slot.
	allowed.Store(false)
	if _, ok := conn.ReceiveOutbound(); !ok {
		t.Fatal("the channel closed")
	}
	select {
	case err := <-result:
		if !errors.Is(err, ErrSendRefused) {
			t.Fatalf("send = %v, want ErrSendRefused", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the send did not finish after the writer freed a slot")
	}
	if got := guardCalls.Load(); got != 1 {
		t.Fatalf("guard calls = %d, want 1", got)
	}
	if got := conn.PendingOutbound(); got != outboundQueue-1 {
		t.Fatalf("pending envelopes = %d, want %d: the refused envelope was queued", got, outboundQueue-1)
	}
	select {
	case <-conn.Done():
		t.Fatalf("a refused send closed the channel: %v", context.Cause(conn.Context()))
	default:
	}
	// The refused send gave its slot back, so the next producer gets it.
	if err := conn.SendIf(t.Context(), ack(outboundQueue+1), func() bool { return true }); err != nil {
		t.Fatalf("send after the refusal = %v", err)
	}
	if got := conn.PendingOutbound(); got != outboundQueue {
		t.Fatalf("pending envelopes = %d, want %d", got, outboundQueue)
	}
}

// TestSendIfDeliversWhenTheGuardAllows checks that SendIf with a passing or a
// nil guard queues the envelope in order, like Send.
func TestSendIfDeliversWhenTheGuardAllows(t *testing.T) {
	t.Parallel()
	h := New()
	conn := h.Register(t.Context(), "device", "org")
	if err := conn.SendIf(t.Context(), ack(1), func() bool { return true }); err != nil {
		t.Fatal(err)
	}
	if err := conn.SendIf(t.Context(), ack(2), nil); err != nil {
		t.Fatal(err)
	}
	for _, want := range []uint64{1, 2} {
		env, ok := conn.ReceiveOutbound()
		if !ok || env.GetHeartbeatAck().GetSequence() != want {
			t.Fatalf("received %v, %v, want sequence %d", env, ok, want)
		}
	}
}

// TestHoldDevicesBlocksRegistrationAndReportsIt checks that HoldDevices keeps
// a channel of a held device from registering until fn returns, and that
// connected reports the registration that waits behind the fence, a
// registered channel, and neither for an idle device.
func TestHoldDevicesBlocksRegistrationAndReportsIt(t *testing.T) {
	t.Parallel()
	h := New()
	existing := h.Register(context.Background(), "has-channel", "org")
	if existing == nil {
		t.Fatal("the first registration failed")
	}

	registered := make(chan *Conn, 1)
	held := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- h.HoldDevices([]string{"waiting", "has-channel", "idle", "waiting"}, func(connected func(string) bool) error {
			close(held)
			go func() { registered <- h.Register(context.Background(), "waiting", "org") }()
			for h.RegisteringCount("waiting") == 0 {
				time.Sleep(time.Millisecond)
			}
			for id, want := range map[string]bool{"waiting": true, "has-channel": true, "idle": false} {
				if got := connected(id); got != want {
					t.Errorf("connected(%q) = %t, want %t", id, got, want)
				}
			}
			select {
			case <-registered:
				t.Error("a channel registered while the device was held")
			case <-time.After(20 * time.Millisecond):
			}
			<-release
			return nil
		})
	}()
	<-held
	// A device outside the held set registers at once.
	if h.Register(context.Background(), "other", "org") == nil {
		t.Error("a device outside the held set did not register")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	select {
	case c := <-registered:
		if c == nil {
			t.Fatal("the held registration failed")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the registration did not finish after HoldDevices returned")
	}
	if n := h.RegisteringCount("waiting"); n != 0 {
		t.Errorf("RegisteringCount after the registration = %d, want 0", n)
	}
	if len(h.fences) != 0 {
		t.Errorf("the hub keeps %d idle fences", len(h.fences))
	}
}

// TestHoldDevicesOverlappingSetsDoNotDeadlock runs calls whose sets list
// the same devices in opposite orders. They take the fences in sorted order,
// so none waits for another in a cycle.
func TestHoldDevicesOverlappingSetsDoNotDeadlock(t *testing.T) {
	t.Parallel()
	h := New()
	var wg sync.WaitGroup
	for i := range 8 {
		ids := []string{"a", "b", "c"}
		if i%2 == 1 {
			ids = []string{"c", "b", "a"}
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				_ = h.HoldDevices(ids, func(func(string) bool) error { return nil })
			}
		}()
	}
	finished := make(chan struct{})
	go func() { wg.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(10 * time.Second):
		t.Fatal("overlapping HoldDevices calls did not finish")
	}
}
