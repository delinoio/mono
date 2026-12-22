// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// stepClock is a Clock that a test moves by hand: the wall reading and the
// monotonic reading change only when the test changes them, independently of
// each other, so a test can step the wall clock without monotonic time
// passing and the other way round.
type stepClock struct {
	wallNanos atomic.Int64
	monoNanos atomic.Int64
}

func newStepClock() *stepClock {
	k := &stepClock{}
	k.wallNanos.Store(time.Date(2026, time.November, 23, 12, 0, 0, 0, time.UTC).UnixNano())
	return k
}

func (k *stepClock) Now() time.Time         { return time.Unix(0, k.wallNanos.Load()) }
func (k *stepClock) Elapsed() time.Duration { return time.Duration(k.monoNanos.Load()) }

// stepWall moves the wall clock by d (negative d moves it back); monotonic
// time does not move.
func (k *stepClock) stepWall(d time.Duration) { k.wallNanos.Add(int64(d)) }

// advance moves monotonic time by d and the wall clock with it, like time
// that passes normally.
func (k *stepClock) advance(d time.Duration) {
	k.monoNanos.Add(int64(d))
	k.wallNanos.Add(int64(d))
}

// The writer checks the keepalive threshold every Keepalive/3. The idle timer
// fires IdleTimeout after the connection opened and then again at the remaining
// time. The stepClock controls whether the thresholds are reached when those
// checks run.
var stepLimits = Limits{
	StreamBuffer:       datapath.MinWindowSize,
	MaxStreamsPerConn:  4,
	MaxStreamsPerGrant: 4,
	Keepalive:          30 * time.Millisecond,
	IdleTimeout:        500 * time.Millisecond,
}

// stepWallDeltas are a forward and a backward wall-clock step, each far
// larger than the thresholds.
var stepWallDeltas = map[string]time.Duration{
	"forward":  time.Hour,
	"backward": -time.Hour,
}

// stepSettle is how long a test waits to show that a timer did not fire. The
// keepalive ticker fires every 10 ms, so a keepalive that the clock reading
// allowed would have been sent many times by then.
const stepSettle = 150 * time.Millisecond

const stepShutdownTimeout = 2 * time.Second

// stepConn is a running connection on a stepClock. recvCh feeds its recv and
// sent receives the frames that its send wrote.
type stepConn struct {
	c   *Conn
	clk *stepClock
	// done holds the result of Run, which one reader takes; finished closes
	// when Run returned and is the same channel as done.finished.
	done     *runResult
	finished <-chan struct{}
	recvCh   chan *ownsandv1.DataFrame
	sent     chan *ownsandv1.DataFrame
}

func runStepConn(t *testing.T, limits Limits) *stepConn {
	t.Helper()
	return runStepConnWithSend(t, limits, nil)
}

func runStepConnWithSend(t *testing.T, limits Limits, wrapSend func(func(*ownsandv1.DataFrame) error) func(*ownsandv1.DataFrame) error) *stepConn {
	t.Helper()
	clk := newStepClock()
	c := NewConnWithClock(context.Background(), "device", 1, limits, clk)
	sc := &stepConn{c: c, clk: clk, recvCh: make(chan *ownsandv1.DataFrame), sent: make(chan *ownsandv1.DataFrame, 64)}
	recv := func() (*ownsandv1.DataFrame, error) {
		select {
		case f := <-sc.recvCh:
			return f, nil
		case <-c.Done():
			return nil, c.Err()
		}
	}
	stop := make(chan struct{})
	c.SetSendInterrupt(func() error {
		close(stop)
		return nil
	})
	send := func(f *ownsandv1.DataFrame) error {
		select {
		case sc.sent <- f:
			return nil
		case <-stop:
			return c.Err()
		}
	}
	if wrapSend != nil {
		send = wrapSend(send)
	}
	done := newRunResult()
	finished := done.finished
	go func() { done.publish(c.Run(recv, send)) }()
	sc.done, sc.finished = done, finished
	t.Cleanup(func() {
		c.Close(errors.New("test done"))
		select {
		case <-finished:
		case <-time.After(stepShutdownTimeout):
			t.Error("clock-step connection did not finish after close")
		}
	})
	return sc
}

