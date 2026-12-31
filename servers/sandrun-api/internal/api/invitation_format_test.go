// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// invitationQueries is a pgx query tracer that records the statements that
// name the invitations table.
type invitationQueries struct {
	mu   sync.Mutex
	seen []string
}

func (q *invitationQueries) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "invitations") {
		q.mu.Lock()
		defer q.mu.Unlock()
		q.seen = append(q.seen, data.SQL)
	}
	return ctx
}

func (q *invitationQueries) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// take returns the recorded statements and forgets them.
func (q *invitationQueries) take() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	seen := q.seen
	q.seen = nil
	return seen
}

func TestAcceptInvitationRejectsDamagedTextBeforeLookup(t *testing.T) {
	t.Parallel()
	queries := &invitationQueries{}
	env := testenv.New(t, testenv.WithQueryTracer(t, queries))
	org := env.NewOrg("owner")
	secret := newMembershipInvitation(t, env, org.ID, org.Owner, sandrunv1.Role_ROLE_MEMBER).GetInvitationSecret()
	accept := func(value string) error {
		ctx, cancel := boundedTestContext(t)
		defer cancel()
		_, err := env.User("carol").Member.AcceptInvitation(ctx, connect.NewRequest(&sandrunv1.AcceptInvitationRequest{
			InvitationSecret: value,
		}))
		return err
	}
	queries.take()

	// The damaged values keep the length of a secret. The base64 decoder
	// skips line breaks, so they decode without an error to fewer than 32
	// bytes. They are synthetic: all "A" keeps the unused bits zero, which
	// the strict decoder accepts.
	a := func(n int) string { return strings.Repeat("A", n) }
	for name, damaged := range map[string]string{
		"embedded CR":   "sri_" + a(20) + "\r" + a(22),
		"embedded LF":   "sri_" + a(20) + "\n" + a(22),
		"embedded CRLF": "sri_" + a(20) + "\r\n\n" + a(20),
		"trailing LF":   "sri_" + a(42) + "\n",
	} {
		wantCode(t, name, accept(damaged), connect.CodeNotFound)
		if seen := queries.take(); len(seen) != 0 {
			t.Errorf("%s: looked up the invitation: %q", name, seen)
		}
	}

	if err := accept(secret); err != nil {
		t.Fatalf("canonical secret: %v", err)
	}
	if len(queries.take()) == 0 {
		t.Fatal("the tracer did not record the lookup of the canonical secret")
	}
}
