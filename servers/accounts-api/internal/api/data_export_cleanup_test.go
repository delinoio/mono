// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

func TestWorkerClearsAbandonedPendingDataExports(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := t.Context()
	now := env.Clock.Now()
	const recipient = "export@example.test"
	const payload = `{"profile":{"displayName":"Export fixture"}}`

	type exportState struct {
		status, recipient, payload string
		hasLease, hasAttempt       bool
	}
	pending := exportState{status: "pending", recipient: recipient, payload: payload}
	leased := exportState{status: "pending", recipient: recipient, payload: payload, hasLease: true, hasAttempt: true}
	failed := exportState{status: "failed"}
	completed := exportState{status: "completed"}
	fixtures := []struct {
		userID      string
		age         time.Duration
		leaseOffset time.Duration
		before      exportState
		after       exportState
	}{
		{userID: "usr_abandoned", age: 26 * time.Hour, before: pending, after: failed},
		{userID: "usr_expired_lease", age: 26 * time.Hour, leaseOffset: -time.Second, before: leased, after: failed},
		{userID: "usr_active_lease", age: 26 * time.Hour, leaseOffset: time.Minute, before: leased, after: leased},
		{userID: "usr_grace_period", age: 24*time.Hour + 30*time.Minute, before: pending, after: pending},
		{userID: "usr_recent", age: 23 * time.Hour, before: pending, after: pending},
		{userID: "usr_completed", age: 26 * time.Hour, before: completed, after: completed},
	}
	exportIDs := make(map[string]string, len(fixtures))
	for _, f := range fixtures {
		var leaseUntil *time.Time
		if f.leaseOffset != 0 {
			until := now.Add(f.leaseOffset)
			leaseUntil = &until
		}
		var exportID string
		err := env.DB.Pool.QueryRow(ctx, `INSERT INTO account_data_exports
			(export_id, user_id, status, recipient_email, payload, create_time, lease_until, attempt_token, attempt_count)
			VALUES (gen_random_uuid(), $1, $2, $3, $4, $5, $6, CASE WHEN $6::timestamptz IS NOT NULL THEN gen_random_uuid() END, 1)
			RETURNING export_id::text`, f.userID, f.before.status, f.before.recipient, f.before.payload,
			now.Add(-f.age), leaseUntil).Scan(&exportID)
		if err != nil {
			t.Fatalf("seed export for %s: %v", f.userID, err)
		}
		exportIDs[f.userID] = exportID
	}

	env.Billing.RunOnce(ctx)
	for _, f := range fixtures {
		var got exportState
		err := env.DB.Pool.QueryRow(ctx, `SELECT status, recipient_email, payload,
			lease_until IS NOT NULL, attempt_token IS NOT NULL FROM account_data_exports WHERE export_id = $1`,
			exportIDs[f.userID]).Scan(&got.status, &got.recipient, &got.payload, &got.hasLease, &got.hasAttempt)
		if err != nil {
			t.Fatalf("load export for %s after worker pass: %v", f.userID, err)
		}
		if got != f.after {
			t.Errorf("export for %s after worker pass = %+v, want %+v", f.userID, got, f.after)
		}
	}

	env.User("usr_recent", recipient, "Export Fixture")
	client := env.AccountClient(env.Issuer.UserToken(t, "usr_recent"))
	resp, err := client.RequestDataExport(ctx, connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
	if err != nil {
		t.Fatalf("retry recent export: %v", err)
	}
	if got, want := resp.Msg.Export.ExportId, exportIDs["usr_recent"]; got != want {
		t.Errorf("retry export ID = %q, want %q", got, want)
	}
	messages := env.Email.Messages()
	if len(messages) != 1 || messages[0].To != recipient || !strings.Contains(messages[0].Text, payload) {
		t.Errorf("expected one email reusing the recent export's recipient and payload, got %+v", messages)
	}
}
