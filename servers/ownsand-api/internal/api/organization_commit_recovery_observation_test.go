// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"bufio"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/accounts/accountstest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
)

// orgRecoveryRPC names the organization mutations that reconcile an unknown
// COMMIT outcome.
type orgRecoveryRPC int

const (
	orgRecoveryDelete orgRecoveryRPC = iota
	orgRecoveryTransfer
)

func (r orgRecoveryRPC) String() string {
	if r == orgRecoveryDelete {
		return "delete"
	}
	return "transfer"
}

// orgRecoveryResult is the outcome that the recovery logs.
type orgRecoveryResult int

const (
	orgRecoveryCommitted orgRecoveryResult = iota
	orgRecoveryRolledBack
	orgRecoveryUnresolved
	orgRecoveryRejected
)

func (r orgRecoveryResult) logValue() string {
	return [...]string{"committed", "rolled_back", "unresolved", "rejected"}[r]
}

type orgRecoveryCase struct {
	name string
	// originalRollback makes PostgreSQL roll back the mutation while the API
	// loses the reply. rejectedReply delivers the failed COMMIT reply instead.
	originalRollback bool
	rejectedReply    bool
	fault            recoveryFault
	limit            int32 // recovery statements that fail; negative fails every one
	exhaust          bool  // the recovery budget is short, so it ends while the fault holds
	want             orgRecoveryResult
	// wantAttempts is the exact number of recovery transactions. With exhaust
	// it is the least number.
	wantAttempts int
}

// orgRecoveryCases covers a recovery whose read completes before its
// transaction fails, and a recovery whose read never completes.
func orgRecoveryCases() []orgRecoveryCase {
	return []orgRecoveryCase{
		{name: "committed then finalization fails", fault: recoveryFaultFinalizeError, limit: -1, want: orgRecoveryCommitted, wantAttempts: 1},
		{name: "rolled back then finalization fails", originalRollback: true, fault: recoveryFaultFinalizeError, limit: -1, want: orgRecoveryRolledBack, wantAttempts: 1},
		{name: "lock fails once", fault: recoveryFaultLockDrop, limit: 1, want: orgRecoveryCommitted, wantAttempts: 2},
		{name: "audit statement fails once", fault: recoveryFaultAuditDrop, limit: 1, want: orgRecoveryCommitted, wantAttempts: 2},
		{name: "scan assigns then fails once", fault: recoveryFaultScanError, limit: 1, want: orgRecoveryCommitted, wantAttempts: 2},
		{name: "lock keeps failing", fault: recoveryFaultLockDrop, limit: -1, exhaust: true, want: orgRecoveryUnresolved, wantAttempts: 2},
		{name: "audit statement keeps failing", fault: recoveryFaultAuditDrop, limit: -1, exhaust: true, want: orgRecoveryUnresolved, wantAttempts: 2},
		{name: "scan keeps failing after it assigns", fault: recoveryFaultScanError, limit: -1, exhaust: true, want: orgRecoveryUnresolved, wantAttempts: 2},
		{name: "rejected commit", originalRollback: true, rejectedReply: true, want: orgRecoveryRejected, wantAttempts: 0},
	}
}

// orgRecoveryLogRecord returns the recovery record with the outcome.
func orgRecoveryLogRecord(t *testing.T, logs string, outcome string) map[string]any {
	t.Helper()
	scanner := bufio.NewScanner(strings.NewReader(logs))
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		var rec map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil {
			continue
		}
		if rec["msg"] == "organization_mutation_commit_recovery" && rec["outcome"] == outcome {
			return rec
		}
	}
	t.Fatalf("no %s recovery record was logged", outcome)
	return nil
}

// orgRecoveryRemovedCount counts the device_removed logs of a device.
func orgRecoveryRemovedCount(logs, deviceID string) int {
	n := 0
	scanner := bufio.NewScanner(strings.NewReader(logs))
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		var rec struct {
			Msg      string `json:"msg"`
			DeviceID string `json:"device_id"`
		}
		if json.Unmarshal(scanner.Bytes(), &rec) == nil && rec.Msg == "device_removed" && rec.DeviceID == deviceID {
			n++
		}
	}
	return n
}

// TestOrganizationCommitRecoveryObservation checks that the recovery of an
// organization deletion and an ownership transfer classifies the original
// COMMIT from a completed audit lookup, even when the recovery transaction
// then fails, and that it never classifies from a lookup that did not
// complete.
func TestOrganizationCommitRecoveryObservation(t *testing.T) {
	t.Parallel()
	for _, rpc := range []orgRecoveryRPC{orgRecoveryDelete, orgRecoveryTransfer} {
		for _, tc := range orgRecoveryCases() {
			t.Run(rpc.String()+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				runOrgRecoveryCase(t, rpc, tc)
			})
		}
	}
}

