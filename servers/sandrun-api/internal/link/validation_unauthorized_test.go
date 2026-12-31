// SPDX-License-Identifier: FSL-1.1-ALv2

package link_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// The answers of the OwnSand fixture to ListDevices.
type validationAnswer int32

const (
	answerDevices validationAnswer = iota
	answerPlainUnauthorized
	// The JSON 401 without a Connect code of an intermediary.
	answerCodelessJSONUnauthorized
	answerWireUnauthenticated
)

// newValidationFixture serves ListDevices over h2c like the OwnSand API
// origin, so that the validation runs through the real SDK client.
func newValidationFixture(t *testing.T, answer *atomic.Int32) *httptest.Server {
	t.Helper()
	const procedure = ownsandv1connect.DeviceServiceListDevicesProcedure
	rpc := connect.NewUnaryHandler(procedure,
		func(context.Context, *connect.Request[ownsandv1.ListDevicesRequest]) (*connect.Response[ownsandv1.ListDevicesResponse], error) {
			if validationAnswer(answer.Load()) == answerWireUnauthenticated {
				return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("invalid API key"))
			}
			return connect.NewResponse(&ownsandv1.ListDevicesResponse{}), nil
		})
	mux := http.NewServeMux()
	mux.HandleFunc(procedure, func(w http.ResponseWriter, r *http.Request) {
		switch validationAnswer(answer.Load()) {
		case answerPlainUnauthorized:
			http.Error(w, "proxy authentication required", http.StatusUnauthorized)
		case answerCodelessJSONUnauthorized:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"message":"Unauthorized"}`)
		default:
			rpc.ServeHTTP(w, r)
		}
	})
	server := httptest.NewUnstartedServer(mux)
	server.Config.Protocols = new(http.Protocols)
	server.Config.Protocols.SetUnencryptedHTTP2(true)
	server.Start()
	t.Cleanup(server.Close)
	return server
}

// storedLinks returns every stored column of the organization's link rows.
func storedLinks(ctx context.Context, t *testing.T, env *testenv.Env, orgID string) string {
	t.Helper()
	var rows string
	if err := env.DB.Pool.QueryRow(ctx, "SELECT coalesce(string_agg(l::text, E'\\n'), '') FROM ownsand_links l WHERE organization_id = $1", orgID).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

// Only an unauthenticated answer that OwnSand sent may blame the submitted
// key. Neither failure stores the key or changes a stored link.
func TestSetOwnSandLinkDistinguishesIntermediaryUnauthorized(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		replace bool
		answer  validationAnswer
		code    connect.Code
		message string
	}{
		{name: "create with intermediary 401", answer: answerPlainUnauthorized,
			code: connect.CodeUnavailable, message: "OwnSand is unavailable; try again"},
		{name: "replace with intermediary 401", replace: true, answer: answerPlainUnauthorized,
			code: connect.CodeUnavailable, message: "OwnSand is unavailable; try again"},
		{name: "create with intermediary JSON 401", answer: answerCodelessJSONUnauthorized,
			code: connect.CodeUnavailable, message: "OwnSand is unavailable; try again"},
		{name: "replace with intermediary JSON 401", replace: true, answer: answerCodelessJSONUnauthorized,
			code: connect.CodeUnavailable, message: "OwnSand is unavailable; try again"},
		{name: "create with rejected key", answer: answerWireUnauthenticated,
			code: connect.CodeInvalidArgument, message: "invalid ownsand_api_key: OwnSand rejected the key"},
		{name: "replace with rejected key", replace: true, answer: answerWireUnauthenticated,
			code: connect.CodeInvalidArgument, message: "invalid ownsand_api_key: OwnSand rejected the key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			t.Cleanup(cancel)
			var answer atomic.Int32
			server := newValidationFixture(t, &answer)
			var wired layers.Layers
			env := testenv.New(t, testenv.WithLayerOptions(layers.Options{OwnSand: ownsandclient.SDKFactory{BaseURL: server.URL}}, &wired))
			// Keep the engine away from the fixture: only the RPC under test calls it.
			env.StopBackground()
			org, ownsandOrg := env.NewOrg("validation"), api.NewID()
			set := func(key string) error {
				_, err := env.User(org.Admin).OwnSandLink.SetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.SetOwnSandLinkRequest{
					OrganizationId: org.ID, OwnsandOrganizationId: ownsandOrg, OwnsandApiKey: key,
				}))
				return err
			}
			if tc.replace {
				if err := set("osk_" + strings.Repeat("o", 43)); err != nil {
					t.Fatal(err)
				}
			}
			before := storedLinks(ctx, t, env, org.ID)
			if tc.replace == (before == "") {
				t.Fatalf("stored link rows before the request = %q", before)
			}

			answer.Store(int32(tc.answer))
			err := set("osk_" + strings.Repeat("n", 43))
			var connectErr *connect.Error
			if !errors.As(err, &connectErr) || connectErr.Code() != tc.code || connectErr.Message() != tc.message {
				t.Fatalf("SetOwnSandLink error = %v, want %v: %s", err, tc.code, tc.message)
			}
			if after := storedLinks(ctx, t, env, org.ID); after != before {
				t.Fatalf("stored link rows changed from %q to %q", before, after)
			}
		})
	}
}

// The client of a stored link marks the link INVALID only for an answer that
// OwnSand sent.
func TestStoredLinkKeepsItsStateForIntermediaryUnauthorized(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		answer validationAnswer
		state  sandrunv1.OwnSandLinkState
	}{
		{name: "intermediary plain 401", answer: answerPlainUnauthorized,
			state: sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE},
		{name: "intermediary JSON 401", answer: answerCodelessJSONUnauthorized,
			state: sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE},
		{name: "rejected key", answer: answerWireUnauthenticated,
			state: sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_INVALID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			t.Cleanup(cancel)
			var answer atomic.Int32
			server := newValidationFixture(t, &answer)
			var wired layers.Layers
			env := testenv.New(t, testenv.WithLayerOptions(layers.Options{OwnSand: ownsandclient.SDKFactory{BaseURL: server.URL}}, &wired))
			env.StopBackground()
			org := env.NewOrg("stored")
			if _, err := env.User(org.Admin).OwnSandLink.SetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.SetOwnSandLinkRequest{
				OrganizationId: org.ID, OwnsandOrganizationId: api.NewID(), OwnsandApiKey: "osk_" + strings.Repeat("o", 43),
			})); err != nil {
				t.Fatal(err)
			}
			client, _, err := wired.Links.Client(ctx, org.ID)
			if err != nil {
				t.Fatal(err)
			}

			answer.Store(int32(tc.answer))
			if _, err := client.ListDevices(ctx); connect.CodeOf(err) != connect.CodeUnauthenticated {
				t.Fatalf("ListDevices error = %v, want unauthenticated", err)
			}
			var state int16
			if err := env.DB.Pool.QueryRow(ctx, "SELECT state FROM ownsand_links WHERE organization_id = $1", org.ID).Scan(&state); err != nil {
				t.Fatal(err)
			}
			if got := sandrunv1.OwnSandLinkState(state); got != tc.state {
				t.Fatalf("link state = %v, want %v", got, tc.state)
			}
		})
	}
}
