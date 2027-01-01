// SPDX-License-Identifier: FSL-1.1-ALv2

package guestlisten

import (
	"errors"
	"net"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/internal/filelock"
)

// failureBound only bounds a test that would otherwise hang when the code
// under test is broken. A passing test never waits for it.
const failureBound = 30 * time.Second

// restoreLockSeams resets the seams of the lock wait when the test ends.
func restoreLockSeams(t *testing.T) {
	t.Helper()
	now, try, sleep, budget, hook := unixLockNow, unixLockTry, unixLockSleep, unixLockBudget, beforeUnixRemove
	t.Cleanup(func() {
		unixLockNow, unixLockTry = now, try
		unixLockSleep, unixLockBudget, beforeUnixRemove = sleep, budget, hook
	})
}

// makeStaleSocket leaves a socket file with no listener at path, like a
// helper that was killed.
func makeStaleSocket(t *testing.T, path string) {
	t.Helper()
	l, err := Listen("unix://" + path)
	if err != nil {
		t.Fatal(err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(path); err != nil || info.Mode().Type() != os.ModeSocket {
		t.Fatalf("stale socket file missing: %v", err)
	}
}

type listenResult struct {
	l   net.Listener
	err error
}

type listenerStart struct {
	done   chan struct{}
	result listenResult
}

func listenAsync(spec string) *listenerStart {
	worker := &listenerStart{done: make(chan struct{})}
	go func() {
		defer close(worker.done)
		l, err := Listen(spec)
		worker.result = listenResult{l, err}
	}()
	return worker
}

func receive[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(failureBound):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

// TestListenUnixSecondStartWaitsForStaleSocketReplacement pauses the first
// start between the probe of a stale socket and its removal, starts a second
// one, and checks that the second start waits for the lock instead of running
// its own probe, removal and bind. After the first start has bound, the
// second one reports the path as served and leaves the path of the first.
func TestListenUnixSecondStartWaitsForStaleSocketReplacement(t *testing.T) {
	restoreLockSeams(t)
	t.Chdir(t.TempDir())
	const path = "g.sock"
	makeStaleSocket(t, path)

	reached := make(chan struct{})
	proceed := make(chan struct{})
	release := sync.OnceFunc(func() { close(proceed) })
	var once sync.Once
	beforeUnixRemove = func() {
		once.Do(func() {
			close(reached)
			<-proceed
		})
	}
	// Signal the first poll and keep the lock wait bounded if it never clears.
	unixLockBudget = failureBound
	polled := make(chan struct{})
	var pollOnce sync.Once
	unixLockSleep = func(d time.Duration) {
		pollOnce.Do(func() { close(polled) })
		time.Sleep(d)
	}

	var started []*listenerStart
	start := func() *listenerStart {
		worker := listenAsync("unix://" + path)
		started = append(started, worker)
		return worker
	}
	// Join all starts before restoring the hooks or working directory. Keep
	// the first listener open until the second start has finished its probe.
	t.Cleanup(func() {
		release()
		for _, worker := range started {
			<-worker.done
		}
		for _, worker := range started {
			if l := worker.result.l; l != nil {
				l.Close()
			}
		}
	})

	first := start()
	receive(t, reached, "the first start to reach the removal")
	second := start()
	receive(t, polled, "the second start to wait for the lock")
	select {
	case <-second.done:
		t.Fatalf("the second start finished while the first held the lock: %v", second.result.err)
	default:
	}
	release()

	receive(t, first.done, "the first start")
	f := first.result
	if f.err != nil {
		t.Fatalf("first start: %v", f.err)
	}
	go serveOnce(f.l)
	receive(t, second.done, "the second start")
	s := second.result
	if s.err == nil {
		t.Fatal("the second start took the path of the first listener")
	}
	if !errors.Is(s.err, ErrAddressInUse) {
		t.Fatalf("second start err = %v, want ErrAddressInUse", s.err)
	}
	if strings.Contains(s.err.Error(), path) {
		t.Fatalf("error contains the path: %v", s.err)
	}
	requireAnswers(t, path)
}

// TestListenUnixConcurrentStartsOnStaleSocket starts several listeners on one
// stale socket file at once. Exactly one wins, the others report the path as
// served, and the winner stays reachable.
func TestListenUnixConcurrentStartsOnStaleSocket(t *testing.T) {
	t.Chdir(t.TempDir())
	const path = "g.sock"
	makeStaleSocket(t, path)

	const starts = 6
	workers := make([]*listenerStart, 0, starts)
	var servingDone chan struct{}
	t.Cleanup(func() {
		// Keep the winner open until every start finishes probing the path.
		for _, worker := range workers {
			<-worker.done
		}
		for _, worker := range workers {
			if l := worker.result.l; l != nil {
				l.Close()
			}
		}
		if servingDone != nil {
			<-servingDone
		}
	})

	for range starts {
		workers = append(workers, listenAsync("unix://"+path))
	}
	var winners []net.Listener
	for i, worker := range workers {
		receive(t, worker.done, "a start")
		r := worker.result
		if r.err == nil {
			winners = append(winners, r.l)
			continue
		}
		if !errors.Is(r.err, ErrAddressInUse) {
			t.Errorf("start %d err = %v, want ErrAddressInUse", i, r.err)
		}
	}
	if len(winners) != 1 {
		t.Fatalf("%d starts won the path, want exactly 1", len(winners))
	}
	servingDone = make(chan struct{})
	go func() {
		defer close(servingDone)
		serveOnce(winners[0])
	}()
	requireAnswers(t, path)
}

// TestListenUnixLockWaitTimesOut checks that a start gives up after its wait
// budget when another start never releases the lock, without a path in the
// error, and that it leaves the socket path untouched. The test advances the
// clock during each pause and checks that the final pause fits the budget.
func TestListenUnixLockWaitTimesOut(t *testing.T) {
	restoreLockSeams(t)
	t.Chdir(t.TempDir())
	const path = "g.sock"
	makeStaleSocket(t, path)
	before, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}

	release, err := lockUnixAddress(path)
	if err != nil {
		t.Fatal(err)
	}
	released := false
	defer func() {
		if !released {
			release()
		}
	}()

	pauses := []time.Duration{unixLockPollInterval, unixLockPollInterval, unixLockPollInterval / 2}
	unixLockBudget = 2*unixLockPollInterval + unixLockPollInterval/2
	now := time.Now()
	unixLockNow = func() time.Time { return now }
	var polls int
	unixLockSleep = func(d time.Duration) {
		if polls >= len(pauses) || d != pauses[polls] {
			t.Fatalf("unexpected pause %d of %v", polls+1, d)
		}
		polls++
		now = now.Add(d)
	}
	l, err := Listen("unix://" + path)
	if err == nil {
		l.Close()
		t.Fatal("Listen succeeded while another start held the lock")
	}
	if !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("err = %v, want ErrLockTimeout", err)
	}
	if strings.Contains(err.Error(), path) {
		t.Fatalf("error contains the path: %v", err)
	}
	if polls != len(pauses) {
		t.Fatalf("paused %d times, want %d", polls, len(pauses))
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("socket file changed: %v", err)
	}

	// Once the holder releases the lock, a start proceeds and replaces the
	// stale socket file.
	release()
	released = true
	l, err = Listen("unix://" + path)
	if err != nil {
		t.Fatalf("Listen after the release: %v", err)
	}
	defer l.Close()
	go serveOnce(l)
	requireAnswers(t, path)
}

func TestListenUnixLockDeadline(t *testing.T) {
	for _, tc := range []struct {
		name         string
		pause        time.Duration
		lockDuration time.Duration
		wantTimeout  bool
		wantAttempts int
	}{
		{"before deadline", unixLockWaitBudget - time.Nanosecond, 0, false, 2},
		{"at deadline", unixLockWaitBudget, 0, true, 1},
		{"late wake", unixLockWaitBudget + time.Millisecond, 0, true, 1},
		{"late acquisition", unixLockWaitBudget - time.Nanosecond, time.Millisecond, true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restoreLockSeams(t)
			t.Chdir(t.TempDir())
			const path = "deadline.sock"
			makeStaleSocket(t, path)
			before, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			release, err := lockUnixAddress(path)
			if err != nil {
				t.Fatal(err)
			}
			release = sync.OnceFunc(release)
			defer release()

			now := time.Now()
			unixLockBudget = unixLockWaitBudget
			unixLockNow = func() time.Time { return now }
			unixLockSleep = func(d time.Duration) {
				if d != unixLockPollInterval {
					t.Fatalf("pause = %v, want %v", d, unixLockPollInterval)
				}
				now = now.Add(tc.pause)
				release()
			}
			var waiter *os.File
			var attempts int
			unixLockTry = func(f *os.File) (bool, error) {
				waiter = f
				attempts++
				locked, err := filelock.TryLock(f)
				if locked {
					now = now.Add(tc.lockDuration)
				}
				return locked, err
			}
			l, err := Listen("unix://" + path)
			if l != nil {
				defer l.Close()
			}
			if attempts != tc.wantAttempts {
				t.Fatalf("lock attempts = %d, want %d", attempts, tc.wantAttempts)
			}
			if !tc.wantTimeout {
				if err != nil || l == nil {
					t.Fatalf("Listen before the deadline: listener %v, error %v", l, err)
				}
				return
			}
			if l != nil || !errors.Is(err, ErrLockTimeout) || strings.Contains(err.Error(), path) {
				t.Fatalf("Listen = (%v, %v), want nil and a path-free timeout", l, err)
			}
			after, err := os.Lstat(path)
			if err != nil || !os.SameFile(before, after) {
				t.Fatalf("socket file changed: %v", err)
			}
			if _, err := waiter.Stat(); !isClosedFileStatError(err) {
				t.Fatalf("waiter file Stat returned %v, want a closed-file error", err)
			}

			unixLockTry = filelock.TryLock
			unixLockBudget = 0
			l, err = Listen("unix://" + path)
			if err != nil {
				t.Fatalf("Listen after timeout: %v", err)
			}
			defer l.Close()
		})
	}
}