func runOrgRecoveryCase(t *testing.T, rpc orgRecoveryRPC, tc orgRecoveryCase) {
	prefix := "DELETE FROM organizations"
	if rpc == orgRecoveryTransfer {
		prefix = "UPDATE memberships SET role"
	}
	armed := make(chan struct{})
	fault := newTransactionCommitFault(t, false, tc.originalRollback, func(query string) bool {
		select {
		case <-armed:
			return strings.HasPrefix(query, prefix)
		default:
			return false
		}
	})
	fault.deliverReply, fault.commitError = tc.rejectedReply, tc.rejectedReply
	budget := 8 * time.Second
	if tc.exhaust {
		budget = time.Second
	}
	env, fake := billingEnvWith(t, func(o *app.Options) {
		o.Timing.CreateFailTimeout = budget
		o.Timing.ExportApplyRetryBackoff = 20 * time.Millisecond
		fault.install(t, o)
	})
	// The organization has a billing link at delino-accounts, so each RPC
	// owes one immediate unlink call after its commit.
	org := linkedOrg(t, env, fake, "recover-"+rpc.String(), billingAccountA)
	devices := []string{
		env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64).ID,
		env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64).ID,
	}
	close(armed)

	done := make(chan error, 1)
	go func() {
		var err error
		if rpc == orgRecoveryDelete {
			_, err = org.OwnerClient.Organization.DeleteOrganization(t.Context(), connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: org.ID}))
		} else {
			_, err = org.OwnerClient.Organization.TransferOwnership(t.Context(), connect.NewRequest(&ownsandv1.TransferOwnershipRequest{OrganizationId: org.ID, UserId: org.Member}))
		}
		done <- err
	}()
	select {
	case <-fault.intercepted:
	case <-time.After(10 * time.Second):
		t.Fatal("the mutation did not reach the commit fault proxy")
	}
	if tc.originalRollback {
		fault.wantOutcome(t, "ROLLBACK")
	} else {
		fault.wantOutcome(t, "COMMIT")
	}
	if tc.fault != recoveryFaultNone {
		fault.armRecovery(tc.fault, tc.limit)
	}
	fault.release()
	err := orgMutationWait(t, done)
	logs := env.Logs.String()

	// What PostgreSQL holds: the original mutation either committed or not.
	mutated := !tc.originalRollback
	var exists bool
	if qerr := env.DB.Pool.QueryRow(context.Background(), "SELECT EXISTS (SELECT 1 FROM organizations WHERE organization_id = $1)", org.ID).Scan(&exists); qerr != nil {
		t.Fatal(qerr)
	}
	role := func(user string) ownsandv1.Role {
		var r int16
		if qerr := env.DB.Pool.QueryRow(t.Context(), "SELECT role FROM memberships WHERE organization_id = $1 AND user_id = $2", org.ID, user).Scan(&r); qerr != nil {
			t.Fatal(qerr)
		}
		return ownsandv1.Role(r)
	}
	action := ownsandv1.AuditAction_AUDIT_ACTION_ORGANIZATION_DELETED
	if rpc == orgRecoveryTransfer {
		action = ownsandv1.AuditAction_AUDIT_ACTION_OWNERSHIP_TRANSFERRED
	}
	wantAudits := 0
	if mutated {
		wantAudits = 1
	}
	if got := orgMutationAuditCount(t, env, org.ID, action); got != wantAudits {
		t.Fatalf("audit events = %d, want %d", got, wantAudits)
	}
	switch rpc {
	case orgRecoveryDelete:
		if exists == mutated {
			t.Fatalf("organization exists = %t after a mutation that committed = %t", exists, mutated)
		}
	case orgRecoveryTransfer:
		if mutated != (role(org.Member) == ownsandv1.Role_ROLE_OWNER) || mutated != (role(org.Owner) == ownsandv1.Role_ROLE_ADMIN) {
			t.Fatalf("roles after a mutation that committed = %t: member %v, former owner %v", mutated, role(org.Member), role(org.Owner))
		}
	}

	// The recovery log shows the outcome and the count of recovery reads.
	rec := orgRecoveryLogRecord(t, logs, tc.want.logValue())
	attempts, _ := rec["attempts"].(float64)
	if tc.exhaust && int(attempts) < tc.wantAttempts || !tc.exhaust && int(attempts) != tc.wantAttempts {
		t.Fatalf("%s attempts = %v, want %d (at least when the budget is exhausted: %t)", tc.want.logValue(), attempts, tc.wantAttempts, tc.exhaust)
	}
	for _, other := range []orgRecoveryResult{orgRecoveryCommitted, orgRecoveryRolledBack, orgRecoveryUnresolved, orgRecoveryRejected} {
		if other != tc.want && strings.Contains(logs, `"outcome":"`+other.logValue()+`"`) {
			t.Fatalf("logged outcome %s, want only %s", other.logValue(), tc.want.logValue())
		}
	}
	if tc.fault == recoveryFaultFinalizeError {
		if _, ok := rec["recovery_finalization_error"]; !ok {
			t.Fatal("the recovery record keeps no finalization error for diagnosis")
		}
		if got := fault.recoveryAuditReads.Load(); got != 1 {
			t.Fatalf("audit reads = %d, want 1: a completed read was repeated", got)
		}
	}

	// The post-commit work runs once, and only on the normal success path.
	unlinks := fake.Calls(accountstest.MethodUnlinkOrganization)
	if tc.want == orgRecoveryCommitted {
		if err != nil {
			t.Fatalf("%v after a recovered commit = %v, want success", rpc, err)
		}
		if unlinks != 1 {
			t.Fatalf("immediate billing unlink calls = %d, want 1", unlinks)
		}
		if rpc == orgRecoveryDelete {
			for _, id := range devices {
				if got := orgRecoveryRemovedCount(logs, id); got != 1 {
					t.Fatalf("device %s removal notifications = %d, want 1", id, got)
				}
			}
		}
		return
	}
	if connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("%v with outcome %s = %v, want internal", rpc, tc.want.logValue(), err)
	}
	if unlinks != 0 {
		t.Fatalf("billing unlink calls = %d, want 0", unlinks)
	}
	for _, id := range devices {
		if got := orgRecoveryRemovedCount(logs, id); got != 0 {
			t.Fatalf("device %s removal notifications = %d, want 0", id, got)
		}
	}
}
