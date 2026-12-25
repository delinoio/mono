// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/lease"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestWatchQueueRequestIteration(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		failSnapshot bool
		failPoll     bool
		// wantGoodReads is how many request rows the failing watch read must
		// evaluate successfully before it reaches the failing row. The fault
		// binds to this read position, not to a row, so it holds in whatever
		// order Postgres scans the seeded rows.
		wantGoodReads int
	}{
		{name: "snapshot fails before first row", failSnapshot: true},
		{name: "snapshot fails after first row", failSnapshot: true, wantGoodReads: 1},
		{name: "poll fails after first changed row", failPoll: true, wantGoodReads: 1},
		{name: "successful snapshot and poll"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Create the environment before the scenario context. testenv.New waits
			// for a shared database slot without a time limit of its own, so a
			// context that started before it would spend its watch budget on the
			// slot wait. The extension seeds the lease row under its own bounded
			// context, and the scenario budget below starts after setup.
			env := testenv.New(t, testenv.WithLayers(ownsandfake.New(), &layers.Layers{}), testenv.WithExtension(func(r *app.Registry) error {
				seedCtx, cancelSeed := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancelSeed()
				// Leave queue rows under the test's control while serving real RPCs.
				_, err := r.Service.DB.Pool.Exec(seedCtx, "INSERT INTO instance_leases VALUES ($1, 'test', 'infinity')", lease.Name)
				return err
			}))
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			org := env.NewOrg("watch-owner")
			if _, err := env.DB.Pool.Exec(ctx, watchQueueFaultSchema); err != nil {
				t.Fatal(err)
			}

			seedWatchQueue(t, ctx, env, org.ID, 98, 100, 99, tc.failSnapshot, tc.wantGoodReads, tc.failSnapshot)
			watch, err := env.User(org.Member).Work.WatchQueue(ctx, connect.NewRequest(&sandrunv1.WatchQueueRequest{OrganizationId: org.ID}))
			if err != nil {
				t.Fatal(err)
			}
			if !tc.failSnapshot {
				requireWatchQueueRows(t, watch, 98, 99, 100)
				if !watch.Receive() || watch.Msg().GetSnapshotComplete() == nil {
					t.Fatalf("watch did not complete the snapshot: %v", watch.Err())
				}

				seedWatchQueue(t, ctx, env, org.ID, 101, 102, 1203, tc.failPoll, tc.wantGoodReads, tc.failPoll)
				if !tc.failPoll {
					requireWatchQueueRows(t, watch, 101, 102, 1203)
					return
				}
			}

			if watch.Receive() {
				t.Fatalf("watch sent an event from a failed batch: %v", watch.Msg())
			}
			wantCode(t, "queue read failure", watch.Err(), connect.CodeInternal)
			// The poll transaction is read-only. Give the marked runner a
			// distinct read error so it cannot mask the request iteration error.
			// The fault view counts the good rows it evaluated in the failing
			// read's own transaction and reports the count in the error. That
			// proves the real watch query scanned the prefix before it failed,
			// whatever order Postgres chose, so the empty stream above shows the
			// watch withheld a prefix it had already read.
			logs := env.Logs.String()
			wantFailure := fmt.Sprintf("injected request row read failure after %d good request rows", tc.wantGoodReads)
			if !strings.Contains(logs, wantFailure) ||
				strings.Contains(logs, "injected runner row read failure") {
				t.Fatalf("watch did not report %q from the request iteration; logs: %s", wantFailure, logs)
			}
		})
	}
}

func requireWatchQueueRows(t *testing.T, watch *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse], seqs ...int) {
	t.Helper()
	for _, seq := range seqs {
		if !watch.Receive() {
			t.Fatalf("watch ended before row %d: %v", seq, watch.Err())
		}
		want := watchQueueID(seq)
		msg := watch.Msg()
		if msg.GetRequest().GetRequestId() != want && msg.GetRunner().GetRunnerId() != want {
			t.Fatalf("expected watch row %d, got %v", seq, msg)
		}
	}
}

