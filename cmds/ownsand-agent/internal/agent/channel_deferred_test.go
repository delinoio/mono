// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const windowsImageCheckID = "windows-base-image"

// windowsCapabilities builds a runtime sample like the Hyper-V runtime does:
// a present image lists BASE_IMAGE_WINDOWS and a passing check, an absent one
// neither, and a deferred one only a placeholder check and the Deferred entry.
func windowsCapabilities(state string, detail string) vmruntime.Capabilities {
	caps := vmruntime.Capabilities{
		GuestOSes: []ownsandv1.GuestOs{ownsandv1.GuestOs_GUEST_OS_LINUX, ownsandv1.GuestOs_GUEST_OS_WINDOWS},
		Checks:    []*ownsandv1.HypervisorCheck{{CheckId: "hyper-v", Passed: true}},
	}
	caps.BaseImages = []ownsandv1.BaseImage{ownsandv1.BaseImage_BASE_IMAGE_LINUX}
	switch state {
	case "present":
		caps.BaseImages = append(caps.BaseImages, ownsandv1.BaseImage_BASE_IMAGE_WINDOWS)
		caps.Checks = append(caps.Checks, &ownsandv1.HypervisorCheck{CheckId: windowsImageCheckID, Passed: true, Detail: detail})
	case "absent":
		caps.Checks = append(caps.Checks, &ownsandv1.HypervisorCheck{CheckId: windowsImageCheckID, Passed: false, Detail: detail})
	case "deferred":
		caps.Checks = append(caps.Checks, &ownsandv1.HypervisorCheck{CheckId: windowsImageCheckID, Passed: false, Detail: detail})
		caps.Deferred = []vmruntime.DeferredBaseImage{{
			BaseImage: ownsandv1.BaseImage_BASE_IMAGE_WINDOWS, CheckID: windowsImageCheckID, Cause: errors.New("locked"),
		}}
	}
	return caps
}

// withoutHCS turns a sample into the one of the Hyper-V runtime after a failed
// HCS check: no guest OS or base image, but the image check and the Deferred
// entry stay.
func withoutHCS(caps vmruntime.Capabilities) vmruntime.Capabilities {
	caps.GuestOSes, caps.BaseImages = nil, nil
	caps.Checks[0] = &ownsandv1.HypervisorCheck{CheckId: "hyper-v", Passed: false, Detail: "not reachable"}
	return caps
}

