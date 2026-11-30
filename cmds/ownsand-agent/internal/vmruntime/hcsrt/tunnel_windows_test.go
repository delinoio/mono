// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"log/slog"
	"testing"
	"testing/synctest"
)

func TestRunTunnelJoinsAfterStopVMClearedNetDone(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		r := &Runtime{logger: slog.Default()}
		done := make(chan struct{})
		v := &vm{
			id:       "sandbox-test",
			exited:   make(chan struct{}),
			stopping: make(chan struct{}),
			netDone:  done,
		}

		stopped := make(chan struct{})
		var stopErr error
		go func() {
			defer close(stopped)
			stopErr = r.stopVM(v)
		}()

		// Let stopVM reach its join while the tunnel worker is still absent.
		synctest.Wait()
		if v.netDone != nil {
			t.Error("stopVM did not clear netDone")
		}
		select {
		case <-stopped:
			t.Error("stopVM returned before the tunnel worker closed its completion channel")
		default:
		}

		go r.runTunnel(v, nil, nil, done)
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Error("runTunnel did not close its completion channel")
		}
		select {
		case <-stopped:
			if stopErr != nil {
				t.Errorf("stopVM returned an error: %v", stopErr)
			}
		default:
			t.Error("stopVM did not return after tunnel completion")
		}
	})
}
