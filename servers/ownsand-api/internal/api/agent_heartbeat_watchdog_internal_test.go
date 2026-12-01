// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
)

func TestHeartbeatWatchdogRefresh(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const timeout = 6 * time.Second
		conn := hub.New().Register(t.Context(), "device", "org")
		refresh := startHeartbeatWatchdog(conn, slog.New(slog.DiscardHandler), timeout)

		time.Sleep(timeout / 2)
		if !refresh() {
			t.Fatal("the watchdog rejected a heartbeat before its deadline")
		}
		time.Sleep(timeout/2 + time.Nanosecond)
		synctest.Wait()
		if cause := context.Cause(conn.Context()); cause != nil {
			t.Fatalf("channel closed after the previous deadline: %v", cause)
		}

		time.Sleep(timeout/2 - 2*time.Nanosecond)
		synctest.Wait()
		if cause := context.Cause(conn.Context()); cause != nil {
			t.Fatalf("channel closed before the refreshed deadline: %v", cause)
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if cause := context.Cause(conn.Context()); cause != errHeartbeatTimeout {
			t.Fatalf("channel cause at the refreshed deadline = %v, want %v", cause, errHeartbeatTimeout)
		}
	})
}

func TestHeartbeatWatchdogRejectsExpiredHeartbeat(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const timeout = 6 * time.Second
		conn := hub.New().Register(t.Context(), "device", "org")
		refresh := startHeartbeatWatchdog(conn, slog.New(slog.DiscardHandler), timeout)

		time.Sleep(timeout)
		if refresh() {
			t.Fatal("the watchdog accepted a heartbeat at the expired deadline")
		}
		synctest.Wait()
		if cause := context.Cause(conn.Context()); cause != errHeartbeatTimeout {
			t.Fatalf("channel cause at the expired deadline = %v, want %v", cause, errHeartbeatTimeout)
		}
	})
}
