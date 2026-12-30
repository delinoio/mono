// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/delinoio/mono/oss-servers/gateway"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
)

func TestHostedFlyClientAddress(t *testing.T) {
	t.Setenv("FLY_APP_NAME", "gateway-test")
	engine, err := gateway.OpenManaged(t.Context(), fixture.NewEmptyURL(t), make([]byte, 32), func(string) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Close)
	validator, token := testAuth(t)
	auth := "Bearer " + token("alice", "gateway:manage")
	api := &server{engine: engine, validator: validator, directory: grants(), allowUsage: testUsage{}.Allow}
	engine.SetHostedInference(api.infer, api.canStartInference, nil)
	handler := api.handler()
	const proxy = "172.19.1.2:45678"
	request := func(t *testing.T, method, path, authorization, clientIP, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		r.RemoteAddr = proxy
		r.Header.Set("Authorization", authorization)
		r.Header.Set("Delino-Organization-Id", testOrg)
		r.Header.Set("Content-Type", "application/json")
		if clientIP != "" {
			r.Header.Set("Fly-Client-IP", clientIP)
		}
		if strings.HasPrefix(path, "/v1/realtime?") {
			r.Header.Set("Upgrade", "websocket")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if got := w.Header().Get("Content-Security-Policy"); got != "sandbox" {
			t.Errorf("%s Content-Security-Policy = %q, want sandbox", path, got)
		}
		return w
	}
	manage := func(t *testing.T, workspace, action, input, clientIP string, result any) {
		t.Helper()
		body := fmt.Sprintf(`{"workspace":%q,"action":%q,"inputJson":%q}`, workspace, action, input)
		w := request(t, http.MethodPost, gatewayv1connect.ManagementServiceExecuteProcedure, auth, clientIP, body)
		var response struct{ ResultJSON string }
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &response) != nil {
			t.Fatalf("%s returned %d: %s", action, w.Code, w.Body)
		}
		if result != nil {
			if err := json.Unmarshal([]byte(response.ResultJSON), result); err != nil {
				t.Fatalf("%s result: %v", action, err)
			}
		}
	}
	manage(t, "", "team.create", `{"Name":"Studio","Organization":"`+testOrg+`"}`, "", nil)
	var directory identity.Directory
	manage(t, "", "identity.list", `{}`, "", &directory)
	if len(directory.Workspaces) != 1 {
		t.Fatalf("identity.list returned %d workspaces, want 1", len(directory.Workspaces))
	}
	ws := directory.Workspaces[0].ID
	manage(t, ws, "provider.set", `{"Name":"demo","Mock":true,"Operations":["/v1/chat/completions","/v1/realtime"]}`, "", nil)
	manage(t, ws, "alias.set", `{"Name":"coding","Routes":[{"Provider":"demo","Model":"demo-v1"}]}`, "", nil)
	manage(t, ws, "policy.set", `{"Access":{"CIDRs":["192.0.2.0/24"]}}`, "", nil)
	var issued struct{ Token string }
	manage(t, ws, "key.issue", `{}`, "", &issued)
	const chat = `{"model":"coding","messages":[{"role":"user","content":"hello"}]}`
	playground := fmt.Sprintf(`{"Token":%q,"Text":"hello","Models":["coding"],"Confirm":true}`, issued.Token)
	for _, tc := range []struct {
		name, ip                 string
		chatStatus, realtimeCode int
		realtimeOutcome          string
	}{
		{"allowed client", "192.0.2.7", http.StatusOK, http.StatusBadRequest, "unsupported_mock_realtime"},
		{"client outside CIDR", "198.51.100.7", http.StatusUnprocessableEntity, http.StatusUnprocessableEntity, "no_eligible_route"},
		{"TCP peer fallback", "", http.StatusUnprocessableEntity, http.StatusUnprocessableEntity, "no_eligible_route"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if w := request(t, http.MethodPost, "/v1/chat/completions", "Bearer "+issued.Token, tc.ip, chat); w.Code != tc.chatStatus {
				t.Errorf("inference returned %d, want %d: %s", w.Code, tc.chatStatus, w.Body)
			}
			w := request(t, http.MethodGet, "/v1/realtime?model=coding", "Bearer "+issued.Token, tc.ip, "")
			if w.Code != tc.realtimeCode || w.Header().Get("X-Delino-Gateway-Code") != tc.realtimeOutcome {
				t.Errorf("Realtime returned %d, want %d (%s): %s", w.Code, tc.realtimeCode, tc.realtimeOutcome, w.Body)
			}
			var results []struct{ Status int }
			manage(t, ws, "playground", playground, tc.ip, &results)
			if len(results) != 1 || results[0].Status != tc.chatStatus {
				t.Errorf("Playground returned %+v, want one result with status %d", results, tc.chatStatus)
			}
		})
	}
}