func TestClockStepFixtureStopsBlockedWriter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		blockedFrame := stepKeepaliveFrame()
		entered := make(chan struct{})
		sendResult := make(chan error, 1)
		returnSend := make(chan struct{})
		allowReturn := sync.OnceFunc(func() { close(returnSend) })
		defer allowReturn()

		sc := runStepConnWithSend(t, stepLimits, func(send func(*ownsandv1.DataFrame) error) func(*ownsandv1.DataFrame) error {
			return func(f *ownsandv1.DataFrame) error {
				if f != blockedFrame {
					return send(f)
				}
				close(entered)
				err := send(f)
				sendResult <- err
				<-returnSend
				return err
			}
		})
		defer func() {
			if t.Failed() {
				// Free one slot on failure so a broken interrupt cannot strand the send.
				sc.c.Close(errors.New("test failed"))
				select {
				case <-sc.sent:
				default:
				}
			}
		}()

		sc.awaitFrame(t) // supported frame kinds
		filler := stepKeepaliveFrame()
		for range cap(sc.sent) {
			if err := sc.c.enqueue(t.Context(), filler); err != nil {
				t.Fatal(err)
			}
		}
		if err := sc.c.enqueue(t.Context(), blockedFrame); err != nil {
			t.Fatal(err)
		}
		awaitSendEntry(t, entered, sc.done)
		synctest.Wait()
		if len(sc.sent) != cap(sc.sent) {
			t.Fatalf("capture holds %d frames, want %d", len(sc.sent), cap(sc.sent))
		}
		select {
		case err := <-sendResult:
			t.Fatalf("send returned %v while capture was full and the connection was open", err)
		default:
		}

		cause := errors.New("close with a full capture channel")
		sc.c.Close(cause)
		select {
		case err := <-sendResult:
			if err != cause {
				t.Fatalf("blocked send returned %v, want %v", err, cause)
			}
		case <-time.After(stepShutdownTimeout):
			t.Fatal("closing the connection did not release the blocked send")
		}

		// Even after the fallback grace period, Run must wait for the writer.
		time.Sleep(2 * writerGrace)
		synctest.Wait()
		select {
		case <-sc.finished:
			t.Fatal("Run finished before the writer could return from send")
		default:
		}
		allowReturn()
		select {
		case <-sc.finished:
			if err := <-sc.done.result; err != cause {
				t.Fatalf("Run returned %v, want %v", err, cause)
			}
		case <-time.After(stepShutdownTimeout):
			t.Fatal("Run did not finish after the blocked send returned")
		}
	})
}

// awaitFrame returns the next frame that the connection sent, or fails.
func (sc *stepConn) awaitFrame(t *testing.T) *ownsandv1.DataFrame {
	t.Helper()
	select {
	case f := <-sc.sent:
		return f
	case err := <-sc.done.result:
		t.Fatalf("Run returned %v before it sent a frame", err)
	case <-time.After(2 * time.Second):
		t.Fatal("no frame sent within 2s")
	}
	return nil
}

func isStepKeepalive(f *ownsandv1.DataFrame) bool {
	_, ok := f.GetPayload().(*ownsandv1.DataFrame_RelayKeepalive)
	return ok
}

// expectNoFrame fails when the connection sends a frame within stepSettle.
func (sc *stepConn) expectNoFrame(t *testing.T, why string) {
	t.Helper()
	select {
	case f := <-sc.sent:
		t.Fatalf("%s: connection sent %T", why, f.GetPayload())
	case <-time.After(stepSettle):
	}
}

// expectRunning fails when Run returns within stepSettle.
func (sc *stepConn) expectRunning(t *testing.T, why string) {
	t.Helper()
	select {
	case err := <-sc.done.result:
		t.Fatalf("%s: Run returned %v", why, err)
	case <-time.After(stepSettle):
	}
}