// TestListenUnixReleasesLockAfterFailure checks that a start that fails
// (here: the path holds a regular file) releases the lock for the next one.
func TestListenUnixReleasesLockAfterFailure(t *testing.T) {
	restoreLockSeams(t)
	t.Chdir(t.TempDir())
	const path = "g.sock"
	if err := os.WriteFile(path, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A held lock would make a later start wait; a zero budget turns that
	// wait into an immediate ErrLockTimeout.
	unixLockBudget = 0
	unixLockSleep = func(time.Duration) { t.Error("start waited for a lock that was not held") }
	for range 2 {
		if l, err := Listen("unix://" + path); err == nil {
			l.Close()
			t.Fatal("Listen replaced a non-socket entry")
		} else if !errors.Is(err, ErrAddressOccupied) {
			t.Fatalf("err = %v, want ErrAddressOccupied", err)
		}
	}
}

// TestLockUnixAddressSkipsAddressesWithoutLockFile checks the two cases that
// need no lock: a Linux abstract address, and a path in a missing directory.
func TestLockUnixAddressSkipsAddressesWithoutLockFile(t *testing.T) {
	t.Chdir(t.TempDir())
	if runtime.GOOS == "linux" {
		release, err := lockUnixAddress("@guestlisten-lock-test")
		if err != nil {
			t.Fatal(err)
		}
		release()
	}
	release, err := lockUnixAddress("no-such-dir/g.sock")
	if err != nil {
		t.Fatalf("a missing directory must leave the error to the bind: %v", err)
	}
	release()
	if _, err := os.Lstat("no-such-dir"); err == nil {
		t.Fatal("the lock created a directory")
	}
}

// TestListenUnixLockFileIsSidecar checks that the sidecar lock
// file stays beside the socket and that TCP listeners create none.
func TestListenUnixLockFileIsSidecar(t *testing.T) {
	t.Chdir(t.TempDir())
	l, err := Listen("tcp://127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read directory: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("a TCP listener created files: %v", entries)
	}
	u, err := Listen("unix://g.sock")
	if err != nil {
		t.Fatal(err)
	}
	u.Close()
	if _, err := os.Lstat("g.sock" + unixLockSuffix); err != nil {
		t.Fatalf("lock file missing: %v", err)
	}
}
