// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/keys"

	"github.com/delinoio/mono/oss-servers/gateway/privacy"
)

func TestHostedInferenceCharge(t *testing.T) {
	t.Parallel()
	for i, request := range []trace{{Status: "completed"}, {Status: "failed"}, {Status: "uncertain"}, {Status: "completed", Shadow: true}, {Status: "completed", Mock: true}} {
		if chargeInference(&request, privacy.Request{Method: "POST", Path: chatEndpoint}) != (i == 0) {
			t.Fatalf("charge for case %d", i)
		}
	}
}

func TestHostedInferenceOperations(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		method, path string
		charge       bool
	}{
		{"POST", "/api/v1/videos", true},
		{"POST", "/v1/batches", true},
		{"POST", "/v1/responses", true},
		{"POST", "/v1beta/models/test:generateContent", true},
		{"POST", "/v1/models/test:batchEmbedContents", true},
		{"GET", "/v1/realtime", true},
		{"GET", "/api/v1/videos/id", false},
		{"GET", "/api/v1/videos/id/content", false},
		{"GET", "/v1/responses/id", false},
		{"GET", "/v1/models", false},
		{"GET", "/v1/files/id/content", false},
		{"GET", "/v1/batches/id", false},
		{"POST", "/v1/batches/id/cancel", false},
		{"POST", "/v1/responses/id/cancel", false},
		{"DELETE", "/v1/responses/id", false},
		{"POST", "/v1/files", false},
		{"POST", "/v1/responses/input_tokens", false},
		{"POST", "/v1/messages/count_tokens", false},
		{"POST", "/v1beta/models/test:countTokens", false},
	} {
		if chargeInference(&trace{Status: "completed"}, privacy.Request{Method: tc.method, Path: tc.path}) != tc.charge {
			t.Errorf("%s %s: want charge=%v", tc.method, tc.path, tc.charge)
		}
	}
}

func TestHostedInferenceRevokedService(t *testing.T) {
	t.Parallel()
	g, _, _ := operationTestDB(t)
	ctx := t.Context()
	var token, service string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if err := g.db.Update(ctx, func(s *state) error {
			_, err := s.Identity.Execute("admin", "service.revoke", []byte(`{"ID":"`+service+`"}`), time.Now())
			return err
		}); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[],"usage":{"prompt_tokens":1,"completion_tokens":2}}`))
	}))
	defer provider.Close()
	if err := g.db.Update(ctx, func(s *state) error {
		now := time.Now()
		s.Identity = identity.State{}
		if _, err := s.Identity.DirectoryActor(identity.DirectoryMember{Subject: "alice", Membership: "admin", Organization: "org", Role: identity.Admin}); err != nil {
			return err
		}
		s.Identity.Teams["team"] = identity.Team{ID: "team", Organization: "org"}
		s.Identity.Workspaces["ws"] = identity.Workspace{ID: "ws", Team: "team"}
		v, err := s.Identity.Execute("admin", "service.create", []byte(`{"Name":"agent","Scope":"ws","Role":"member","Permissions":["use"]}`), now)
		if err != nil {
			return err
		}
		service = v.(identity.IssuedService).ID
		v, err = s.Keys.Execute(service, "ws", "key.issue", []byte("{}"), now)
		if err != nil {
			return err
		}
		token = v.(keys.Issued).Token
		if _, err = g.configure(s, "admin", "ws", "provider.set", []byte(`{"Name":"test","Operations":["/v1/chat/completions"],"BaseURL":"`+provider.URL+`"}`), now); err != nil {
			return err
		}
		_, err = g.configure(s, "admin", "ws", "alias.set", []byte(`{"Name":"chat","Routes":[{"Provider":"test","Model":"test","Context":4096,"Free":true}]}`), now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	checks := 0
	g.allowInference = func(ctx context.Context, org string) (bool, error) {
		checks++
		return org == "org", g.db.Update(ctx, func(s *state) error {
			if len(s.Ledger.Active) != 0 {
				t.Error("billing lookup retained the reservation")
			}
			return nil
		})
	}
	var recorded []string
	g.recordInference = func(_ context.Context, _ pgx.Tx, organization string) error {
		recorded = append(recorded, organization)
		return nil
	}
	for _, want := range []int{http.StatusOK, http.StatusForbidden} {
		req := httptest.NewRequest("POST", chatEndpoint, strings.NewReader(`{"model":"chat","messages":[]}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Idempotency-Key", "chat")
		w := httptest.NewRecorder()
		g.infer(w, req)
		if w.Code != want {
			t.Fatalf("got %d, want %d", w.Code, want)
		}
	}
	if err := g.db.View(ctx, func(s *state) error {
		if len(s.Usage.Records["ws"]) != 1 || len(s.Ledger.Active) != 0 {
			t.Error("provider settlement did not commit")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if checks != 1 {
		t.Fatalf("expected one eligibility check, got %d", checks)
	}
	if len(recorded) != 1 || recorded[0] != "org" {
		t.Fatalf("usage recorded for %v", recorded)
	}
}
