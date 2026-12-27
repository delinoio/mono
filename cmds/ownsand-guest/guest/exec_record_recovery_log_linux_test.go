// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux

package guest

import (
	"log/slog"
	"sync"
	"testing"
	"time"
)

// A recovered command is terminated although the logger never returns, at
// startup and after the SIGTERM alike.
func TestRecoveredExecTimeoutIsIndependentOfLogging(t *testing.T) {
	t.Parallel()
	for _, message := range []string{"exec timeout recovered after restart", "exec timeout reached; terminating"} {
		t.Run(message, func(t *testing.T) {
			t.Parallel()
			stateDir, _, _, pid := killedHelper(t, `trap "" TERM; echo $$ >"$DIR/pid"; exec sleep 60`, time.Second, execPhaseArmed, nil)
			handler := blockingExecHandler{
				Handler: slog.DiscardHandler,
				message: message,
				entered: make(chan struct{}),
				release: make(chan struct{}),
				exited:  make(chan struct{}),
			}
			release := sync.OnceFunc(func() { close(handler.release) })
			t.Cleanup(release)
			started := make(chan struct{})
			go func() {
				defer close(started)
				srv, err := New(Config{StateDir: stateDir, Clock: ClockModeIgnore, execKillGrace: 500 * time.Millisecond, Logger: slog.New(handler)})
				if err != nil {
					t.Error(err)
					return
				}
				t.Cleanup(func() { srv.Close() })
			}()
			select {
			case <-started:
			case <-time.After(execFixtureBound):
				t.Fatal("the helper did not start while its logger blocked")
			}
			waitForExecDiagnostic(t, message, handler.entered)
			eventually(t, "the recovered SIGKILL before the logger returns", func() bool { return !pidRunning(pid) })
			release()
			eventually(t, "the record removal", func() bool { return len(execRecordNames(t, stateDir)) == 0 })
		})
	}
}
