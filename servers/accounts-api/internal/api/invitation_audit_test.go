// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/api"
	"github.com/delinoio/mono/servers/accounts-api/internal/email"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

// memberRowCount counts the members of the billing account, owner included.
func memberRowCount(t *testing.T, env *testenv.Env, accountID string) int {
	t.Helper()
	var n int
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM billing_account_members
		WHERE billing_account_id = $1`, accountID).Scan(&n); err != nil {
		t.Fatalf("count members: %v", err)
	}
	return n
}

// installFailingCreationAudit makes every insert of an invitation_created
// audit event fail, like a failing audit write, while other audit events and
// the invitation insert itself still succeed.
func installFailingCreationAudit(t *testing.T, env *testenv.Env) {
	t.Helper()
	for _, stmt := range []string{
		`CREATE FUNCTION fail_invitation_created_audit() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				IF NEW.kind = 'invitation_created' THEN RAISE EXCEPTION '` + forcedCreationAuditFailure + `'; END IF;
				RETURN NEW;
			END $$`,
		`CREATE TRIGGER fail_invitation_created_audit BEFORE INSERT ON billing_audit_events
			FOR EACH ROW EXECUTE FUNCTION fail_invitation_created_audit()`,
	} {
		if _, err := env.DB.Pool.Exec(ctx(), stmt); err != nil {
			t.Fatalf("install the failing audit trigger: %v", err)
		}
	}
}

// tokenOf reads the invitation token from the acceptance link of the message.
func tokenOf(msg email.Message) (string, error) {
	linkPrefix := strings.TrimRight(testenv.WebOrigin, "/") + email.InvitationPath + "#token="
	for _, line := range strings.Split(msg.Text, "\n") {
		if token, ok := strings.CutPrefix(strings.TrimSpace(line), linkPrefix); ok && token != "" {
			return token, nil
		}
	}
	return "", errors.New("no acceptance link with a token in the invitation email")
}

// forcedCreationAuditFailure is the text that the failing audit trigger of
// installFailingCreationAudit raises.
const forcedCreationAuditFailure = "forced audit failure"

// creationAuditFailureLogged checks that the logs hold exactly one
// rpc_internal_error record of the create_invitation operation, and that its
// error is the synthetic failure of the invitation_created audit insert. The
// client sees the same generic internal error for every failure of the
// transaction, so only this record shows which statement failed.
func creationAuditFailureLogged(logs string) error {
	var matched int
	var others []string
	for line := range strings.SplitSeq(logs, "\n") {
		if line == "" {
			continue
		}
		var record struct {
			Message   string `json:"msg"`
			Operation string `json:"operation"`
			Error     string `json:"error"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			return fmt.Errorf("decode log record %q: %w", line, err)
		}
		if record.Message != "rpc_internal_error" || record.Operation != "create_invitation" {
			continue
		}
		if strings.Contains(record.Error, forcedCreationAuditFailure) {
			matched++
		} else {
			others = append(others, record.Error)
		}
	}
	if matched != 1 || len(others) != 0 {
		return fmt.Errorf("create_invitation logged %d rpc_internal_error records with %q and %d with another error %q, want exactly one with the forced audit failure",
			matched, forcedCreationAuditFailure, len(others), others)
	}
	return nil
}

func TestCreationAuditFailureLoggedRequiresTheForcedAuditFailure(t *testing.T) {
	t.Parallel()
	record := func(operation, errText string) string {
		line, err := json.Marshal(map[string]string{"msg": "rpc_internal_error", "operation": operation, "error": errText})
		if err != nil {
			t.Fatalf("encode log record: %v", err)
		}
		return string(line) + "\n"
	}
	unrelated := `{"msg":"billing_audit_event","kind":"billing_account_created"}` + "\n"
	for _, tc := range []struct {
		name    string
		logs    string
		wantErr bool
	}{
		{"audit failure", unrelated + record("create_invitation", "ERROR: forced audit failure (SQLSTATE P0001)"), false},
		{"no internal error", unrelated, true},
		{"another cause", record("create_invitation", "ERROR: forced invitation insert failure (SQLSTATE P0001)"), true},
		{"another operation", record("revoke_invitation", "ERROR: forced audit failure (SQLSTATE P0001)"), true},
		{"audit failure after another cause", record("create_invitation", "context canceled") + record("create_invitation", "forced audit failure"), true},
		{"audit failure twice", record("create_invitation", "forced audit failure") + record("create_invitation", "forced audit failure"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := creationAuditFailureLogged(tc.logs); (err != nil) != tc.wantErr {
				t.Errorf("creationAuditFailureLogged error = %v, want error: %t", err, tc.wantErr)
			}
		})
	}
}