// awaitStoredSend waits for the writer to send f and record its monotonic time.
// Call it inside the synctest bubble that runs the writer.
func (sc *stepConn) awaitStoredSend(t *testing.T, f *ownsandv1.DataFrame, allowDueKeepalive bool) {
	t.Helper()
	want := sc.clk.Elapsed()
	if err := sc.c.enqueue(t.Context(), f); err != nil {
		t.Fatal(err)
	}
	got := sc.awaitFrame(t)
	if allowDueKeepalive && got != f && isStepKeepalive(got) {
		got = sc.awaitFrame(t)
	}
	if got != f {
		t.Fatalf("sent frame %p (%T), want queued frame %p (%T)", got, got.GetPayload(), f, f.GetPayload())
	}
	// The send callback reports the frame before the writer stores lastSend.
	synctest.Wait()
	if got := time.Duration(sc.c.lastSend.Load()); got != want {
		t.Fatalf("lastSend = %v, want %v for the queued frame", got, want)
	}
}

// deliver hands a frame to the connection and waits until the receive time
// for the current monotonic reading is recorded.
func (sc *stepConn) deliver(t *testing.T, f *ownsandv1.DataFrame) {
	t.Helper()
	select {
	case sc.recvCh <- f:
	case <-time.After(2 * time.Second):
		t.Fatal("the connection did not take a received frame within 2s")
	}
	awaitStepValue(t, "lastRecv", &sc.c.lastRecv, int64(sc.clk.Elapsed()))
}

// deliverInBubble is deliver for a lockstep test. It waits with synctest.Wait,
// which lets no fake time pass, so the bubble's time stays level with the
// stepClock.
func (sc *stepConn) deliverInBubble(t *testing.T, f *ownsandv1.DataFrame) {
	t.Helper()
	select {
	case sc.recvCh <- f:
	case <-time.After(2 * time.Second):
		t.Fatal("the connection did not take a received frame within 2s")
	}
	synctest.Wait()
	if got, want := time.Duration(sc.c.lastRecv.Load()), sc.clk.Elapsed(); got != want {
		t.Fatalf("lastRecv = %v, want %v for the received frame", got, want)
	}
}

func awaitStepValue(t *testing.T, name string, v *atomic.Int64, want int64) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for v.Load() != want {
		if time.Now().After(deadline) {
			t.Fatalf("%s = %d, want %d within 2s", name, v.Load(), want)
		}
		time.Sleep(time.Millisecond)
	}
}

func stepKeepaliveFrame() *ownsandv1.DataFrame {
	return datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{})
}

// elapse moves the stepClock and the bubble's fake time forward together in
// 1ms steps, so a timer that fires reads the clock value of the moment at which
// it fires. d must be a whole number of milliseconds. It discards the frames
// that the connection sends, so keepalives cannot fill the capture channel.
func (sc *stepConn) elapse(d time.Duration) {
	for range d / time.Millisecond {
		sc.clk.advance(time.Millisecond)
		time.Sleep(time.Millisecond)
		synctest.Wait()
		for len(sc.sent) > 0 {
			<-sc.sent
		}
	}
}

// expectIdleBoundary checks the idle boundary against the monotonic clock. The
// connection must be open IdleTimeout-1ms after the last received frame, and
// Run must have returned ErrIdle at exactly IdleTimeout. The wall clock steps
// by wallDelta at the start of the count, so every idle check during the count
// reads the stepped wall clock. Call it inside the synctest bubble that runs
// the connection, at the fake time of the last received frame.
func (sc *stepConn) expectIdleBoundary(t *testing.T, wallDelta time.Duration) {
	t.Helper()
	timeout := stepLimits.IdleTimeout
	// Let the connection's goroutines arm their timers before time moves.
	synctest.Wait()
	sc.clk.stepWall(wallDelta)

	sc.elapse(timeout - time.Millisecond)
	sc.expectOpen(t, "1ms before the idle timeout")

	sc.elapse(time.Millisecond)
	// elapse already let the connection finish, so this receive must not wait:
	// any more fake time would hide a late close.
	select {
	case err := <-sc.done.result:
		if !errors.Is(err, ErrIdle) {
			t.Fatalf("Run = %v, want ErrIdle", err)
		}
	default:
		t.Fatal("the connection is still open at the idle timeout")
	}
}

