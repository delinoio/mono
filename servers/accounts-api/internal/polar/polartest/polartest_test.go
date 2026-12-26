// SPDX-License-Identifier: FSL-1.1-ALv2

package polartest_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/delinoio/mono/servers/accounts-api/internal/polar/polartest"
)

// The history holds every request, also one with invalid headers. A rejected
// request changes no state and no failure rule applies to it.
func TestServerRecordsRequestsWithInvalidHeaders(t *testing.T) {
	t.Parallel()
	const (
		validToken   = "Bearer " + polartest.AccessToken
		validVersion = "2026-10"
		customerBody = `{"type":"team","external_id":"account-1","owner":{"email":"owner@example.com"}}`
	)
	fake := polartest.New(t)
	send := func(method, path, body, token, version string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, fake.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", token)
		}
		if version != "" {
			req.Header.Set("Polar-Version", version)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var answer struct {
			Error string `json:"error"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, answer.Error
	}
	var want []polartest.Request
	wantBody := map[string]any{
		"type": "team", "external_id": "account-1", "owner": map[string]any{"email": "owner@example.com"},
	}

	fake.Fail("POST /v1/customers/", &polartest.Failure{Status: http.StatusServiceUnavailable, Code: "Unavailable"})
	for _, tc := range []struct{ name, token, version string }{
		{"missing token", "", validVersion},
		{"wrong token", "Bearer wrong", validVersion},
		{"missing version", validToken, ""},
		{"wrong version", validToken, "2025-01"},
	} {
		if status, code := send(http.MethodPost, "/v1/customers/", customerBody, tc.token, tc.version); status != http.StatusUnauthorized || code != "Unauthorized" {
			t.Errorf("%s: answer = %d %q, want 401 Unauthorized", tc.name, status, code)
		}
		want = append(want, polartest.Request{Method: http.MethodPost, Path: "/v1/customers/", Body: wantBody})
	}
	fake.Fail("POST /v1/customers/", nil)

	const customerPath = "/v1/customers/external/account-1"
	if status, _ := send(http.MethodGet, customerPath, "", validToken, validVersion); status != http.StatusNotFound {
		t.Errorf("customer after rejected requests = %d, want 404", status)
	}
	want = append(want, polartest.Request{Method: http.MethodGet, Path: customerPath})
	if got := fake.Requests(); !reflect.DeepEqual(got, want) {
		t.Errorf("requests = %+v, want %+v", got, want)
	}
}