// A failure of the invitation insert, which comes before the audit insert,
// returns the same generic internal error and rolls back the same way, so the
// rollback test must reject it: it did not reach the audit insert.
func TestInvitationInsertFailureIsNotTheCreationAuditFailure(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()
	for _, stmt := range []string{
		`CREATE FUNCTION fail_invitation_insert() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN RAISE EXCEPTION 'forced invitation insert failure'; END $$`,
		`CREATE TRIGGER fail_invitation_insert BEFORE INSERT ON billing_account_invitations
			FOR EACH ROW EXECUTE FUNCTION fail_invitation_insert()`,
	} {
		if _, err := env.DB.Pool.Exec(ctx(), stmt); err != nil {
			t.Fatalf("install the failing invitation insert trigger: %v", err)
		}
	}

	_, err := owner.Client.CreateInvitation(ctx(), connect.NewRequest(&accountsv1.CreateInvitationRequest{
		BillingAccountId: accountID, Email: "guest@example.com", Role: roleViewer,
	}))
	wantCode(t, err, connect.CodeInternal)
	if err := creationAuditFailureLogged(env.Logs.String()); err == nil {
		t.Error("an invitation insert failure passed as the creation audit failure")
	}
}

// The invitation_created audit event is stored in the transaction that inserts
// the invitation, so a failing audit write fails the RPC before any email is
// sent. Nobody can accept an invitation that was never committed, so there is
// no committed membership next to an internal error and a missing creation
// audit. The address can be invited again once the audit works.
func TestInvitationCreationAuditFailureRollsBackInvitation(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()
	installFailingCreationAudit(t, env)

	_, err := owner.Client.CreateInvitation(ctx(), connect.NewRequest(&accountsv1.CreateInvitationRequest{
		BillingAccountId: accountID, Email: "guest@example.com", Role: roleViewer,
	}))
	wantCode(t, err, connect.CodeInternal)
	if err := creationAuditFailureLogged(env.Logs.String()); err != nil {
		t.Fatalf("the first request did not fail at the creation audit insert: %v", err)
	}
	if n := len(env.Email.Messages()); n != 0 {
		t.Errorf("%d emails after a failed creation audit, want 0", n)
	}
	if got := invitationRows(t, env, accountID); len(got) != 0 {
		t.Errorf("invitations after a failed creation audit = %v, want none", got)
	}
	for _, kind := range []api.AuditKind{api.AuditInvitationCreated, api.AuditInvitationRevoked, api.AuditInvitationAccepted} {
		if n := auditRowCount(t, env, accountID, kind); n != 0 {
			t.Errorf("%d %s rows after a failed creation audit, want 0", n, kind)
		}
		if n := auditRecordCount(env.Logs.String(), kind); n != 0 {
			t.Errorf("%d %s log records after a failed creation audit, want 0", n, kind)
		}
	}
	if n := memberRowCount(t, env, accountID); n != 1 {
		t.Errorf("%d members after a failed creation audit, want only the owner", n)
	}

	if _, err := env.DB.Pool.Exec(ctx(), `DROP TRIGGER fail_invitation_created_audit ON billing_audit_events`); err != nil {
		t.Fatalf("remove the failing audit trigger: %v", err)
	}
	invite(t, owner, accountID, "guest@example.com", roleViewer)
	if got := strings.Join(invitationRows(t, env, accountID), ","); got != "guest@example.com=pending" {
		t.Errorf("invitations after the retry = %s, want one pending", got)
	}
	if n := auditRowCount(t, env, accountID, api.AuditInvitationCreated); n != 1 {
		t.Errorf("%d invitation_created rows after the retry, want 1", n)
	}
}

