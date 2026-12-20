// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestAPIKeyCreateExpiry(t *testing.T) {
	for _, tc := range []struct {
		name     string
		flag     string
		duration time.Duration
		invalid  bool
	}{
		{name: "empty", flag: "--expires-in=", invalid: true},
		{name: "zero", flag: "--expires-in=0", invalid: true},
		{name: "zero seconds", flag: "--expires-in=0s", invalid: true},
		{name: "zero days", flag: "--expires-in=0d", invalid: true},
		{name: "negative", flag: "--expires-in=-1s", invalid: true},
		{name: "malformed", flag: "--expires-in=invalid", invalid: true},
		{name: "hours", flag: "--expires-in=1h", duration: time.Hour},
		{name: "days", flag: "--expires-in=1d", duration: 24 * time.Hour},
		{name: "omitted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			var mu sync.Mutex
			var requests []*sandrunv1.CreateApiKeyRequest
			const procedure = sandrunv1connect.ApiKeyServiceCreateApiKeyProcedure
			mux := http.NewServeMux()
			mux.Handle(procedure, connect.NewUnaryHandler(procedure, func(_ context.Context, req *connect.Request[sandrunv1.CreateApiKeyRequest]) (*connect.Response[sandrunv1.CreateApiKeyResponse], error) {
				mu.Lock()
				requests = append(requests, req.Msg)
				mu.Unlock()
				return connect.NewResponse(&sandrunv1.CreateApiKeyResponse{
					ApiKey: &sandrunv1.ApiKey{Name: "fixture"},
					Secret: "fixture-secret",
				}), nil
			}))
			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)
			f.env[EnvAPIURL] = srv.URL
			f.httpClient = srv.Client()
			args := []string{"--org", f.org, "api-key", "create", "--name", "fixture"}
			if tc.flag != "" {
				args = append(args, tc.flag)
			}
			start := time.Now()
			r := f.run("", args...)
			end := time.Now()

			mu.Lock()
			defer mu.Unlock()
			if tc.invalid {
				if r.code != ExitUsage || r.stdout != "" || !strings.Contains(r.stderr, "--expires-in:") {
					t.Errorf("exit = %d, stdout = %q, stderr = %q, want an expiry usage error and empty stdout", r.code, r.stdout, r.stderr)
				}
				if len(requests) != 0 {
					t.Errorf("create requests = %d, want 0", len(requests))
				}
				return
			}
			if r.code != ExitOK || r.stdout != "fixture-secret\n" || len(requests) != 1 {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q, create requests = %d, want success and 1 request", r.code, r.stdout, r.stderr, len(requests))
			}
			expiresAt := requests[0].GetExpiresAt()
			if tc.duration == 0 {
				if expiresAt != nil {
					t.Errorf("expiry = %v, want absent", expiresAt)
				}
				return
			}
			if err := expiresAt.CheckValid(); err != nil {
				t.Fatalf("invalid expiry: %v", err)
			}
			if got := expiresAt.AsTime(); got.Before(start.Add(tc.duration)) || got.After(end.Add(tc.duration)) {
				t.Errorf("expiry = %v, want %v after a time between %v and %v", got, tc.duration, start, end)
			}
		})
	}
}

// checkAPIKeyCreateJSON validates the JSON that `api-key create --output json`
// prints. It reports a malformed document, or a missing, null or non-string
// secret, as an error instead of panicking on an unchecked type assertion.
func checkAPIKeyCreateJSON(stdout, wantName string) error {
	var key map[string]any
	if err := json.Unmarshal([]byte(stdout), &key); err != nil {
		return fmt.Errorf("stdout is not a JSON object: %w", err)
	}
	secret, ok := key["secret"].(string)
	if !ok {
		return fmt.Errorf("secret = %#v, want a string", key["secret"])
	}
	if !strings.HasPrefix(secret, "sandrun_") {
		return errors.New("secret does not start with the sandrun_ prefix")
	}
	if key["name"] != wantName {
		return fmt.Errorf("name = %#v, want %q", key["name"], wantName)
	}
	return nil
}

func TestCheckAPIKeyCreateJSON(t *testing.T) {
	for _, tc := range []struct {
		name    string
		stdout  string
		wantErr string
	}{
		{name: "valid", stdout: `{"secret":"sandrun_abc","name":"agent2"}`},
		{name: "not json", stdout: "sandrun_abc", wantErr: "not a JSON object"},
		{name: "not an object", stdout: `["sandrun_abc"]`, wantErr: "not a JSON object"},
		{name: "missing secret", stdout: `{"name":"agent2"}`, wantErr: "secret = <nil>, want a string"},
		{name: "null secret", stdout: `{"secret":null,"name":"agent2"}`, wantErr: "secret = <nil>, want a string"},
		{name: "non-string secret", stdout: `{"secret":7,"name":"agent2"}`, wantErr: "secret = 7, want a string"},
		{name: "wrong prefix", stdout: `{"secret":"other_abc","name":"agent2"}`, wantErr: "sandrun_ prefix"},
		{name: "wrong name", stdout: `{"secret":"sandrun_abc","name":"other"}`, wantErr: `name = "other", want "agent2"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkAPIKeyCreateJSON(tc.stdout, "agent2")
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("err = %v, want nil", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("err = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}
