// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// openChannelWithPausedConfiguration opens the channel of a new device and
// pauses its first configuration send after the device limits were read. The
// channel is registered, so the removal event worker can see it, while the
// handler has not queued the configuration. The returned function releases
// the paused send; it is safe to call more than once.
func openChannelWithPausedConfiguration(t *testing.T, env *testenv.Env, org *testenv.Org) (*testenv.Device, *testenv.FakeAgent, *hub.Conn, func()) {
	t.Helper()
	dev := env.EnrollDeviceT(t, org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	agent := env.NewFakeAgentT(t, dev)
	env.WaitForChannelAdmission()

	paused := make(chan struct{})
	release := make(chan struct{})
	var pauseOnce, releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseFn)
	env.App.Service.SetAfterConfigLimitsReadForTest(func(string) {
		first := false
		pauseOnce.Do(func() { first = true })
		if !first {
			return
		}
		close(paused)
		<-release
	})
	t.Cleanup(func() { env.App.Service.SetAfterConfigLimitsReadForTest(nil) })

	agent.OpenChannelWithoutStateReport()
	select {
	case <-paused:
	case <-time.After(10 * time.Second):
		t.Fatal("the first configuration send did not read the limits")
	}
	conn := env.App.Service.Hub.Get(dev.ID)
	if conn == nil {
		t.Fatal("the paused channel is not registered")
	}
	return dev, agent, conn, releaseFn
}

// requireNoEnvelopeFor fails when the agent receives any envelope within d.
// A server that queues the clean-up command ahead of the configuration
// delivers it inside this window.
func requireNoEnvelopeFor(t *testing.T, agent *testenv.FakeAgent, d time.Duration) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if received := agent.Received(); len(received) > 0 {
			t.Fatalf("the agent received %T before the configuration", received[0].GetMessage())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestRemovalDuringInitialConfigurationKeepsConfigurationFirst removes a
// device while the first configuration send of its channel waits for the
// device limits. The removal event worker finds the registered channel at
// once, but the configuration must stay the first envelope: the agent then
// receives the clean-up command and the close.
func TestRemovalDuringInitialConfigurationKeepsConfigurationFirst(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev, agent, _, release := openChannelWithPausedConfiguration(t, env, org)

	if err := removeDeviceWithContext(t.Context(), org, dev.ID); err != nil {
		t.Fatal(err)
	}
	requireNoEnvelopeFor(t, agent, time.Second)
	release()

	requireCleanUpThenClose(t, agent, 0)
	received := agent.Received()
	if len(received) < 2 {
		t.Fatalf("the agent received %d envelopes, want the configuration and the clean-up command", len(received))
	}
	if received[0].GetConfiguration() == nil {
		t.Fatalf("the first envelope is %T, want the configuration", received[0].GetMessage())
	}
	if received[1].GetCommand().GetCleanUp() == nil {
		t.Fatalf("the second envelope is %T, want the clean-up command", received[1].GetMessage())
	}
}

// TestRemovalDuringFailedInitialConfigurationClosesWithoutCleanUp ends the
// channel while its first configuration send waits for the device limits and
// removes the device in that window. The removal event worker is not held
// beyond the failed send, the channel closes, and the agent receives neither
// a clean-up command nor any envelope ahead of a configuration.
func TestRemovalDuringFailedInitialConfigurationClosesWithoutCleanUp(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev, agent, conn, release := openChannelWithPausedConfiguration(t, env, org)

	if err := removeDeviceWithContext(t.Context(), org, dev.ID); err != nil {
		t.Fatal(err)
	}
	removalID, err := events.LatestID(t.Context(), env.DB.Pool)
	if err != nil {
		t.Fatal(err)
	}
	// The configuration send fails: it queues nothing on a closed channel.
	conn.Close(errors.New("the test ended the channel during the initial configuration"))
	release()

	select {
	case <-agent.Closed():
	case <-time.After(10 * time.Second):
		t.Fatal("the channel stayed open after the failed configuration")
	}
	testenv.Eventually(t, "the removal event to be processed", func() bool {
		cursor, ok := env.App.Control.ProcessedCursor()
		return ok && cursor >= removalID
	})
	for _, e := range agent.Received() {
		if e.GetCommand().GetCleanUp() != nil {
			t.Fatal("the agent received a clean-up command although its initial configuration failed")
		}
		if e.GetConfiguration() == nil {
			t.Fatalf("the agent received %T on a channel whose initial configuration failed", e.GetMessage())
		}
	}
}

// TestRemovalWaitForStalledInitialConfigurationIsBounded removes a device
// whose first configuration send never ends and then removes a second device.
// The first removal event waits for the configuration only up to
// Timing.InitialConfigurationWait, so the event worker closes the stuck channel
// without a clean-up command, goes on with the next event, and the agent never
// receives an envelope ahead of its configuration.
func TestRemovalWaitForStalledInitialConfigurationIsBounded(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, func(o *app.Options) { o.Timing.InitialConfigurationWait = 300 * time.Millisecond })
	org := env.NewOrg("alice")
	dev, agent, conn, release := openChannelWithPausedConfiguration(t, env, org)
	other := env.EnrollDeviceT(t, org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)

	if err := removeDeviceWithContext(t.Context(), org, dev.ID); err != nil {
		t.Fatal(err)
	}
	if err := removeDeviceWithContext(t.Context(), org, other.ID); err != nil {
		t.Fatal(err)
	}
	lastID, err := events.LatestID(t.Context(), env.DB.Pool)
	if err != nil {
		t.Fatal(err)
	}
	// The first configuration send stays paused throughout this phase.
	testenv.Eventually(t, "the event worker to pass the removal of the stalled channel", func() bool {
		cursor, ok := env.App.Control.ProcessedCursor()
		return ok && cursor >= lastID
	})
	select {
	case <-conn.Done():
	default:
		t.Fatal("the stalled channel stayed open after the wait ended")
	}
	if !strings.Contains(env.Logs.String(), "device_removal_cleanup_skipped") {
		t.Fatal("the skipped clean-up is not logged")
	}
	requireNoEnvelopeFor(t, agent, 200*time.Millisecond)
	release()
	select {
	case <-agent.Closed():
	case <-time.After(10 * time.Second):
		t.Fatal("the channel handler did not end after the configuration send was released")
	}
	for _, e := range agent.Received() {
		if e.GetCommand().GetCleanUp() != nil {
			t.Fatal("the agent received a clean-up command although the wait for its configuration ended")
		}
	}
}
