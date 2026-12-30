// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/directory"
	"github.com/delinoio/mono/servers/accounts-api/internal/email"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

const (
	exportTestUserID   = "usr_alex"
	exportTestEmail    = "alex@delino.io"
	exportTestNewEmail = "alex.new@delino.io"
)

func TestAccountDataExportUsesPrimaryEmailAfterLockWait(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.WithMinPoolConns(2))
	env.User(exportTestUserID, exportTestEmail, "Alex Kim")
	client := env.AccountClient(env.Issuer.UserToken(t, exportTestUserID))

	env.Email.SetErr(email.ErrAcceptanceUnknown)
	_, err := client.RequestDataExport(t.Context(), connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
	assertCode(t, err, connect.CodeUnavailable)
	env.Email.SetErr(nil)

	err = raceLockWait(t, env, "account export lock", func(tx pgx.Tx) {
		execTx(t, tx, `SELECT pg_advisory_xact_lock(hashtextextended('account_export:' || $1, 0))`, exportTestUserID)
	}, func(_ pgx.Tx) {
		env.Directory.Set(exportTestUserID, directory.User{PrimaryEmail: exportTestNewEmail})
	}, func(ctx context.Context) error {
		_, err := client.RequestDataExport(ctx, connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
		return err
	})
	if err != nil {
		t.Fatalf("retry after lock wait: %v", err)
	}
	msgs := env.Email.Messages()
	if len(msgs) != 1 || msgs[0].To != exportTestNewEmail {
		t.Fatalf("want one email to the address set during the lock wait, got %d emails with a match of %t",
			len(msgs), len(msgs) > 0 && msgs[0].To == exportTestNewEmail)
	}
}

func TestAccountDataExportChecksPrimaryEmailAfterCommit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		reused      bool
		newAddress  string
		wantStatus  string
		wantCleared bool
	}{
		{name: "new export changes address", newAddress: exportTestNewEmail, wantStatus: "failed", wantCleared: true},
		{name: "pending retry changes address", reused: true, newAddress: exportTestNewEmail, wantStatus: "pending"},
		{name: "pending retry loses directory access", reused: true, wantStatus: "pending"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testenv.New(t, testenv.WithMinPoolConns(2))
			env.User(exportTestUserID, exportTestEmail, "Alex Kim")
			client := env.AccountClient(env.Issuer.UserToken(t, exportTestUserID))
			if tt.reused {
				env.Email.SetErr(email.ErrAcceptanceUnknown)
				_, err := client.RequestDataExport(t.Context(), connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
				assertCode(t, err, connect.CodeUnavailable)
				env.Email.SetErr(nil)
			}

			// Defer the trigger until COMMIT so the export has already chosen a recipient.
			for _, stmt := range []string{
				`CREATE FUNCTION gate_data_export_commit() RETURNS trigger LANGUAGE plpgsql AS $$
					BEGIN PERFORM pg_advisory_xact_lock(hashtextextended('test: data export commit', 0)); RETURN NULL; END $$`,
				`CREATE CONSTRAINT TRIGGER gate_data_export_commit AFTER INSERT OR UPDATE ON account_data_exports
					DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.status = 'pending')
					EXECUTE FUNCTION gate_data_export_commit()`,
			} {
				if _, err := env.DB.Pool.Exec(t.Context(), stmt); err != nil {
					t.Fatalf("install export commit gate: %v", err)
				}
			}
			err := raceLockWait(t, env, "data export commit gate", func(tx pgx.Tx) {
				execTx(t, tx, `SELECT pg_advisory_xact_lock(hashtextextended('test: data export commit', 0))`)
			}, func(_ pgx.Tx) {
				if tt.newAddress == "" {
					env.Directory.SetErr(errors.New("directory unavailable"))
				} else {
					env.Directory.Set(exportTestUserID, directory.User{PrimaryEmail: tt.newAddress})
				}
			}, func(ctx context.Context) error {
				_, err := client.RequestDataExport(ctx, connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
				return err
			})
			if sent := len(env.Email.Messages()); sent != 0 {
				t.Fatalf("sent %d emails after recipient verification became invalid during commit", sent)
			}
			assertCode(t, err, connect.CodeUnavailable)

			var status string
			var released, cleared bool
			if err := env.DB.Pool.QueryRow(t.Context(), `SELECT status, lease_until IS NULL AND attempt_token IS NULL,
				recipient_email = '' AND payload = '' FROM account_data_exports WHERE user_id = $1`, exportTestUserID).
				Scan(&status, &released, &cleared); err != nil {
				t.Fatalf("read export after recipient verification failed: %v", err)
			}
			if status != tt.wantStatus || !released || cleared != tt.wantCleared {
				t.Fatalf("export status = %q, lease released = %t, data cleared = %t. Want %q, true, %t",
					status, released, cleared, tt.wantStatus, tt.wantCleared)
			}

			env.Directory.SetErr(nil)
			if _, err := client.RequestDataExport(t.Context(), connect.NewRequest(&accountsv1.RequestDataExportRequest{})); err != nil {
				t.Fatalf("request after recipient verification recovers: %v", err)
			}
			wantAddress := tt.newAddress
			if wantAddress == "" {
				wantAddress = exportTestEmail
			}
			msgs := env.Email.Messages()
			if len(msgs) != 1 || msgs[0].To != wantAddress {
				t.Fatal("expected one email to the current primary address after retry")
			}
		})
	}
}

