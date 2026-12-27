// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestOrganizationDeletionRecoversInterruptedLinkClaim(t *testing.T) {
	t.Parallel()
	// The core-only instance holds the lease to keep background work from
	// driving the fixture runners during the two deletion RPCs.
	seed := testenv.New(t)
	eventually(t, "core instance holds lease", seed.App.Lease.Held)
	fake := ownsandfake.New()
	org := seed.NewOrg("alice")
	firstLayers := &layers.Layers{}
	first := seed.NewReplica(t, testenv.WithLayers(fake, firstLayers))
	second := seed.NewReplica(t, testenv.WithLayers(fake, &layers.Layers{}))
	w := &workWorld{
		world: &world{fake: fake, l: firstLayers, env: first, org: org},
		osOrg: api.NewID(),
	}
	fake.AddOrg(w.osOrg, ownsandKey('a'))
	if _, err := w.setLink(org.Admin, w.osOrg, ownsandKey('a')); err != nil {
		t.Fatal(err)
	}
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	queued := w.createSession(t, first.User(org.Member), profileID)
	seed.NewAPIKey(org.ID, org.Member)
	client, _, err := firstLayers.Links.Client(t.Context(), org.ID)
	if err != nil {
		t.Fatal(err)
	}
	pool := seed.DB.Pool
	for range 2 {
		runnerID := api.NewID()
		sb, err := client.CreateSandbox(t.Context(), &ownsandv1.CreateSandboxRequest{IdempotencyKey: runnerID})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), `INSERT INTO runners (runner_id, organization_id, runner_profile_id, kind, guest_os, state,
			idempotency_key, create_request, ownsand_sandbox_id, create_time, update_time)
			VALUES ($1, $2, $3, $4, $5, $6, $1, '', $7, now(), now())`,
			runnerID, org.ID, profileID, int16(sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION), int16(sandrunv1.GuestOs_GUEST_OS_LINUX),
			int16(sandrunv1.RunnerState_RUNNER_STATE_BUSY), sb.GetSandboxId()); err != nil {
			t.Fatal(err)
		}
	}

	// Start the scenario budget only now: waiting for the shared database slot
	// and building the fixture must not consume the time bound of the
	// deletion and retry assertions below.
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	var calls atomic.Int32
	entered := make(chan int32, 4)
	allowFirst, allowRetry := make(chan struct{}), make(chan struct{})
	fake.SetDeleteHook(func(ctx context.Context) error {
		n := calls.Add(1)
		var credentialsPresent bool
		err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ownsand_links l JOIN organizations o USING (organization_id)
			WHERE l.organization_id = $1 AND length(l.api_key_ciphertext) > 0
			AND l.removing AND l.removal_token = o.deletion_attempt_id)`, org.ID).Scan(&credentialsPresent)
		if err != nil {
			return err
		}
		if !credentialsPresent {
			return errors.New("OwnSand cleanup reached the provider without the claimed credentials")
		}
		select {
		case entered <- n:
		case <-ctx.Done():
			return ctx.Err()
		}
		var allow <-chan struct{}
		switch n {
		case 1:
			allow = allowFirst
		case 2:
			allow = allowRetry
		default:
			return nil
		}
		select {
		case <-allow:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	waitCall := func(want int32) {
		t.Helper()
		select {
		case got := <-entered:
			if got != want {
				t.Fatalf("OwnSand cleanup call = %d, want %d", got, want)
			}
		case <-ctx.Done():
			t.Fatalf("OwnSand cleanup call %d did not arrive", want)
		}
	}
	remove := func(env *testenv.Env, user string) error {
		_, err := env.User(user).Organization.DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: org.ID}))
		return err
	}
	transfer := func() error {
		_, err := second.User(org.Owner).Organization.TransferOwnership(ctx, connect.NewRequest(&sandrunv1.TransferOwnershipRequest{
			OrganizationId: org.ID, UserId: org.Admin,
		}))
		return err
	}

	old := make(chan error, 1)
	go func() { old <- remove(first, org.Owner) }()
	waitCall(1)
	wantCode(t, "competing linked deletion", remove(second, org.Owner), connect.CodeFailedPrecondition)
	wantCode(t, "ownership transfer during linked deletion", transfer(), connect.CodeFailedPrecondition)
	if got := w.session(t, queued.GetDevSessionId()).GetState(); got != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("queued session during preparation = %s", got)
	}
	var oldID string
	if err := pool.QueryRow(ctx, "SELECT deletion_attempt_id::text FROM organizations WHERE organization_id = $1", org.ID).Scan(&oldID); err != nil {
		t.Fatal(err)
	}
	var killed bool
	// The only advisory lock in this database is the active deletion
	// session's lock. Wait for Postgres to terminate that backend.
	if err := pool.QueryRow(ctx, `SELECT pg_terminate_backend(pid, 5000) FROM pg_locks
		WHERE locktype = 'advisory' AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&killed); err != nil || !killed {
		t.Fatalf("terminate the old cleanup session: %v, %v", killed, err)
	}
	wantCode(t, "admin attempts to resume deletion", remove(second, org.Admin), connect.CodePermissionDenied)
	wantCode(t, "transfer before the interrupted deletion is retried", transfer(), connect.CodeFailedPrecondition)

	// Advance the persisted lease past its deadline without waiting for the
	// production lease duration. The old provider call is still in flight.
	if _, err := pool.Exec(ctx, "UPDATE ownsand_links SET removal_expires_at = clock_timestamp() WHERE organization_id = $1", org.ID); err != nil {
		t.Fatal(err)
	}
	retry := make(chan error, 1)
	go func() { retry <- remove(second, org.Owner) }()
	waitCall(2)
	close(allowFirst)
	if err := <-old; err == nil {
		t.Fatal("the attempt whose database session ended completed deletion")
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("the stale attempt reached another provider call: %d calls", n)
	}
	var newID, linkID string
	if err := pool.QueryRow(ctx, `SELECT o.deletion_attempt_id::text, l.removal_token::text
		FROM organizations o JOIN ownsand_links l USING (organization_id) WHERE o.organization_id = $1`, org.ID).Scan(&newID, &linkID); err != nil {
		t.Fatal(err)
	}
	if newID == oldID || linkID != newID {
		t.Fatalf("retry did not replace the old intent and take over its OwnSand link: %q, %q, %q", oldID, newID, linkID)
	}
	close(allowRetry)
	if err := <-retry; err != nil {
		t.Fatal(err)
	}
	waitCall(3)
	if fake.Active(w.osOrg) != 0 {
		t.Fatal("a sandbox survived the retry")
	}
	var orgExists bool
	var deletes, revocations int
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM organizations WHERE organization_id = $1),
		(SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2 AND actor_user_id = $4),
		(SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $3)`, org.ID,
		int16(sandrunv1.AuditAction_AUDIT_ACTION_ORGANIZATION_DELETED), int16(sandrunv1.AuditAction_AUDIT_ACTION_API_KEY_REVOKED),
		org.Owner).Scan(&orgExists, &deletes, &revocations); err != nil {
		t.Fatal(err)
	}
	if orgExists || deletes != 1 || revocations != 1 {
		t.Fatalf("deletion result: organization exists = %v, deletion audits = %d, revocation audits = %d", orgExists, deletes, revocations)
	}
	t.Log("Two SandRun replicas rejected competing linked requests. After PostgreSQL terminated the old session, the current owner resumed with the stored credentials. The stale attempt made no further provider call or change to the new claim. The retry deleted both sandboxes and recorded one deletion and one key revocation.")
}

// TestOrganizationDeletionCleanupIgnoresSessionDefaultIsolation commits a
// change to a runner row while each cleanup transaction of a deletion waits
// for its row lock: the one that marks the runner DELETING and the one that
// ends it after its sandbox is gone. Both run on the deletion session. Under an
// inherited REPEATABLE READ default they would fail with a serialization error
// (40001), which fails the deletion.
func TestOrganizationDeletionCleanupIgnoresSessionDefaultIsolation(t *testing.T) {
	t.Parallel()
	for _, isolation := range []pgx.TxIsoLevel{pgx.ReadCommitted, pgx.RepeatableRead} {
		t.Run(string(isolation), func(t *testing.T) {
			t.Parallel()
			// The core-only instance holds the lease, so no background work
			// drives the fixture runner or locks its row.
			seed := testenv.New(t)
			eventually(t, "core instance holds lease", seed.App.Lease.Held)
			fake := ownsandfake.New()
			org := seed.NewOrg("alice")
			layer := &layers.Layers{}
			env := seed.NewReplica(t, testenv.WithLayers(fake, layer))
			w := &workWorld{
				world: &world{fake: fake, l: layer, env: env, org: org},
				osOrg: api.NewID(),
			}
			fake.AddOrg(w.osOrg, ownsandKey('a'))
			if _, err := w.setLink(org.Admin, w.osOrg, ownsandKey('a')); err != nil {
				t.Fatal(err)
			}
			profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
			client, _, err := layer.Links.Client(t.Context(), org.ID)
			if err != nil {
				t.Fatal(err)
			}
			pool := seed.DB.Pool
			runnerID := api.NewID()
			sb, err := client.CreateSandbox(t.Context(), &ownsandv1.CreateSandboxRequest{IdempotencyKey: runnerID})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(t.Context(), `INSERT INTO runners (runner_id, organization_id, runner_profile_id, kind, guest_os, state,
				idempotency_key, create_request, ownsand_sandbox_id, create_time, update_time)
				VALUES ($1, $2, $3, $4, $5, $6, $1, '', $7, now(), now())`,
				runnerID, org.ID, profileID, int16(sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION), int16(sandrunv1.GuestOs_GUEST_OS_LINUX),
				int16(sandrunv1.RunnerState_RUNNER_STATE_BUSY), sb.GetSandboxId()); err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			// Only sessions that open after this statement inherit the default.
			// The test database is private to this test.
			if _, err := pool.Exec(ctx, "DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET default_transaction_isolation = ''"+string(isolation)+"''', current_database()); END $$"); err != nil {
				t.Fatal(err)
			}
			// holdRunnerChange leaves an uncommitted change of the runner row
			// in a separate session.
			holdRunnerChange := func() (pgx.Tx, int32) {
				t.Helper()
				conn, closeConn := openLockFixtureConn(t, ctx, env, "writer")
				t.Cleanup(closeConn)
				tx, err := conn.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := tx.Exec(ctx, "UPDATE runners SET update_time = update_time WHERE runner_id = $1", runnerID); err != nil {
					t.Fatal(err)
				}
				return tx, int32(conn.PgConn().PID())
			}

			entered, resume := make(chan struct{}), make(chan struct{})
			var deletes atomic.Int32
			fake.SetDeleteHook(func(ctx context.Context) error {
				if deletes.Add(1) != 1 {
					return nil
				}
				close(entered)
				select {
				case <-resume:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})

			marking, markingPID := holdRunnerChange()
			deleted := make(chan error, 1)
			go func() {
				_, err := env.User(org.Owner).Organization.DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: org.ID}))
				deleted <- err
			}()
			waitForLockWaiter(t, env, lockWait{blockerPID: markingPID, query: "FROM runners WHERE organization_id = $1 AND runner_id = $2 FOR UPDATE"})
			if err := marking.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case <-entered:
			case err := <-deleted:
				t.Fatalf("deletion returned before the sandbox deletion: code %v (%v)", testenv.Code(err), err)
			case <-ctx.Done():
				t.Fatal("deletion did not reach the sandbox deletion")
			}
			finishing, finishingPID := holdRunnerChange()
			close(resume)
			waitForLockWaiter(t, env, lockWait{blockerPID: finishingPID, query: "FROM runners WHERE runner_id = $1 FOR UPDATE"})
			if err := finishing.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-deleted; err != nil {
				t.Fatalf("deletion after concurrent changes to the runner row: code %v (%v), want success", testenv.Code(err), err)
			}
			if n := fake.Active(w.osOrg); n != 0 {
				t.Fatalf("active sandboxes after the deletion = %d, want 0", n)
			}
			var orgExists bool
			if err := pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM organizations WHERE organization_id = $1)", org.ID).Scan(&orgExists); err != nil {
				t.Fatal(err)
			}
			if orgExists {
				t.Fatal("organization still exists after the deletion")
			}
			if logs := env.Logs.String(); strings.Contains(logs, "SQLSTATE 40001") {
				t.Fatalf("a cleanup step failed with a serialization error: %s", logs)
			}
		})
	}
}