// TestHeartbeatRetainsWindowsImageWhenHCSFailsWhileDeferred checks that a
// deferred probe with a failed HCS check reports the failure and keeps the last
// Windows image and check, also after the HCS recovers while the probe defers.
func TestHeartbeatRetainsWindowsImageWhenHCSFailsWhileDeferred(t *testing.T) {
	t.Parallel()
	const free = 10 << 30
	var published atomic.Pointer[vmruntime.Capabilities]
	publish := func(sample vmruntime.Capabilities) { published.Store(&sample) }
	publish(windowsCapabilities("present", "generation-1"))
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	a := newAgent(t, cp, st, id, func(opts *Options) {
		opts.FreeDisk = func() (int64, error) { return free, nil }
		opts.Runtime = capabilityRuntime{Runtime: opts.Runtime, probe: func(context.Context) vmruntime.Capabilities {
			// Copy the slices: retainDeferred replaces entries in place.
			caps := *published.Load()
			caps.Checks = slices.Clone(caps.Checks)
			caps.BaseImages = slices.Clone(caps.BaseImages)
			return caps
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
		requireWindows := func(report *ownsandv1.CapabilityReport, hcs bool) {
			t.Helper()
			if report == nil {
				t.Fatal("no capability report")
			}
			caps := report.GetCapabilities()
			if !slices.Contains(caps.GetBuiltBaseImages(), ownsandv1.BaseImage_BASE_IMAGE_WINDOWS) {
				t.Errorf("report omits BASE_IMAGE_WINDOWS: %v", caps.GetBuiltBaseImages())
			}
			if got := slices.Contains(caps.GetGuestOses(), ownsandv1.GuestOs_GUEST_OS_WINDOWS); got != hcs {
				t.Errorf("report guest OSes = %v, want Windows listed: %v", caps.GetGuestOses(), hcs)
			}
			checks := caps.GetHypervisorChecks()
			if checks[0].GetPassed() != hcs {
				t.Errorf("HCS check = %v, want passed %v", checks[0], hcs)
			}
			if checks[1].GetDetail() != "generation-1" || !checks[1].GetPassed() {
				t.Errorf("Windows image check = %v, want the last passing check", checks[1])
			}
		}

		publish(withoutHCS(windowsCapabilities("deferred", "deferred placeholder")))
		requireWindows(tick(), false)
		publish(windowsCapabilities("deferred", "deferred placeholder"))
		requireWindows(tick(), true)
		publish(windowsCapabilities("absent", "not built"))
		report := tick()
		if report == nil || slices.Contains(report.GetCapabilities().GetBuiltBaseImages(), ownsandv1.BaseImage_BASE_IMAGE_WINDOWS) {
			t.Errorf("a confirmed missing image was not reported as missing: %v", report)
		}
	})
}

// probeState is the state and detail that a heartbeat fixture publishes to its
// runtime probe. The probe builds a new capability sample from it on every
// call, because retainDeferred replaces the entries of the Checks slice in
// place: a sample that several probes shared would pass the replaced check to
// the next probe and hide a probe that skips the replacement.
type probeState struct{ state, detail string }

func TestRetainDeferredKeepsLastWindowsAnswer(t *testing.T) {
	t.Parallel()
	last := &ownsandv1.DeviceCapabilities{
		BuiltBaseImages: []ownsandv1.BaseImage{ownsandv1.BaseImage_BASE_IMAGE_LINUX, ownsandv1.BaseImage_BASE_IMAGE_WINDOWS},
		HypervisorChecks: []*ownsandv1.HypervisorCheck{
			{CheckId: "hyper-v", Passed: true},
			{CheckId: windowsImageCheckID, Passed: true, Detail: "generation-1"},
		},
	}
	sample := windowsCapabilities("deferred", "placeholder")
	current := &ownsandv1.DeviceCapabilities{BuiltBaseImages: sample.BaseImages, HypervisorChecks: sample.Checks}
	retainDeferred(current, last, sample.Deferred)
	if !slices.Contains(current.GetBuiltBaseImages(), ownsandv1.BaseImage_BASE_IMAGE_WINDOWS) {
		t.Errorf("deferred probe dropped BASE_IMAGE_WINDOWS: %v", current.GetBuiltBaseImages())
	}
	if got := current.GetHypervisorChecks()[1]; got.GetDetail() != "generation-1" || !got.GetPassed() {
		t.Errorf("deferred probe replaced the last Windows check: %v", got)
	}

	// A last report without the image stays without it: deferral never adds
	// an image.
	// The sample is new: the first case replaced a check of the first one.
	lastWithout := &ownsandv1.DeviceCapabilities{HypervisorChecks: []*ownsandv1.HypervisorCheck{{CheckId: windowsImageCheckID, Detail: "not built"}}}
	sample = windowsCapabilities("deferred", "placeholder")
	current = &ownsandv1.DeviceCapabilities{BuiltBaseImages: []ownsandv1.BaseImage{ownsandv1.BaseImage_BASE_IMAGE_LINUX}, HypervisorChecks: sample.Checks}
	retainDeferred(current, lastWithout, sample.Deferred)
	if slices.Contains(current.GetBuiltBaseImages(), ownsandv1.BaseImage_BASE_IMAGE_WINDOWS) {
		t.Errorf("deferred probe added BASE_IMAGE_WINDOWS: %v", current.GetBuiltBaseImages())
	}
	if got := current.GetHypervisorChecks()[1]; got.GetDetail() != "not built" || got.GetPassed() {
		t.Errorf("deferred probe check = %v, want the last failed %q check", got, "not built")
	}
}

// TestHeartbeatRetainsWindowsImageWhileProbeDefers checks that a probe that an
// install defers sends no report that omits BASE_IMAGE_WINDOWS, heartbeats
// continue, and the first successful probe reports the replacement generation.
func TestHeartbeatRetainsWindowsImageWhileProbeDefers(t *testing.T) {
	t.Parallel()
	const free = 10 << 30
	var published atomic.Pointer[probeState]
	published.Store(&probeState{"present", "generation-1"})
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	a := newAgent(t, cp, st, id, func(opts *Options) {
		opts.FreeDisk = func() (int64, error) { return free, nil }
		opts.Runtime = capabilityRuntime{Runtime: opts.Runtime, probe: func(context.Context) vmruntime.Capabilities {
			s := published.Load()
			return windowsCapabilities(s.state, s.detail)
		}}
	})
	t.Cleanup(a.shutdown)

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		c := &conn{queue: make(chan *ownsandv1.AgentEnvelope, sendQueue), done: make(chan struct{}), acked: time.Now()}
		a.conn = c
		initial, deferred := a.sampleCapabilities(ctx)
		if len(deferred) != 0 || !slices.Contains(initial.GetCapabilities().GetBuiltBaseImages(), ownsandv1.BaseImage_BASE_IMAGE_WINDOWS) {
			t.Fatalf("initial sample = %v, deferred %v", initial, deferred)
		}
		a.setCapabilities(ctx, c, initial.GetCapabilities())
		go a.heartbeats(ctx, c, cancel, time.Now(), initial)

		publish := func(state, detail string) { published.Store(&probeState{state, detail}) }
		tick := func(seq uint64) *ownsandv1.CapabilityReport {
			t.Helper()
			time.Sleep(a.opts.HeartbeatInterval)
			synctest.Wait()
			select {
			case e := <-c.queue:
				if e.GetHeartbeat().GetSequence() != seq {
					t.Fatalf("heartbeat sequence = %d, want %d", e.GetHeartbeat().GetSequence(), seq)
				}
			default:
				t.Fatalf("missing heartbeat %d", seq)
			}
			select {
			case e := <-c.queue:
				return e.GetCapabilityReport()
			default:
				return nil
			}
		}

		// The install holds exclusive access between its renames for three
		// heartbeats; no report may omit the image and every heartbeat is sent.
		publish("deferred", "deferred placeholder")
		for seq := uint64(1); seq <= 3; seq++ {
			if report := tick(seq); report != nil {
				t.Fatalf("heartbeat %d: a deferred probe sent a capability report: %v", seq, report)
			}
		}
		if !slices.Contains(a.status.BaseImages, ownsandv1.BaseImage_BASE_IMAGE_WINDOWS.String()) {
			t.Errorf("local status lost BASE_IMAGE_WINDOWS during deferral: %v", a.status.BaseImages)
		}

		// The install finished: the next probe sees the replacement.
		publish("present", "generation-2")
		report := tick(4)
		if report == nil {
			t.Fatal("the replacement generation was not reported")
		}
		caps := report.GetCapabilities()
		if !slices.Contains(caps.GetBuiltBaseImages(), ownsandv1.BaseImage_BASE_IMAGE_WINDOWS) {
			t.Errorf("replacement report omits BASE_IMAGE_WINDOWS: %v", caps.GetBuiltBaseImages())
		}
		var detail string
		for _, check := range caps.GetHypervisorChecks() {
			if check.GetCheckId() == windowsImageCheckID {
				detail = check.GetDetail()
			}
		}
		if detail != "generation-2" {
			t.Errorf("replacement report Windows check detail = %q, want generation-2", detail)
		}

		// A confirmed missing image still omits the capability.
		publish("absent", "not built")
		report = tick(5)
		if report == nil || slices.Contains(report.GetCapabilities().GetBuiltBaseImages(), ownsandv1.BaseImage_BASE_IMAGE_WINDOWS) {
			t.Errorf("a confirmed missing image was not reported as missing: %v", report)
		}
	})
}

