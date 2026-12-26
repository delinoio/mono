// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func TestAwaitSupervisorReplyReturnsPID(t *testing.T) {
	t.Parallel()
	reply, err := awaitSupervisorReply(context.Background(), time.Minute, func() (supervisorReply, error) {
		return supervisorReply{PID: 42}, nil
	})
	if err != nil || reply.PID != 42 {
		t.Fatalf("reply = %+v, err = %v; want PID 42", reply, err)
	}
}

func TestAwaitSupervisorReplyReturnsDecodeError(t *testing.T) {
	t.Parallel()
	want := errors.New("pipe closed")
	if _, err := awaitSupervisorReply(context.Background(), time.Minute, func() (supervisorReply, error) {
		return supervisorReply{}, want
	}); !errors.Is(err, want) {
		t.Fatalf("err = %v; want %v", err, want)
	}
}

func TestAwaitSupervisorReplyCancelReturnsPromptly(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	defer close(release)
	started := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := awaitSupervisorReply(ctx, time.Minute, func() (supervisorReply, error) {
			close(started)
			<-release
			return supervisorReply{}, nil
		})
		done <- err
	}()
	<-started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v; want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("awaitSupervisorReply stayed blocked after the context was canceled")
	}
}

func TestAwaitSupervisorReplyTimesOut(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	defer close(release)
	_, err := awaitSupervisorReply(context.Background(), 20*time.Millisecond, func() (supervisorReply, error) {
		<-release
		return supervisorReply{}, nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v; want context.DeadlineExceeded", err)
	}
}

// steppedClock returns start on its first reading, which sets the deadline,
// and start+step on every later reading, which is the time at which the decode
// returned.
func steppedClock(start time.Time, step time.Duration) func() time.Time {
	var calls atomic.Int32
	return func() time.Time {
		if calls.Add(1) == 1 {
			return start
		}
		return start.Add(step)
	}
}

func TestAwaitSupervisorReplyRejectsReplyDecodedAfterDeadline(t *testing.T) {
	t.Parallel()
	start := time.Now()
	// The decode returns at once, so the result is ready long before the timer
	// fires. The injected clock reports that the reply arrived after the
	// deadline, as when the result and the timer become ready together.
	reply, err := awaitSupervisorReplyAt(context.Background(), time.Minute, func() (supervisorReply, error) {
		return supervisorReply{PID: 42}, nil
	}, steppedClock(start, time.Minute+time.Nanosecond))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v; want context.DeadlineExceeded for a late reply", err)
	}
	if reply.PID != 0 {
		t.Fatalf("reply = %+v; want the late reply dropped", reply)
	}
}

func TestAwaitSupervisorReplyRejectsLateDecodeError(t *testing.T) {
	t.Parallel()
	pipeClosed := errors.New("pipe closed")
	_, err := awaitSupervisorReplyAt(context.Background(), time.Minute, func() (supervisorReply, error) {
		return supervisorReply{}, pipeClosed
	}, steppedClock(time.Now(), 2*time.Minute))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v; want context.DeadlineExceeded for a late result", err)
	}
}

func TestAwaitSupervisorReplyAcceptsReplyBeforeDeadline(t *testing.T) {
	t.Parallel()
	reply, err := awaitSupervisorReplyAt(context.Background(), time.Minute, func() (supervisorReply, error) {
		return supervisorReply{PID: 42}, nil
	}, steppedClock(time.Now(), time.Minute-time.Nanosecond))
	if err != nil || reply.PID != 42 {
		t.Fatalf("reply = %+v, err = %v; want PID 42 for a reply before the deadline", reply, err)
	}
}

func TestAwaitSupervisorReplyLateReplyKeepsCancelPrecedence(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := awaitSupervisorReplyAt(ctx, time.Minute, func() (supervisorReply, error) {
		return supervisorReply{PID: 42}, nil
	}, steppedClock(time.Now(), 2*time.Minute))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v; want context.Canceled to win over a late reply", err)
	}
}

// replyReadyContext is a canceled context whose Done method returns only after
// the decode goroutine has returned and had time to publish its result.
// awaitSupervisorReplyAt calls Done when it enters its select, so the select
// then finds the canceled context and the decoded reply ready together, which
// the plain select cannot guarantee because the goroutine may not have run yet.
type replyReadyContext struct {
	context.Context
	decoded <-chan struct{}
}

