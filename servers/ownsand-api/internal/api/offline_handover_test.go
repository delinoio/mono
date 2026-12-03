// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

type handoverRenewalGate struct {
	mu      sync.RWMutex
	closed  bool
	blocked chan struct{}
}

var errHandoverRenewalBlocked = errors.New("fixture blocks renewal by the former lease holder")

func (g *handoverRenewalGate) renew(ctx context.Context, tryAcquire lease.RenewFunc) (bool, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if !g.closed {
		return tryAcquire(ctx)
	}
	select {
	case g.blocked <- struct{}{}:
	default:
	}
	return false, errHandoverRenewalBlocked
}

// close prevents new attempts and drains any database call already in progress
// so the original worker cannot reclaim the row after Release.
func (g *handoverRenewalGate) close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed = true
}

func newHandoverEnv(t *testing.T, ticks <-chan time.Time) (*testenv.Env, *handoverRenewalGate) {
	t.Helper()
	gate := &handoverRenewalGate{blocked: make(chan struct{}, 1)}
	env := testenv.New(t, func(o *app.Options) {
		o.LeaseRenew = gate.renew
		o.LeaseRenewTicks = ticks
	})
	return env, gate
}

// waitForBlockedHandoverRenewal forces a tick after release and verifies
// that the original worker leaves the lease row free for the peer.
func waitForBlockedHandoverRenewal(t *testing.T, env *testenv.Env, renewal *handoverRenewalGate, ticks chan<- time.Time) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	select {
	case ticks <- time.Now():
	case <-ctx.Done():
		t.Fatal("the original lease worker did not receive the renewal tick")
	}
	select {
	case <-renewal.blocked:
	case <-ctx.Done():
		t.Fatal("the original lease worker did not hit the renewal gate")
	}
	var leaseExists bool
	if err := env.DB.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM instance_leases WHERE lease_name = $1)", lease.Name).Scan(&leaseExists); err != nil {
		t.Fatalf("check for a reclaimed lease: %v", err)
	}
	if leaseExists {
		t.Fatal("the original lease worker reclaimed the row before the successor started")
	}
	t.Log("the original worker attempted renewal after release and the lease row stayed absent")
}

func checkHandoverLeaseHolder(t *testing.T, env *testenv.Env) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var holder string
	if err := env.DB.Pool.QueryRow(ctx, "SELECT holder FROM instance_leases WHERE lease_name = $1", lease.Name).Scan(&holder); err != nil {
		t.Fatalf("query the lease holder after handover: %v", err)
	}
	if want := env.App.Lease.InstanceID; holder != want {
		t.Fatalf("database lease holder = %q, want %q", holder, want)
	}
}

func runHandoverLease(t *testing.T, env *testenv.Env) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		env.App.Lease.Run(ctx)
	}()
	stop = func() {
		cancel()
		<-done
	}
	t.Cleanup(stop)
	env.WaitForLease()
	return stop
}

func pauseOfflineCleanup(t *testing.T, env *testenv.Env, deviceID string) (<-chan struct{}, func()) {
	t.Helper()
	conn := env.App.Service.Hub.Get(deviceID)
	if conn == nil {
		t.Fatal("device has no channel to close")
	}
	entered := make(chan struct{})
	resume := make(chan struct{})
	env.App.Service.Hub.OnClose(func(closed *hub.Conn) {
		if closed == conn {
			close(entered)
			<-resume
		}
	})
	return entered, sync.OnceFunc(func() { close(resume) })
}

func waitForOfflineLeaseSkip(t *testing.T, env *testenv.Env, deviceID string) {
	t.Helper()
	testenv.Eventually(t, "the old channel's offline write to skip", func() bool {
		for _, rec := range deviceOfflineLogs(t, env, deviceID) {
			switch rec.Msg {
			case "device_offline", "device_offline_update_failed":
				t.Fatalf("offline cleanup should skip instead of logging %s", rec.Msg)
			case "device_offline_skipped":
				if rec.Reason != "the channel's lease period is no longer current" {
					t.Fatalf("offline skip reason = %q", rec.Reason)
				}
				return true
			}
		}
		return false
	})
}

// assertLeasePeriodStillCurrent fails the test unless period is still the
// lease's current period and its bounded context is live. An offline skip
// observed while it holds was not caused by a local period loss.
func assertLeasePeriodStillCurrent(t *testing.T, env *testenv.Env, period *lease.Period) {
	t.Helper()
	current := env.App.Lease.WhileHeld(func(p *lease.Period) {
		if p != period {
			t.Errorf("the lease period changed to a different acquisition")
		}
	})
	if !current {
		t.Fatal("the local lease period ended, so the skip does not prove the database expiry check")
	}
	ctx, cancel := period.Context(t.Context())
	defer cancel()
	if err := ctx.Err(); err != nil {
		t.Fatalf("the local lease period context ended (%v), so the skip does not prove the database expiry check", err)
	}
}

