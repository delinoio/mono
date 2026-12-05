// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/grants"
)

func TestRelayGrantWaitUsesOutcomeTime(t *testing.T) {
	t.Parallel()
	const accepted = ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED
	const limit = ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_REJECTED_GRANT_LIMIT
	const timeout = "the agent did not acknowledge the relay grant"
	tests := []struct {
		name   string
		result ownsandv1.RelayGrantResult
		offset time.Duration
		code   connect.Code
		msg    string
		retry  bool
	}{
		{name: "timely acceptance", result: accepted, offset: -time.Nanosecond},
		{name: "acceptance at deadline", result: accepted, code: connect.CodeUnavailable, msg: timeout, retry: true},
		{name: "late acceptance", result: accepted, offset: time.Nanosecond, code: connect.CodeUnavailable, msg: timeout, retry: true},
		{name: "timely limit rejection", result: limit, offset: -time.Nanosecond, code: connect.CodeResourceExhausted, msg: "rate limit exceeded"},
		{name: "late limit rejection", result: limit, offset: time.Nanosecond, code: connect.CodeUnavailable, msg: timeout},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				// Repeat so select can take either ready case.
				for range 32 {
					registry := grants.New(nil)
					h := DataPathHandler{DataPlane: &DataPlane{Grants: registry}}
					req := grants.Request{AuthorizationID: "authorization"}
					g, _, err := registry.Reserve(req, func() string { return "grant" })
					if err != nil {
						t.Fatal(err)
					}
					deadline := time.Now().Add(time.Second)
					time.Sleep(time.Until(deadline.Add(tt.offset)))
					registry.Ack(g.ID, tt.result, "")
					time.Sleep(time.Until(deadline.Add(time.Nanosecond)))
					// The result is published and the timer is due when the wait starts.
					checkRelayGrantWaitResult(t, h.waitForRelayGrant(t.Context(), g, deadline), tt.code, tt.msg)
					if tt.retry {
						retry, existing, err := registry.Reserve(req, func() string { return "unexpected grant" })
						if err != nil || !existing || retry != g {
							t.Fatalf("retry: grant = %v, existing = %t, err = %v", retry, existing, err)
						}
						if err := h.waitForRelayGrant(t.Context(), retry, time.Now().Add(time.Second)); err != nil {
							t.Fatalf("retry after late acceptance: %v", err)
						}
					}
				}
			})
		})
	}
}

func checkRelayGrantWaitResult(t *testing.T, err error, code connect.Code, message string) {
	t.Helper()
	if code == 0 && err == nil {
		return
	}
	var rpcErr *connect.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code() != code || rpcErr.Message() != message {
		t.Fatalf("wait result = %v, want code %v and message %q", err, code, message)
	}
	if code == connect.CodeResourceExhausted {
		details := rpcErr.Details()
		if len(details) != 1 {
			t.Fatalf("limit rejection has %d error details, want 1", len(details))
		}
		value, err := details[0].Value()
		detail, ok := value.(*ownsandv1.ErrorDetail)
		if err != nil || !ok || detail.GetRetryAfter().AsDuration() != time.Second {
			t.Fatalf("limit rejection detail = %v, error = %v, want a 1-second retry delay", value, err)
		}
	} else if len(rpcErr.Details()) != 0 {
		t.Fatalf("unavailable response has error details: %v", rpcErr.Details())
	}
}

func TestRelayGrantWaitHandlesRemovalAndCancellation(t *testing.T) {
	t.Parallel()
	registry := grants.New(nil)
	h := DataPathHandler{DataPlane: &DataPlane{Grants: registry}}
	g, _, err := registry.Reserve(grants.Request{DeviceID: "device", ChannelGen: 1}, func() string { return "grant" })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	deadline := time.Now().Add(time.Minute)
	if err := h.waitForRelayGrant(ctx, g, deadline); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled wait on pending grant: %v", err)
	}
	registry.RemoveChannel("device", 1)
	checkRelayGrantWaitResult(t, h.waitForRelayGrant(t.Context(), g, deadline), connect.CodeUnavailable,
		"the agent channel closed before it acknowledged the relay grant")
	if err := h.waitForRelayGrant(ctx, g, deadline); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled wait on completed grant: %v", err)
	}
}

// TestRelayGrantWaitRechecksAcceptedGrant covers a grant that the agent
// accepted and that ended before the response is decided: the published
// outcome stays accepted, so only the registry state tells the caller. The
// result is a retryable unavailable error without the grant-limit delay.
func TestRelayGrantWaitRechecksAcceptedGrant(t *testing.T) {
	t.Parallel()
	const accepted = ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED
	const ended = "the relay grant ended before the response was sent"
	tests := []struct {
		name string
		end  func(registry *grants.Registry, g *grants.Grant)
		want bool
	}{
		{name: "installed", want: true, end: func(*grants.Registry, *grants.Grant) {}},
		{name: "released", end: func(registry *grants.Registry, g *grants.Grant) { registry.Release(g.ID, g.DeviceID) }},
		{name: "revoked", end: func(registry *grants.Registry, g *grants.Grant) {
			registry.RemoveMatching(func(x *grants.Grant) bool { return x.ID == g.ID })
		}},
		{name: "channel closed", end: func(registry *grants.Registry, g *grants.Grant) { registry.RemoveChannel(g.DeviceID, g.ChannelGen) }},
		{name: "expired", end: func(registry *grants.Registry, g *grants.Grant) {
			now := time.Now().Add(grants.Lifetime + grants.AdmissionTolerance)
			registry.Now = func() time.Time { return now }
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			registry := grants.New(nil)
			h := DataPathHandler{DataPlane: &DataPlane{Grants: registry}}
			req := grants.Request{AuthorizationID: "authorization", DeviceID: "device", ChannelGen: 1}
			g, _, err := registry.Reserve(req, func() string { return "grant" })
			if err != nil {
				t.Fatal(err)
			}
			registry.Ack(g.ID, accepted, "")
			tt.end(registry, g)
			err = h.waitForRelayGrant(t.Context(), g, time.Now().Add(time.Minute))
			if tt.want {
				if err != nil {
					t.Fatalf("admittable accepted grant: %v", err)
				}
				return
			}
			checkRelayGrantWaitResult(t, err, connect.CodeUnavailable, ended)
		})
	}
}