func watchQueueID(seq int) string {
	return fmt.Sprintf("018f0000-0000-7000-8000-%012d", seq)
}

// seedWatchQueue inserts two request rows and one runner row. When failRead is
// set, it labels both request rows so that the watch read fails on the row it
// reads after failAfter good request rows, whichever of the two that is. When
// markRunner is set, it also marks the runner row with a distinct read error.
func seedWatchQueue(t *testing.T, ctx context.Context, env *testenv.Env, orgID string, first, second, runner int, failRead bool, failAfter int, markRunner bool) {
	t.Helper()
	requestLabel := ""
	if failRead {
		requestLabel = fmt.Sprintf("fail-after-%d", failAfter)
	}
	// Commit all rows together so a poll cannot see only part of the fixture.
	_, err := env.DB.Pool.Exec(ctx, `
		WITH inserted_requests AS (
			INSERT INTO watch_requests (request_id, organization_id, runner_profile_id, kind, source, source_key, state, priority,
				queue_time, queue_deadline, raw_label, create_time, update_time, change_seq, watch_xact_id)
			SELECT req.id, $1, $2, 3, 1, req.id::text, 1, 2, now(), now() + interval '1 hour',
				$9::text, now(), now(), req.seq, pg_current_xact_id()
			FROM (VALUES ($3::uuid, $4::bigint), ($5::uuid, $6::bigint)) AS req(id, seq)
		)
		INSERT INTO watch_runners (runner_id, organization_id, runner_profile_id, kind, guest_os, state,
			idempotency_key, create_request, raw_device_id, create_time, update_time, change_seq, watch_xact_id)
		VALUES ($7, $1, $2, 3, 1, 5, $7, '', CASE WHEN $10 THEN 'mark' ELSE '' END, now(), now(), $8, pg_current_xact_id())
	`, orgID, watchQueueID(1), watchQueueID(first), first, watchQueueID(second), second, watchQueueID(runner), runner, requestLabel, markRunner)
	if err != nil {
		t.Fatal(err)
	}
}

const watchQueueFaultSchema = `
	ALTER TABLE requests RENAME TO watch_requests;
	ALTER TABLE watch_requests RENAME COLUMN label TO raw_label;
	ALTER TABLE watch_requests DISABLE TRIGGER requests_touch;
	ALTER TABLE runners RENAME TO watch_runners;
	ALTER TABLE watch_runners RENAME COLUMN ownsand_device_id TO raw_device_id;
	ALTER TABLE watch_runners DISABLE TRIGGER runners_touch;

	-- The function is VOLATILE because it records, in a transaction-local
	-- setting, how many good rows the current read evaluated so far. A
	-- read-only transaction may set a setting but not write a table or
	-- sequence. A label 'fail-after-N' makes the read fail on the row that it
	-- evaluates after N good rows. The fault is bound to this read position,
	-- not to a row, because the watch query has no ORDER BY and Postgres may
	-- scan the seeded rows in either order. The count in the error shows what
	-- that read evaluated before it failed.
	CREATE FUNCTION watch_request_read(label text) RETURNS text VOLATILE LANGUAGE plpgsql AS $$
	DECLARE
		good_reads int := coalesce(nullif(current_setting('watch.request_good_reads', true), ''), '0')::int;
	BEGIN
		IF label = 'fail-after-' || good_reads::text THEN
			RAISE EXCEPTION 'injected request row read failure after % good request rows', good_reads;
		END IF;
		PERFORM set_config('watch.request_good_reads', (good_reads + 1)::text, true);
		RETURN label;
	END $$;
	CREATE VIEW requests AS SELECT *, watch_request_read(raw_label) AS label FROM watch_requests;

	CREATE FUNCTION watch_runner_read(device_id text) RETURNS text STABLE LANGUAGE plpgsql AS $$
	BEGIN
		IF device_id = 'mark' THEN
			RAISE EXCEPTION 'injected runner row read failure';
		END IF;
		RETURN device_id;
	END $$;
	CREATE VIEW runners AS SELECT *, watch_runner_read(raw_device_id) AS ownsand_device_id FROM watch_runners;
`
