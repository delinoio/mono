// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// syntheticProbeBound only proves that a probe returned long before the sleeper
// of its synthetic command ended, not that it was fast.
const syntheticProbeBound = 20 * time.Second

type syntheticProbeResult struct {
	value string
	err   error
}

// startSyntheticProbe runs a shell script in place of ps and returns when the
// script created its marker file. The script receives the marker path as $1 and
// a sleep duration, which also identifies its sleeper, as $2. It must write the
// PID of the sleeper to the marker.
func startSyntheticProbe(t *testing.T, ctx context.Context, script string) <-chan syntheticProbeResult {
	t.Helper()
	// A unique duration lets the cleanup verify the identity of the sleeper.
	sleepSeconds := strconv.Itoa(100 + int(time.Now().UnixNano()%100000))
	marker := filepath.Join(t.TempDir(), "sleeper-pid")
	t.Cleanup(func() {
		data, err := os.ReadFile(marker)
		if err != nil {
			return
		}
		if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil {
			osFixtureEnv.killFixtureIfMatches(pid, sleepSeconds)
		}
	})
	result := make(chan syntheticProbeResult, 1)
	go func() {
		value, err := commandProbe(ctx, "/bin/sh", "-c", script, "synthetic-ps", marker, sleepSeconds)
		result <- syntheticProbeResult{value, err}
	}()
	deadline := time.Now().Add(syntheticProbeBound)
	for {
		if _, err := os.Stat(marker); err == nil {
			return result
		}
		if time.Now().After(deadline) {
			t.Fatal("synthetic probe did not record its sleeper")
		}
		time.Sleep(fixturePollInterval)
	}
}

func awaitSyntheticProbe(t *testing.T, result <-chan syntheticProbeResult) syntheticProbeResult {
	t.Helper()
	select {
	case r := <-result:
		return r
	case <-time.After(syntheticProbeBound):
		t.Fatalf("probe did not return within %s", syntheticProbeBound)
		return syntheticProbeResult{}
	}
}

// The scripts print a state before they stop making progress, so that an
// incomplete observation has partial output that must not reach the caller.
func TestFixtureCommandProbeIncompleteObservation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		script string
		cancel bool
		// wantWaitDelay is set when the command itself succeeds and only the
		// open pipe makes the observation incomplete.
		wantWaitDelay bool
	}{
		{
			name: "canceled with inherited stdout",
			script: `echo T
/bin/sleep "$2" &
echo "$!" > "$1.tmp" && /bin/mv "$1.tmp" "$1"
wait`,
			cancel: true,
		},
		{
			name: "exited with inherited stdout",
			script: `echo T
/bin/sleep "$2" &
echo "$!" > "$1.tmp" && /bin/mv "$1.tmp" "$1"`,
			wantWaitDelay: true,
		},
		{
			name: "canceled direct child",
			script: `echo T
echo "$$" > "$1.tmp" && /bin/mv "$1.tmp" "$1"
exec /bin/sleep "$2"`,
			cancel: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			result := startSyntheticProbe(t, ctx, tc.script)
			if tc.cancel {
				cancel()
			}
			r := awaitSyntheticProbe(t, result)
			if r.err == nil {
				t.Fatalf("probe passed with %q", r.value)
			}
			if tc.wantWaitDelay && !errors.Is(r.err, exec.ErrWaitDelay) {
				t.Fatalf("error = %v; want exec.ErrWaitDelay", r.err)
			}
			if r.value != "" {
				t.Fatalf("incomplete observation supplied %q (error %v)", r.value, r.err)
			}
		})
	}
}

func TestFixtureCommandProbeCompletedObservation(t *testing.T) {
	t.Parallel()
	value, err := commandProbe(t.Context(), "/bin/sh", "-c", "echo '  T  '")
	if err != nil || value != "T" {
		t.Fatalf("probe = %q, error %v; want T", value, err)
	}
}
