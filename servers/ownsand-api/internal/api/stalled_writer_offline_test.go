// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// holdDeviceLock takes the row lock of a device in a separate transaction,
// the lock that the offline write of a closing channel waits for. The
// transaction runs on a dedicated connection, so the lock holder does not
// use a connection of the application pool: with a small pool the holder
// and the blocked offline write would otherwise leave no connection for the
// RPCs of the test. The returned function releases the lock.
func holdDeviceLock(t *testing.T, env *testenv.Env, deviceID string) (release func()) {
	t.Helper()
	holder := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM devices WHERE device_id = $1 FOR UPDATE", deviceID)
	released := false
	return func() {
		t.Helper()
		if released {
			return
		}
		released = true
		// The rollback uses a bounded context that outlives the test
		// context, which is canceled before cleanup runs.
		finishFixtureLock(t, "roll back", holder.Rollback)
	}
}

// deviceState reads the device state with a bounded context. A readback that
// waits for an application pool connection or a lock fails with a timeout
// diagnostic instead of blocking until the package timeout.
func deviceState(t *testing.T, org *testenv.Org, deviceID string) ownsandv1.DeviceState {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancel()
	d, err := org.OwnerClient.Device.GetDevice(ctx, connect.NewRequest(&ownsandv1.GetDeviceRequest{OrganizationId: org.ID, DeviceId: deviceID}))
	if err != nil {
		if ctx.Err() != nil {
			t.Fatalf("device state readback did not finish within %s (the application pool may have no free connection or the device row stays locked): %v", fixtureLockTimeout, err)
		}
		t.Fatal(err)
	}
	return d.Msg.GetDevice().GetState()
}

func newStalledWriterEnv(t *testing.T) (*testenv.Env, chan time.Time) {
	t.Helper()
	drainExpiry := make(chan time.Time)
	env := testenv.New(t, func(o *app.Options) {
		o.Timing.WriterDrainAfter = func(time.Duration) <-chan time.Time {
			return drainExpiry
		}
	})
	env.App.Service.Hub.QueueFullWait = saturationQueueFullWait
	return env, drainExpiry
}

// closeSaturatedChannelUnderLock closes the saturated channel and lets
// the writer drain wait expire only after it holds the device row lock.
// It returns the function that releases the lock.
func closeSaturatedChannelUnderLock(t *testing.T, env *testenv.Env, dev *testenv.Device, agent *testenv.FakeAgent, drainExpiry chan<- time.Time) (release func()) {
	t.Helper()
	defer close(drainExpiry)
	conn := env.App.Service.Hub.Get(dev.ID)
	saturate(t, env, agent)
	agent.Heartbeat(901)
	select {
	case <-conn.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the saturated channel stayed open")
	}
	return holdDeviceLock(t, env, dev.ID)
}

// TestStalledWriterAbortedBeforeOfflineUpdate checks that the handler aborts
// the blocked transport write after the writer drain timeout even while the
// offline write waits for the device row lock, and that the offline write
// then completes once the lock is released. Before the abort was moved ahead
// of the offline write, a delayed offline write kept the blocked write, the
// handler and the outbound queue for as long as the lock was held.
func TestStalledWriterAbortedBeforeOfflineUpdate(t *testing.T) {
	t.Parallel()
	env, drainExpiry := newStalledWriterEnv(t)
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, nil)

	release := closeSaturatedChannelUnderLock(t, env, dev, agent, drainExpiry)
	testenv.Eventually(t, "the writer was found stalled", func() bool {
		return strings.Contains(env.Logs.String(), "agent_channel_writer_stalled")
	})
	// The stalled log is written before the abort is requested, so it does
	// not prove the abort. The agent that reads again observes the reset of
	// its stream only after the transport write was aborted: the handler
	// cannot return while the device row is locked, so nothing else ends
	// the stream. A delayed abort leaves the stream open until the lock is
	// released, and this wait then fails.
	agent.ResumeReads()
	select {
	case <-agent.Closed():
	case <-time.After(5 * time.Second):
		t.Fatalf("the blocked write was not aborted while the device row is locked:\n%s", env.Logs.String())
	}
	if err := agent.CloseErr(); err == nil || errors.Is(err, io.EOF) {
		t.Fatalf("the agent stream ended with %v, want a stream reset by the abort", err)
	}
	waitForLockWaiter(t, env, "FROM devices WHERE device_id", "FOR UPDATE")
	// The offline write is still waiting for the lock: the device is ONLINE
	// and the handler has not finished.
	logs := env.Logs.String()
	if strings.Contains(logs, "agent_channel_writer_abort_failed") {
		t.Fatalf("the abort of the blocked write failed:\n%s", logs)
	}
	if strings.Contains(logs, `"msg":"device_offline"`) || strings.Contains(logs, "agent_channel_writer_ended") {
		t.Fatalf("the offline write or the handler finished under the device lock:\n%s", logs)
	}
	if state := deviceState(t, org, dev.ID); state != ownsandv1.DeviceState_DEVICE_STATE_ONLINE {
		t.Fatalf("device state under the lock = %v, want ONLINE", state)
	}

	release()
	testenv.Eventually(t, "device offline after the lock release", func() bool {
		return deviceState(t, org, dev.ID) == ownsandv1.DeviceState_DEVICE_STATE_OFFLINE
	})
	testenv.Eventually(t, "the handler waited for the writer", func() bool {
		return strings.Contains(env.Logs.String(), "agent_channel_writer_ended")
	})
}

