// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/jackc/pgx/v5"
)

// TestOrganizationMutationCommitRejectedLogsZeroAttempts checks that a
// confirmed COMMIT rejection logs attempts=0 so that a consumer can tell zero
// audit reads from a missing value. The rejected branch reads nothing, so the
// test needs no database.
func TestOrganizationMutationCommitRejectedLogsZeroAttempts(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	s := &Service{Logger: slog.New(slog.NewJSONHandler(&buf, nil))}

	if s.organizationMutationCommitted(context.Background(), "delete_organization", "org-1", "audit-1", pgx.ErrTxCommitRollback) {
		t.Fatal("a rejected COMMIT was reported as committed")
	}
	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("decode the structured log %q: %v", buf.String(), err)
	}
	if got := rec["outcome"]; got != "rejected" {
		t.Fatalf("outcome = %v, want rejected", got)
	}
	attempts, ok := rec["attempts"]
	if !ok {
		t.Fatal("the rejected record has no attempts field")
	}
	if attempts != float64(0) {
		t.Fatalf("attempts = %v, want 0", attempts)
	}
}
