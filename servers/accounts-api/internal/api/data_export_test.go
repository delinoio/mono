// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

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
