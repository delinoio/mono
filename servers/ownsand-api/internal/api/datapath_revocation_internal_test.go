// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/relay"
)

func revocationTestPlane(now func() time.Time) *DataPlane {
	return NewDataPlane(&Service{Hub: hub.New(), Now: now, Logger: slog.New(slog.DiscardHandler)}, relay.Limits{}, DefaultRelayTiming())
}

func TestDeferredRevocationInitialEnqueueInFlight(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := revocationTestPlane(time.Now)
		ctx := t.Context()
		conn := p.S.Hub.Register(ctx, "device", "org")
		defer p.S.Hub.Unregister(conn)
		for {
			queued, err := p.S.Hub.TrySend(conn.DeviceID, conn.Generation, &ownsandv1.AgentEnvelope{})
			if err != nil {
				t.Fatal(err)
			}
			if !queued {
				break
			}
		}
		r := &ownsandv1.SessionRevocation{Target: &ownsandv1.SessionRevocation_SessionId{SessionId: "session"}}
		go func() {
			first, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			p.sendRevocation(first, conn.DeviceID, conn.Generation, revocationTargetSession, time.Now().Add(time.Hour), r, revocationWaitForQueue)
		}()
		synctest.Wait()
		id := r.GetRevocationId()
		checkDelivery := func(want revocationDelivery) {
			t.Helper()
			p.mu.Lock()
			record, ok := p.revocations[id]
			p.mu.Unlock()
			if !ok || record.delivery != want {
				t.Fatalf("pending revocation %s: exists = %t, delivery = %v, want delivery %v", id, ok, record.delivery, want)
			}
		}
		p.SweepExpired(ctx)
		checkDelivery(revocationSending)
		time.Sleep(time.Second)
		synctest.Wait()
		checkDelivery(revocationDeferred)
		conn.ReceiveOutbound()
		p.SweepExpired(ctx)
		p.SweepExpired(ctx)
		var queued []string
		for conn.PendingOutbound() > 0 {
			env, _ := conn.ReceiveOutbound()
			if r := env.GetSessionRevocation(); r != nil {
				queued = append(queued, r.GetRevocationId())
			}
		}
		if len(queued) != 1 || queued[0] != id {
			t.Fatalf("queued revocations = %v, want only %s", queued, id)
		}
	})
}

func TestDeferredRevocationTerminalCleanup(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		end  func(t *testing.T, p *DataPlane, conn *hub.Conn, now *time.Time, expireAt time.Time)
	}{
		{"expiry", func(_ *testing.T, _ *DataPlane, _ *hub.Conn, now *time.Time, expireAt time.Time) { *now = expireAt }},
		{"unregister", func(_ *testing.T, p *DataPlane, conn *hub.Conn, _ *time.Time, _ time.Time) { p.S.Hub.Unregister(conn) }},
		{"replacement", func(t *testing.T, p *DataPlane, conn *hub.Conn, _ *time.Time, _ time.Time) {
			replacement := p.S.Hub.Register(t.Context(), conn.DeviceID, conn.OrganizationID)
			p.SweepExpired(t.Context())
			if replacement.PendingOutbound() != 0 {
				t.Error("the replacement channel got a revocation of the old generation")
			}
			p.S.Hub.Unregister(replacement)
		}},
		{"device removal", func(_ *testing.T, p *DataPlane, conn *hub.Conn, _ *time.Time, _ time.Time) {
			p.HandleEvent(context.Background(), events.Event{Kind: events.KindDeviceRemoved, DeviceID: conn.DeviceID}, channelGenerations{first: conn.Generation, last: conn.Generation})
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			now := time.Now()
			expireAt := now.Add(time.Hour)
			p := revocationTestPlane(func() time.Time { return now })
			conn := p.S.Hub.Register(t.Context(), "device", "org")
			defer p.S.Hub.Unregister(conn)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			r := &ownsandv1.SessionRevocation{Target: &ownsandv1.SessionRevocation_RelayGrantId{RelayGrantId: "grant"}}
			p.sendRevocation(ctx, conn.DeviceID, conn.Generation, revocationTargetRelayGrant, expireAt, r, revocationWaitForQueue)
			if n := p.PendingRevocations(); n != 1 {
				t.Fatalf("pending revocations after the initial enqueue = %d, want 1", n)
			}
			c.end(t, p, conn, &now, expireAt)
			p.SweepExpired(t.Context())
			p.SweepExpired(t.Context())
			if n := p.PendingRevocations(); n != 0 {
				t.Fatalf("pending revocations after terminal cleanup = %d, want 0", n)
			}
			if conn.PendingOutbound() != 0 {
				t.Fatal("a terminal revocation was queued")
			}
		})
	}
}

func TestPeerSessionPeriodicSweep(t *testing.T) {
	t.Parallel()
	now := time.Now()
	p := revocationTestPlane(func() time.Time { return now })
	conn := p.S.Hub.Register(t.Context(), "device", "org")
	defer p.S.Hub.Unregister(conn)
	p.sessions["due"] = &session{deviceID: conn.DeviceID, gen: conn.Generation, retainUntil: now}
	p.sessions["later"] = &session{deviceID: conn.DeviceID, gen: conn.Generation, retainUntil: now.Add(time.Second)}
	p.sessions["pending"] = &session{deviceID: conn.DeviceID, gen: conn.Generation, expireAt: now.Add(-time.Second)}

	p.SweepExpired(t.Context())
	if p.sessions["due"] != nil || p.sessions["later"] == nil || p.sessions["pending"] == nil {
		t.Fatalf("the first sweep must remove only the due session: %v", p.sessions)
	}

	now = now.Add(time.Second)
	p.SweepExpired(t.Context())
	p.SweepExpired(t.Context())
	if len(p.sessions) != 1 || p.sessions["pending"] == nil {
		t.Fatalf("the later sweeps must keep only the pending offer: %v", p.sessions)
	}
	if conn.PendingOutbound() != 0 || p.PendingRevocations() != 0 {
		t.Fatal("expiry cleanup must not send revocations")
	}

	p.S.Hub.Unregister(conn)
	if len(p.sessions) != 0 {
		t.Fatal("channel teardown must remove the pending offer")
	}
}