// TestInitialReportsWaitForAuthoritativeWindowsResult checks that a probe that
// defers during channel setup opens no channel and that both initial reports
// use the one result of the later successful probe.
func TestInitialReportsWaitForAuthoritativeWindowsResult(t *testing.T) {
	t.Parallel()
	var probes atomic.Int32
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	h := startWith(t, cp, st, id, func(opts *Options) {
		opts.Runtime = capabilityRuntime{Runtime: opts.Runtime, probe: func(context.Context) vmruntime.Capabilities {
			switch probes.Add(1) {
			case 1:
				return windowsCapabilities("deferred", "deferred placeholder")
			case 2:
				return withoutHCS(windowsCapabilities("deferred", "deferred placeholder"))
			}
			return windowsCapabilities("present", "generation-2")
		}}
	})

	capability, i := h.wait(0, "capability report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCapabilityReport() != nil })
	state, _ := h.wait(i+1, "state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })
	if n := probes.Load(); n < 3 {
		t.Errorf("probed %d times, want at least two deferred probes and one result", n)
	}
	want := []ownsandv1.BaseImage{ownsandv1.BaseImage_BASE_IMAGE_LINUX, ownsandv1.BaseImage_BASE_IMAGE_WINDOWS}
	if got := capability.GetCapabilityReport().GetCapabilities().GetBuiltBaseImages(); !slices.Equal(got, want) {
		t.Errorf("initial capability report images = %v, want %v", got, want)
	}
	if got := state.GetStateReport().GetBuiltBaseImages(); !slices.Equal(got, want) {
		t.Errorf("initial state report images = %v, want the same %v", got, want)
	}
	if n := cp.Channels(); n != 1 {
		t.Errorf("control plane saw %d channels, want only the one after the deferred probes", n)
	}
	placeholder := func(e *ownsandv1.AgentEnvelope) bool {
		for _, check := range e.GetCapabilityReport().GetCapabilities().GetHypervisorChecks() {
			if check.GetDetail() == "deferred placeholder" {
				return true
			}
		}
		return false
	}
	if e, _ := cp.WaitFor(100*time.Millisecond, 0, placeholder); e != nil {
		t.Errorf("a deferred placeholder reached the control plane: %v", e)
	}
}

// TestInitialDeferredProbeStopsOnCancellationWithoutReport checks that
// canceling the agent while the probe defers publishes nothing and ends the
// retry.
func TestInitialDeferredProbeStopsOnCancellationWithoutReport(t *testing.T) {
	t.Parallel()
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	var probes atomic.Int32
	h := startWith(t, cp, st, id, func(opts *Options) {
		opts.Runtime = capabilityRuntime{Runtime: opts.Runtime, probe: func(context.Context) vmruntime.Capabilities {
			probes.Add(1)
			return windowsCapabilities("deferred", "deferred placeholder")
		}}
	})
	deadline := time.Now().Add(10 * time.Second)
	for probes.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if probes.Load() < 3 {
		t.Fatalf("the agent did not retry the deferred probe: %d probes", probes.Load())
	}
	h.stop()
	select {
	case <-h.errc:
	case <-time.After(10 * time.Second):
		t.Fatal("the agent did not stop while the probe was deferred")
	}
	if n := cp.Channels(); n != 0 {
		t.Errorf("control plane saw %d channels, want none while the probe stayed deferred", n)
	}
	if n := cp.Received(); n != 0 {
		t.Errorf("the agent published %d envelopes while the probe stayed deferred", n)
	}
}

const macOSImageCheckID = "macos-base-image"

// macOSCapabilities builds a runtime sample like the Virtualization.framework
// runtime does: a present image lists BASE_IMAGE_MACOS, its hardware model and
// a passing check, an absent one none of them, and a deferred one only a
// placeholder check and the Deferred entry.
func macOSCapabilities(state string, model string) vmruntime.Capabilities {
	caps := vmruntime.Capabilities{
		GuestOSes:            []ownsandv1.GuestOs{ownsandv1.GuestOs_GUEST_OS_LINUX, ownsandv1.GuestOs_GUEST_OS_MACOS},
		MacOSGuestsSupported: true,
		BaseImages:           []ownsandv1.BaseImage{ownsandv1.BaseImage_BASE_IMAGE_LINUX},
		Checks:               []*ownsandv1.HypervisorCheck{{CheckId: "virtualization-framework", Passed: true}},
	}
	switch state {
	case "present":
		caps.BaseImages = append(caps.BaseImages, ownsandv1.BaseImage_BASE_IMAGE_MACOS)
		caps.MacOSHardwareModels = [][]byte{[]byte(model)}
		caps.Checks = append(caps.Checks, &ownsandv1.HypervisorCheck{CheckId: macOSImageCheckID, Passed: true, Detail: model})
	case "absent":
		caps.Checks = append(caps.Checks, &ownsandv1.HypervisorCheck{CheckId: macOSImageCheckID, Passed: false, Detail: "not built"})
	case "deferred":
		caps.Checks = append(caps.Checks, &ownsandv1.HypervisorCheck{CheckId: macOSImageCheckID, Passed: false, Detail: "deferred placeholder"})
		caps.Deferred = []vmruntime.DeferredBaseImage{{
			BaseImage: ownsandv1.BaseImage_BASE_IMAGE_MACOS, CheckID: macOSImageCheckID, Cause: errors.New("locked"),
		}}
	}
	return caps
}

func TestRetainDeferredKeepsLastMacOSAnswerAndModel(t *testing.T) {
	t.Parallel()
	last := &ownsandv1.DeviceCapabilities{
		BuiltBaseImages:     []ownsandv1.BaseImage{ownsandv1.BaseImage_BASE_IMAGE_LINUX, ownsandv1.BaseImage_BASE_IMAGE_MACOS},
		MacosHardwareModels: [][]byte{[]byte("image-model"), []byte("snapshot-model")},
		HypervisorChecks: []*ownsandv1.HypervisorCheck{
			{CheckId: "virtualization-framework", Passed: true},
			{CheckId: macOSImageCheckID, Passed: true, Detail: "generation-1"},
		},
	}
	sample := macOSCapabilities("deferred", "")
	// The current sample holds the model of a local snapshot only.
	current := &ownsandv1.DeviceCapabilities{
		BuiltBaseImages:     sample.BaseImages,
		MacosHardwareModels: [][]byte{[]byte("snapshot-model")},
		HypervisorChecks:    sample.Checks,
	}
	retainDeferred(current, last, sample.Deferred)
	if !slices.Contains(current.GetBuiltBaseImages(), ownsandv1.BaseImage_BASE_IMAGE_MACOS) {
		t.Errorf("deferred probe dropped BASE_IMAGE_MACOS: %v", current.GetBuiltBaseImages())
	}
	if got := current.GetMacosHardwareModels(); len(got) != 2 || string(got[0]) != "snapshot-model" || string(got[1]) != "image-model" {
		t.Errorf("deferred probe changed the hardware models: %q", got)
	}
	if got := current.GetHypervisorChecks()[1]; got.GetDetail() != "generation-1" || !got.GetPassed() {
		t.Errorf("deferred probe replaced the last macOS check: %v", got)
	}

	// A last report without the image adds neither the image nor a model. The
	// sample is new: the first case replaced a check of the first one.
	sample = macOSCapabilities("deferred", "")
	lastWithout := &ownsandv1.DeviceCapabilities{
		MacosHardwareModels: [][]byte{[]byte("snapshot-model"), []byte("deleted-snapshot-model")},
		HypervisorChecks:    []*ownsandv1.HypervisorCheck{{CheckId: macOSImageCheckID, Detail: "not built"}},
	}
	current = &ownsandv1.DeviceCapabilities{
		BuiltBaseImages:     []ownsandv1.BaseImage{ownsandv1.BaseImage_BASE_IMAGE_LINUX},
		MacosHardwareModels: [][]byte{[]byte("snapshot-model")},
		HypervisorChecks:    sample.Checks,
	}
	retainDeferred(current, lastWithout, sample.Deferred)
	if slices.Contains(current.GetBuiltBaseImages(), ownsandv1.BaseImage_BASE_IMAGE_MACOS) || len(current.GetMacosHardwareModels()) != 1 || string(current.GetMacosHardwareModels()[0]) != "snapshot-model" {
		t.Errorf("deferred probe added the image or a model: %v, %q", current.GetBuiltBaseImages(), current.GetMacosHardwareModels())
	}
	if got := current.GetHypervisorChecks()[1]; got.GetDetail() != "not built" || got.GetPassed() {
		t.Errorf("deferred probe check = %v, want the last failed %q check", got, "not built")
	}
}

// TestHeartbeatRetainsMacOSImageWhileProbeDefers checks that a due probe during
// a complete-to-complete replacement keeps BASE_IMAGE_MACOS and the model of
// the image in the last published report and in every report that another
// change makes due, that heartbeats continue, and that the next probe after
// the release reports the replacement generation.
func TestHeartbeatRetainsMacOSImageWhileProbeDefers(t *testing.T) {
	t.Parallel()
	var free atomic.Int64
	free.Store(10 << 30)
	var published atomic.Pointer[probeState]
	published.Store(&probeState{"present", "model-1"})
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	a := newAgent(t, cp, st, id, func(opts *Options) {
		opts.FreeDisk = func() (int64, error) { return free.Load(), nil }
		opts.Runtime = capabilityRuntime{Runtime: opts.Runtime, probe: func(context.Context) vmruntime.Capabilities {
			s := published.Load()
			return macOSCapabilities(s.state, s.detail)
		}}
	})
	t.Cleanup(a.shutdown)

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		c := &conn{queue: make(chan *ownsandv1.AgentEnvelope, sendQueue), done: make(chan struct{}), acked: time.Now()}
		a.conn = c
		initial, deferred := a.sampleCapabilities(ctx)
		if len(deferred) != 0 || !slices.Contains(initial.GetCapabilities().GetBuiltBaseImages(), ownsandv1.BaseImage_BASE_IMAGE_MACOS) {
			t.Fatalf("initial sample = %v, deferred %v", initial, deferred)
		}
		a.setCapabilities(ctx, c, initial.GetCapabilities())
		go a.heartbeats(ctx, c, cancel, time.Now(), initial)

		publish := func(state, detail string) { published.Store(&probeState{state, detail}) }
		tick := func(seq uint64) *ownsandv1.CapabilityReport {
			t.Helper()
			time.Sleep(a.opts.HeartbeatInterval)
			synctest.Wait()
			select {
			case e := <-c.queue:
				if e.GetHeartbeat().GetSequence() != seq {
					t.Fatalf("heartbeat sequence = %d, want %d", e.GetHeartbeat().GetSequence(), seq)
				}
			default:
				t.Fatalf("missing heartbeat %d", seq)
			}
			select {
			case e := <-c.queue:
				return e.GetCapabilityReport()
			default:
				return nil
			}
		}
		models := func(report *ownsandv1.CapabilityReport) []string {
			var out []string
			for _, m := range report.GetCapabilities().GetMacosHardwareModels() {
				out = append(out, string(m))
			}
			return out
		}
		macOSCheck := func(report *ownsandv1.CapabilityReport) *ownsandv1.HypervisorCheck {
			for _, check := range report.GetCapabilities().GetHypervisorChecks() {
				if check.GetCheckId() == macOSImageCheckID {
					return check
				}
			}
			return nil
		}

		// The install holds exclusive access between its renames: nothing is
		// reported while the probe only defers, and every heartbeat is sent.
		publish("deferred", "")
		for seq := uint64(1); seq <= 2; seq++ {
			if report := tick(seq); report != nil {
				t.Fatalf("heartbeat %d: a deferred probe sent a capability report: %v", seq, report)
			}
		}
		if !slices.Contains(a.status.BaseImages, ownsandv1.BaseImage_BASE_IMAGE_MACOS.String()) {
			t.Errorf("local status lost BASE_IMAGE_MACOS during deferral: %v", a.status.BaseImages)
		}

		// Another change makes a report due while the probe still defers: the
		// report keeps the image, its model and its check.
		free.Store(5 << 30)
		report := tick(3)
		if report == nil {
			t.Fatal("a free-disk change during deferral sent no report")
		}
		if got := report.GetCapabilities().GetFreeDiskBytes(); got != 5<<30 {
			t.Errorf("report during deferral free disk = %d, want %d", got, int64(5<<30))
		}
		if !slices.Contains(report.GetCapabilities().GetBuiltBaseImages(), ownsandv1.BaseImage_BASE_IMAGE_MACOS) {
			t.Errorf("report during deferral omits BASE_IMAGE_MACOS: %v", report.GetCapabilities().GetBuiltBaseImages())
		}
		if got := models(report); !slices.Equal(got, []string{"model-1"}) {
			t.Errorf("report during deferral hardware models = %q, want model-1", got)
		}
		if check := macOSCheck(report); check.GetDetail() != "model-1" || !check.GetPassed() {
			t.Errorf("report during deferral macOS check = %v, want the last passing check", check)
		}

		// The install finished: the next probe sees the replacement.
		publish("present", "model-2")
		report = tick(4)
		if report == nil {
			t.Fatal("the replacement generation was not reported")
		}
		if got := models(report); !slices.Equal(got, []string{"model-2"}) {
			t.Errorf("replacement report hardware models = %q, want model-2", got)
		}
		if !slices.Contains(report.GetCapabilities().GetBuiltBaseImages(), ownsandv1.BaseImage_BASE_IMAGE_MACOS) {
			t.Errorf("replacement report omits BASE_IMAGE_MACOS: %v", report.GetCapabilities().GetBuiltBaseImages())
		}

		// A confirmed missing image still omits the capability and the model.
		publish("absent", "")
		report = tick(5)
		if report == nil || slices.Contains(report.GetCapabilities().GetBuiltBaseImages(), ownsandv1.BaseImage_BASE_IMAGE_MACOS) || len(models(report)) != 0 {
			t.Errorf("a confirmed missing image was not reported as missing: %v", report)
		}
	})
}