// TestOfflineWriteAfterLeaseHandover keeps the old handler alive until the
// new holder has acknowledged the same device's full state report.
func TestOfflineWriteAfterLeaseHandover(t *testing.T) {
	t.Parallel()
	ticks := make(chan time.Time)
	env, renewal := newHandoverEnv(t, ticks)
	org := env.NewOrg("alice")
	dev, _ := setupAgent(t, env, org, nil)
	created, err := org.OwnerClient.Sandbox.CreateSandbox(context.Background(), connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatal(err)
	}
	sandboxID := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, org.OwnerClient, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)

	entered, resume := pauseOfflineCleanup(t, env, dev.ID)
	defer resume()
	renewal.close()
	env.App.Lease.Release()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("old channel did not reach the close listener")
	}

	waitForBlockedHandoverRenewal(t, env, renewal, ticks)

	successor := env.StartPeer()
	runHandoverLease(t, successor)
	agent := successor.NewFakeAgent(dev)
	agent.SetSandbox(sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED)
	agent.Connect() // Waits for the successor's StateReportAck.
	t.Log("successor acknowledged its state report while the former holder's cleanup was paused")

	resume()
	waitForOfflineLeaseSkip(t, env, dev.ID)
	if got := deviceState(t, org, dev.ID); got != ownsandv1.DeviceState_DEVICE_STATE_ONLINE {
		t.Fatalf("device state after the former holder's cleanup = %s, want ONLINE", got)
	}
	if got := getSandbox(t, org.OwnerClient, org.ID, sandboxID).GetState(); got != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("sandbox state after the former holder's cleanup = %s, want RUNNING", got)
	}
	agent.Heartbeat(42)
	agent.WaitFor("successor heartbeat ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == 42 })
	t.Log("former holder skipped its write; device stayed ONLINE, sandbox stayed RUNNING, and successor acknowledged a heartbeat")
}

func TestOfflineWriteDuringLeaseLossWhileDeviceRowHeld(t *testing.T) {
	t.Parallel()
	for _, sameInstance := range []bool{false, true} {
		name := "takeover"
		if sameInstance {
			name = "reacquisition"
		}
		t.Run(name, func(t *testing.T) {
			env, renewal := newHandoverEnv(t, nil)
			org := env.NewOrg("alice")
			dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
			env.WaitForLease()
			renewal.close()
			env.App.Lease.Release()
			holder := env.StartPeer()
			stop := runHandoverLease(t, holder)
			agent := holder.NewFakeAgent(dev)
			agent.Connect()

			releaseDevice := holdDeviceLock(t, env, dev.ID)
			defer releaseDevice()
			agent.Close()
			waitForLockWaiter(t, env, "FROM devices WHERE device_id", "FOR UPDATE")

			stopped := make(chan struct{})
			go func() {
				stop()
				close(stopped)
			}()
			select {
			case <-stopped:
			case <-time.After(5 * time.Second):
				t.Fatal("lease release waited for the device row")
			}
			successor := holder
			if !sameInstance {
				successor = env.StartPeer()
			}
			runHandoverLease(t, successor)
			t.Log("lease released and acquired while the device row remained locked")
			waitForOfflineLeaseSkip(t, env, dev.ID)
			releaseDevice()
			if got := deviceState(t, org, dev.ID); got != ownsandv1.DeviceState_DEVICE_STATE_ONLINE {
				t.Fatalf("device state after loss while waiting = %s, want ONLINE", got)
			}
		})
	}
}

func TestOfflineWriteFromEarlierLeasePeriodAfterReacquisition(t *testing.T) {
	t.Parallel()
	env, renewal := newHandoverEnv(t, nil)
	org := env.NewOrg("alice")
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	env.WaitForLease()
	renewal.close()
	env.App.Lease.Release()
	holder := env.StartPeer()
	stop := runHandoverLease(t, holder)
	agent := holder.NewFakeAgent(dev)
	agent.Connect()
	entered, resume := pauseOfflineCleanup(t, holder, dev.ID)
	defer resume()
	stop()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("old channel did not reach the close listener")
	}

	runHandoverLease(t, holder)
	resume()
	waitForOfflineLeaseSkip(t, env, dev.ID)
	if got := deviceState(t, org, dev.ID); got != ownsandv1.DeviceState_DEVICE_STATE_ONLINE {
		t.Fatalf("device state after cleanup from the earlier period = %s, want ONLINE", got)
	}
	t.Log("the old cleanup skipped even though the same instance held a new lease period")
}

func TestOfflineWriteChecksExpiryAfterLeaseRowWait(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, nil)

	ctx := context.Background()
	// markOffline logs one reason for a local period loss, a missing lease row
	// and the database expiry check. Capture the period the channel was
	// admitted under so the test can prove it is still current when the skip
	// is observed, which leaves the database check as the only cause.
	var period *lease.Period
	if !env.App.Lease.WhileHeld(func(p *lease.Period) { period = p }) {
		t.Fatal("the instance does not hold the lease")
	}
	tx := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM instance_leases WHERE lease_name = $1 FOR UPDATE", lease.Name)
	agent.Close()
	waitForLockWaiter(t, env, "FROM instance_leases", "FOR SHARE")
	// Expire the shared row after the cleanup transaction started, while
	// the server's local deadline is still current.
	if _, err := tx.Exec(ctx, "UPDATE instance_leases SET expire_time = clock_timestamp() WHERE lease_name = $1", lease.Name); err != nil {
		t.Fatal(err)
	}
	finishFixtureLock(t, "commit", tx.Commit)
	waitForOfflineLeaseSkip(t, env, dev.ID)
	assertLeasePeriodStillCurrent(t, env, period)
	if got := deviceState(t, org, dev.ID); got != ownsandv1.DeviceState_DEVICE_STATE_ONLINE {
		t.Fatalf("device state after database lease expiry = %s, want ONLINE", got)
	}
}
