// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"testing"
	"time"
)

type recordedWaitTimer struct {
	ch      chan time.Time
	stopped int
}

func (r *recordedWaitTimer) C() <-chan time.Time { return r.ch }
func (r *recordedWaitTimer) Stop()               { r.stopped++ }

func TestDefaultWaitTimerExpires(t *testing.T) {
	t.Parallel()
	timer := (&Engine{}).waitTimer(time.Millisecond)
	defer timer.Stop()
	select {
	case <-timer.C():
	case <-time.After(5 * time.Second):
		t.Fatal("the default wait timer did not expire")
	}
	timer.Stop() // Stopping after expiry must not panic or block.
}

func TestDefaultWaitTimerStopPreventsExpiry(t *testing.T) {
	t.Parallel()
	timer := (&Engine{}).waitTimer(time.Hour)
	timer.Stop()
	select {
	case <-timer.C():
		t.Fatal("a stopped wait timer expired")
	case <-time.After(20 * time.Millisecond):
	}
}

func TestWaitTimerFactoryReplacesAndRestoresDefault(t *testing.T) {
	t.Parallel()
	e := &Engine{}
	var requested []time.Duration
	fake := &recordedWaitTimer{ch: make(chan time.Time, 1)}
	e.SetWaitTimerFactory(func(d time.Duration) WaitTimer {
		requested = append(requested, d)
		return fake
	})
	if got := e.waitTimer(3 * time.Second); got != WaitTimer(fake) {
		t.Fatalf("waitTimer returned %T, want the factory timer", got)
	}
	if len(requested) != 1 || requested[0] != 3*time.Second {
		t.Fatalf("factory requests = %v, want [3s]", requested)
	}
	e.SetWaitTimerFactory(nil)
	restored := e.waitTimer(time.Hour)
	defer restored.Stop()
	if _, ok := restored.(systemWaitTimer); !ok {
		t.Fatalf("a nil factory selected %T, want the time.Timer default", restored)
	}
}
