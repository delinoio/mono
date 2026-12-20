// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// stallingTB records Fatalf and ends the calling goroutine like the real one.
type stallingTB struct {
	testing.TB
	ctx    context.Context
	failed chan string
}

func (s *stallingTB) Context() context.Context { return s.ctx }
func (s *stallingTB) Helper()                  {}
func (s *stallingTB) Fatalf(format string, args ...any) {
	s.failed <- fmt.Sprintf(format, args...)
	runtime.Goexit()
}

// fixtureBoundTestTimeout is the fixture bound that these tests set, and
// fixtureBoundLimit is how long a helper may take to report a stalled stage.
const (
	fixtureBoundTestTimeout = 200 * time.Millisecond
	fixtureBoundLimit       = 5 * time.Second
)

// runFixture runs fn on its own goroutine, like a test body, and returns the
// Fatalf message and how long fn took. It fails t when fn ends without
// Fatalf and when fn does not end.
func runFixture(t *testing.T, tb *stallingTB, fn func()) (string, time.Duration) {
	t.Helper()
	start := time.Now()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("fixture helper did not return")
	}
	select {
	case msg := <-tb.failed:
		return msg, time.Since(start)
	default:
		t.Fatal("fixture helper returned without Fatalf")
		return "", 0
	}
}

// stubControlPlane answers the setup RPCs of NewUnlinkedOrg with fixed
// responses and holds the request of stalled, once the request body has been
// read, until the test ends. An empty stalled answers every RPC.
func stubControlPlane(t *testing.T, stalled string) *httptest.Server {
	t.Helper()
	release := make(chan struct{})
	responses := map[string]proto.Message{
		ownsandv1connect.OrganizationServiceCreateOrganizationProcedure: &ownsandv1.CreateOrganizationResponse{
			Organization: &ownsandv1.Organization{OrganizationId: "org-1"},
		},
		ownsandv1connect.MemberServiceCreateInvitationProcedure: &ownsandv1.CreateInvitationResponse{InvitationSecret: "secret"},
		ownsandv1connect.MemberServiceAcceptInvitationProcedure: &ownsandv1.AcceptInvitationResponse{},
		ownsandv1connect.ApiKeyServiceCreateApiKeyProcedure: &ownsandv1.CreateApiKeyResponse{
			ApiKey:       &ownsandv1.ApiKey{ApiKeyId: "key-1"},
			ApiKeySecret: "key-secret",
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The request body is complete before the stall: the stage is stuck
		// on the response, not on the upload.
		_, _ = io.Copy(io.Discard, r.Body)
		if r.URL.Path == stalled {
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		msg, ok := responses[r.URL.Path]
		if !ok {
			http.Error(w, "unexpected "+r.URL.Path, http.StatusInternalServerError)
			return
		}
		body, err := proto.Marshal(msg)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/proto")
		_, _ = w.Write(body)
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})
	return srv
}

func newStalledEnv(t *testing.T, srv *httptest.Server) (*Env, *stallingTB) {
	t.Helper()
	tb := &stallingTB{TB: t, ctx: t.Context(), failed: make(chan string, 1)}
	return &Env{T: tb, Server: srv, fixtureTimeout: fixtureBoundTestTimeout}, tb
}

func TestNewUnlinkedOrgReportsTheStalledStage(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		procedure string
		message   string
	}{
		{"CreateOrganization", ownsandv1connect.OrganizationServiceCreateOrganizationProcedure, "create organization"},
		{"CreateInvitation", ownsandv1connect.MemberServiceCreateInvitationProcedure, "create invitation"},
		{"AcceptInvitation", ownsandv1connect.MemberServiceAcceptInvitationProcedure, "accept invitation"},
		{"CreateApiKey", ownsandv1connect.ApiKeyServiceCreateApiKeyProcedure, "create api key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env, tb := newStalledEnv(t, stubControlPlane(t, tc.procedure))
			msg, took := runFixture(t, tb, func() { env.NewUnlinkedOrg("alice") })
			if took > fixtureBoundLimit {
				t.Fatalf("NewUnlinkedOrg took %v, want it bounded near %v", took, fixtureBoundTestTimeout)
			}
			if !strings.HasPrefix(msg, tc.message+":") || !strings.Contains(msg, "deadline exceeded") {
				t.Fatalf("Fatalf message = %q, want the %q stage with a deadline error", msg, tc.message)
			}
		})
	}
}

