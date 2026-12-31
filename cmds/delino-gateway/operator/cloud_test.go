// SPDX-License-Identifier: Apache-2.0

package operator

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/internal/logto"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
)

func TestCloudDeviceLogin(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.FormValue("client_id") != "native" {
			t.Error("unexpected client")
		}
		switch r.URL.Path {
		case "/oidc/device/auth":
			if r.FormValue("resource") != cloudResource || !strings.Contains(r.FormValue("scope"), "gateway:manage") {
				t.Error("missing resource or scope")
			}
			io.WriteString(w, `{"device_code":"private-device","user_code":"ABCD","verification_uri":"https://example.test/device","expires_in":30}`)
		case "/oidc/token":
			if r.FormValue("grant_type") == "refresh_token" {
				if r.FormValue("resource") != cloudResource || r.FormValue("refresh_token") != "private-refresh" {
					t.Error("incorrect resource exchange")
				}
				io.WriteString(w, `{"access_token":"cloud-access","expires_in":60}`)
			} else {
				io.WriteString(w, `{"refresh_token":"private-refresh"}`)
			}
		default:
			t.Error("unexpected request")
		}
	}))
	defer srv.Close()
	var prompt bytes.Buffer
	secret, err := cloudLogin(t.Context(), &prompt, logto.Config{Endpoint: srv.URL, AppID: "native", Resource: cloudResource, Scopes: []string{"gateway:manage"}}, time.Millisecond)
	if err != nil || secret.Token != "cloud-access" || secret.RefreshToken != "private-refresh" || !strings.Contains(prompt.String(), "ABCD") || strings.Contains(prompt.String(), "private") || strings.Contains(prompt.String(), secret.Token) {
		t.Fatal("device flow failed or leaked credentials", err)
	}
}

type testCloud struct {
	gatewayv1connect.UnimplementedCloudServiceHandler
	t *testing.T
}

func (c testCloud) PublishPolicy(_ context.Context, req *connect.Request[v1.PublishPolicyRequest]) (*connect.Response[v1.PublishPolicyResponse], error) {
	if req.Header().Get("Authorization") != "Bearer cloud" || req.Msg.InstallationId != "installation" || req.Msg.ExpectedVersion != 9007199254740993 || req.Msg.ConfigurationJson != `{"workspace":{}}` {
		c.t.Error("incorrect policy request")
	}
	return connect.NewResponse(&v1.PublishPolicyResponse{Version: req.Msg.ExpectedVersion + 1}), nil
}

func TestCloudCommandsUseSeparateCredentials(t *testing.T) {
	t.Setenv("DELINO_GATEWAY_CLOUD_ORGANIZATION_ID", "studio")
	t.Setenv("DELINO_GATEWAY_TOKEN", "local")
	t.Setenv("DELINO_GATEWAY_URL", "https://local.example")
	t.Setenv("DELINO_GATEWAY_WORKSPACE", "local")
	t.Setenv("DELINO_GATEWAY_CLOUD_TOKEN", "")
	o, err := parse([]string{"cloud", "list"})
	if err != nil || o.url != cloudResource || o.workspace != "" {
		t.Fatal("cloud inherited local settings")
	}
	if _, err := command(t, "", nil, "cloud", "list"); err == nil {
		t.Fatal("used a local token")
	}
	t.Setenv("DELINO_GATEWAY_CLOUD_TOKEN", "cloud")
	mux := http.NewServeMux()
	mux.Handle(gatewayv1connect.NewCloudServiceHandler(testCloud{t: t}))
	mux.HandleFunc(executePath, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Delino-Organization-Id") != "studio" {
			t.Error("missing Cloud organization")
		}
		var msg map[string]string
		if json.NewDecoder(r.Body).Decode(&msg) != nil || msg["workspace"] != "hosted" || msg["action"] != "usage.get" || r.Header.Get("Authorization") != "Bearer cloud" {
			t.Error("incorrect hosted request")
		}
		io.WriteString(w, `{"resultJson":"{}"}`)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	output, err := command(t, `{"workspace":{}}`, nil, "cloud", "publish", "installation", "9007199254740993", "--url", server.URL, "--input", "-", "--json")
	if err != nil || !strings.Contains(output, `"9007199254740994"`) {
		t.Fatal(output, err)
	}
	output, err = command(t, "", nil, "cloud", "rpc", "usage.get", "--url", server.URL, "--workspace", "hosted", "--json")
	if err != nil || output != "{}\n" {
		t.Fatal(output, err)
	}
	if _, err := command(t, "", nil, "cloud", "publish", "installation", "0", "--url", server.URL); err == nil {
		t.Fatal("published without input")
	}
}