// awaitIdleCheck waits until the idle timer has run on the current clock
// readings. The timer waits on the bubble's fake time, which the stepClock
// does not drive, so the wait sleeps for longer than IdleTimeout. A timer that
// found the deadline not reached has restarted for the remaining time, which
// is shorter than IdleTimeout, and fires again within that sleep.
func (sc *stepConn) awaitIdleCheck() {
	time.Sleep(stepLimits.IdleTimeout + time.Millisecond)
	synctest.Wait()
}

// expectOpen fails when Run returned. The caller has already waited for the
// connection to settle, so no fake time has to pass here.
func (sc *stepConn) expectOpen(t *testing.T, why string) {
	t.Helper()
	select {
	case err := <-sc.done.result:
		t.Fatalf("%s: Run returned %v", why, err)
	default:
	}
}

// TestIdleCloseIgnoresWallClockSteps checks that a wall-clock step moves the
// idle close neither earlier nor later: only monotonic time counts, and the
// close happens at IdleTimeout of monotonic time.
func TestIdleCloseIgnoresWallClockSteps(t *testing.T) {
	for name, delta := range stepWallDeltas {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				sc := runStepConn(t, stepLimits)
				sc.awaitFrame(t) // supported frame kinds
				sc.expectIdleBoundary(t, delta)
			})
		})
	}
}

// TestIdleCloseWithoutMonotonicProgressIgnoresWallClockSteps checks that a
// wall step alone, however large, never closes the connection.
func TestIdleCloseWithoutMonotonicProgressIgnoresWallClockSteps(t *testing.T) {
	for name, delta := range stepWallDeltas {
		t.Run(name, func(t *testing.T) {
			// The idle timer fires IdleTimeout after the connection opened, so
			// the test runs past that point on fake time.
			synctest.Test(t, func(t *testing.T) {
				sc := runStepConn(t, stepLimits)
				sc.awaitFrame(t)
				sc.clk.stepWall(delta)
				sc.awaitIdleCheck()
				sc.expectRunning(t, "only the wall clock moved")
			})
		})
	}
}

// TestReceiveResetsIdleTimerOnMonotonicTime checks that a received frame
// restarts the idle count, also across a wall-clock step, and that the count
// then ends exactly IdleTimeout after that frame.
func TestReceiveResetsIdleTimerOnMonotonicTime(t *testing.T) {
	for name, delta := range stepWallDeltas {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				sc := runStepConn(t, stepLimits)
				sc.awaitFrame(t)
				// Let the connection's goroutines arm their timers first.
				synctest.Wait()
				// Run the clock to 1ms before the idle timeout, so a count
				// that the frame did not restart would end 1ms later.
				sc.elapse(stepLimits.IdleTimeout - time.Millisecond)
				sc.expectOpen(t, "1ms before the idle timeout since the connection opened")
				sc.deliverInBubble(t, stepKeepaliveFrame())
				// The count from the opening ends 1ms from now. The frame
				// moved the deadline to IdleTimeout after this reading.
				sc.expectIdleBoundary(t, delta)
			})
		})
	}
}

