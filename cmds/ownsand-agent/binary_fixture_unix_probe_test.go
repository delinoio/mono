// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package main

import (
	"context"
	"errors"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeFixtureOS is a fake clock with a scripted probe and signal. Nothing here
// starts a process or sleeps.
type fakeFixtureOS struct {
	t        *testing.T
	clock    time.Time
	probes   int
	probeCtx []context.Context
	// probeFn runs one probe; it may advance the clock.
	probeFn  func(f *fakeFixtureOS, ctx context.Context, pid int, field string) (string, error)
	signalFn func(f *fakeFixtureOS, pid int, sig syscall.Signal) error
	kills    []int
}

func (f *fakeFixtureOS) env() fixtureEnv {
	return fixtureEnv{
		probe: func(ctx context.Context, pid int, field string) (string, error) {
			f.probes++
			f.probeCtx = append(f.probeCtx, ctx)
			return f.probeFn(f, ctx, pid, field)
		},
		signal: func(pid int, sig syscall.Signal) error {
			if sig == syscall.SIGKILL {
				f.kills = append(f.kills, pid)
			}
			if f.signalFn == nil {
				return nil
			}
			return f.signalFn(f, pid, sig)
		},
		now:   func() time.Time { return f.clock },
		sleep: func(d time.Duration) { f.clock = f.clock.Add(d) },
	}
}

func newFakeFixtureOS(t *testing.T) *fakeFixtureOS {
	return &fakeFixtureOS{t: t, clock: time.Unix(1000, 0)}
}

func TestFixtureWaitStateOnTimeMatchPasses(t *testing.T) {
	t.Parallel()
	f := newFakeFixtureOS(t)
	f.probeFn = func(f *fakeFixtureOS, _ context.Context, _ int, _ string) (string, error) {
		f.clock = f.clock.Add(time.Second)
		if f.probes < 3 {
			return "S", nil
		}
		return "T", nil
	}
	if err := f.env().waitState(42, true, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if f.probes != 3 {
		t.Fatalf("probes = %d; want 3", f.probes)
	}
}

func TestFixtureWaitStateProbeSharesDeadline(t *testing.T) {
	t.Parallel()
	f := newFakeFixtureOS(t)
	f.probeFn = func(f *fakeFixtureOS, _ context.Context, _ int, _ string) (string, error) {
		f.clock = f.clock.Add(time.Millisecond)
		return "T", nil
	}
	start := f.clock
	if err := f.env().waitState(42, true, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	deadline, ok := f.probeCtx[0].Deadline()
	if !ok {
		t.Fatal("probe context has no deadline")
	}
	// The probe context carries the wait's absolute deadline, not a budget of
	// its own.
	if got := deadline.Sub(start); got != 5*time.Second {
		t.Fatalf("probe deadline %s after start; want 5s", got)
	}
}

func TestFixtureWaitStateLateMatchFails(t *testing.T) {
	t.Parallel()
	for _, lateBy := range []time.Duration{0, time.Second} {
		f := newFakeFixtureOS(t)
		// The probe returns a matching state exactly at, or after, expiry.
		f.probeFn = func(f *fakeFixtureOS, _ context.Context, _ int, _ string) (string, error) {
			f.clock = f.clock.Add(5*time.Second + lateBy)
			return "T", nil
		}
		err := f.env().waitState(42, true, 5*time.Second)
		if err == nil {
			t.Fatalf("late by %s: a matching response at or after the deadline passed", lateBy)
		}
		if !strings.Contains(err.Error(), "process 42") || !strings.Contains(err.Error(), "late response") {
			t.Fatalf("late by %s: error = %v", lateBy, err)
		}
		if f.probes != 1 {
			t.Fatalf("late by %s: probes = %d; want no probe after expiry", lateBy, f.probes)
		}
	}
}

func TestFixtureWaitStateIneligibleStates(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		state   string
		err     error
		stopped bool
	}{
		{"empty", "", nil, false},
		{"empty stopped", "", nil, true},
		{"zombie", "Z", nil, false},
		{"zombie stopped", "Z+", nil, true},
		{"probe error", "T", errors.New("signal: killed"), true},
		{"wrong state", "S", nil, true},
	} {
		f := newFakeFixtureOS(t)
		f.probeFn = func(_ *fakeFixtureOS, _ context.Context, _ int, _ string) (string, error) {
			return tc.state, tc.err
		}
		err := f.env().waitState(7, tc.stopped, 5*time.Second)
		if err == nil || !strings.Contains(err.Error(), "process 7") {
			t.Fatalf("%s: error = %v; want a timeout naming the PID", tc.name, err)
		}
		if !f.clock.Equal(time.Unix(1000, 0).Add(5 * time.Second)) {
			t.Fatalf("%s: clock advanced to %s; sleeps must be capped by the remaining time", tc.name, f.clock.Sub(time.Unix(1000, 0)))
		}
	}
}

func TestFixtureWaitReapedOneDeadlineAcrossPIDs(t *testing.T) {
	t.Parallel()
	f := newFakeFixtureOS(t)
	alive := map[int]bool{10: true, 20: true}
	f.signalFn = func(f *fakeFixtureOS, pid int, _ syscall.Signal) error {
		if pid == 10 && f.clock.After(time.Unix(1000, 0).Add(time.Second)) {
			alive[10] = false
		}
		if alive[pid] {
			return nil
		}
		return syscall.ESRCH
	}
	f.probeFn = func(_ *fakeFixtureOS, _ context.Context, _ int, _ string) (string, error) {
		return "S", nil
	}
	deadline := f.clock.Add(3 * time.Second)
	err := f.env().waitReaped(deadline, 10, 20)
	if err == nil || !strings.Contains(err.Error(), "process 20") {
		t.Fatalf("error = %v; want a timeout that names pending PID 20", err)
	}
	if !f.clock.Equal(deadline) {
		t.Fatalf("clock = %s; the second PID must not get a budget of its own", f.clock.Sub(time.Unix(1000, 0)))
	}
}

func TestFixtureWaitReapedTimeoutReportsLastDiagnosticsWithoutNewProbe(t *testing.T) {
	t.Parallel()
	f := newFakeFixtureOS(t)
	f.signalFn = func(_ *fakeFixtureOS, _ int, _ syscall.Signal) error { return nil }
	f.probeFn = func(f *fakeFixtureOS, _ context.Context, _ int, _ string) (string, error) {
		return "Ss", nil
	}
	err := f.env().waitReaped(f.clock.Add(time.Second), 5)
	if err == nil {
		t.Fatal("waitReaped passed for a live process")
	}
	for _, want := range []string{"process 5", `"Ss"`} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not contain %q", err, want)
		}
	}
	probes := f.probes
	if probes == 0 {
		t.Fatal("no probe recorded diagnostics")
	}
	// The failure message must come from the recorded observation; a probe
	// started at expiry would raise the count above the polling probes.
	want := int(time.Second / fixturePollInterval)
	if probes != want {
		t.Fatalf("probes = %d; want %d polling probes and none at expiry", probes, want)
	}
}

