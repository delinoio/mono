// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/relay"
)

func TestRelayConnectionCloseLog(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		streams      int
		closeChannel bool
	}{
		{name: "active_peer_disconnect", streams: 2},
		{name: "idle_peer_disconnect"},
		{name: "active_agent_channel_shutdown", streams: 2, closeChannel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const deviceID = "device"
			var logs bytes.Buffer
			deviceHub := hub.New()
			channel := deviceHub.Register(t.Context(), deviceID, "org")
			relays := relay.NewRegistry()
			plane := &DataPlane{
				S:      &Service{Hub: deviceHub, Logger: slog.New(slog.NewJSONHandler(&logs, nil)), Now: time.Now},
				Relays: relays,
				Limits: relay.Limits{StreamBuffer: datapath.MinWindowSize, MaxStreamsPerConn: 4, MaxStreamsPerGrant: 4, Keepalive: 30 * time.Second, IdleTimeout: time.Minute},
			}
			_, handler := ownsandv1connect.NewRelayAgentServiceHandler(RelayAgentHandler{DataPlane: plane})
			handler = RelayAgentWriteInterrupt(handler)
			handled := make(chan struct{})
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ctx := auth.WithPrincipal(r.Context(), auth.Principal{Kind: ownsandv1.PrincipalKind_PRINCIPAL_KIND_DEVICE, ID: deviceID})
				handler.ServeHTTP(w, r.WithContext(ctx))
				close(handled)
			}))
			server.EnableHTTP2 = true
			server.StartTLS()
			t.Cleanup(server.Close)

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			client := ownsandv1connect.NewRelayAgentServiceClient(server.Client(), server.URL)
			stream := client.Connect(ctx)
			if err := stream.Send(&ownsandv1.ConnectRequest{Frame: datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{})}); err != nil {
				t.Fatal(err)
			}
			if _, err := stream.Receive(); err != nil {
				t.Fatal(err)
			}
			conn := relays.Get(deviceID, channel.Generation)
			if conn == nil {
				t.Fatal("relay connection is not registered")
			}
			for range tc.streams {
				if _, err := conn.Open(ctx, "grant", "sandbox"); err != nil {
					t.Fatal(err)
				}
				response, err := stream.Receive()
				if err != nil || response.GetFrame().GetRelayStreamOpen() == nil {
					t.Fatalf("receive stream open = %v, %v", response, err)
				}
			}
			if tc.closeChannel {
				channel.Close(errors.New("test agent channel shutdown"))
			} else if err := stream.CloseRequest(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-handled:
			case <-ctx.Done():
				t.Fatal("relay handler did not return after disconnect")
			}

			if got := conn.StreamCount(); got != 0 {
				t.Fatalf("live stream count after disconnect = %d, want 0", got)
			}

			for line := range bytes.SplitSeq(bytes.TrimSpace(logs.Bytes()), []byte("\n")) {
				var record struct {
					Message     string `json:"msg"`
					DeviceID    string `json:"device_id"`
					Generation  uint64 `json:"generation"`
					OpenStreams *int   `json:"open_streams"`
				}
				if err := json.Unmarshal(line, &record); err != nil {
					t.Fatal(err)
				}
				if record.Message == "relay_connection_closed" {
					if record.DeviceID != deviceID || record.Generation != channel.Generation || record.OpenStreams == nil || *record.OpenStreams != tc.streams {
						t.Fatalf("close log = %s, want device %s, generation %d and open_streams %d", line, deviceID, channel.Generation, tc.streams)
					}
					t.Logf("close log = %s", line)
					return
				}
			}
			t.Fatalf("missing relay connection close log in %s", &logs)
		})
	}
}