// TestKeepaliveIgnoresWallClockSteps checks that a wall-clock step neither
// sends a keepalive early nor delays it.
func TestKeepaliveIgnoresWallClockSteps(t *testing.T) {
	limits := stepLimits
	limits.IdleTimeout = time.Hour
	for name, delta := range stepWallDeltas {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				sc := runStepConn(t, limits)
				sc.awaitFrame(t)
				synctest.Wait()

				// Leave a due timer keepalive in the fixture's sent channel.
				sc.clk.advance(time.Second)
				time.Sleep(limits.Keepalive / 3)
				synctest.Wait()
				if len(sc.sent) != 1 {
					t.Fatalf("sent %d frames after the keepalive became due, want 1", len(sc.sent))
				}
				// Give the queued frame its own monotonic send time.
				sc.clk.advance(time.Nanosecond)
				sc.awaitStoredSend(t, stepKeepaliveFrame(), true)
				sc.clk.stepWall(delta)
				sc.expectNoFrame(t, "no monotonic time passed since the last send")
				sc.clk.advance(limits.Keepalive)
				if f := sc.awaitFrame(t); !isStepKeepalive(f) {
					t.Fatalf("frame = %T, want a keepalive", f.GetPayload())
				}
			})
		})
	}
}

// TestSendResetsKeepaliveTimerOnMonotonicTime checks that a send restarts the
// keepalive count.
func TestSendResetsKeepaliveTimerOnMonotonicTime(t *testing.T) {
	limits := stepLimits
	limits.IdleTimeout = time.Hour
	synctest.Test(t, func(t *testing.T) {
		sc := runStepConn(t, limits)
		sc.awaitFrame(t)
		synctest.Wait()
		sc.clk.advance(limits.Keepalive / 2)
		sc.awaitStoredSend(t, stepKeepaliveFrame(), false)
		sc.clk.advance(limits.Keepalive * 4 / 5)
		sc.expectNoFrame(t, "80% of the keepalive interval since the last send")
		sc.awaitStoredSend(t, stepKeepaliveFrame(), false)
		sc.clk.advance(limits.Keepalive * 4 / 5)
		// 160% of the keepalive interval since the first send, 80% since the
		// second.
		sc.expectNoFrame(t, "the second send restarted the keepalive count")
		sc.clk.advance(limits.Keepalive * 4 / 5)
		if f := sc.awaitFrame(t); !isStepKeepalive(f) {
			t.Fatalf("frame = %T, want a keepalive", f.GetPayload())
		}
	})
}

// TestTimerKeepaliveRestartsOutboundIdleInterval checks that an automatic
// keepalive from the writer's timer restarts the outbound idle interval on its
// own. No ordinary frame is sent between the keepalives, because an ordinary
// send would store lastSend itself and hide a missing refresh.
func TestTimerKeepaliveRestartsOutboundIdleInterval(t *testing.T) {
	limits := stepLimits
	limits.IdleTimeout = time.Hour
	synctest.Test(t, func(t *testing.T) {
		sc := runStepConn(t, limits)
		sc.awaitFrame(t)
		synctest.Wait()

		// Make the first timer keepalive due and let the ticker send it.
		sc.clk.advance(limits.Keepalive)
		time.Sleep(stepSettle)
		synctest.Wait()
		if f := sc.awaitFrame(t); !isStepKeepalive(f) {
			t.Fatalf("frame = %T, want the timer keepalive", f.GetPayload())
		}
		synctest.Wait()
		if got, want := time.Duration(sc.c.lastSend.Load()), sc.clk.Elapsed(); got != want {
			t.Fatalf("lastSend = %v after the timer keepalive, want %v", got, want)
		}

		sc.clk.advance(limits.Keepalive * 4 / 5)
		time.Sleep(stepSettle)
		synctest.Wait()
		sc.expectNoFrame(t, "80% of the keepalive interval since the timer keepalive")

		sc.clk.advance(limits.Keepalive / 5)
		time.Sleep(stepSettle)
		synctest.Wait()
		if f := sc.awaitFrame(t); !isStepKeepalive(f) {
			t.Fatalf("frame = %T, want the next timer keepalive", f.GetPayload())
		}
	})
}

