// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/sandrun"
	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	accountsrpc "github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	sandflow "github.com/delinoio/mono/protos/delino/sandflow/v1"
	sandflowrpc "github.com/delinoio/mono/protos/delino/sandflow/v1/sandflowv1connect"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	sandrunrpc "github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/sandflow-api/internal/api"
)

type fixtureUserValidator struct{}

func (fixtureUserValidator) Validate(_ context.Context, bearer string) (logtojwt.Token, error) {
	if bearer != "fixture-user-token" {
		return logtojwt.Token{}, &logtojwt.InvalidTokenError{Reason: logtojwt.RejectSignature}
	}
	return logtojwt.Token{Subject: "fixture-user", Scopes: []string{"sandflow:use"}}, nil
}

func TestExecutionSettingsMachineCredentials(t *testing.T) {
	const organization = "01943da3-1122-7123-8abc-000000000002"
	for _, tc := range []struct {
		name         string
		input        string
		secret       string
		withAccounts bool
	}{
		{name: "ASCII padding", input: " \t\n\v\f\rfixture-secret\r\f\v\n\t ", secret: "fixture-secret"},
		{name: "Accounts with ASCII padding", input: "\tfixture-secret ", secret: "fixture-secret", withAccounts: true},
		{name: "unpadded", input: "fixture-secret", secret: "fixture-secret"},
		{name: "interior whitespace", input: "fixture secret", secret: "fixture secret"},
		{name: "Unicode edges", input: " \u00a0fixture-secret\u2003\t", secret: "\u00a0fixture-secret\u2003"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
				id, secret, ok := r.BasicAuth()
				if !ok || id != "fixture-client" || secret != tc.secret {
					t.Error("incorrect machine credentials")
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				if err := r.ParseForm(); err != nil || r.PostForm.Get("grant_type") != "client_credentials" {
					t.Error("incorrect token grant")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				var token string
				switch {
				case r.PostForm.Get("resource") == sandrun.DefaultBaseURL && r.PostForm.Get("scope") == "sandrun:act-for-user":
					token = "fixture-profile-token"
				case r.PostForm.Get("resource") == productaccess.Audience && r.PostForm.Get("scope") == "accounts:product-access":
					token = "fixture-access-token"
				default:
					t.Error("incorrect token resource or scope")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"access_token":%q,"token_type":"Bearer","expires_in":3600}`, token)
			})
			const profiles = sandrunrpc.DevSessionServiceListDevSessionProfilesProcedure
			mux.Handle(profiles, connect.NewUnaryHandler(profiles, func(_ context.Context, req *connect.Request[sandrunv1.ListDevSessionProfilesRequest]) (*connect.Response[sandrunv1.ListDevSessionProfilesResponse], error) {
				if req.Header().Get("Authorization") != "Bearer fixture-profile-token" || req.Header().Get("Delino-Acting-User") != "fixture-user" {
					t.Error("incorrect profile request authorization")
				}
				return connect.NewResponse(&sandrunv1.ListDevSessionProfilesResponse{}), nil
			}))
			const access = accountsrpc.ProductAccessServiceCheckProductAccessProcedure
			mux.Handle(access, connect.NewUnaryHandler(access, func(_ context.Context, req *connect.Request[accounts.CheckProductAccessRequest]) (*connect.Response[accounts.CheckProductAccessResponse], error) {
				if req.Header().Get("Authorization") != "Bearer fixture-access-token" {
					t.Error("missing product access token")
				}
				return connect.NewResponse(&accounts.CheckProductAccessResponse{
					MembershipId: "01943da3-1122-7123-8abc-000000000001",
					Role:         accounts.ProductRole_PRODUCT_ROLE_MEMBER,
				}), nil
			}))
			srv := httptest.NewServer(mux)
			defer srv.Close()
			t.Setenv("LOGTO_TOKEN_ENDPOINT", srv.URL+"/token")
			t.Setenv("LOGTO_M2M_CLIENT_ID", "fixture-client ")
			t.Setenv("LOGTO_M2M_CLIENT_SECRET", tc.input)
			t.Setenv("SANDRUN_API_URL", srv.URL)
			t.Setenv("ACCOUNTS_API_URL", "")
			if tc.withAccounts {
				t.Setenv("ACCOUNTS_API_URL", srv.URL)
			}
			settings, err := readExecutionSettings()
			if err != nil {
				t.Fatal(err)
			}
			service := new(api.Service)
			if _, err := settings.configure(service); err != nil {
				t.Fatal(err)
			}
			apiServer := httptest.NewServer(service.Handler(fixtureUserValidator{}))
			defer apiServer.Close()
			client := sandflowrpc.NewWorkflowServiceClient(apiServer.Client(), apiServer.URL)
			req := connect.NewRequest(&sandflow.ListRunnerProfilesRequest{OrganizationId: organization})
			req.Header().Set("Authorization", "Bearer fixture-user-token")
			if tc.withAccounts {
				req.Header().Set(productaccess.OrganizationHeader, organization)
			}
			if _, err := client.ListRunnerProfiles(t.Context(), req); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestExecutionSettingsRejectMissingMachineSecret(t *testing.T) {
	t.Setenv("LOGTO_TOKEN_ENDPOINT", "http://127.0.0.1:1/token")
	t.Setenv("LOGTO_M2M_CLIENT_ID", "fixture-client")
	t.Setenv("SANDRUN_API_URL", "http://127.0.0.1:1")
	for _, tc := range []struct {
		name  string
		input string
		unset bool
	}{
		{name: "whitespace only", input: " \t\n\v\f\r"},
		{name: "empty"},
		{name: "unset", unset: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("LOGTO_M2M_CLIENT_SECRET", tc.input)
			if tc.unset {
				if err := os.Unsetenv("LOGTO_M2M_CLIENT_SECRET"); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := readExecutionSettings(); err == nil || err.Error() != "invalid execution service settings" {
				t.Fatal("expected invalid execution service settings")
			}
		})
	}
}
