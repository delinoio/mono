// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/relay"
)

// replaceChannelClock is a relay.Clock whose first reading installs a newer
// agent channel. RelayAgentHandler.Connect reads the clock after it looked up
// the current channel and before it registers the relay connection, so this
// makes the channel stale at exactly the step the registry rechecks.
type replaceChannelClock struct {
	once    sync.Once
	replace func()
}

func (c *replaceChannelClock) Now() time.Time {
	c.once.Do(c.replace)
	return time.Now()
}

func (c *replaceChannelClock) Elapsed() time.Duration { return 0 }

// TestRelayConnectRegistrationFailureStatus checks the terminal status that
// the server produces when relay registration fails, and that the failed
// registration leaves the relay connection that is already registered alone.
func TestRelayConnectRegistrationFailureStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		ctx      func(context.Context) (context.Context, context.CancelFunc)
		stale    bool
		wantCode connect.Code
		wantLog  string
	}{
		{
			name: "request_deadline_expired",
			ctx: func(parent context.Context) (context.Context, context.CancelFunc) {
				return context.WithDeadline(parent, time.Now().Add(-time.Second))
			},
			wantCode: connect.CodeDeadlineExceeded,
			wantLog:  "relay_connection_canceled_before_registration",
		},
		{
			name: "request_canceled",
			ctx: func(parent context.Context) (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(parent)
				cancel()
				return ctx, cancel
			},
			wantCode: connect.CodeCanceled,
			wantLog:  "relay_connection_canceled_before_registration",
		},
		{
			name:     "stale_channel",
			stale:    true,
			wantCode: connect.CodeUnavailable,
			wantLog:  "relay_connection_rejected_stale_channel",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const deviceID = "device"
			var logs bytes.Buffer
			deviceHub := hub.New()
			channel := deviceHub.Register(t.Context(), deviceID, "org")
			limits := relay.Limits{StreamBuffer: datapath.MinWindowSize, MaxStreamsPerConn: 4, MaxStreamsPerGrant: 4, Keepalive: 30 * time.Second, IdleTimeout: time.Minute}
			relays := relay.NewRegistry()
			// A live connection that the rejected registration must not replace.
			existing := relay.NewConn(t.Context(), deviceID, channel.Generation, limits)
			if err := relays.Register(existing, nil); err != nil {
				t.Fatal(err)
			}
			plane := &DataPlane{
				S:      &Service{Hub: deviceHub, Logger: slog.New(slog.NewJSONHandler(&logs, nil)), Now: time.Now},
				Relays: relays,
				Limits: limits,
			}
			handlerValue := RelayAgentHandler{DataPlane: plane}
			if tc.stale {
				handlerValue.Clock = &replaceChannelClock{replace: func() { deviceHub.Register(t.Context(), deviceID, "org") }}
			}
			_, handler := ownsandv1connect.NewRelayAgentServiceHandler(handlerValue)
			handled := make(chan struct{})
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(handled)
				ctx := auth.WithPrincipal(r.Context(), auth.Principal{Kind: ownsandv1.PrincipalKind_PRINCIPAL_KIND_DEVICE, ID: deviceID})
				if tc.ctx != nil {
					var cancel context.CancelFunc
					ctx, cancel = tc.ctx(ctx)
					defer cancel()
				}
				handler.ServeHTTP(w, r.WithContext(ctx))
			}))
			server.EnableHTTP2 = true
			server.StartTLS()
			t.Cleanup(server.Close)

			// The client keeps its own deadline far away, so the status it
			// reads is the one that the server produced.
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			client := ownsandv1connect.NewRelayAgentServiceClient(server.Client(), server.URL)
			stream := client.Connect(ctx)
			// The send can fail once the server ended the stream; the status
			// comes from Receive either way.
			_ = stream.Send(&ownsandv1.ConnectRequest{Frame: datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{})})
			_, err := stream.Receive()
			if got := connect.CodeOf(err); got != tc.wantCode {
				t.Fatalf("terminal status = %v (%v), want %v", got, err, tc.wantCode)
			}
			select {
			case <-handled:
			case <-ctx.Done():
				t.Fatal("relay handler did not return")
			}
			if !bytes.Contains(logs.Bytes(), []byte(tc.wantLog)) {
				t.Fatalf("missing %s log in %s", tc.wantLog, &logs)
			}
			if got := relays.Get(deviceID, channel.Generation); got != existing {
				t.Fatalf("registered relay connection = %p, want the existing one %p", got, existing)
			}
		})
	}
}