func TestInvitationDeliveryFailureWithRevocationCommitFailure(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()
	const address = "guest@example.com"
	const commitFailure = "forced invitation revocation commit failure"

	// Let the revocation update and audit insert run before failing at commit.
	// Manual revocations do not have the delivery_failed reason.
	for _, stmt := range []string{
		`CREATE FUNCTION fail_delivery_revocation_commit() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN RAISE EXCEPTION '` + commitFailure + `'; END $$`,
		`CREATE CONSTRAINT TRIGGER fail_delivery_revocation_commit AFTER INSERT ON billing_audit_events
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
			WHEN (NEW.kind = 'invitation_revoked' AND NEW.details->>'reason' = 'delivery_failed')
			EXECUTE FUNCTION fail_delivery_revocation_commit()`,
	} {
		if _, err := env.DB.Pool.Exec(ctx(), stmt); err != nil {
			t.Fatalf("install the deferred revocation trigger: %v", err)
		}
	}

	pendingID := func() string {
		t.Helper()
		resp, err := owner.Client.ListInvitations(ctx(), connect.NewRequest(&accountsv1.ListInvitationsRequest{BillingAccountId: accountID}))
		if err != nil {
			t.Fatalf("ListInvitations: %v", err)
		}
		invitations := resp.Msg.GetInvitations()
		if len(invitations) != 1 {
			t.Fatalf("ListInvitations returned %d invitations, want 1", len(invitations))
		}
		inv := invitations[0]
		if inv.GetInvitationId() == "" || inv.GetEmail() != address || inv.GetState() != accountsv1.InvitationState_INVITATION_STATE_PENDING {
			t.Fatalf("ListInvitations returned %v, want a pending invitation for %s", inv, address)
		}
		return inv.GetInvitationId()
	}
	wantCreationAudits := func(want int) {
		t.Helper()
		if n := auditRowCount(t, env, accountID, api.AuditInvitationCreated); n != want {
			t.Errorf("%d invitation_created audit rows, want %d", n, want)
		}
		if n := auditRecordCount(env.Logs.String(), api.AuditInvitationCreated); n != want {
			t.Errorf("%d invitation_created audit log records, want %d", n, want)
		}
	}

	request := &accountsv1.CreateInvitationRequest{BillingAccountId: accountID, Email: address, Role: roleViewer}
	env.Email.SetErr(errors.New("resend down"))
	_, err := owner.Client.CreateInvitation(ctx(), connect.NewRequest(request))
	wantCode(t, err, connect.CodeUnavailable)

	originalID := pendingID()
	if got := invitationRows(t, env, accountID); strings.Join(got, ",") != address+"=pending" {
		t.Errorf("stored invitations after failed revocation = %v, want one pending", got)
	}
	wantCreationAudits(1)
	var createdID string
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT invitation_id::text FROM billing_audit_events
		WHERE billing_account_id = $1 AND kind = $2`, accountID, api.AuditInvitationCreated).Scan(&createdID); err != nil || createdID != originalID {
		t.Errorf("creation audit invitation ID = %q, %v, want %q", createdID, err, originalID)
	}
	logs := env.Logs.String()
	if n := auditRowCount(t, env, accountID, api.AuditInvitationRevoked); n != 0 {
		t.Errorf("%d invitation_revoked audit rows after failed revocation, want 0", n)
	}
	if n := auditRecordCount(logs, api.AuditInvitationRevoked); n != 0 {
		t.Errorf("%d invitation_revoked audit log records after failed revocation, want 0", n)
	}
	if n := len(env.Email.Messages()); n != 0 {
		t.Errorf("%d emails after failed delivery, want 0", n)
	}

	var creationLogs, failureLogs int
	for line := range strings.SplitSeq(logs, "\n") {
		if line == "" {
			continue
		}
		var record struct {
			Message          string        `json:"msg"`
			Level            string        `json:"level"`
			Kind             api.AuditKind `json:"kind"`
			BillingAccountID string        `json:"billing_account_id"`
			InvitationID     string        `json:"invitation_id"`
			Reason           string        `json:"reason"`
			Error            string        `json:"error"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decode log record: %v", err)
		}
		switch record.Message {
		case "billing_audit_event":
			if record.Kind == api.AuditInvitationCreated && record.BillingAccountID == accountID && record.InvitationID == originalID {
				creationLogs++
			}
		case "invitation_revoke_failed":
			failureLogs++
			if record.Level != slog.LevelError.String() || record.BillingAccountID != accountID ||
				record.InvitationID != originalID || record.Reason != "delivery_failed" || !strings.Contains(record.Error, commitFailure) {
				t.Errorf("unexpected invitation_revoke_failed record: %s", line)
			}
		}
	}
	if creationLogs != 1 || failureLogs != 1 {
		t.Errorf("creation audit logs for invitation %s = %d, revocation failure logs = %d, want 1 of each", originalID, creationLogs, failureLogs)
	}

	env.Email.SetErr(nil)
	_, err = owner.Client.CreateInvitation(ctx(), connect.NewRequest(request))
	wantCode(t, err, connect.CodeAlreadyExists)
	if id := pendingID(); id != originalID {
		t.Errorf("pending invitation after duplicate request = %s, want %s", id, originalID)
	}
	wantCreationAudits(1)
	if n := len(env.Email.Messages()); n != 0 {
		t.Errorf("%d emails after duplicate request, want 0", n)
	}

	revoked, err := owner.Client.RevokeInvitation(ctx(), connect.NewRequest(&accountsv1.RevokeInvitationRequest{
		BillingAccountId: accountID, InvitationId: originalID,
	}))
	if err != nil {
		t.Fatalf("RevokeInvitation with the deferred trigger installed: %v", err)
	}
	if state := revoked.Msg.GetInvitation().GetState(); state != accountsv1.InvitationState_INVITATION_STATE_REVOKED {
		t.Errorf("RevokeInvitation state = %s, want revoked", state)
	}
	var manualAudits int
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM billing_audit_events
		WHERE billing_account_id = $1 AND kind = $2 AND invitation_id = $3
		AND details->>'reason' IS DISTINCT FROM 'delivery_failed'`,
		accountID, api.AuditInvitationRevoked, originalID).Scan(&manualAudits); err != nil || manualAudits != 1 {
		t.Errorf("manual revocation audit rows for invitation %s = %d, %v, want 1", originalID, manualAudits, err)
	}

	// The rolled-back compensation logged no revocation, so the only
	// invitation_revoked record is the manual one, and it has no reason.
	revokedLogs := auditLogRecords(t, env.Logs.String(), api.AuditInvitationRevoked)
	if len(revokedLogs) != 1 || revokedLogs[0]["invitation_id"] != originalID {
		t.Fatalf("invitation_revoked log records = %v, want one for invitation %s", revokedLogs, originalID)
	}
	if reason, ok := revokedLogs[0]["reason"]; ok {
		t.Errorf("manual revocation log record has reason %v, want none", reason)
	}

	newID := invite(t, owner, accountID, address, roleViewer).GetInvitationId()
	if id := pendingID(); id != newID || id == originalID {
		t.Errorf("pending invitation after reinvite = %s, want new invitation %s distinct from %s", id, newID, originalID)
	}
	wantCreationAudits(2)
	messages := env.Email.Messages()
	if len(messages) != 1 {
		t.Fatalf("%d emails after reinvite, want 1", len(messages))
	}
	if msg := messages[0]; msg.To != address || msg.IdempotencyKey != "invitation/"+newID {
		t.Errorf("reinvite email recipient and key = %q, %q, want %q, %q", msg.To, msg.IdempotencyKey, address, "invitation/"+newID)
	}
}

// duringSendResult is what the send hook of the acceptance-during-send tests
// observed.
type duringSendResult struct {
	called        bool
	creationCount int
	err           error
}

// observeInvitationDuringSend is the body of the send hook. It reads the
// stored creation audit and lets the guest accept the invitation of msg. The
// sender holds the fake email sender's lock and waits for the hook, so a hook
// that never returns would hang the RPC that sends the email. Every database
// read and RPC of the hook therefore uses hookCtx, and the hook returns an
// error when hookCtx ends first.
func observeInvitationDuringSend(hookCtx context.Context, env *testenv.Env, guest person, accountID string, msg email.Message) duringSendResult {
	result := duringSendResult{called: true}
	if err := env.DB.Pool.QueryRow(hookCtx, `SELECT count(*) FROM billing_audit_events
		WHERE billing_account_id = $1 AND kind = $2`, accountID, string(api.AuditInvitationCreated)).Scan(&result.creationCount); err != nil {
		result.err = fmt.Errorf("count audit events: %w", err)
		return result
	}
	token, err := tokenOf(msg)
	if err != nil {
		result.err = err
		return result
	}
	if _, err := guest.Client.AcceptInvitation(hookCtx, connect.NewRequest(&accountsv1.AcceptInvitationRequest{InvitationToken: token})); err != nil {
		result.err = fmt.Errorf("AcceptInvitation: %w", err)
	}
	return result
}

// A recipient who accepts while CreateInvitation is still sending the email
// (the invitation is committed and its creation audit is stored by then) gets
// the membership, and CreateInvitation still succeeds with its creation audit
// intact. Before the creation audit moved into the first transaction, a failing
// audit write after the send could not undo the acceptance and left the sender
// with an internal error; the audit write cannot fail at this point any more.
//
// One deadline bounds the outer RPC, the hook's audit read and the nested
// acceptance. Without it, a regression that sends inside the invitation
// transaction would hold the only connection of a pool_max_conns=1 database
// while the hook waits for a connection, and the test would hang until the
// Go test timeout instead of failing.
func TestInvitationAcceptedDuringSendKeepsCreationAudit(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()
	guest := newPerson(env, "guest")
	env.Directory.Set(guest.ID, directoryUser("guest@example.com"))

	deadlineCtx, cancel := context.WithTimeout(t.Context(), lockWaitDeadline)
	defer cancel()
	var hookMu sync.Mutex
	var hookResult duringSendResult
	env.Email.SetOnSend(func(msg email.Message) {
		result := observeInvitationDuringSend(deadlineCtx, env, guest, accountID, msg)
		hookMu.Lock()
		hookResult = result
		hookMu.Unlock()
	})
	resp, err := owner.Client.CreateInvitation(deadlineCtx, connect.NewRequest(&accountsv1.CreateInvitationRequest{
		BillingAccountId: accountID, Email: "guest@example.com", Role: roleViewer,
	}))
	hookMu.Lock()
	result := hookResult
	hookMu.Unlock()
	if result.err != nil {
		t.Fatalf("send hook: %v", result.err)
	}
	if err != nil {
		t.Fatalf("CreateInvitation with a concurrent acceptance: %v", err)
	}
	if !result.called {
		t.Fatal("the send hook did not run during CreateInvitation")
	}
	if result.creationCount != 1 {
		t.Errorf("%d invitation_created rows at the send, want 1: the creation audit is stored before the email", result.creationCount)
	}
	if resp.Msg.GetInvitation().GetEmail() != "guest@example.com" {
		t.Errorf("response invitation email = %q", resp.Msg.GetInvitation().GetEmail())
	}
	if got := strings.Join(invitationRows(t, env, accountID), ","); got != "guest@example.com=accepted" {
		t.Errorf("invitations = %s, want one accepted", got)
	}
	if n := memberRowCount(t, env, accountID); n != 2 {
		t.Errorf("%d members, want the owner and the guest", n)
	}
	if n := auditRowCount(t, env, accountID, api.AuditInvitationCreated); n != 1 {
		t.Errorf("%d invitation_created rows, want 1", n)
	}
	if n := auditRowCount(t, env, accountID, api.AuditInvitationAccepted); n != 1 {
		t.Errorf("%d invitation_accepted rows, want 1", n)
	}
}

// stalledHookDeadline is the hook deadline of the stall tests. A stalled hook
// operation must fail at this deadline, not at the end of the test process.
const stalledHookDeadline = 2 * time.Second

// A hook database operation that PostgreSQL cannot finish ends with the hook
// deadline: the hook returns an error, which releases the send of the email,
// instead of waiting for the lock holder or the Go test timeout.
func TestInvitationSendHookStallEndsAtDeadline(t *testing.T) {
	t.Parallel()
	stalls := []struct {
		name string
		// hold makes the hook operation stall, on a connection outside the pool.
		hold func(t *testing.T, env *testenv.Env, tx pgx.Tx, accountID string)
		// auditReadStalls is true when the hook stalls at its audit read, so
		// it has no audit count to report.
		auditReadStalls bool
	}{
		{
			name: "audit read",
			hold: func(t *testing.T, _ *testenv.Env, tx pgx.Tx, _ string) {
				t.Helper()
				if _, err := tx.Exec(t.Context(), `LOCK TABLE billing_audit_events IN ACCESS EXCLUSIVE MODE`); err != nil {
					t.Fatalf("lock the audit table: %v", err)
				}
			},
			auditReadStalls: true,
		},
		{
			name: "acceptance RPC",
			hold: func(t *testing.T, _ *testenv.Env, tx pgx.Tx, accountID string) {
				t.Helper()
				// The acceptance locks the account row before it changes anything.
				var locked int
				if err := tx.QueryRow(t.Context(), `SELECT 1 FROM billing_accounts WHERE billing_account_id = $1 FOR UPDATE`, accountID).Scan(&locked); err != nil {
					t.Fatalf("lock the account row: %v", err)
				}
			},
		},
	}
	for _, tc := range stalls {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := testenv.New(t, testenv.WithMinPoolConns(stagedRequestConns))
			owner := newPerson(env, "owner")
			accountID := createAccount(t, owner, "Team").GetBillingAccountId()
			guest := newPerson(env, "guest")
			env.Directory.Set(guest.ID, directoryUser("guest@example.com"))
			// Create the invitation before the hold, which blocks the acceptance.
			invite(t, owner, accountID, "guest@example.com", roleViewer)
			messages := env.Email.Messages()
			if len(messages) != 1 {
				t.Fatalf("%d emails, want 1", len(messages))
			}
			tc.hold(t, env, beginDedicatedHolder(t, env), accountID)

			hookCtx, cancel := context.WithTimeout(t.Context(), stalledHookDeadline)
			defer cancel()
			started := time.Now()
			result := observeInvitationDuringSend(hookCtx, env, guest, accountID, messages[0])
			elapsed := time.Since(started)

			if result.err == nil {
				t.Fatal("hook error = nil, want the deadline error of the stalled operation")
			}
			// The server of the nested RPC enforces the deadline that the client
			// sent, so it can answer a moment before the client context ends.
			// Accept the deadline error of either side.
			if !errors.Is(result.err, context.DeadlineExceeded) && connect.CodeOf(result.err) != connect.CodeDeadlineExceeded {
				t.Errorf("hook error = %v, want a deadline error", result.err)
			}
			// A hook that fails at once did not stall, so the test would prove nothing.
			if elapsed < stalledHookDeadline/2 {
				t.Errorf("hook returned after %s, before the %s deadline: the operation did not stall (%v)", elapsed, stalledHookDeadline, result.err)
			}
			if elapsed > stalledHookDeadline+lockObservationTimeout {
				t.Errorf("hook took %s, want it to end near its %s deadline", elapsed, stalledHookDeadline)
			}
			if !tc.auditReadStalls && result.creationCount != 1 {
				t.Errorf("%d invitation_created rows read before the stall, want 1", result.creationCount)
			}
		})
	}
}