func TestFixtureWaitReapedLateProbeResponseDoesNotStartAnotherProbe(t *testing.T) {
	t.Parallel()
	f := newFakeFixtureOS(t)
	f.signalFn = func(_ *fakeFixtureOS, _ int, _ syscall.Signal) error { return nil }
	f.probeFn = func(f *fakeFixtureOS, _ context.Context, _ int, _ string) (string, error) {
		f.clock = f.clock.Add(10 * time.Second)
		return "S", nil
	}
	err := f.env().waitReaped(f.clock.Add(time.Second), 5)
	if err == nil || !strings.Contains(err.Error(), "late response") {
		t.Fatalf("error = %v; want a timeout with the late diagnostics", err)
	}
	if f.probes != 1 {
		t.Fatalf("probes = %d; want 1", f.probes)
	}
}

func TestFixtureWaitReapedReapedPasses(t *testing.T) {
	t.Parallel()
	f := newFakeFixtureOS(t)
	f.signalFn = func(_ *fakeFixtureOS, _ int, _ syscall.Signal) error { return syscall.ESRCH }
	f.probeFn = func(_ *fakeFixtureOS, _ context.Context, _ int, _ string) (string, error) {
		t.Error("probe started for a reaped process")
		return "", nil
	}
	if err := f.env().waitReaped(f.clock.Add(time.Second), 1, 2, 3); err != nil {
		t.Fatal(err)
	}
}

func TestFixtureKillIfMatches(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		pid      int
		identity string
		command  string
		err      error
		wantKill bool
	}{
		{"matching identity", 99, "sleep 123456", "/bin/sleep 123456", nil, true},
		{"reused PID", 99, "sleep 123456", "/usr/bin/vim", nil, false},
		{"empty command", 99, "sleep 123456", "", nil, false},
		{"probe timed out", 99, "sleep 123456", "/bin/sleep 123456", context.DeadlineExceeded, false},
		{"PID 1", 1, "sleep 123456", "/bin/sleep 123456", nil, false},
		{"empty identity", 99, "", "/bin/sleep 123456", nil, false},
	} {
		f := newFakeFixtureOS(t)
		f.probeFn = func(_ *fakeFixtureOS, _ context.Context, _ int, _ string) (string, error) {
			return tc.command, tc.err
		}
		f.env().killFixtureIfMatches(tc.pid, tc.identity)
		if got := len(f.kills) == 1 && f.kills[0] == tc.pid; got != tc.wantKill {
			t.Fatalf("%s: kills = %v; want kill=%t", tc.name, f.kills, tc.wantKill)
		}
	}
}

func TestFixtureCleanupProbeHasFiniteBudget(t *testing.T) {
	t.Parallel()
	f := newFakeFixtureOS(t)
	f.probeFn = func(_ *fakeFixtureOS, ctx context.Context, _ int, _ string) (string, error) {
		return "", ctx.Err()
	}
	f.env().killFixtureIfMatches(99, "sleep 123456")
	deadline, ok := f.probeCtx[0].Deadline()
	if !ok {
		t.Fatal("cleanup probe context has no deadline")
	}
	if remaining := time.Until(deadline); remaining <= 0 || remaining > fixtureProbeBudget {
		t.Fatalf("cleanup probe budget remaining = %s; want within (0, %s]", remaining, fixtureProbeBudget)
	}
}

func TestFixtureOSProbeCancelsAtDeadline(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := psProbe(ctx, 1, "stat"); err == nil {
		t.Fatal("psProbe ignored a cancelled context")
	}
}