func (c replyReadyContext) Done() <-chan struct{} {
	<-c.decoded
	// Gives the goroutine time to send the decoded result to its channel.
	time.Sleep(2 * time.Millisecond)
	return c.Context.Done()
}

func TestAwaitSupervisorReplyCanceledContextRejectsReadyReply(t *testing.T) {
	t.Parallel()
	// Both the canceled context and the decoded reply are ready, and select
	// picks between them at random, so the check repeats to make an unfixed
	// implementation fail with near certainty.
	const attempts = 128
	for range attempts {
		canceled, cancel := context.WithCancel(context.Background())
		cancel()
		decoded := make(chan struct{})
		ctx := replyReadyContext{Context: canceled, decoded: decoded}
		reply, err := awaitSupervisorReplyAt(ctx, time.Minute, func() (supervisorReply, error) {
			defer close(decoded)
			return supervisorReply{PID: 42}, nil
		}, steppedClock(time.Now(), time.Nanosecond))
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v; want context.Canceled for a reply that is ready after the cancellation", err)
		}
		if reply.PID != 0 {
			t.Fatalf("reply = %+v; want no PID after the cancellation", reply)
		}
	}
}

func TestAwaitSupervisorReplyLiveContextAcceptsReadyReply(t *testing.T) {
	t.Parallel()
	// The control for the canceled-context test: the same timely reply with a
	// live context is accepted on every attempt.
	const attempts = 128
	for range attempts {
		reply, err := awaitSupervisorReplyAt(context.Background(), time.Minute, func() (supervisorReply, error) {
			return supervisorReply{PID: 42}, nil
		}, steppedClock(time.Now(), time.Nanosecond))
		if err != nil || reply.PID != 42 {
			t.Fatalf("reply = %+v, err = %v; want PID 42 for a live context", reply, err)
		}
	}
}

// delayedContext is a context whose Done method returns only after the decode
// returned and delay passed. awaitSupervisorReplyAt calls Done when it enters
// its select, so this holds the caller until its timer and the decoded reply
// are both ready.
type delayedContext struct {
	context.Context
	decoded <-chan struct{}
	delay   time.Duration
}

func (c delayedContext) Done() <-chan struct{} {
	<-c.decoded
	time.Sleep(c.delay)
	return c.Context.Done()
}

func TestAwaitSupervisorReplyLateCallerUsesDecodeTime(t *testing.T) {
	t.Parallel()
	const timeout = 5 * time.Millisecond
	// Both the timer and the reply are ready when select runs, so it picks one
	// of them at random. The check repeats to cover both picks.
	const attempts = 32
	for _, tc := range []struct {
		name string
		// decodedAfter is the decode time, relative to the start of the wait.
		decodedAfter time.Duration
		accepted     bool
	}{
		{"before the deadline", timeout - time.Nanosecond, true},
		{"at the deadline", timeout, false},
		{"after the deadline", timeout + time.Nanosecond, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for range attempts {
				decoded := make(chan struct{})
				ctx := delayedContext{Context: context.Background(), decoded: decoded, delay: 4 * timeout}
				reply, err := awaitSupervisorReplyAt(ctx, timeout, func() (supervisorReply, error) {
					defer close(decoded)
					return supervisorReply{PID: 42}, nil
				}, steppedClock(time.Now(), tc.decodedAfter))
				if tc.accepted {
					if err != nil || reply.PID != 42 {
						t.Fatalf("reply = %+v, err = %v; want PID 42", reply, err)
					}
				} else if !errors.Is(err, context.DeadlineExceeded) || reply.PID != 0 {
					t.Fatalf("reply = %+v, err = %v; want no PID and context.DeadlineExceeded", reply, err)
				}
			}
		})
	}
}

func TestReapUnresponsiveSupervisorWaitsForGracefulExit(t *testing.T) {
	t.Parallel()
	exited := make(chan struct{})
	var killed atomic.Bool
	reapDone := make(chan struct{})
	go func() {
		reapUnresponsiveSupervisor(func() { close(exited) }, func() { killed.Store(true) }, exited, time.Minute)
		close(reapDone)
	}()
	select {
	case <-reapDone:
	case <-time.After(5 * time.Second):
		t.Fatal("reaper did not finish after the supervisor exited")
	}
	if killed.Load() {
		t.Fatal("reaper killed a supervisor that exited after its control pipe closed")
	}
}

