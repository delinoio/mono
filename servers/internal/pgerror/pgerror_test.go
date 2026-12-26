// SPDX-License-Identifier: FSL-1.1-ALv2

package pgerror_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/delinoio/mono/servers/internal/pgerror"
)

func TestIsCommitOutcomeUnknown(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "commit turned into a rollback", err: pgx.ErrTxCommitRollback, want: false},
		{name: "wrapped commit rollback", err: fmt.Errorf("commit: %w", pgx.ErrTxCommitRollback), want: false},
		{name: "connection error after send", err: io.ErrUnexpectedEOF, want: true},
		{name: "context canceled while waiting for the reply", err: context.Canceled, want: true},
		{name: "statement error rejects the commit", err: &pgconn.PgError{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "23505"}, want: false},
		{name: "deferred constraint error", err: &pgconn.PgError{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "P0001"}, want: false},
		{name: "connection exception class", err: &pgconn.PgError{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "08006"}, want: true},
		{name: "statement completion unknown", err: &pgconn.PgError{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "40003"}, want: true},
		{name: "fatal server error", err: &pgconn.PgError{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "57P01"}, want: true},
		{name: "wrapped connection error", err: fmt.Errorf("commit: %w", errors.New("conn closed")), want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := pgerror.IsCommitOutcomeUnknown(tc.err); got != tc.want {
				t.Fatalf("IsCommitOutcomeUnknown(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