// TestInitialReportsWaitForAuthoritativeMacOSResult checks that a probe that
// defers during channel setup opens no channel and that both initial reports
// use the one result of the later successful probe.
func TestInitialReportsWaitForAuthoritativeMacOSResult(t *testing.T) {
	t.Parallel()
	var probes atomic.Int32
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	h := startWith(t, cp, st, id, func(opts *Options) {
		opts.Runtime = capabilityRuntime{Runtime: opts.Runtime, probe: func(context.Context) vmruntime.Capabilities {
			if probes.Add(1) <= 2 {
				return macOSCapabilities("deferred", "")
			}
			return macOSCapabilities("present", "model-2")
		}}
	})

	capability, i := h.wait(0, "capability report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCapabilityReport() != nil })
	state, _ := h.wait(i+1, "state report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReport() != nil })
	if n := probes.Load(); n < 3 {
		t.Errorf("probed %d times, want at least two deferred probes and one result", n)
	}
	want := []ownsandv1.BaseImage{ownsandv1.BaseImage_BASE_IMAGE_LINUX, ownsandv1.BaseImage_BASE_IMAGE_MACOS}
	if got := capability.GetCapabilityReport().GetCapabilities().GetBuiltBaseImages(); !slices.Equal(got, want) {
		t.Errorf("initial capability report images = %v, want %v", got, want)
	}
	if got := state.GetStateReport().GetBuiltBaseImages(); !slices.Equal(got, want) {
		t.Errorf("initial state report images = %v, want the same %v", got, want)
	}
	if n := cp.Channels(); n != 1 {
		t.Errorf("control plane saw %d channels, want only the one after the deferred probes", n)
	}
}