func TestReapUnresponsiveSupervisorKillsStuckSupervisor(t *testing.T) {
	t.Parallel()
	exited := make(chan struct{})
	var closed atomic.Bool
	reapDone := make(chan struct{})
	go func() {
		reapUnresponsiveSupervisor(func() { closed.Store(true) }, func() { close(exited) }, exited, 20*time.Millisecond)
		close(reapDone)
	}()
	select {
	case <-reapDone:
	case <-time.After(5 * time.Second):
		t.Fatal("reaper did not kill the stuck supervisor")
	}
	if !closed.Load() {
		t.Fatal("reaper did not close the control pipe first")
	}
}

// supervisorResponderJoinTimeout bounds how long teardown waits for the
// responders after it closes the pipes. Closing the pipes unblocks any pending
// read or write, so a responder that is still running after this long is stuck
// on something else.
const supervisorResponderJoinTimeout = 5 * time.Second

// supervisorFixture is the supervisor side of a supervisorChannel: it reads
// signal bytes from the control pipe and answers through the reply pipe. It
// stands in for the macOS supervisor so that the channel is testable on every
// platform.
//
// Start asynchronous responders with respond. A responder must not call
// testing.T: it can outlive its test when an exchange times out, and a late
// call panics. It returns its error instead, and teardown joins it and reports
// the error from the test goroutine.
type supervisorFixture struct {
	channel   *supervisorChannel
	controlIn *os.File // The supervisor reads signal bytes here.
	replies   *json.Encoder
	replyOut  *os.File
	abandoned atomic.Int32

	pipes      []io.Closer
	responders sync.WaitGroup
	// closing is set before teardown closes the pipes, so a responder error
	// after that point is a result of teardown and is not reported.
	closing      atomic.Bool
	teardownOnce sync.Once
	joinErr      error
	errMu        sync.Mutex
	responderErr []error
}

// openSupervisorPipes allocates the control and reply pipes of a fixture. It
// releases the control pipe if the reply pipe cannot be allocated, so the
// caller owns either all four files or none.
func openSupervisorPipes(pipe func() (*os.File, *os.File, error)) (controlRead, controlWrite, replyRead, replyWrite *os.File, err error) {
	controlRead, controlWrite, err = pipe()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	replyRead, replyWrite, err = pipe()
	if err != nil {
		_ = controlRead.Close()
		_ = controlWrite.Close()
		return nil, nil, nil, nil, err
	}
	return controlRead, controlWrite, replyRead, replyWrite, nil
}

func TestOpenSupervisorPipesClosesControlPipeWhenReplyPipeFails(t *testing.T) {
	t.Parallel()
	want := errors.New("too many open files")
	var control []*os.File
	_, _, _, _, err := openSupervisorPipes(func() (*os.File, *os.File, error) {
		if control != nil {
			return nil, nil, want
		}
		r, w, err := os.Pipe()
		if err == nil {
			control = []*os.File{r, w}
		}
		return r, w, err
	})
	if !errors.Is(err, want) {
		t.Fatalf("err = %v; want %v", err, want)
	}
	if len(control) != 2 {
		t.Fatalf("allocated %d control files; want 2", len(control))
	}
	for i, f := range control {
		if err := f.Close(); !errors.Is(err, os.ErrClosed) {
			t.Errorf("control file %d was left open: second Close = %v", i, err)
		}
	}
}

func newSupervisorFixture(t *testing.T, timeout time.Duration) *supervisorFixture {
	t.Helper()
	controlRead, controlWrite, replyRead, replyWrite, err := openSupervisorPipes(os.Pipe)
	if err != nil {
		t.Fatal(err)
	}
	f := &supervisorFixture{
		controlIn: controlRead,
		replies:   json.NewEncoder(replyWrite),
		replyOut:  replyWrite,
		pipes:     []io.Closer{controlRead, controlWrite, replyRead, replyWrite},
	}
	f.channel = newSupervisorChannel(controlWrite, replyRead, timeout, func() { f.abandoned.Add(1) })
	t.Cleanup(func() {
		if err := f.teardown(); err != nil {
			t.Error(err)
		}
		for _, err := range f.responderErrors() {
			t.Errorf("supervisor fixture responder: %v", err)
		}
	})
	return f
}

// respond runs fn as an asynchronous responder that teardown joins. A non-nil
// error from fn is collected for the test unless teardown has begun.
func (f *supervisorFixture) respond(fn func() error) {
	f.responders.Add(1)
	go func() {
		defer f.responders.Done()
		if err := fn(); err != nil && !f.closing.Load() {
			f.errMu.Lock()
			f.responderErr = append(f.responderErr, err)
			f.errMu.Unlock()
		}
	}()
}

