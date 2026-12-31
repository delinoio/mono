// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// lifecycleRun starts runWithHooks on a unix socket in a goroutine. The
// fixture never inherits OWNSAND_GUEST_GROW_DISK: growDisk selects the
// --grow-disk flag explicitly.
func lifecycleRun(t *testing.T, hooks runHooks, growDisk bool, extra ...string) (sock string, cancel context.CancelFunc, code chan int) {
	t.Helper()
	sock = filepath.Join(shortSocketDir(t), "g.sock")
	grow := "--grow-disk=false"
	if growDisk {
		grow = "--grow-disk=true"
	}
	args := append(startupFixtureArgs("unix://"+sock, t.TempDir(), fixtureLogLevelArgs...), grow)
	args = append(args, extra...)
	ctx, cancel := context.WithCancel(context.Background())
	code = make(chan int, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		code <- runWithHooks(ctx, args, func(string) (logOutput, error) { return logOutput{W: io.Discard}, nil }, hooks)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-finished:
		case <-time.After(30 * time.Second):
		}
	})
	return sock, cancel, code
}

func TestRunReportsReadyOnceTheListenerIsOwned(t *testing.T) {
	t.Parallel()
	// The socket path is published through a value and a close-once signal, so
	// every ready callback can read it. A repeated callback then returns at
	// once instead of blocking run, and the count check below fails on the
	// observed count and not on a timeout.
	var sockPath string
	sockKnown := make(chan struct{})
	readyAt := make(chan error, 1)
	var calls atomic.Int32
	hooks := runHooks{ready: func() {
		if calls.Add(1) != 1 {
			return
		}
		<-sockKnown
		// The listener exists before ready: a dial reaches it.
		c, err := net.DialTimeout("unix", sockPath, 5*time.Second)
		if err == nil {
			_ = c.Close()
		}
		readyAt <- err
	}}
	sock, cancel, code := lifecycleRun(t, hooks, false)
	sockPath = sock
	close(sockKnown)
	select {
	case err := <-readyAt:
		if err != nil {
			t.Fatalf("the listener was not owned when ready fired: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("ready did not fire")
	}
	waitServing(t, sock, code, nil)
	cancel()
	select {
	case c := <-code:
		if c != 0 {
			t.Fatalf("exit code %d, want 0", c)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("run did not return")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("ready fired %d times, want 1", got)
	}
}

func TestRunDoesNotReportReadyWhenTheListenerFails(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	var code int
	done := make(chan struct{})
	go func() {
		defer close(done)
		// A listener spec that no platform accepts: run returns 1 before
		// it serves.
		code = runWithHooks(context.Background(), startupFixtureArgs("bogus://x", t.TempDir(), fixtureLogLevelArgs...),
			func(string) (logOutput, error) { return logOutput{W: io.Discard}, nil },
			runHooks{ready: func() { calls.Add(1) }})
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("run did not return")
	}
	if code != 1 || calls.Load() != 0 {
		t.Fatalf("exit code %d with %d ready calls, want 1 with none", code, calls.Load())
	}
}

func TestRunDoesNotReportReadyWhenTheStateDirectoryFails(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	state := filepath.Join(t.TempDir(), "occupied")
	writeFile(t, state, "a file, not a directory")
	code := runWithHooks(context.Background(), startupFixtureArgs("tcp://127.0.0.1:0", state, fixtureLogLevelArgs...),
		func(string) (logOutput, error) { return logOutput{W: io.Discard}, nil },
		runHooks{ready: func() { calls.Add(1) }})
	if code != 1 || calls.Load() != 0 {
		t.Fatalf("exit code %d with %d ready calls, want 1 with none", code, calls.Load())
	}
}

func TestRunStopsAndWaitsForDiskGrowth(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	var released atomic.Bool
	var sawCancel atomic.Bool
	hooks := runHooks{growDisk: func(ctx context.Context, _ *slog.Logger) {
		close(started)
		<-ctx.Done()
		sawCancel.Store(true)
		// A killed child takes a moment to be reaped.
		time.Sleep(200 * time.Millisecond)
		released.Store(true)
	}}
	sock, cancel, code := lifecycleRun(t, hooks, true)
	waitServing(t, sock, code, nil)
	select {
	case <-started:
	case <-time.After(20 * time.Second):
		t.Fatal("the disk growth did not start")
	}
	if sawCancel.Load() {
		t.Fatal("the disk growth was cancelled while the helper serves")
	}
	cancel()
	select {
	case c := <-code:
		if c != 0 {
			t.Fatalf("exit code %d, want 0", c)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("run did not return")
	}
	if !sawCancel.Load() || !released.Load() {
		t.Fatalf("run returned before the disk growth ended (cancelled=%t, returned=%t)", sawCancel.Load(), released.Load())
	}
}

func TestRunLetsDiskGrowthFinishWhileServing(t *testing.T) {
	t.Parallel()
	finished := make(chan error, 1)
	hooks := runHooks{growDisk: func(ctx context.Context, _ *slog.Logger) {
		time.Sleep(300 * time.Millisecond)
		finished <- ctx.Err()
	}}
	sock, _, code := lifecycleRun(t, hooks, true)
	waitServing(t, sock, code, nil)
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("the disk growth context ended before it finished: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the disk growth did not finish")
	}
}

func TestRunWithoutGrowDiskStartsNoGrowth(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	sock, cancel, code := lifecycleRun(t, runHooks{growDisk: func(context.Context, *slog.Logger) { calls.Add(1) }}, false)
	waitServing(t, sock, code, nil)
	cancel()
	select {
	case c := <-code:
		if c != 0 {
			t.Fatalf("exit code %d, want 0", c)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("run did not return")
	}
	if calls.Load() != 0 {
		t.Fatalf("the disk growth started %d times without --grow-disk", calls.Load())
	}
}

func TestStartDiskGrowthStopGivesUpOnAStuckGrowth(t *testing.T) {
	t.Parallel()
	const (
		stopTimeout = 100 * time.Millisecond
		// stopDeadline bounds the wait for stop independently of the
		// timeout under test, so that a stop that never returns fails with
		// a diagnostic instead of hanging until the package timeout.
		stopDeadline = 10 * time.Second
		// joinDeadline bounds the cleanup wait for the goroutines.
		joinDeadline = 10 * time.Second
	)
	release := make(chan struct{})
	growerDone := make(chan struct{})
	stopDone := make(chan struct{})
	elapsed := make(chan time.Duration, 1)
	t.Cleanup(func() {
		// Release the fake grower first: it ignores cancellation, so that a
		// stop that waits for it cannot return before this point.
		close(release)
		for name, done := range map[string]chan struct{}{"the grower": growerDone, "the stop call": stopDone} {
			select {
			case <-done:
			case <-time.After(joinDeadline):
				t.Errorf("%s did not return within %v of the release", name, joinDeadline)
			}
		}
	})
	stop := startDiskGrowth(context.Background(), slog.New(slog.NewTextHandler(io.Discard, nil)), stopTimeout,
		func(context.Context, *slog.Logger) {
			defer close(growerDone)
			<-release
		})
	go func() {
		defer close(stopDone)
		begin := time.Now()
		stop()
		elapsed <- time.Since(begin)
	}()
	select {
	case d := <-elapsed:
		if d < stopTimeout || d > stopDeadline {
			t.Fatalf("stop took %v, want about the %v timeout", d, stopTimeout)
		}
	case <-time.After(stopDeadline):
		t.Fatalf("stop did not return within %v while the growth ignored the cancellation, want it to give up after %v", stopDeadline, stopTimeout)
	}
}
