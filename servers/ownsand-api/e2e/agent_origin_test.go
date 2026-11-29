// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// Not parallel: the child processes inherit the API override from the test environment.
func TestFixtureIgnoresInheritedAgentAPIURL(t *testing.T) { //nolint:paralleltest // Sets the inherited API override.
	requireE2E(t)
	var alternateConnections atomic.Int64
	alternate := httptest.NewUnstartedServer(http.NotFoundHandler())
	// Count connections before HTTP parsing so an h2c attempt also counts.
	alternate.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			alternateConnections.Add(1)
		}
	}
	alternate.Start()
	t.Cleanup(func() {
		alternate.Close()
		if got := alternateConnections.Load(); got != 0 {
			t.Errorf("inherited API origin received %d connections, want 0", got)
		}
	})
	t.Setenv("OWNSAND_AGENT_API_URL", alternate.URL)

	s := newStack(t, stackOptions{noSandboxes: true})
	ctx := s.ctx(time.Minute)
	position := s.logs.position()
	s.killAgent(t, 0)
	position = s.waitForAgentChannelEvent(ctx, s.deviceID, agentChannelDisconnected, position)
	s.restartAgent(t, 0)
	s.waitForAgentChannelEvent(ctx, s.deviceID, agentStateReport, position)
}