// responderErrors returns the errors that responders reported before teardown.
func (f *supervisorFixture) responderErrors() []error {
	f.errMu.Lock()
	defer f.errMu.Unlock()
	return append([]error(nil), f.responderErr...)
}

// teardown closes every pipe end, then waits for the responders to finish. It
// closes first because closing ends a read or write that a responder or an
// abandoned decode left blocked, as the launcher's wait does. It is safe to
// call more than once and from any goroutine.
func (f *supervisorFixture) teardown() error {
	f.teardownOnce.Do(func() {
		f.closing.Store(true)
		for _, c := range f.pipes {
			_ = c.Close()
		}
		joined := make(chan struct{})
		go func() {
			f.responders.Wait()
			close(joined)
		}()
		select {
		case <-joined:
		case <-time.After(supervisorResponderJoinTimeout):
			f.joinErr = fmt.Errorf("supervisor fixture responders still running %s after the pipes closed", supervisorResponderJoinTimeout)
		}
	})
	return f.joinErr
}

// readSignal reads one signal byte from the control pipe. It returns an error
// instead of failing the test, so that responder goroutines can use it.
func (f *supervisorFixture) readSignal() (syscall.Signal, error) {
	var b [1]byte
	if _, err := io.ReadFull(f.controlIn, b[:]); err != nil {
		return 0, fmt.Errorf("read signal from the control pipe: %w", err)
	}
	return syscall.Signal(b[0]), nil
}

// mustReadSignal is readSignal for the test goroutine.
func (f *supervisorFixture) mustReadSignal(t *testing.T) syscall.Signal {
	t.Helper()
	sig, err := f.readSignal()
	if err != nil {
		t.Fatal(err)
	}
	return sig
}

func TestSupervisorChannelPairsRepliesWithSignals(t *testing.T) {
	t.Parallel()
	f := newSupervisorFixture(t, time.Minute)
	const calls = 16
	f.respond(func() error {
		for range calls {
			sig, err := f.readSignal()
			if err != nil {
				return err
			}
			// The errno identifies the signal that the reply answers.
			if err := f.replies.Encode(supervisorReply{Errno: syscall.Errno(sig)}); err != nil {
				return fmt.Errorf("write reply for signal %d: %w", sig, err)
			}
		}
		return nil
	})
	var wg sync.WaitGroup
	for sig := 1; sig <= calls; sig++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := f.channel.signal(syscall.Signal(sig)); !errors.Is(err, syscall.Errno(sig)) {
				t.Errorf("signal(%d) = %v; want the reply for signal %d", sig, err, sig)
			}
		}()
	}
	wg.Wait()
	if f.abandoned.Load() != 0 {
		t.Fatal("the channel abandoned a supervisor that answered every signal")
	}
}

func TestSupervisorChannelSuccessAndErrorReplies(t *testing.T) {
	t.Parallel()
	f := newSupervisorFixture(t, time.Minute)
	replies := []supervisorReply{{}, {Error: "boom"}, {Errno: syscall.ESRCH}}
	f.respond(func() error {
		for _, reply := range replies {
			if _, err := f.readSignal(); err != nil {
				return err
			}
			if err := f.replies.Encode(reply); err != nil {
				return fmt.Errorf("write reply %+v: %w", reply, err)
			}
		}
		return nil
	})
	if err := f.channel.signal(sigCont); err != nil {
		t.Fatalf("signal with an empty reply = %v; want nil", err)
	}
	if err := f.channel.signal(sigCont); err == nil || err.Error() != "boom" {
		t.Fatalf("signal with an error reply = %v; want boom", err)
	}
	// An error that the supervisor reports is not a transport failure: the
	// channel stays usable.
	if err := f.channel.signal(sigCont); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("signal with an errno reply = %v; want ESRCH", err)
	}
	if f.abandoned.Load() != 0 {
		t.Fatal("the channel abandoned a supervisor that answered every signal")
	}
}

