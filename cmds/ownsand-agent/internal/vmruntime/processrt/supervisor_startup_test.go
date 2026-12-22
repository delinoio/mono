// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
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
// and start+step on every later reading, which is the reply's arrival time.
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

// supervisorFixture is the supervisor side of a supervisorChannel: it reads
// signal bytes from the control pipe and answers through the reply pipe. It
// stands in for the macOS supervisor so that the channel is testable on every
// platform.
type supervisorFixture struct {
	channel   *supervisorChannel
	controlIn *os.File // The supervisor reads signal bytes here.
	replies   *json.Encoder
	replyOut  *os.File
	abandoned atomic.Int32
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
	f := &supervisorFixture{controlIn: controlRead, replies: json.NewEncoder(replyWrite), replyOut: replyWrite}
	f.channel = newSupervisorChannel(controlWrite, replyRead, timeout, func() { f.abandoned.Add(1) })
	t.Cleanup(func() {
		// Closing the reader also ends a decode that an abandoned exchange left
		// blocked, as the launcher's wait does.
		for _, c := range []io.Closer{controlRead, controlWrite, replyRead, replyWrite} {
			_ = c.Close()
		}
	})
	return f
}

func (f *supervisorFixture) readSignal(t *testing.T) syscall.Signal {
	t.Helper()
	var b [1]byte
	// Not Fatalf: fixtures call this from goroutines other than the test's.
	if _, err := io.ReadFull(f.controlIn, b[:]); err != nil {
		t.Errorf("read signal from the control pipe: %v", err)
	}
	return syscall.Signal(b[0])
}

func TestSupervisorChannelPairsRepliesWithSignals(t *testing.T) {
	t.Parallel()
	f := newSupervisorFixture(t, time.Minute)
	const calls = 16
	go func() {
		for range calls {
			sig := f.readSignal(t)
			// The errno identifies the signal that the reply answers.
			_ = f.replies.Encode(supervisorReply{Errno: syscall.Errno(sig)})
		}
	}()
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
	go func() {
		for _, reply := range replies {
			f.readSignal(t)
			_ = f.replies.Encode(reply)
		}
	}()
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
	if got := f.readSignal(t); got != sigStop {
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
	go func() {
		f.readSignal(t)
		_ = f.replyOut.Close() // The supervisor exits without a reply.
	}()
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
	go func() {
		var b [1]byte
		for range 2 {
			if _, err := f.controlIn.Read(b[:]); err != nil {
				return
			}
			got <- b[0]
			_ = f.replies.Encode(supervisorReply{})
		}
	}()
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