// TestStalledWriterReplacementChannelKeepsDeviceOnline checks that the
// protection of a replacement channel stays intact when the stalled writer is
// aborted before the offline write: a replacement channel that registers
// while the offline write waits for the device row lock keeps the device
// from going OFFLINE.
func TestStalledWriterReplacementChannelKeepsDeviceOnline(t *testing.T) {
	t.Parallel()
	env, drainExpiry := newStalledWriterEnv(t)
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, nil)

	// The replacement authenticates before the lock is taken: the
	// authentication writes the device row.
	cred := env.SessionCredential(dev)

	release := closeSaturatedChannelUnderLock(t, env, dev, agent, drainExpiry)
	// The old channel is unregistered as the current channel, then its
	// offline write waits for the lock.
	testenv.Eventually(t, "the old channel is unregistered", func() bool {
		return strings.Contains(env.Logs.String(), `"current":true`)
	})
	waitForLockWaiter(t, env, "FROM devices WHERE device_id", "FOR UPDATE")

	// The replacement registers before the offline write runs. It sends no
	// state report, so the device state stays the one of the old channel.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream := env.Clients(cred).Agent.Channel(ctx)
	defer func() { _ = stream.CloseRequest() }()
	// The stream opens on its first message. An envelope without a message
	// registers the channel and changes nothing else.
	if err := stream.Send(&ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{}}); err != nil {
		t.Fatal(err)
	}
	testenv.Eventually(t, "the replacement channel registered", func() bool {
		return env.App.Service.Hub.Get(dev.ID) != nil
	})
	// The old channel is already unregistered, so the registered channel is
	// the replacement. The skip below is only correct while this same live
	// channel stays current.
	replacement := env.App.Service.Hub.Get(dev.ID)
	release()
	// markOffline also logs device_offline_skipped when the lease period of
	// the old channel is no longer current, and it logs a failed offline
	// write as device_offline_update_failed. Only the skip with the
	// newer-channel reason proves that the replacement protected the device.
	testenv.Eventually(t, "the offline write was skipped for the replacement channel", func() bool {
		for _, rec := range deviceOfflineLogs(t, env, dev.ID) {
			switch rec.Msg {
			case "device_offline", "device_offline_update_failed":
				t.Fatalf("the stale channel logged %s for the device: %s", rec.Msg, rec.Line)
			case "device_offline_skipped":
				if rec.Reason != "a newer agent channel is registered" {
					t.Fatalf("device_offline_skipped reason = %q, want the newer agent channel reason: %s", rec.Reason, rec.Line)
				}
				return true
			}
		}
		return false
	})
	testenv.Eventually(t, "the handler waited for the writer", func() bool {
		return strings.Contains(env.Logs.String(), "agent_channel_writer_ended")
	})
	if current := env.App.Service.Hub.Get(dev.ID); current != replacement {
		t.Fatalf("the current channel after the stale cleanup = %p, want the replacement channel %p", current, replacement)
	}
	if state := deviceState(t, org, dev.ID); state != ownsandv1.DeviceState_DEVICE_STATE_ONLINE {
		t.Fatalf("device state = %v, want ONLINE", state)
	}
}

// TestGracefulChannelCloseDoesNotAbortWriter checks that a channel whose
// writer is not blocked drains without an abort: the offline write runs and
// no stalled-writer record appears.
func TestGracefulChannelCloseDoesNotAbortWriter(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	env.App.Service.Timing.WriterDrainTimeout = time.Second
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, nil)

	agent.Close()
	testenv.Eventually(t, "device offline", func() bool {
		return deviceState(t, org, dev.ID) == ownsandv1.DeviceState_DEVICE_STATE_OFFLINE
	})
	logs := env.Logs.String()
	for _, record := range []string{"agent_channel_writer_stalled", "agent_channel_writer_abort_failed", "agent_channel_writer_ended"} {
		if strings.Contains(logs, record) {
			t.Fatalf("a graceful close logged %s:\n%s", record, logs)
		}
	}
}