func TestAccountDataExportChecksPrimaryEmailBeforeProviderReplay(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		mutate    func(*directory.Fake)
		wantSends int32
	}{
		{name: "changed", wantSends: 1, mutate: func(dir *directory.Fake) {
			dir.Set(exportTestUserID, directory.User{PrimaryEmail: exportTestNewEmail})
		}},
		{name: "lookup unavailable", wantSends: 1, mutate: func(dir *directory.Fake) {
			dir.SetErr(errors.New("directory unavailable"))
		}},
		{name: "unchanged", wantSends: 2, mutate: func(_ *directory.Fake) {}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testenv.New(t)
			env.User(exportTestUserID, exportTestEmail, "Alex Kim")
			client := env.AccountClient(env.Issuer.UserToken(t, exportTestUserID))
			var sends atomic.Int32
			env.Email.SetSendHook(func(_ context.Context, _ email.Message) error {
				if sends.Add(1) == 1 {
					tt.mutate(env.Directory)
					return email.ErrAcceptanceUnknown
				}
				return nil
			})
			_, err := client.RequestDataExport(t.Context(), connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
			if got := sends.Load(); got != tt.wantSends {
				t.Fatalf("provider calls = %d, want %d", got, tt.wantSends)
			}
			if tt.wantSends == 1 {
				assertCode(t, err, connect.CodeUnavailable)
				if got := len(env.Email.Messages()); got != 0 {
					t.Fatalf("deliveries = %d, want 0", got)
				}
			} else if err != nil {
				t.Fatalf("provider replay for the same address failed: %v", err)
			}
		})
	}
}