func TestSupervisorChannelBoundsMissingReplyAndBreaksChannel(t *testing.T) {
	t.Parallel()
	f := newSupervisorFixture(t, 50*time.Millisecond)
	start := time.Now()
	err := f.channel.signal(sigStop)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("signal without a reply = %v; want context.DeadlineExceeded", err)
	}
	if errors.Is(err, errHelperExited) {
		t.Fatal("a missing reply was reported as an exited helper")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("signal blocked for %v; want about the 50ms timeout", elapsed)
	}
	if got := f.abandoned.Load(); got != 1 {
		t.Fatalf("supervisor abandoned %d times; want once", got)
	}
	if got := f.mustReadSignal(t); got != sigStop {
		t.Fatalf("supervisor read signal %d; want SIGSTOP", got)
	}

	// The supervisor answers late. Without the broken channel, the next
	// signal would read this stale reply as its own.
	if err := f.replies.Encode(supervisorReply{}); err != nil {
		t.Fatal(err)
	}
	for _, sig := range []syscall.Signal{sigCont, sigKill} {
		start := time.Now()
		if err := f.channel.signal(sig); !errors.Is(err, errHelperExited) {
			t.Fatalf("signal %d after a timeout = %v; want errHelperExited", sig, err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("signal %d after a timeout blocked for %v; want a fast failure", sig, elapsed)
		}
	}
	if got := f.abandoned.Load(); got != 1 {
		t.Fatalf("supervisor abandoned %d times after later signals; want once", got)
	}
	// The broken channel wrote nothing more to the supervisor.
	if err := f.controlIn.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Skipf("control pipe does not support read deadlines: %v", err)
	}
	var b [1]byte
	if n, _ := f.controlIn.Read(b[:]); n != 0 {
		t.Fatalf("a signal reached the supervisor over the broken channel: %d", b[0])
	}
}

func TestSupervisorChannelReportsClosedReplyPipeAsExitedHelper(t *testing.T) {
	t.Parallel()
	f := newSupervisorFixture(t, time.Minute)
	f.respond(func() error {
		if _, err := f.readSignal(); err != nil {
			return err
		}
		// The supervisor exits without a reply.
		return f.replyOut.Close()
	})
	if err := f.channel.signal(sigStop); !errors.Is(err, errHelperExited) {
		t.Fatalf("signal to an exited supervisor = %v; want errHelperExited", err)
	}
	if err := f.channel.signal(sigKill); !errors.Is(err, errHelperExited) {
		t.Fatalf("signal after the transport failed = %v; want errHelperExited", err)
	}
	if got := f.abandoned.Load(); got != 0 {
		t.Fatalf("supervisor abandoned %d times for an exited supervisor; want none", got)
	}
}

func TestSupervisorChannelFlagsLeaderOnlySignals(t *testing.T) {
	t.Parallel()
	f := newSupervisorFixture(t, time.Minute)
	got := make(chan byte, 2)
	f.respond(func() error {
		var b [1]byte
		for range 2 {
			if _, err := f.controlIn.Read(b[:]); err != nil {
				return fmt.Errorf("read signal from the control pipe: %w", err)
			}
			got <- b[0]
			if err := f.replies.Encode(supervisorReply{}); err != nil {
				return fmt.Errorf("write reply: %w", err)
			}
		}
		return nil
	})
	if err := f.channel.signalLeader(sigStop); err != nil {
		t.Fatal(err)
	}
	if err := f.channel.signal(sigStop); err != nil {
		t.Fatal(err)
	}
	if first := <-got; first != byte(sigStop)|leaderOnly {
		t.Fatalf("leader signal byte = %#x; want SIGSTOP with the leaderOnly flag", first)
	}
	if second := <-got; second != byte(sigStop) {
		t.Fatalf("group signal byte = %#x; want plain SIGSTOP", second)
	}
}

// A supervisor writes its reply and exits at once, so the reap can run before
// the reply was read. The reap must not close the reply reader before that.
func TestCloseRepliesWaitsForTheFirstReply(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		replies, writer, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer replies.Close()
		// The supervisor reported a launch error and exited.
		if err := json.NewEncoder(writer).Encode(supervisorReply{Error: "launch failed"}); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		channel := newSupervisorChannel(io.Discard, replies, time.Minute, func() {})
		startupRead := make(chan struct{})
		go channel.closeReplies(replies, startupRead, time.Minute)
		// The reap now waits for the read.
		synctest.Wait()

		var reply supervisorReply
		if err := channel.decoder.Decode(&reply); err != nil || reply.Error != "launch failed" {
			t.Fatalf("first reply = %+v, %v; want the launch error", reply, err)
		}
		close(startupRead)
		synctest.Wait()
		if _, err := replies.Read(make([]byte, 1)); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("read after the reap: %v; want a closed reader", err)
		}
	})
}
