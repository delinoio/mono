// SPDX-License-Identifier: FSL-1.1-ALv2

package paddletest_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

// The history holds every request, also one with invalid headers. A rejected
// request changes no state and no failure rule applies to it.
func TestServerRecordsRequestsWithInvalidHeaders(t *testing.T) {
	t.Parallel()
	const (
		validToken      = "Bearer " + paddletest.APIKey
		validVersion    = "1"
		transactionBody = `{"currency_code":"USD"}`
	)
	fake := paddletest.New(t)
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
			req.Header.Set("Paddle-Version", version)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var answer struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, answer.Error.Code
	}
	var want []paddletest.Request
	wantBody := map[string]any{
		"currency_code": "USD",
	}

	fake.Fail("POST /transactions", &paddletest.Failure{Status: http.StatusServiceUnavailable, Code: "Unavailable"})
	for _, tc := range []struct{ name, token, version string }{
		{"missing token", "", validVersion},
		{"wrong token", "Bearer wrong", validVersion},
		{"missing version", validToken, ""},
		{"wrong version", validToken, "2"},
	} {
		if status, code := send(http.MethodPost, "/transactions", transactionBody, tc.token, tc.version); status != http.StatusForbidden || code != "forbidden" {
			t.Errorf("%s: answer = %d %q, want 403 forbidden", tc.name, status, code)
		}
		want = append(want, paddletest.Request{Method: http.MethodPost, Path: "/transactions", Body: wantBody})
	}
	fake.Fail("POST /transactions", nil)

	if got := fake.Requests(); !reflect.DeepEqual(got, want) {
		t.Errorf("requests = %+v, want %+v", got, want)
	}
}
