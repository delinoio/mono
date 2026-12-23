// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const entitlementCheckID = "virtualization-entitlement"

// withoutEntitlement turns a sample into the one of the Virtualization runtime
// after a failed entitlement inspection: no guest OS, base image, hardware
// model or macOS support, but the image check and the Deferred entry stay.
func withoutEntitlement(caps vmruntime.Capabilities) vmruntime.Capabilities {
	caps.GuestOSes, caps.BaseImages, caps.MacOSHardwareModels = nil, nil, nil
	caps.MacOSGuestsSupported = false
	caps.Checks[0] = &ownsandv1.HypervisorCheck{CheckId: entitlementCheckID, Passed: false, Detail: "cannot inspect"}
	return caps
}

// TestHeartbeatRetainsMacOSImageWhenEntitlementFailsWhileDeferred checks that
// a deferred probe with a failed entitlement inspection reports the failure and
// keeps the last macOS image, hardware model and image check, also after the
// inspection recovers while the probe defers.
func TestHeartbeatRetainsMacOSImageWhenEntitlementFailsWhileDeferred(t *testing.T) {
	t.Parallel()
	const free = 10 << 30
	var published atomic.Pointer[func() vmruntime.Capabilities]
	publish := func(sample func() vmruntime.Capabilities) { published.Store(&sample) }
	publish(func() vmruntime.Capabilities { return macOSCapabilities("present", "model-1") })
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	a := newAgent(t, cp, st, id, func(opts *Options) {
		opts.FreeDisk = func() (int64, error) { return free, nil }
		opts.Runtime = capabilityRuntime{Runtime: opts.Runtime, probe: func(context.Context) vmruntime.Capabilities {
			return (*published.Load())()
		}}
	})
	t.Cleanup(a.shutdown)

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		c := &conn{queue: make(chan *ownsandv1.AgentEnvelope, sendQueue), done: make(chan struct{}), acked: time.Now()}
		a.conn = c
		initial, _ := a.sampleCapabilities(ctx)
		a.setCapabilities(ctx, c, initial.GetCapabilities())
		go a.heartbeats(ctx, c, cancel, time.Now(), initial)

		tick := func() *ownsandv1.CapabilityReport {
			t.Helper()
			time.Sleep(a.opts.HeartbeatInterval)
			synctest.Wait()
			if e := <-c.queue; e.GetHeartbeat() == nil {
				t.Fatalf("expected a heartbeat, got %v", e)
			}
			select {
			case e := <-c.queue:
				return e.GetCapabilityReport()
			default:
				return nil
			}
		}
		// require checks a report that keeps the last image and model. The
		// sample lists its guest OS, macOS support and checks as they are now.
		require := func(report *ownsandv1.CapabilityReport, entitled bool, model string) {
			t.Helper()
			if report == nil {
				t.Fatal("no capability report")
			}
			caps := report.GetCapabilities()
			if !slices.Contains(caps.GetBuiltBaseImages(), ownsandv1.BaseImage_BASE_IMAGE_MACOS) {
				t.Errorf("report omits BASE_IMAGE_MACOS: %v", caps.GetBuiltBaseImages())
			}
			if got := caps.GetMacosHardwareModels(); len(got) != 1 || string(got[0]) != model {
				t.Errorf("report hardware models = %q, want %q", got, model)
			}
			if got := caps.GetMacosGuestsSupported(); got != entitled {
				t.Errorf("report macOS support = %v, want %v", got, entitled)
			}
			if got := slices.Contains(caps.GetGuestOses(), ownsandv1.GuestOs_GUEST_OS_MACOS); got != entitled {
				t.Errorf("report guest OSes = %v, want macOS listed: %v", caps.GetGuestOses(), entitled)
			}
			checks := caps.GetHypervisorChecks()
			if checks[0].GetPassed() != entitled {
				t.Errorf("host check = %v, want passed %v", checks[0], entitled)
			}
			if checks[1].GetDetail() != model || !checks[1].GetPassed() {
				t.Errorf("macOS image check = %v, want the passing check of %q", checks[1], model)
			}
		}

		publish(func() vmruntime.Capabilities { return withoutEntitlement(macOSCapabilities("deferred", "")) })
		require(tick(), false, "model-1")
		publish(func() vmruntime.Capabilities { return macOSCapabilities("deferred", "") })
		require(tick(), true, "model-1")
		publish(func() vmruntime.Capabilities { return macOSCapabilities("present", "model-2") })
		require(tick(), true, "model-2")
	})
}

// TestInitialReportsWaitForDeferredMacOSProbeWithoutEntitlement checks that a deferred
// probe with a failed entitlement inspection opens no channel, so no initial
// report carries an unsampled image.
func TestInitialReportsWaitForDeferredMacOSProbeWithoutEntitlement(t *testing.T) {
	t.Parallel()
	var probes atomic.Int32
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	h := startWith(t, cp, st, id, func(opts *Options) {
		opts.Runtime = capabilityRuntime{Runtime: opts.Runtime, probe: func(context.Context) vmruntime.Capabilities {
			if probes.Add(1) <= 2 {
				return withoutEntitlement(macOSCapabilities("deferred", ""))
			}
			return macOSCapabilities("present", "model-2")
		}}
	})

	capability, _ := h.wait(0, "capability report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCapabilityReport() != nil })
	if n := probes.Load(); n < 3 {
		t.Errorf("probed %d times, want at least two deferred probes and one result", n)
	}
	if got := capability.GetCapabilityReport().GetCapabilities().GetBuiltBaseImages(); !slices.Contains(got, ownsandv1.BaseImage_BASE_IMAGE_MACOS) {
		t.Errorf("initial capability report images = %v, want BASE_IMAGE_MACOS", got)
	}
	if n := cp.Channels(); n != 1 {
		t.Errorf("control plane saw %d channels, want only the one after the deferred probes", n)
	}
}
