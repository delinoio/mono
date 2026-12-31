// SPDX-License-Identifier: Apache-2.0

package wire

import (
	"encoding/json"
	"net"
	"testing"
	"time"
)

func TestSessionMetaOnlyOnNewSession(t *testing.T) {
	t.Parallel()
	for _, extended := range []bool{false, true} {
		t.Run(map[bool]string{false: "default", true: "metadata"}[extended], func(t *testing.T) {
			client, adapter := net.Pipe()
			defer client.Close()
			defer adapter.Close()
			if err := adapter.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			conn := NewConn(client, client, &recordingHandler{})
			defer conn.Close()
			done := make(chan error, 1)
			go func() {
				var err error
				if extended {
					_, err = conn.StartSessionWithMeta(t.Context(), Implementation{}, "api-key", "/work", map[string]any{"fixed": true})
				} else {
					_, err = conn.StartSession(t.Context(), Implementation{}, "api-key", "/work")
				}
				done <- err
			}()
			in, out := json.NewDecoder(adapter), json.NewEncoder(adapter)
			for _, step := range []struct{ method, result string }{
				{MethodInitialize, `{"protocolVersion":1,"authMethods":[{"id":"api-key","name":"API key"}]}`},
				{MethodAuthenticate, `{}`},
				{MethodSessionNew, `{"sessionId":"s"}`},
			} {
				var msg struct {
					ID     json.RawMessage
					Method string
					Params map[string]json.RawMessage
				}
				if err := in.Decode(&msg); err != nil {
					t.Fatal(err)
				}
				meta, present := msg.Params["_meta"]
				if msg.Method != step.method || present != (extended && step.method == MethodSessionNew) || present && string(meta) != `{"fixed":true}` {
					t.Fatalf("method %s, _meta %s", msg.Method, meta)
				}
				if err := out.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": json.RawMessage(step.result)}); err != nil {
					t.Fatal(err)
				}
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}
