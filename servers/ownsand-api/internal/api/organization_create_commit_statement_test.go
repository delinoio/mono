// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

type createOrganizationResult struct {
	resp *connect.Response[ownsandv1.CreateOrganizationResponse]
	err  error
}

func startCreateOrganization(ctx context.Context, c *testenv.Clients) <-chan createOrganizationResult {
	done := make(chan createOrganizationResult, 1)
	go func() {
		resp, err := c.Organization.CreateOrganization(ctx, connect.NewRequest(&ownsandv1.CreateOrganizationRequest{Name: "Acme"}))
		done <- createOrganizationResult{resp, err}
	}()
	return done
}

func waitForCreateOrganization(t *testing.T, done <-chan createOrganizationResult) createOrganizationResult {
	t.Helper()
	select {
	case got := <-done:
		return got
	case <-time.After(10 * time.Second):
		t.Fatal("CreateOrganization did not return")
		return createOrganizationResult{}
	}
}

// waitForCreateOrganizationRPCLog waits until the server finished the
// CreateOrganization handler, which outlives a canceled client call.
func waitForCreateOrganizationRPCLog(t *testing.T, env *testenv.Env) {
	t.Helper()
	const record = `"msg":"rpc","procedure":"` + ownsandv1connect.OrganizationServiceCreateOrganizationProcedure + `"`
	deadline := time.Now().Add(15 * time.Second)
	for !strings.Contains(env.Logs.String(), record) {
		if time.Now().After(deadline) {
			t.Fatalf("no rpc record of CreateOrganization:\n%s", env.Logs.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A statement that fails before COMMIT is a definite rollback, so no commit
// outcome is looked up or logged.
func TestCreateOrganizationStatementFailureSkipsCommitRecovery(t *testing.T) {
	t.Parallel()
	for _, statement := range []struct{ name, prefix string }{
		{"membership", "INSERT INTO memberships ("},
		{"billing status", "INSERT INTO organization_billing ("},
		{"audit", "INSERT INTO audit_events ("},
	} {
		for _, mode := range []struct {
			name  string
			fault statementFault
		}{
			{"connection drop", statementFaultDrop},
			{"ended context", statementFaultHold},
		} {
			t.Run(statement.name+" "+mode.name, func(t *testing.T) {
				t.Parallel()
				fault := newTransactionCommitFault(t, false, false, func(query string) bool {
					return strings.HasPrefix(query, statement.prefix)
				})
				fault.statement = mode.fault
				env := testenv.New(t, createFailTiming(8*time.Second, 20*time.Millisecond), func(o *app.Options) { fault.install(t, o) })
				alice := env.User("alice")
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()

				done := startCreateOrganization(ctx, alice)
				select {
				case <-fault.intercepted:
				case <-time.After(10 * time.Second):
					t.Fatalf("the proxy did not see the %s statement", statement.name)
				}
				want := connect.CodeInternal
				if mode.fault == statementFaultHold {
					cancel()
					want = connect.CodeCanceled
				}
				got := waitForCreateOrganization(t, done)
				if connect.CodeOf(got.err) != want {
					t.Fatalf("CreateOrganization error = %v, want %v", got.err, want)
				}
				// The rpc record follows the handler, so every recovery log
				// of this request precedes it.
				waitForCreateOrganizationRPCLog(t, env)
				if logs := env.Logs.String(); strings.Contains(logs, "organization_create_commit_") {
					t.Fatalf("a commit outcome was looked up:\n%s", logs)
				}
				var stored int
				if err := env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM organizations").Scan(&stored); err != nil {
					t.Fatal(err)
				}
				if stored != 0 {
					t.Fatalf("stored organizations = %d, want 0", stored)
				}
			})
		}
	}
}
