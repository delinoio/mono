// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/cursor"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/cursor/cursorfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// vendorBase is agent.Vendor under a name that does not hide the method Vendor
// when a struct embeds it.
type vendorBase = agent.Vendor

// drainingVendor is the Devin vendor with a watch that reports its start and
// its cancellation and then drains until the test releases it.
type drainingVendor struct {
	vendorBase
	started, canceled chan struct{}
	release           chan struct{}
}

func (v *drainingVendor) Watch(ctx context.Context, _ *agent.Watch) {
	v.started <- struct{}{}
	<-ctx.Done()
	v.canceled <- struct{}{}
	<-v.release
}

// TestAgentWatcherDrainDoesNotBlockUnrelatedWatchers holds the drain of one
// organization's watcher until the test releases it, and checks that the
// watcher sync keeps its ordinary cadence: a Cursor integration that another
// organization adds during the drain gets its watcher before the release. The
// drained integration gets a replacement profile during the drain; its second
// watch starts only after the first one ended, so the integration never has
// two watchers.
func TestAgentWatcherDrainDoesNotBlockUnrelatedWatchers(t *testing.T) {
	t.Parallel()
	fake := cursorfake.New(t, cursorKey, "sandrun-pool")
	drain := &drainingVendor{started: make(chan struct{}, 4), canceled: make(chan struct{}, 4), release: make(chan struct{})}
	osFake, l := ownsandfake.New(), &layers.Layers{}
	env := testenv.New(t, testenv.WithLayerOptions(layers.Options{
		OwnSand: osFake, AgentTiming: fastAgentTiming(),
		Cursor: cursor.Options{BaseURL: fake.Server.URL, RelistInterval: time.Hour},
	}, l), func(o *app.Options) {
		o.Extensions = append(o.Extensions, func(*app.Registry) error {
			drain.vendorBase = l.Devin
			l.Agents.AddVendor(drain)
			return nil
		})
	})
	// Release every held watch before the app stops.
	released := false
	release := func() {
		if !released {
			released = true
			close(drain.release)
		}
	}
	t.Cleanup(release)
	newOrg := func(owner string, key byte) *agentWorld {
		t.Helper()
		w := &agentWorld{workWorld: &workWorld{world: &world{env: env, fake: osFake, l: l, org: env.NewOrg(owner)}, osOrg: api.NewID()}}
		osFake.AddOrg(w.osOrg, ownsandKey(key))
		if _, err := w.setLink(w.org.Admin, w.osOrg, ownsandKey(key)); err != nil {
			t.Fatal(err)
		}
		return w
	}
	w, other := newOrg("alice", 'a'), newOrg("bob", 'b')

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	wait := func(what string, ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", what)
		}
	}
	noSecondWatch := func() bool {
		select {
		case <-drain.started:
			return false
		default:
			return true
		}
	}

	devinID := w.createIntegration(t, &sandrunv1.CreateAgentIntegrationRequest{
		Vendor: sandrunv1.AgentVendor_AGENT_VENDOR_DEVIN, Name: "devin",
		Settings: &sandrunv1.CreateAgentIntegrationRequest_Devin{Devin: &sandrunv1.DevinSettings{OutpostName: "outpost"}},
		Credentials: &sandrunv1.CreateAgentIntegrationRequest_DevinCredentials{DevinCredentials: &sandrunv1.DevinCredentials{
			ApiToken: "api-token", OutpostToken: "outpost-token"}},
	})
	profileID := w.createProfile(t, agentProfileProto("devin-agents", devinID, sandrunv1.GuestOs_GUEST_OS_LINUX, time.Hour))
	wait("the first watch", drain.started)

	// Deleting the last profile drains the watcher; the vendor holds the
	// drain until the test releases it.
	if _, err := env.User(w.org.Admin).Profile.DeleteRunnerProfile(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: profileID,
	})); err != nil {
		t.Fatal(err)
	}
	wait("the cancellation of the first watch", drain.canceled)

	// The integration is eligible again while its old watcher still drains.
	w.createProfile(t, agentProfileProto("devin-agents-again", devinID, sandrunv1.GuestOs_GUEST_OS_LINUX, time.Hour))

	// An unrelated organization adds an eligible Cursor integration during the
	// drain. Its watcher starts on the ordinary cadence, before the release.
	cursorID := other.createIntegration(t, &sandrunv1.CreateAgentIntegrationRequest{
		Vendor: sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR, Name: "cursor",
		Settings:    &sandrunv1.CreateAgentIntegrationRequest_Cursor{Cursor: &sandrunv1.CursorSettings{PoolName: "sandrun-pool"}},
		Credentials: &sandrunv1.CreateAgentIntegrationRequest_CursorCredentials{CursorCredentials: &sandrunv1.CursorCredentials{ServiceAccountApiKey: cursorKey}},
	})
	other.createProfile(t, agentProfileProto("cursor-agents", cursorID, sandrunv1.GuestOs_GUEST_OS_LINUX, time.Hour))
	eventually(t, "the Cursor stream during the drain", func() bool { return fake.Streams() == 1 })

	// The replacement for the draining integration waits for its done.
	stays(t, "no second watch during the drain", noSecondWatch)

	release()
	wait("the replacement watch", drain.started)
	stays(t, "one replacement watch and one Cursor stream", func() bool { return noSecondWatch() && fake.Streams() == 1 })
}
