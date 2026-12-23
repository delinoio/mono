// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package main

import (
	"context"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A process that a reap wait first sees gone after the shared deadline was not
// shown to be reaped in time, so the wait must time out for it.
func TestFixtureWaitReapedLateESRCH(t *testing.T) {
	t.Parallel()
	const budget = time.Second
	for _, tc := range []struct {
		name string
		pids []int
		// The probe of pending advances the clock by probeTakes. The signal of
		// pending advances it by signalTakes.
		pending     int
		probeTakes  time.Duration
		signalTakes time.Duration
		// want lists the parts of the timeout error; none means success.
		want []string
	}{
		{
			name: "after a late diagnostic", pids: []int{5}, pending: 5, probeTakes: 10 * time.Second,
			want: []string{"process 5 ", "before the deadline", `late response "S"`},
		},
		{
			name: "later PID after a late diagnostic", pids: []int{10, 20}, pending: 20, probeTakes: 10 * time.Second,
			want: []string{"process 20 ", "before the deadline", `late response "S"`},
		},
		{
			name: "later PID first observed late", pids: []int{10, 20}, pending: 20, signalTakes: budget + time.Nanosecond,
			want: []string{"process 20 ", "before the deadline", "no probe finished"},
		},
		{name: "at the deadline after a diagnostic", pids: []int{5}, pending: 5, probeTakes: budget},
		{name: "later PID at the deadline", pids: []int{10, 20}, pending: 20, signalTakes: budget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeFixtureOS(t)
			probed := false
			f.signalFn = func(f *fakeFixtureOS, pid int, _ syscall.Signal) error {
				if pid != tc.pending {
					return syscall.ESRCH
				}
				// With a probe delay, the pending process is alive until its
				// first diagnostic.
				if tc.probeTakes > 0 && !probed {
					return nil
				}
				f.clock = f.clock.Add(tc.signalTakes)
				return syscall.ESRCH
			}
			f.probeFn = func(f *fakeFixtureOS, _ context.Context, _ int, _ string) (string, error) {
				probed = true
				f.clock = f.clock.Add(tc.probeTakes)
				return "S", nil
			}
			err := f.env().waitReaped(f.clock.Add(budget), tc.pids...)
			if len(tc.want) == 0 {
				if err != nil {
					t.Fatalf("error = %v; want success at the deadline", err)
				}
				return
			}
			if err == nil {
				t.Fatal("waitReaped passed for a process first seen gone after the deadline")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error %q does not contain %q", err, want)
				}
			}
		})
	}
}