func TestJoinReportsTheStalledStage(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		procedure string
		message   string
	}{
		{"CreateInvitation", ownsandv1connect.MemberServiceCreateInvitationProcedure, "create invitation"},
		{"AcceptInvitation", ownsandv1connect.MemberServiceAcceptInvitationProcedure, "accept invitation"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env, tb := newStalledEnv(t, stubControlPlane(t, tc.procedure))
			msg, took := runFixture(t, tb, func() {
				env.Join("org-1", env.User("alice"), "bob", ownsandv1.Role_ROLE_MEMBER)
			})
			if took > fixtureBoundLimit {
				t.Fatalf("Join took %v, want it bounded near %v", took, fixtureBoundTestTimeout)
			}
			if !strings.HasPrefix(msg, tc.message+":") || !strings.Contains(msg, "deadline exceeded") {
				t.Fatalf("Fatalf message = %q, want the %q stage with a deadline error", msg, tc.message)
			}
		})
	}
}

// TestNewUnlinkedOrgKeepsASuccessfulSetup proves that the bound leaves a
// setup that does not stall unchanged: the organization, both members and the
// API key come back.
func TestNewUnlinkedOrgKeepsASuccessfulSetup(t *testing.T) {
	t.Parallel()
	env := &Env{T: t, Server: stubControlPlane(t, "")}
	org := env.NewUnlinkedOrg("alice")
	if org.ID != "org-1" || org.Owner != "alice" || org.Admin != "alice-admin" || org.Member != "alice-member" {
		t.Fatalf("org = %+v, want the organization of alice with an admin and a member", org)
	}
	if org.APIKey != "key-secret" || org.APIKeyID != "key-1" || org.OwnerClient == nil {
		t.Fatalf("org = %+v, want the API key and the owner client", org)
	}
}

func TestFixtureBoundHonorsAShorterTestDeadline(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	tb := &stallingTB{TB: t, ctx: ctx, failed: make(chan string, 1)}
	// The fixture bound is far longer than the test deadline.
	env := &Env{T: tb, Server: stubControlPlane(t, ownsandv1connect.OrganizationServiceCreateOrganizationProcedure), fixtureTimeout: time.Minute}
	msg, took := runFixture(t, tb, func() { env.NewUnlinkedOrg("alice") })
	if took > fixtureBoundLimit {
		t.Fatalf("NewUnlinkedOrg took %v, the 100ms test deadline was ignored", took)
	}
	if !strings.Contains(msg, "deadline exceeded") {
		t.Fatalf("Fatalf message = %q, want a deadline error", msg)
	}
}

// TestAllowBillingReportsAHeldRowLock proves that an update that waits on the
// organization_billing row lock fails within the bound, and that the helper
// works once the lock is released.
func TestAllowBillingReportsAHeldRowLock(t *testing.T) {
	t.Parallel()
	env := New(t)
	org := env.NewUnlinkedOrg("alice")

	tx, err := env.DB.Pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM organization_billing WHERE organization_id = $1 FOR UPDATE`, org.ID); err != nil {
		t.Fatalf("lock the billing row: %v", err)
	}

	tb := &stallingTB{TB: t, ctx: t.Context(), failed: make(chan string, 1)}
	blocked := &Env{T: tb, DB: env.DB, Clock: env.Clock, fixtureTimeout: fixtureBoundTestTimeout}
	msg, took := runFixture(t, tb, func() { blocked.AllowBilling(org.ID) })
	if took > fixtureBoundLimit {
		t.Fatalf("AllowBilling took %v, want it bounded near %v", took, fixtureBoundTestTimeout)
	}
	if !strings.HasPrefix(msg, "allow billing:") {
		t.Fatalf("Fatalf message = %q, want the allow billing stage", msg)
	}

	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatalf("release the billing row: %v", err)
	}
	env.AllowBilling(org.ID)
}
