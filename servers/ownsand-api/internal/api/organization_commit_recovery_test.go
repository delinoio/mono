// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"bufio"
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// orgMutationCommitEnv builds an environment whose first matching
// organization-mutation transaction loses its COMMIT reply. The fault stays
// disarmed while the fixtures run.
func orgMutationCommitEnv(t *testing.T, prefix string, rollback bool) (*testenv.Env, *transactionCommitFault, func()) {
	t.Helper()
	var armed atomic.Bool
	fault := newTransactionCommitFault(t, false, rollback, func(query string) bool {
		return armed.Load() && strings.HasPrefix(query, prefix)
	})
	env := testenv.New(t, func(o *app.Options) {
		o.Timing.CreateFailTimeout = 8 * time.Second
		o.Timing.ExportApplyRetryBackoff = 20 * time.Millisecond
		fault.install(t, o)
	})
	return env, fault, func() { armed.Store(true) }
}

func orgMutationAuditCount(t *testing.T, env *testenv.Env, orgID string, action ownsandv1.AuditAction) int {
	t.Helper()
	var n int
	if err := env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2", orgID, int16(action)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func orgMutationWait(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(15 * time.Second):
		t.Fatal("the organization mutation did not return")
		return nil
	}
}

// orgMutationRecoveryAttempts decodes the structured log and returns the
// attempts field of the recovery record with the given outcome. A record that
// has the outcome but no attempts field fails the test.
func orgMutationRecoveryAttempts(t *testing.T, logs, outcome string) int {
	t.Helper()
	scanner := bufio.NewScanner(strings.NewReader(logs))
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		var rec struct {
			Msg      string `json:"msg"`
			Outcome  string `json:"outcome"`
			Attempts *int   `json:"attempts"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil || rec.Msg != "organization_mutation_commit_recovery" || rec.Outcome != outcome {
			continue
		}
		if rec.Attempts == nil {
			t.Fatalf("the %s recovery record has no attempts field", outcome)
		}
		return *rec.Attempts
	}
	t.Fatalf("no %s recovery record was logged", outcome)
	return 0
}

func TestOrganizationDeleteCommitRecovery(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"committed", "rolled back"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rollback := name == "rolled back"
			env, fault, arm := orgMutationCommitEnv(t, "DELETE FROM organizations", rollback)
			org := env.NewOrg("alice")
			dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
			arm()
			done := make(chan error, 1)
			go func() {
				_, err := org.OwnerClient.Organization.DeleteOrganization(t.Context(), connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: org.ID}))
				done <- err
			}()
			select {
			case <-fault.intercepted:
			case <-time.After(10 * time.Second):
				t.Fatal("the deletion did not reach the commit fault proxy")
			}
			if rollback {
				fault.wantOutcome(t, "ROLLBACK")
			} else {
				fault.wantOutcome(t, "COMMIT")
			}
			fault.release()
			err := orgMutationWait(t, done)
			logs := env.Logs.String()
			if !strings.Contains(logs, `"msg":"organization_mutation_commit_recovery"`) {
				t.Fatal("no recovery outcome was logged")
			}
			var exists bool
			if qerr := env.DB.Pool.QueryRow(context.Background(), "SELECT EXISTS (SELECT 1 FROM organizations WHERE organization_id = $1)", org.ID).Scan(&exists); qerr != nil {
				t.Fatal(qerr)
			}
			audits := orgMutationAuditCount(t, env, org.ID, ownsandv1.AuditAction_AUDIT_ACTION_ORGANIZATION_DELETED)
			followUp := strings.Contains(logs, `"msg":"device_removed"`) && strings.Contains(logs, dev.ID)
			if rollback {
				if connect.CodeOf(err) != connect.CodeInternal {
					t.Fatalf("DeleteOrganization after a rollback = %v, want internal", err)
				}
				if !exists || audits != 0 || followUp || !strings.Contains(logs, `"outcome":"rolled_back"`) {
					t.Fatalf("rollback state: exists=%t audits=%d followUp=%t", exists, audits, followUp)
				}
				if got := orgMutationRecoveryAttempts(t, logs, "rolled_back"); got < 1 {
					t.Fatalf("rolled_back attempts = %d, want at least 1", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("DeleteOrganization after a lost COMMIT reply = %v, want success", err)
			}
			if exists || audits != 1 || !followUp || !strings.Contains(logs, `"outcome":"committed"`) {
				t.Fatalf("committed state: exists=%t audits=%d followUp=%t", exists, audits, followUp)
			}
			if got := orgMutationRecoveryAttempts(t, logs, "committed"); got < 1 {
				t.Fatalf("committed attempts = %d, want at least 1", got)
			}
		})
	}
}

func TestOrganizationTransferCommitRecovery(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"committed", "rolled back", "unrelated later transfer"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rollback := name != "committed"
			env, fault, arm := orgMutationCommitEnv(t, "UPDATE memberships SET role", rollback)
			org := env.NewOrg("alice")
			arm()
			done := make(chan error, 1)
			go func() {
				_, err := org.OwnerClient.Organization.TransferOwnership(t.Context(), connect.NewRequest(&ownsandv1.TransferOwnershipRequest{OrganizationId: org.ID, UserId: org.Member}))
				done <- err
			}()
			select {
			case <-fault.intercepted:
			case <-time.After(10 * time.Second):
				t.Fatal("the transfer did not reach the commit fault proxy")
			}
			if rollback {
				fault.wantOutcome(t, "ROLLBACK")
			} else {
				fault.wantOutcome(t, "COMMIT")
			}
			if name == "unrelated later transfer" {
				// Another mutation of the same organization commits while the
				// failed attempt is unresolved. Its audit event has another ID.
				if _, err := org.OwnerClient.Organization.TransferOwnership(t.Context(), connect.NewRequest(&ownsandv1.TransferOwnershipRequest{OrganizationId: org.ID, UserId: org.Admin})); err != nil {
					t.Fatal(err)
				}
			}
			fault.release()
			err := orgMutationWait(t, done)
			logs := env.Logs.String()
			if !strings.Contains(logs, `"msg":"organization_mutation_commit_recovery"`) {
				t.Fatal("no recovery outcome was logged")
			}
			role := func(user string) ownsandv1.Role {
				var r int16
				if qerr := env.DB.Pool.QueryRow(t.Context(), "SELECT role FROM memberships WHERE organization_id = $1 AND user_id = $2", org.ID, user).Scan(&r); qerr != nil {
					t.Fatal(qerr)
				}
				return ownsandv1.Role(r)
			}
			audits := orgMutationAuditCount(t, env, org.ID, ownsandv1.AuditAction_AUDIT_ACTION_OWNERSHIP_TRANSFERRED)
			if rollback {
				if connect.CodeOf(err) != connect.CodeInternal {
					t.Fatalf("TransferOwnership after a rollback = %v, want internal", err)
				}
				if role(org.Member) == ownsandv1.Role_ROLE_OWNER || !strings.Contains(logs, `"outcome":"rolled_back"`) {
					t.Fatal("the rolled back attempt was credited with ownership")
				}
				wantAudits := 0
				if name == "unrelated later transfer" {
					wantAudits = 1
					if role(org.Admin) != ownsandv1.Role_ROLE_OWNER {
						t.Fatal("the later transfer did not make the admin the owner")
					}
				}
				if audits != wantAudits {
					t.Fatalf("ownership audit events = %d, want %d", audits, wantAudits)
				}
				return
			}
			if err != nil {
				t.Fatalf("TransferOwnership after a lost COMMIT reply = %v, want success", err)
			}
			if role(org.Member) != ownsandv1.Role_ROLE_OWNER || audits != 1 || !strings.Contains(logs, `"outcome":"committed"`) {
				t.Fatalf("committed state: audits=%d", audits)
			}
		})
	}
}
