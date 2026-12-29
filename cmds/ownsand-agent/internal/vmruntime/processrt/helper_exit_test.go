// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

var original = identifiedProcess{pid: 4242, start: "start-a"}

// scriptedTable returns the observations in order and then repeats the last.
func scriptedTable(probes []processProbe, err error) (func(context.Context, int) (processProbe, error), *atomic.Int32) {
	var calls atomic.Int32
	return func(context.Context, int) (processProbe, error) {
		n := int(calls.Add(1)) - 1
		if err != nil {
			return processProbe{}, err
		}
		return probes[min(n, len(probes)-1)], nil
	}, &calls
}

func checkWith(probe func(context.Context, int) (processProbe, error), kill func(context.Context, int) error) helperExitCheck {
	return helperExitCheck{probe: probe, kill: kill, poll: time.Millisecond}
}

func TestConfirmHelperExitVerifiedByProcessTable(t *testing.T) {
	t.Parallel()
	for name, probe := range map[string]processProbe{
		"PID is gone":               {},
		"process is a zombie":       {exists: true, dead: true, start: original.start},
		"PID reused by new process": {exists: true, start: "start-b"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			probe, _ := scriptedTable([]processProbe{probe}, nil)
			var kills atomic.Int32
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			got := confirmHelperExit(ctx, original, checkWith(probe, func(context.Context, int) error { kills.Add(1); return nil }))
			if got != helperExitVerified {
				t.Errorf("verdict = %v; want verified", got)
			}
			if kills.Load() != 0 {
				t.Errorf("kills = %d; want none, because the original helper is not there", kills.Load())
			}
		})
	}
}

func TestConfirmHelperExitCleansExitedSession(t *testing.T) {
	t.Parallel()
	zombie := processProbe{exists: true, dead: true, start: original.start}
	reused := processProbe{exists: true, start: "start-b"}
	alive := processProbe{exists: true, start: original.start}
	failure := errors.New("session cleanup failed")
	for _, tc := range []struct {
		name      string
		probes    []processProbe
		killErr   error
		want      helperExit
		wantKills int
	}{
		{name: "absent", probes: []processProbe{{}}, want: helperExitVerified, wantKills: 1},
		{name: "zombie", probes: []processProbe{zombie}, want: helperExitVerified, wantKills: 1},
		{name: "reused", probes: []processProbe{reused}, want: helperExitVerified},
		{name: "reused after absence", probes: []processProbe{{}, reused}, want: helperExitVerified},
		{name: "reused after zombie", probes: []processProbe{zombie, reused}, want: helperExitVerified},
		{name: "failed cleanup after exit", probes: []processProbe{{}}, killErr: failure, want: helperExitUnconfirmed, wantKills: 1},
		{name: "failed cleanup while alive", probes: []processProbe{alive, {}}, killErr: failure, want: helperExitUnconfirmed, wantKills: 1},
		{name: "live helper killed once", probes: []processProbe{alive, zombie}, want: helperExitVerified, wantKills: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			probe, _ := scriptedTable(tc.probes, nil)
			kills := 0
			check := checkWith(probe, func(_ context.Context, pid int) error {
				kills++
				if pid != original.pid {
					t.Errorf("session kill targeted %d; want %d", pid, original.pid)
				}
				return tc.killErr
			})
			check.cleanExitedSession = true
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if got := confirmHelperExit(ctx, original, check); got != tc.want {
				t.Errorf("verdict = %v; want %v", got, tc.want)
			}
			if kills != tc.wantKills {
				t.Errorf("kills = %d; want %d", kills, tc.wantKills)
			}
		})
	}
}

func TestConfirmHelperExitKillsOnlyTheVerifiedIdentityOnce(t *testing.T) {
	t.Parallel()
	alive := processProbe{exists: true, start: original.start}
	probe, calls := scriptedTable([]processProbe{alive, alive, alive, {}}, nil)
	var killed atomic.Int32
	var killedPID atomic.Int32
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got := confirmHelperExit(ctx, original, checkWith(probe, func(_ context.Context, pid int) error {
		killed.Add(1)
		killedPID.Store(int32(pid))
		return nil
	}))
	if got != helperExitVerified {
		t.Fatalf("verdict = %v; want verified after the kill", got)
	}
	if killed.Load() != 1 || int(killedPID.Load()) != original.pid {
		t.Errorf("kills = %d of PID %d; want one kill of PID %d", killed.Load(), killedPID.Load(), original.pid)
	}
	if calls.Load() < 4 {
		t.Errorf("probes = %d; want the check to go on until the exit shows", calls.Load())
	}
}

func TestConfirmHelperExitStaysUnconfirmedWhileHelperRuns(t *testing.T) {
	t.Parallel()
	probe, _ := scriptedTable([]processProbe{{exists: true, start: original.start}}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	got := confirmHelperExit(ctx, original, checkWith(probe, func(context.Context, int) error { return errors.New("kill failed") }))
	if got != helperExitUnconfirmed {
		t.Errorf("verdict = %v; want unconfirmed for a helper that runs after the bounded check", got)
	}
}

func TestConfirmHelperExitProbeFailureProvesNothing(t *testing.T) {
	t.Parallel()
	probe, _ := scriptedTable(nil, errors.New("ps failed"))
	var kills atomic.Int32
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	got := confirmHelperExit(ctx, original, checkWith(probe, func(context.Context, int) error { kills.Add(1); return nil }))
	if got != helperExitUnconfirmed {
		t.Errorf("verdict = %v; want unconfirmed when the process table cannot be read", got)
	}
	if kills.Load() != 0 {
		t.Errorf("kills = %d; want none without a verified identity", kills.Load())
	}
}

func TestConfirmHelperExitNeedsKnownIdentity(t *testing.T) {
	t.Parallel()
	for name, id := range map[string]identifiedProcess{
		"no PID":        {start: "start-a"},
		"no start time": {pid: 4242},
		"nothing":       {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			probe, calls := scriptedTable([]processProbe{{}}, nil)
			var kills atomic.Int32
			got := confirmHelperExit(context.Background(), id, checkWith(probe, func(context.Context, int) error { kills.Add(1); return nil }))
			if got != helperExitUnconfirmed {
				t.Errorf("verdict = %v; want unconfirmed, because a bare PID is not an identity", got)
			}
			if calls.Load() != 0 || kills.Load() != 0 {
				t.Errorf("probes = %d, kills = %d; want neither without an identity", calls.Load(), kills.Load())
			}
		})
	}
}

func TestHelperExitProof(t *testing.T) {
	t.Parallel()
	for verdict, want := range map[helperExit]bool{
		helperExitUnconfirmed: false,
		helperExitVerified:    true,
		helperNeverStarted:    true,
	} {
		if got := verdict.proven(); got != want {
			t.Errorf("%v.proven() = %v; want %v", verdict, got, want)
		}
	}
	var zero helperExit
	if zero.proven() {
		t.Error("the zero verdict authorizes cleanup; want it unconfirmed")
	}
}