// TestObserversReturnWallTimestamps checks that LastReceive and
// LastLargeReceive keep reporting wall time, including a wall-clock step.
func TestObserversReturnWallTimestamps(t *testing.T) {
	limits := stepLimits
	limits.IdleTimeout = time.Hour
	sc := runStepConn(t, limits)
	sc.awaitFrame(t)
	opened := sc.clk.Now()
	if got := sc.c.LastReceive(); !got.Equal(opened) {
		t.Fatalf("LastReceive of a new connection = %v, want its wall start %v", got, opened)
	}
	if !sc.c.LastLargeReceive().IsZero() {
		t.Fatal("a new connection has a large receive time")
	}
	s := openStream(t, sc.c)

	sc.clk.advance(time.Second)
	sc.clk.stepWall(-time.Hour)
	want := sc.clk.Now()
	sc.deliver(t, stepKeepaliveFrame())
	awaitStepValue(t, "lastRecvWall", &sc.c.lastRecvWall, want.UnixNano())
	if got := sc.c.LastReceive(); !got.Equal(want) {
		t.Fatalf("LastReceive = %v, want the wall time %v of the received frame", got, want)
	}

	large := datapath.MustNewFrame(s.ID, "sandbox", &ownsandv1.ExecEvent{
		Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: make([]byte, 2*LargeFrameBytes)}}})
	sc.clk.stepWall(2 * time.Hour)
	wantLarge := sc.clk.Now()
	if err := sc.c.dispatch(large); err != nil {
		t.Fatal(err)
	}
	if got := sc.c.LastLargeReceive(); !got.Equal(wantLarge) {
		t.Fatalf("LastLargeReceive = %v, want the wall time %v of the large frame", got, wantLarge)
	}
}

// TestSystemClockMeasuresElapsedMonotonicTime checks the production clock.
func TestSystemClockMeasuresElapsedMonotonicTime(t *testing.T) {
	clk := newSystemClock()
	first := clk.Elapsed()
	time.Sleep(5 * time.Millisecond)
	second := clk.Elapsed()
	if first < 0 || second < first+5*time.Millisecond {
		t.Fatalf("mono = %v then %v, want elapsed time since creation to grow by at least 5ms", first, second)
	}
	before := time.Now()
	got := clk.Now()
	after := time.Now()
	if got.Before(before) || got.After(after) {
		t.Fatalf("wall = %v, want between %v and %v inclusive", got, before, after)
	}
}

// TestAcceptanceExtensionsAreMonotonic checks that every in-window receipt
// extends the deadline, even when the handler has not checked it yet.
func TestAcceptanceExtensionsAreMonotonic(t *testing.T) {
	clock := newStepClock()
	c := NewConnWithClock(t.Context(), "device", 1, testLimits, clock)
	t.Cleanup(func() { c.Close(errors.New("test finished")) })
	waiting := openStream(t, c)
	other, err := c.Open(t.Context(), "other-grant", "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	large := datapath.MustNewFrame(other.ID, other.SandboxID, &ownsandv1.ExecEvent{
		Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: make([]byte, LargeFrameBytes)}},
	})
	receiveLarge := func() {
		t.Helper()
		if err := c.dispatch(large); err != nil {
			t.Fatal(err)
		}
	}

	writeAcceptanceRequest(t, waiting, func(*ownsandv1.DataFrame) error { return nil })
	clock.advance(10 * time.Second)
	clock.stepWall(time.Hour)
	receiveLarge() // Deadline moves from elapsed second 30 to 40.
	clock.advance(25 * time.Second)
	clock.stepWall(-2 * time.Hour)
	receiveLarge() // Deadline moves from elapsed second 40 to 65.
	clock.advance(30*time.Second - time.Nanosecond)
	if waiting.AcceptanceExpired() {
		t.Fatal("acceptance expired before the extended deadline")
	}
	clock.advance(time.Nanosecond)
	receiveLarge() // A receipt at the deadline cannot restart the wait.
	if !waiting.AcceptanceExpired() {
		t.Fatal("a receipt at the deadline revived the acceptance wait")
	}
}
