// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/cpclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/update"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const (
	probeWindowsImage   = ownsandv1.BaseImage_BASE_IMAGE_WINDOWS
	probeWindowsCheckID = "windows-base-image"
)

type capabilityProbeRuntime struct {
	vmruntime.Runtime
	probe func(context.Context) vmruntime.Capabilities
}

func (r capabilityProbeRuntime) Kind() config.RuntimeKind { return config.RuntimeKindHyperV }
func (r capabilityProbeRuntime) Capabilities(ctx context.Context) vmruntime.Capabilities {
	return r.probe(ctx)
}
func (r capabilityProbeRuntime) Running(context.Context) ([]string, error) { return nil, nil }
func (r capabilityProbeRuntime) Close() error                              { return nil }

func startCapabilityProbeAgent(t *testing.T, probe func(context.Context) vmruntime.Capabilities, free *atomic.Int64, heartbeat time.Duration) (*testcp.Server, *store.Store, context.CancelFunc, <-chan struct{}) {
	t.Helper()
	cp := testcp.New(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	client, err := cpclient.New(cp.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := Enroll(t.Context(), st, client, testcp.Token, "probe-host", logger)
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(t.Context(), Options{
		Store: st, Identity: id, Control: client, Runtime: capabilityProbeRuntime{probe: probe}, Logger: logger,
		FreeDisk:          func() (int64, error) { return free.Load(), nil },
		HeartbeatInterval: heartbeat,
		BackoffMin:        20 * time.Millisecond, BackoffMax: 100 * time.Millisecond,
		Update: update.Options{Platform: "windows-amd64", Running: "1.0.0"},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	var runErr error
	go func() {
		runErr = a.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
			if runErr != nil {
				t.Errorf("agent Run: %v", runErr)
			}
		case <-time.After(10 * time.Second):
			t.Error("agent did not stop")
		}
	})
	return cp, st, cancel, done
}

func windowsProbeCapabilities(source, hostDetail string) vmruntime.Capabilities {
	caps := vmruntime.Capabilities{
		GuestOSes: []ownsandv1.GuestOs{ownsandv1.GuestOs_GUEST_OS_WINDOWS},
		Checks:    []*ownsandv1.HypervisorCheck{{CheckId: "hyper-v", Passed: true, Detail: hostDetail}},
	}
	if source == "" {
		caps.DeferredBaseImage = &vmruntime.DeferredBaseImage{Image: probeWindowsImage, CheckID: probeWindowsCheckID}
	} else {
		caps.BaseImages = []ownsandv1.BaseImage{probeWindowsImage}
		caps.Checks = append(caps.Checks, &ownsandv1.HypervisorCheck{CheckId: probeWindowsCheckID, Passed: true, Detail: source})
	}
	return caps
}

func waitProbeEnvelope(t *testing.T, cp *testcp.Server, from int, match func(*ownsandv1.AgentEnvelope) bool) (*ownsandv1.AgentEnvelope, int) {
	t.Helper()
	env, index := cp.WaitFor(10*time.Second, from, match)
	if env == nil {
		t.Fatal("expected agent channel envelope did not arrive")
	}
	return env, index
}

func isProbeCapabilityReport(env *ownsandv1.AgentEnvelope) bool {
	return env.GetCapabilityReport() != nil
}
func isProbeStateReport(env *ownsandv1.AgentEnvelope) bool { return env.GetStateReport() != nil }
func isProbeHeartbeat(env *ownsandv1.AgentEnvelope) bool   { return env.GetHeartbeat() != nil }

func requireWindowsProbeReport(t *testing.T, env *ownsandv1.AgentEnvelope, source, hostDetail string, free int64) {
	t.Helper()
	caps := env.GetCapabilityReport().GetCapabilities()
	if !slices.Equal(caps.GetBuiltBaseImages(), []ownsandv1.BaseImage{probeWindowsImage}) || caps.GetFreeDiskBytes() != free {
		t.Fatalf("capability report = %v, want Windows image and %d free bytes", caps, free)
	}
	if check := probeCheck(caps, probeWindowsCheckID); !check.GetPassed() || check.GetDetail() != source {
		t.Errorf("Windows check = %v, want passed with detail %q", check, source)
	}
	if check := probeCheck(caps, "hyper-v"); !check.GetPassed() || check.GetDetail() != hostDetail {
		t.Errorf("Hyper-V check = %v, want passed with detail %q", check, hostDetail)
	}
}

func probeCheck(caps *ownsandv1.DeviceCapabilities, id string) *ownsandv1.HypervisorCheck {
	for _, check := range caps.GetHypervisorChecks() {
		if check.GetCheckId() == id {
			return check
		}
	}
	return nil
}

func TestWindowsImageProbeChannelRetainsImageAndRetriesOnHeartbeat(t *testing.T) {
	var phase atomic.Int32
	var free atomic.Int64
	free.Store(4 << 30)
	cp, _, _, _ := startCapabilityProbeAgent(t, func(context.Context) vmruntime.Capabilities {
		switch phase.Load() {
		case 1:
			return windowsProbeCapabilities("", "during publication")
		case 2:
			return windowsProbeCapabilities("replacement", "after publication")
		default:
			return windowsProbeCapabilities("previous", "before publication")
		}
	}, &free, 50*time.Millisecond)
	initial, index := waitProbeEnvelope(t, cp, 0, isProbeCapabilityReport)
	requireWindowsProbeReport(t, initial, "previous", "before publication", 4<<30)
	_, index = waitProbeEnvelope(t, cp, index+1, isProbeStateReport)

	phase.Store(1)
	free.Store(8 << 30)
	_, index = waitProbeEnvelope(t, cp, index+1, isProbeHeartbeat)
	deferred, index := waitProbeEnvelope(t, cp, index+1, isProbeCapabilityReport)
	requireWindowsProbeReport(t, deferred, "previous", "during publication", 8<<30)

	phase.Store(2)
	refreshed, refreshedIndex := waitProbeEnvelope(t, cp, index+1, func(env *ownsandv1.AgentEnvelope) bool {
		caps := env.GetCapabilityReport().GetCapabilities()
		return probeCheck(caps, "hyper-v").GetDetail() == "after publication"
	})
	anyEnvelope := func(*ownsandv1.AgentEnvelope) bool { return true }
	for next := index + 1; next <= refreshedIndex; next += 2 {
		heartbeat, _ := waitProbeEnvelope(t, cp, next, anyEnvelope)
		report, _ := waitProbeEnvelope(t, cp, next+1, anyEnvelope)
		if !isProbeHeartbeat(heartbeat) || !isProbeCapabilityReport(report) {
			t.Fatalf("expected a capability retry after each heartbeat, got %v then %v", heartbeat, report)
		}
		if next+1 < refreshedIndex {
			requireWindowsProbeReport(t, report, "previous", "during publication", 8<<30)
		}
	}
	requireWindowsProbeReport(t, refreshed, "replacement", "after publication", 8<<30)
	if cp.Channels() != 1 {
		t.Fatalf("agent opened %d channels during replacement", cp.Channels())
	}
}

func TestWindowsImageProbeChannelWaitsForAuthoritativeInitialSample(t *testing.T) {
	var ready atomic.Bool
	var completeSamples atomic.Int32
	var free atomic.Int64
	attempted := make(chan struct{}, 2)
	cp, st, _, _ := startCapabilityProbeAgent(t, func(context.Context) vmruntime.Capabilities {
		if !ready.Load() {
			select {
			case attempted <- struct{}{}:
			default:
			}
			return windowsProbeCapabilities("", "")
		}
		completeSamples.Add(1)
		return windowsProbeCapabilities("replacement", "after publication")
	}, &free, time.Hour)
	for range 2 {
		select {
		case <-attempted:
		case <-time.After(10 * time.Second):
			t.Fatal("initial probe did not retry")
		}
	}
	if cp.Received() != 0 || cp.Channels() != 0 {
		t.Fatal("agent sent an envelope or opened a channel with a deferred initial probe")
	}
	ready.Store(true)
	capability, index := waitProbeEnvelope(t, cp, 0, isProbeCapabilityReport)
	requireWindowsProbeReport(t, capability, "replacement", "after publication", 0)
	state, _ := waitProbeEnvelope(t, cp, index+1, isProbeStateReport)
	if got := state.GetStateReport().GetBuiltBaseImages(); !slices.Equal(got, []ownsandv1.BaseImage{probeWindowsImage}) {
		t.Fatalf("initial state built images = %v, want Windows", got)
	}
	if got := completeSamples.Load(); got != 1 {
		t.Fatalf("initial reports used %d complete capability samples, want one", got)
	}
	var status Status
	if err := st.LoadStatus(&status); err != nil || !slices.Equal(status.BaseImages, []string{probeWindowsImage.String()}) {
		t.Fatalf("local status images = %v, error = %v, want Windows", status.BaseImages, err)
	}
}

func TestWindowsImageProbeChannelCancellationSendsNoInitialReports(t *testing.T) {
	var free atomic.Int64
	entered := make(chan struct{})
	cp, _, cancel, done := startCapabilityProbeAgent(t, func(ctx context.Context) vmruntime.Capabilities {
		close(entered)
		<-ctx.Done()
		return windowsProbeCapabilities("", "")
	}, &free, time.Hour)
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("initial probe did not start")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("cancellation did not end channel setup")
	}
	if cp.Received() != 0 || cp.Channels() != 0 {
		t.Fatal("agent sent an envelope or opened a channel after cancellation")
	}
}
