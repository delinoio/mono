// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"fmt"
	"io"
	"log/slog"
	"testing"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

// TestMigrateMarksBoundClaudeAndCodexStarts upgrades a database that holds
// runners from before Claude Code and OpenAI Codex reserved their program
// exec IDs. A bound Claude Code or Codex runner in PREPARING or WARM with a
// stored sandbox and neither a saved nor a pending exec may have launched its
// program already, so the migration marks it for the legacy start cleanup. A
// runner with an exec ID, without a sandbox or request, in another state or of
// another source keeps its mark unset. A live control-plane lease blocks the
// migration.
func TestMigrateMarksBoundClaudeAndCodexStarts(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	// The migration is 00032. Version 27 is below it and below any migration
	// between them, so the test stays valid when another migration takes a
	// number below 32.
	const beforeMigration = 27
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, beforeMigration))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)

	const (
		orgID       = "01900000-0000-7000-8000-000000000001"
		profileID   = "01900000-0000-7000-8000-0000000000a1"
		sandboxID   = "01900000-0000-7000-8000-0000000000c1"
		savedExec   = "01900000-0000-7000-8000-0000000000e1"
		pendingExec = "01900000-0000-7000-8000-0000000000e2"
	)
	// work.Source values; see internal/work/types.go.
	const (
		sourceGitHub, sourceClaudeCode, sourceCursor, sourceCodex, sourceDevin = 2, 3, 4, 5, 6
	)
	// sandrunv1.RunnerState values.
	const (
		statePreparing, stateWarm, stateWaiting = 2, 3, 4
	)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec("INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', now())", orgID)

	type fixture struct {
		name    string
		id      string
		source  int
		state   int
		sandbox bool
		request bool
		exec    string
		pending string
		want    bool
	}
	fixtures := []fixture{
		{name: "Claude Code preparing", source: sourceClaudeCode, state: statePreparing, sandbox: true, request: true, want: true},
		{name: "Codex warm", source: sourceCodex, state: stateWarm, sandbox: true, request: true, want: true},
		{name: "Codex preparing", source: sourceCodex, state: statePreparing, sandbox: true, request: true, want: true},
		{name: "Claude Code with a saved exec", source: sourceClaudeCode, state: statePreparing, sandbox: true, request: true, exec: savedExec},
		{name: "Codex with a pending exec", source: sourceCodex, state: statePreparing, sandbox: true, request: true, pending: pendingExec},
		{name: "Claude Code waiting for work", source: sourceClaudeCode, state: stateWaiting, sandbox: true, request: true, exec: savedExec},
		{name: "Codex without a sandbox", source: sourceCodex, state: statePreparing, request: true},
		{name: "unbound Codex warm runner", source: sourceCodex, state: stateWarm, sandbox: true},
		{name: "GitHub preparing", source: sourceGitHub, state: statePreparing, sandbox: true, request: true},
		{name: "Cursor preparing", source: sourceCursor, state: statePreparing, sandbox: true, request: true},
		{name: "Devin preparing", source: sourceDevin, state: statePreparing, sandbox: true, request: true},
	}
	for i := range fixtures {
		f := &fixtures[i]
		f.id = fmt.Sprintf("01900000-0000-7000-8000-0000000001%02d", i+1)
		requestID := fmt.Sprintf("01900000-0000-7000-8000-0000000002%02d", i+1)
		var request, sandbox any
		if f.request {
			request = requestID
			exec(`INSERT INTO requests (request_id, organization_id, runner_profile_id, kind, source, source_key, state, priority,
				queue_time, queue_deadline, create_time, update_time) VALUES ($1::uuid, $2, $3, 2, $4, $1::uuid::text, 2, 2, now(), now(), now(), now())`,
				requestID, orgID, profileID, f.source)
		}
		if f.sandbox {
			sandbox = sandboxID
		}
		exec(`INSERT INTO runners (runner_id, organization_id, runner_profile_id, kind, guest_os, state, request_id, idempotency_key, create_request,
			ownsand_sandbox_id, program_exec_id, pending_program_exec_id, create_time, update_time)
			VALUES ($1, $2, $3, 2, 1, $4, $5, gen_random_uuid(), ''::bytea, $6, NULLIF($7, '')::uuid, NULLIF($8, '')::uuid, now(), now())`,
			f.id, orgID, profileID, f.state, request, sandbox, f.exec, f.pending)
	}

	// A live lease blocks the migration.
	exec(`INSERT INTO instance_leases (lease_name, holder, expire_time) VALUES ('control-plane', 'old-worker', now() + interval '1 hour')`)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	if err := d.MigrateUpTo(ctx, logger, 32); err == nil {
		t.Fatal("Migrate() succeeded with a live control-plane lease, want an error")
	}
	exec("DELETE FROM instance_leases")
	if err := d.MigrateUpTo(ctx, logger, 32); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}

	for _, f := range fixtures {
		var legacy bool
		if err := d.Pool.QueryRow(ctx, "SELECT legacy_cursor_start FROM runners WHERE runner_id = $1", f.id).Scan(&legacy); err != nil {
			t.Fatal(err)
		}
		if legacy != f.want {
			t.Errorf("%s: legacy_cursor_start = %t, want %t", f.name, legacy, f.want)
		}
	}
}