func TestAccountDataExportSupersededPendingCountsTowardRateLimit(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	env.User(exportTestUserID, exportTestEmail, "Alex Kim")
	client := env.AccountClient(env.Issuer.UserToken(t, exportTestUserID))
	for range 2 {
		if _, err := client.RequestDataExport(t.Context(), connect.NewRequest(&accountsv1.RequestDataExportRequest{})); err != nil {
			t.Fatalf("complete export: %v", err)
		}
	}

	env.Email.SetErr(email.ErrAcceptanceUnknown)
	_, err := client.RequestDataExport(t.Context(), connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
	assertCode(t, err, connect.CodeUnavailable)
	var pendingID string
	if err := env.DB.Pool.QueryRow(t.Context(), `SELECT export_id::text FROM account_data_exports
		WHERE user_id = $1 AND status = 'pending'`, exportTestUserID).Scan(&pendingID); err != nil {
		t.Fatalf("read pending export: %v", err)
	}

	env.Directory.Set(exportTestUserID, directory.User{PrimaryEmail: exportTestNewEmail})
	env.Email.SetErr(nil)
	for range 2 {
		_, err := client.RequestDataExport(t.Context(), connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
		assertCode(t, err, connect.CodeResourceExhausted)
	}
	var status string
	var cleared bool
	if err := env.DB.Pool.QueryRow(t.Context(), `SELECT status, recipient_email = '' AND payload = ''
		AND lease_until IS NULL AND attempt_token IS NULL FROM account_data_exports WHERE export_id = $1`, pendingID).
		Scan(&status, &cleared); err != nil {
		t.Fatalf("read superseded export: %v", err)
	}
	if status != "failed" || !cleared {
		t.Fatalf("original export status = %q, delivery fields cleared = %t", status, cleared)
	}
	if got := len(env.Email.Messages()); got != 2 {
		t.Fatalf("deliveries before rate limit window ends = %d, want 2", got)
	}

	env.Clock.Advance(24 * time.Hour)
	if _, err := client.RequestDataExport(t.Context(), connect.NewRequest(&accountsv1.RequestDataExportRequest{})); err != nil {
		t.Fatalf("export after rate limit window: %v", err)
	}
	msgs := env.Email.Messages()
	if len(msgs) != 3 || msgs[2].To != exportTestNewEmail {
		t.Fatal("expected one delivery to the new address after the rate limit window")
	}
}

func TestAccountDataExportLateProviderAcceptance(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		primary    string
		supersedes bool
	}{
		{name: "superseded export", primary: exportTestNewEmail, supersedes: true},
		{name: "same export already completed", primary: exportTestEmail},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testenv.New(t, testenv.WithMinPoolConns(2))
			env.User(exportTestUserID, exportTestEmail, "Alex Kim")
			client := env.AccountClient(env.Issuer.UserToken(t, exportTestUserID))

			started := make(chan struct{})
			release := make(chan struct{}, 1)
			var sends atomic.Int32
			env.Email.SetSendHook(func(ctx context.Context, _ email.Message) error {
				if sends.Add(1) != 1 {
					return nil
				}
				close(started)
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
			var originalID string
			done, stop := startFixtureRPC(t, lockRPCTimeout, func(ctx context.Context) error {
				resp, err := client.RequestDataExport(ctx, connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
				if err == nil {
					originalID = resp.Msg.GetExport().GetExportId()
				}
				return err
			})
			defer stop()
			select {
			case <-started:
			case err := <-done:
				t.Fatalf("request returned before reaching provider: %v", err)
			case <-time.After(lockObservationTimeout):
				t.Fatal("original attempt did not reach the provider")
			}

			env.Directory.Set(exportTestUserID, directory.User{PrimaryEmail: tt.primary})
			env.Clock.Advance(31 * time.Second)
			retry, err := client.RequestDataExport(t.Context(), connect.NewRequest(&accountsv1.RequestDataExportRequest{}))
			if err != nil {
				t.Fatalf("retry export: %v", err)
			}
			retryID := retry.Msg.GetExport().GetExportId()
			release <- struct{}{}
			select {
			case err := <-done:
				if tt.supersedes {
					assertCode(t, err, connect.CodeUnavailable)
				} else if err != nil || originalID != retryID {
					t.Fatalf("original attempt returned export %q and error %v, want export %q", originalID, err, retryID)
				}
			case <-time.After(lockObservationTimeout):
				t.Fatal("original attempt did not return after provider acceptance")
			}

			var audits int
			var auditedID string
			if err := env.DB.Pool.QueryRow(t.Context(), `SELECT count(*), COALESCE(max(details->>'export_id'), '')
				FROM account_audit_events WHERE user_id = $1 AND kind = 'account_data_export_requested'`, exportTestUserID).
				Scan(&audits, &auditedID); err != nil {
				t.Fatalf("read completion audit: %v", err)
			}
			if audits != 1 || auditedID != retryID {
				t.Fatalf("completion audits = %d, export ID = %q, want one audit for %q", audits, auditedID, retryID)
			}
		})
	}
}
