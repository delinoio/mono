// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestChannelAdmissionConfirmsLeaseInDatabase simulates a host suspend: the
// local monotonic clock of the holder does not advance and no renewal runs,
// while the database lease expires and then moves to a successor. The former
// holder must refuse new agent channels although its local deadline has not
// passed.
func TestChannelAdmissionConfirmsLeaseInDatabase(t *testing.T) {
	t.Parallel()
	frozen := time.Now()
	env := testenv.New(t, func(o *app.Options) {
		o.LeaseDeadlineNow = func() time.Time { return frozen }
		// The first renewal still runs; no later one does.
		o.LeaseRenewTicks = make(chan time.Time)
	})
	org := env.NewOrg("alice")
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	cred := env.SessionCredential(dev)

	// Control: while the database lease is valid, the holder admits.
	admitted := env.NewFakeAgent(dev)
	admitted.Connect()
	current := env.App.Service.Hub.Get(dev.ID)

	refused := func(when string) {
		t.Helper()
		if !env.App.Lease.Held() {
			t.Fatalf("%s: the former holder lost the lease locally; the scenario needs a valid local deadline", when)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		stream := (&instance{app: env.App, server: env.Server}).channel(ctx, cred)
		_ = stream.Send(&ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{}})
		r := awaitReceive(t, "the admission result "+when, receive(stream))
		if r.err == nil {
			t.Fatalf("%s: the former holder admitted the channel and sent %v", when, r.msg)
		}
		if testenv.Code(r.err) != connect.CodeUnavailable {
			t.Fatalf("%s: admission error = %v", when, r.err)
		}
		if env.App.Service.Hub.Get(dev.ID) != current {
			t.Fatalf("%s: the refused channel changed the hub", when)
		}
	}

	// The database time passed the expiry while no instance took the lease.
	if _, err := env.DB.Pool.Exec(t.Context(), "UPDATE instance_leases SET expire_time = statement_timestamp() - interval '1 second' WHERE lease_name = $1", lease.Name); err != nil {
		t.Fatal(err)
	}
	refused("after expiry")

	successor := env.StartPeer()
	runHandoverLease(t, successor)
	checkHandoverLeaseHolder(t, successor)
	refused("after takeover")

	successor.NewFakeAgent(dev).Connect()
}
