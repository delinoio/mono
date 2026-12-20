// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"context"
	"reflect"
	"syscall"
	"testing"
	"time"
)

// TestHelperStopSignalsLeaderBeforeGroup checks the order of the stop signals
// when the platform offers a leader-only signal. A group-wide SIGSTOP that
// reaches a child that Go started with clone(CLONE_VFORK) before its execve
// stops the child while the helper's starting thread sleeps until that
// execve, so the helper never stops (see signalHelper). The stop must reach
// only the helper first, and the rest of the group only after the helper is
// observed stopped. Other signals keep going to the whole group.
func TestHelperStopSignalsLeaderBeforeGroup(t *testing.T) {
	t.Parallel()
	type call struct {
		target string
		sig    syscall.Signal
	}
	var calls []call
	h := &vm{
		id: "sandbox",
		helper: helperProcess{
			pid: 1,
			signal: func(sig syscall.Signal) error {
				calls = append(calls, call{"group", sig})
				return nil
			},
			signalLeader: func(sig syscall.Signal) error {
				calls = append(calls, call{"leader", sig})
				return nil
			},
		},
		exited: make(chan struct{}),
	}
	observed := 0
	useStopSeams(t, h, func(context.Context, int) (bool, error) {
		observed++
		// The helper is observed stopped on the second probe, after the
		// leader's stop only.
		if want := []call{{"leader", sigStop}}; !reflect.DeepEqual(calls, want) {
			t.Errorf("signals before the helper was observed stopped = %v; want %v", calls, want)
		}
		return observed >= 2, nil
	}, 5*time.Second)

	if err := h.signalHelper(sigStop); err != nil {
		t.Fatal(err)
	}
	if err := h.waitHelperStopped(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Skipping the observer would still produce the final signal sequence,
	// so the probe count proves that the group stop followed an observation.
	if observed != 2 {
		t.Fatalf("helper stop probes = %d; want 2", observed)
	}
	if err := h.signalHelper(sigCont); err != nil {
		t.Fatal(err)
	}
	if err := h.signalHelper(sigKill); err != nil {
		t.Fatal(err)
	}
	want := []call{{"leader", sigStop}, {"group", sigStop}, {"group", sigCont}, {"group", sigKill}}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("signals = %v; want %v", calls, want)
	}
}
