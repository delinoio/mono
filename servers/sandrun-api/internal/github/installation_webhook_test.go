// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi/githubfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
	"github.com/delinoio/mono/servers/sandrun-api/internal/webhook"
)

func TestLinkGitHubInstallationAfterAcknowledgedLifecycleEvent(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		action string
		change func(*githubfake.Fake, int64)
	}{
		{"suspend", func(gh *githubfake.Fake, id int64) { gh.SetSuspended(id, true) }},
		{"deleted", (*githubfake.Fake).RemoveInstallation},
	} {
		t.Run(tc.action, func(t *testing.T) {
			gate := newRenameQueryGate("begin isolation level read committed", false)
			// The paused link keeps one application connection while the
			// installation webhook needs another.
			w := newGHWorld(t, worldOpts{manualDispatch: true}, testenv.WithPoolCapacityAtLeast(t, 2), gate.install(t))
			defer gate.release()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()

			const githubID = 501
			w.gh.AddInstallation(githubID, "acme", "Organization", "octo")
			client, req := newGitHubLinkAttempt(t, ctx, w, w.org, githubID, "delayed-link")
			// Arm the gate after the OAuth state transaction, so it pauses the
			// link after both GitHub authorization and runner group selection.
			w.gh.Update(func() { w.gh.RunnerGroupsGate = func() { gate.armed.Store(true) } })
			linked := make(chan error, 1)
			go func() {
				_, err := client.LinkGitHubInstallation(ctx, req)
				linked <- err
			}()
			select {
			case <-gate.entered:
			case err := <-linked:
				t.Fatalf("link returned before the write transaction: %v", err)
			case <-ctx.Done():
				t.Fatal("link did not reach the write transaction")
			}

			tc.change(w.gh, githubID)
			w.send(t, "installation", installationEvent(tc.action, githubID, "acme"))
			gate.release()
			wantCode(t, "link after "+tc.action, <-linked, connect.CodeFailedPrecondition)

			var exists bool
			err := w.env.DB.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM github_installations WHERE github_installation_id = $1)", githubID).Scan(&exists)
			if err != nil || exists {
				t.Fatalf("link exists after %s = %t, query error = %v", tc.action, exists, err)
			}
		})
	}
}

func TestInstallationWebhookWaitsForFirstLink(t *testing.T) {
	t.Parallel()
	// The paused link keeps one application connection while the installation
	// webhook needs another.
	w := newGHWorld(t, worldOpts{manualDispatch: true}, testenv.WithPoolCapacityAtLeast(t, 2))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	observer := newGitHubLockObserver(t, ctx, w)
	pool := w.env.DB.Pool
	if _, err := pool.Exec(ctx, `CREATE FUNCTION pause_link_insert() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			PERFORM pg_advisory_xact_lock(501);
			RETURN NEW;
		END $$;
		CREATE TRIGGER pause_link_insert BEFORE INSERT ON github_installations
			FOR EACH ROW EXECUTE FUNCTION pause_link_insert()`); err != nil {
		t.Fatal(err)
	}
	barrier := beginGitHubTestBarrier(t, ctx, w, "first-link barrier")
	defer rollbackGitHubTestBarrier(t, barrier)
	if _, err := barrier.Exec(ctx, "SELECT pg_advisory_xact_lock(501)"); err != nil {
		t.Fatal(err)
	}

	const githubID = 501
	w.gh.AddInstallation(githubID, "acme", "Organization", "octo")
	client, req := newGitHubLinkAttempt(t, ctx, w, w.org, githubID, "first-link")
	linked := make(chan error, 1)
	go func() {
		_, err := client.LinkGitHubInstallation(ctx, req)
		linked <- err
	}()
	linkPID, _ := waitForInstallationTestBlock(t, ctx, observer, barrier.Conn().PgConn().PID(), "first link at insert")

	w.gh.SetSuspended(githubID, true)
	delivered := make(chan int, 1)
	go func() {
		// The fixture context cancels the HTTP request, so a delivery that
		// never answers cannot outlive the test or block the server close.
		_, status := w.gh.SendContext(ctx, "installation", installationEvent("suspend", githubID, "acme"))
		delivered <- status
	}()
	_, query := waitForInstallationTestBlock(t, ctx, observer, linkPID, "suspension behind the first link")
	if !strings.Contains(query, "pg_advisory_xact_lock") {
		t.Fatalf("suspension waited on %q, want the installation lifecycle lock", query)
	}
	if err := barrier.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-linked; err != nil {
		t.Fatalf("active authorized link failed: %v", err)
	}
	select {
	case status := <-delivered:
		if status != http.StatusNoContent {
			t.Fatalf("suspension delivery = %d, want 204", status)
		}
	case <-ctx.Done():
		t.Fatalf("suspension delivery did not finish before the fixture deadline: %v", ctx.Err())
	}
	var state int16
	err := pool.QueryRow(ctx, "SELECT state FROM github_installations WHERE github_installation_id = $1", githubID).Scan(&state)
	if err != nil || sandrunv1.GitHubInstallationState(state) != sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_SUSPENDED {
		t.Fatalf("linked installation state = %d, error = %v, want suspended", state, err)
	}
}

func TestInstallationWebhookIgnoresStaleSuspension(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualRedelivery: true})
	inst := w.link(t, 501, "acme")

	// Record the old deliveries before the provider renames the organization.
	oldSuspend := w.gh.SendLost("installation", installationEvent("suspend", 501, "acme"))
	oldUnsuspend := w.gh.SendLost("installation", installationEvent("unsuspend", 501, "acme"))
	w.gh.SetAccountLogin(501, "renamed")
	w.send(t, "installation", installationEvent("unsuspend", 501, "renamed"))

	checkActiveLink := func() {
		t.Helper()
		var state int16
		var login string
		err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT state, github_account_login FROM github_installations WHERE github_installation_id = 501").Scan(&state, &login)
		if err != nil || state != int16(sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_ACTIVE) || login != "renamed" {
			t.Fatalf("installation state = %d, login = %q, error = %v, want active under renamed", state, login, err)
		}
	}
	checkActiveLink()

	w.createProfile(t, ghProfile("linux", 0))
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	eventually(t, "a waiting runner", func() bool { return len(w.runnersIn(t, waiting)) == 1 })
	runnerID := w.runnersIn(t, waiting)[0].GetRunnerId()

	if n := w.l.GitHub.RedeliverOnce(t.Context()); n != 2 {
		t.Fatalf("redelivery requests = %d, want 2", n)
	}
	eventually(t, "successful redelivery of both stale events", func() bool {
		var suspend, unsuspend bool
		for _, d := range w.gh.Deliveries() {
			if d.Redelivery && d.StatusCode == http.StatusNoContent {
				suspend = suspend || d.GUID == oldSuspend
				unsuspend = unsuspend || d.GUID == oldUnsuspend
			}
		}
		return suspend && unsuspend
	})
	checkActiveLink()
	if got := w.gh.Calls("redeliver_hook_delivery"); got != 2 {
		t.Fatalf("redelivery calls = %d, want 2", got)
	}
	groups, err := w.env.User(w.org.Admin).GitHub.ListGitHubRunnerGroups(t.Context(), connect.NewRequest(&sandrunv1.ListGitHubRunnerGroupsRequest{
		OrganizationId: w.org.ID, InstallationId: inst.GetInstallationId(),
	}))
	if err != nil || len(groups.Msg.GetRunnerGroups()) != 2 {
		t.Fatalf("runner groups after redelivery = %v, error = %v", groups, err)
	}
	if req := w.requestOfJob(t, 1); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("stale suspension changed queued work: %v", req)
	}
	if got := w.runner(t, runnerID).GetState(); got != waiting {
		t.Fatalf("runner state = %v, want %v", got, waiting)
	}
	w.send(t, "workflow_job", job("queued", 501, 2, sandRunLinux, ""))
	if req := w.requestOfJob(t, 2); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("installation did not admit a matching job: %v", req)
	}
	eventually(t, "JIT registration under the renamed organization after redelivery", func() bool {
		for _, reg := range w.gh.Runners() {
			if reg.Name != "sandrun-"+runnerID && reg.Org == "renamed" {
				return true
			}
		}
		return false
	})
	t.Log("both stale deliveries kept the link active under renamed; runner groups and a new JIT registration succeeded")
}

func TestInstallationWebhookLookupFailureCanRetry(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	w.link(t, 501, "acme")
	before := w.gh.Calls("get_installation")
	w.createProfile(t, ghProfile("linux", 0))
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))

	w.gh.SetAccountLogin(501, "renamed")
	w.gh.SetSuspended(501, true)
	w.gh.Update(func() { w.gh.FailInstallationLookup = http.StatusServiceUnavailable })
	body, err := json.Marshal(installationEvent("suspend", 501, ""))
	if err != nil {
		t.Fatal(err)
	}
	const deliveryID = "suspension-retry"
	headers := w.gh.Headers("installation", deliveryID, body)
	if status := w.gh.SendRaw(headers, body); status != http.StatusInternalServerError {
		t.Fatalf("failed lookup webhook status = %d, want 500", status)
	}
	var recorded bool
	err = w.env.DB.Pool.QueryRow(t.Context(), "SELECT EXISTS (SELECT 1 FROM webhook_deliveries WHERE delivery_id = $1)", deliveryID).Scan(&recorded)
	if err != nil || recorded {
		t.Fatalf("failed delivery recorded = %v, query error = %v", recorded, err)
	}
	const active = sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_ACTIVE
	const suspended = sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_SUSPENDED
	checkLink := func(wantState sandrunv1.GitHubInstallationState, wantLogin string) {
		t.Helper()
		var state int16
		var login string
		err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT state, github_account_login FROM github_installations WHERE github_installation_id = 501").Scan(&state, &login)
		if err != nil || state != int16(wantState) || login != wantLogin {
			t.Fatalf("installation state = %d, login = %q, error = %v, want %v and %q", state, login, err, wantState, wantLogin)
		}
	}
	checkLink(active, "acme")
	if req := w.requestOfJob(t, 1); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("failed lookup changed queued work: %v", req)
	}

	for range 2 {
		if status := w.gh.SendRaw(headers, body); status != http.StatusNoContent {
			t.Fatalf("retry or duplicate status = %d, want 204", status)
		}
	}
	if got := w.webhookCounts(t)[string(webhook.ResultDuplicate)]; got != 1 {
		t.Errorf("duplicates = %d, want 1", got)
	}
	if got := w.gh.Calls("get_installation") - before; got != 2 {
		t.Errorf("installation lookups = %d, want 2", got)
	}
	checkLink(suspended, "renamed")
	if req := w.requestOfJob(t, 1); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED ||
		req.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_INTEGRATION_REMOVED {
		t.Fatalf("successful suspension did not cancel queued work: %v", req)
	}
	w.send(t, "installation", installationEvent("unsuspend", 501, "renamed"))
	checkLink(suspended, "renamed")
	w.send(t, "workflow_job", job("queued", 501, 2, sandRunLinux, ""))
	if req := w.requestOfJob(t, 2); req != nil {
		t.Fatalf("suspended installation admitted work: %v", req)
	}
	w.gh.SetSuspended(501, false)
	w.send(t, "installation", installationEvent("unsuspend", 501, "renamed"))
	checkLink(active, "renamed")
	w.send(t, "workflow_job", job("queued", 501, 3, sandRunLinux, ""))
	if req := w.requestOfJob(t, 3); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("restored installation did not admit work: %v", req)
	}
}

func TestInstallationWebhookConcurrentOrganizationDeletion(t *testing.T) {
	t.Parallel()
	for _, deletionFirst := range []bool{true, false} {
		name := "webhook first"
		if deletionFirst {
			name = "deletion first"
		}
		t.Run(name, func(t *testing.T) {
			// The first staged operation keeps one application connection while the
			// second one needs another.
			w := newGHWorld(t, worldOpts{manualDispatch: true}, testenv.WithPoolCapacityAtLeast(t, 2))
			w.link(t, 501, "acme")
			w.createProfile(t, ghProfile("linux", 0))
			w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
			w.gh.SetSuspended(501, true)
			requestID := w.requestOfJob(t, 1).GetRequestId()

			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			observer := newGitHubLockObserver(t, ctx, w)
			pool := w.env.DB.Pool
			barrier := beginGitHubTestBarrier(t, ctx, w, "organization deletion barrier")
			defer rollbackGitHubTestBarrier(t, barrier)
			barrierPID := barrier.Conn().PgConn().PID()
			deleted := make(chan error, 1)
			deleteOrg := func() {
				_, err := w.env.User(w.org.Owner).Organization.DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: w.org.ID}))
				deleted <- err
			}
			body, err := json.Marshal(installationEvent("suspend", 501, "renamed"))
			if err != nil {
				t.Fatal(err)
			}
			headers := w.gh.Headers("installation", "concurrent-installation", body)
			delivered := make(chan int, 1)
			deliver := func() { delivered <- w.gh.SendRaw(headers, body) }

			wantResult := webhook.ResultProcessed
			if deletionFirst {
				// Pause the final DELETE after it has locked the organization
				// and updated the queued request, before it cascades to the link.
				if _, err := pool.Exec(ctx, `
					CREATE FUNCTION pause_organization_delete() RETURNS trigger LANGUAGE plpgsql AS $$
					BEGIN
						PERFORM pg_advisory_xact_lock(501);
						RETURN OLD;
					END;
					$$;
					CREATE TRIGGER pause_organization_delete BEFORE DELETE ON organizations
						FOR EACH ROW EXECUTE FUNCTION pause_organization_delete()
				`); err != nil {
					t.Fatal(err)
				}
				if _, err := barrier.Exec(ctx, "SELECT pg_advisory_xact_lock(501)"); err != nil {
					t.Fatal(err)
				}
				go deleteOrg()
				deletionPID, _ := waitForInstallationTestBlock(t, ctx, observer, barrierPID, "deletion at the cascade barrier")
				go deliver()
				_, query := waitForInstallationTestBlock(t, ctx, observer, deletionPID, "webhook behind deletion")
				if !strings.Contains(query, "FROM organizations") || !strings.Contains(query, "FOR KEY SHARE") {
					t.Errorf("webhook waited on %q, want the organization key-share lock", query)
				}
				wantResult = webhook.ResultIgnored
			} else {
				if _, err := barrier.Exec(ctx, "SELECT 1 FROM requests WHERE request_id = $1 FOR UPDATE", requestID); err != nil {
					t.Fatal(err)
				}
				go deliver()
				webhookPID, _ := waitForInstallationTestBlock(t, ctx, observer, barrierPID, "webhook at the request lock")
				go deleteOrg()
				_, query := waitForInstallationTestBlock(t, ctx, observer, webhookPID, "deletion behind the webhook")
				if !strings.Contains(query, "FROM organizations") || !strings.Contains(query, "FOR UPDATE") {
					t.Errorf("deletion waited on %q, want the organization update lock", query)
				}
			}
			if err := barrier.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case status := <-delivered:
				if status != http.StatusNoContent {
					t.Errorf("webhook status %d, want 204", status)
				}
			case <-ctx.Done():
				t.Fatal("webhook did not finish after releasing the barrier")
			}
			if err := <-deleted; err != nil {
				t.Fatalf("organization deletion: %v", err)
			}
			if status := w.gh.SendRaw(headers, body); status != http.StatusNoContent {
				t.Fatalf("duplicate status %d, want 204", status)
			}
			counts := w.webhookCounts(t)
			want := int64(1)
			if wantResult == webhook.ResultProcessed {
				want++ // The setup workflow_job was also processed.
			}
			if counts[string(wantResult)] != want || counts[string(webhook.ResultDuplicate)] != 1 {
				t.Errorf("delivery counts %v, want %d %s and one duplicate", counts, want, wantResult)
			}
			var exists bool
			if err := pool.QueryRow(ctx, `SELECT
				EXISTS (SELECT 1 FROM organizations WHERE organization_id = $1)
				OR EXISTS (SELECT 1 FROM github_installations WHERE organization_id = $1)
				OR EXISTS (SELECT 1 FROM requests WHERE organization_id = $1)`, w.org.ID).Scan(&exists); err != nil || exists {
				t.Errorf("organization or dependent rows remain: %v (query error %v)", exists, err)
			}
		})
	}
}

func TestInstallationWebhookRechecksLockedLink(t *testing.T) {
	t.Parallel()
	const (
		active  = sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_ACTIVE
		deleted = sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_DELETED
	)
	for _, name := range []string{"removed", "reassigned", "deleted state"} {
		t.Run(name, func(t *testing.T) {
			w := newGHWorld(t, worldOpts{manualDispatch: true})
			w.link(t, 501, "acme")
			w.createProfile(t, ghProfile("linux", 0))
			w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
			owner := w.org.ID
			if name == "reassigned" {
				owner = w.env.NewOrg("bob").ID
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			observer := newGitHubLockObserver(t, ctx, w)
			pool := w.env.DB.Pool
			tx := beginGitHubTestBarrier(t, ctx, w, "organization barrier")
			defer rollbackGitHubTestBarrier(t, tx)
			if err := api.LockOrganization(ctx, tx, w.org.ID); err != nil {
				t.Fatal(err)
			}
			login, wantLogin := "renamed", "acme"
			if name == "deleted state" {
				// Skip the independent account-login refresh for this check.
				login = wantLogin
			}
			delivered := make(chan int, 1)
			go func() {
				_, status := w.gh.Send("installation", installationEvent("suspend", 501, login))
				delivered <- status
			}()
			waitForInstallationTestBlock(t, ctx, observer, tx.Conn().PgConn().PID(), "webhook at the organization lock")

			wantState := active
			var err error
			switch name {
			case "removed":
				_, err = tx.Exec(ctx, "DELETE FROM github_installations WHERE github_installation_id = 501")
			case "reassigned":
				_, err = tx.Exec(ctx, "UPDATE github_installations SET organization_id = $1 WHERE github_installation_id = 501", owner)
			case "deleted state":
				wantState = deleted
				_, err = tx.Exec(ctx, "UPDATE github_installations SET state = $1 WHERE github_installation_id = 501", int16(deleted))
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case status := <-delivered:
				if status != http.StatusNoContent {
					t.Fatalf("webhook status %d, want 204", status)
				}
			case <-ctx.Done():
				t.Fatal("webhook did not finish after releasing the organization lock")
			}
			if got := w.webhookCounts(t)[string(webhook.ResultIgnored)]; got != 1 {
				t.Errorf("ignored deliveries %d, want 1", got)
			}
			var gotOwner, gotLogin string
			var gotState int16
			err = pool.QueryRow(ctx, `SELECT organization_id::text, github_account_login, state
				FROM github_installations WHERE github_installation_id = 501`).Scan(&gotOwner, &gotLogin, &gotState)
			if name == "removed" {
				if err != pgx.ErrNoRows {
					t.Errorf("removed link lookup returned %v, want no rows", err)
				}
			} else if err != nil || gotOwner != owner || gotLogin != wantLogin || gotState != int16(wantState) {
				t.Errorf("link = (%s, %s, %d), want (%s, %s, %d), query error %v", gotOwner, gotLogin, gotState, owner, wantLogin, wantState, err)
			}
			if req := w.requestOfJob(t, 1); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
				t.Errorf("webhook changed queued work: %v", req)
			}
		})
	}
}

func TestInstallationWebhookRedeliversAfterLockFailure(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	w.gh.SetSuspended(501, true)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	observer := newGitHubLockObserver(t, ctx, w)
	tx := beginGitHubTestBarrier(t, ctx, w, "organization barrier")
	defer rollbackGitHubTestBarrier(t, tx)
	if err := api.LockOrganization(ctx, tx, w.org.ID); err != nil {
		t.Fatal(err)
	}

	delivered := make(chan int, 1)
	go func() {
		_, status := w.gh.Send("installation", installationEvent("suspend", 501, "acme"))
		delivered <- status
	}()
	pid, _ := waitForInstallationTestBlock(t, ctx, observer, tx.Conn().PgConn().PID(), "webhook at the organization lock")
	cancelCtx, cancelQuery := context.WithTimeout(ctx, 5*time.Second)
	var canceled bool
	err := observer.QueryRow(cancelCtx, "SELECT pg_cancel_backend($1)", pid).Scan(&canceled)
	cancelQuery()
	if err != nil || !canceled {
		t.Fatalf("cancel database wait: canceled %v, error %v", canceled, err)
	}
	select {
	case status := <-delivered:
		if status != http.StatusInternalServerError {
			t.Fatalf("webhook status %d, want 500", status)
		}
	case <-ctx.Done():
		t.Fatal("webhook did not finish after canceling the database wait")
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if req := w.requestOfJob(t, 1); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("failed delivery changed queued work: %v", req)
	}
	if n := w.l.GitHub.RedeliverOnce(ctx); n != 1 {
		t.Fatalf("redelivery requests %d, want 1", n)
	}
	eventually(t, "redelivery to cancel queued work", func() bool {
		return w.requestOfJob(t, 1).GetEndReason() == sandrunv1.RequestEndReason_REQUEST_END_REASON_INTEGRATION_REMOVED
	})
}

func TestInstallationLockObserverDeadline(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	setupCtx, cancelSetup := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancelSetup()
	observer := newGitHubLockObserver(t, setupCtx, w)
	barrier, err := w.env.DB.Pool.Begin(setupCtx)
	if err != nil {
		t.Fatal(err)
	}
	defer rollbackGitHubTestBarrier(t, barrier)
	if _, err := barrier.Exec(setupCtx, "SELECT pg_advisory_xact_lock(501)"); err != nil {
		t.Fatal(err)
	}

	started := time.Now()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, _, err = observeGitHubTestBlock(ctx, observer, 0, barrier.Conn().PgConn().PID())
	if elapsed := time.Since(started); !errors.Is(err, context.DeadlineExceeded) || elapsed > 3*time.Second {
		t.Fatalf("lock observation with no waiter returned %v after %s, want the caller's deadline", err, elapsed)
	}
}

func newGitHubLockObserver(t *testing.T, ctx context.Context, w *ghWorld) *pgx.Conn {
	t.Helper()
	return newGitHubLockFixtureConn(t, ctx, w, "lock observer")
}

// Use a separate connection to the same child database so the fixture can
// operate while application waiters hold every pool connection.
func newGitHubLockFixtureConn(t *testing.T, ctx context.Context, w *ghWorld, role string) *pgx.Conn {
	t.Helper()
	connectCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := pgx.ConnectConfig(connectCtx, w.env.DB.Pool.Config().ConnConfig)
	if err != nil {
		t.Fatalf("connect GitHub %s: %v", role, err)
	}
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := conn.Close(closeCtx); err != nil {
			t.Errorf("close GitHub %s: %v", role, err)
		}
		// pgx can close a canceled query's connection asynchronously.
		// Wait for that cleanup before the fixture drops the database.
		select {
		case <-conn.PgConn().CleanupDone():
		case <-closeCtx.Done():
			t.Errorf("wait for GitHub %s to close: %v", role, closeCtx.Err())
		}
	})
	return conn
}

// beginGitHubTestBarrier begins a test-only barrier transaction on a dedicated
// connection to the fixture database. The barrier must not take a connection
// from the application pool: the operations that the test stages behind it can
// need every pool connection, and then a staged operation cannot reach
// PostgreSQL when pool_max_conns is small. The caller rolls the barrier back
// with a deferred rollbackGitHubTestBarrier. The connection closes in the
// cleanup of the test, which runs after that deferred call.
func beginGitHubTestBarrier(t *testing.T, ctx context.Context, w *ghWorld, role string) pgx.Tx {
	t.Helper()
	conn := newGitHubLockFixtureConn(t, ctx, w, role)
	beginCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	barrier, err := conn.Begin(beginCtx)
	if err != nil {
		t.Fatalf("begin GitHub %s: %v", role, err)
	}
	return barrier
}

func rollbackGitHubTestBarrier(t *testing.T, tx pgx.Tx) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		t.Errorf("roll back GitHub test barrier: %v", err)
	}
}

// pg_stat_activity reads query from a snapshot of backend activity that
// PostgreSQL takes the first time a transaction reads it and keeps until the
// transaction ends. It reads wait_event_type from the live process entry, and
// pg_blocking_pids reads the lock manager when it runs. Thus one statement
// can pair the lock wait of a backend with the query text of an earlier
// statement of that backend, for example "begin".
//
// Find the waiter first. Then read its query in a new statement on the
// autocommit observer connection, so that PostgreSQL takes a new snapshot
// after the wait started. The blocker holds its lock until the test releases
// it, so the waiting statement cannot finish between the two reads. The
// second read checks the wait again to confirm this.
const (
	githubTestBlockedSQL = `
		SELECT pid FROM pg_stat_activity
		WHERE datname = current_database() AND ($2::int = 0 OR pid = $2)
			AND $1 = ANY(pg_blocking_pids(pid))
		LIMIT 1
	`
	githubTestBlockedQuerySQL = `
		SELECT query FROM pg_stat_activity
		WHERE pid = $2 AND $1 = ANY(pg_blocking_pids(pid))
	`
)

// waitForInstallationTestBlock returns a backend that waits for a lock that
// blocker holds, and the statement that waits.
func waitForInstallationTestBlock(t *testing.T, ctx context.Context, observer *pgx.Conn, blocker uint32, what string) (uint32, string) {
	t.Helper()
	return waitForGitHubTestWaiter(t, ctx, observer, 0, blocker, what)
}

// waitForGitHubTestWaiter waits until the backend waiter waits for a lock
// that blocker holds, and returns the statement that waits. A zero waiter
// matches any backend. Name the waiter when other sessions of the test world
// can also wait for the blocker.
func waitForGitHubTestWaiter(t *testing.T, ctx context.Context, observer *pgx.Conn, waiter, blocker uint32, what string) (uint32, string) {
	t.Helper()
	pid, query, err := observeGitHubTestBlock(ctx, observer, waiter, blocker)
	if err != nil {
		t.Fatalf("observe %s: %v", what, err)
	}
	return pid, query
}

// observeGitHubTestBlock polls until a backend waits for blocker. observer
// must not be in a transaction, so that each read takes a new snapshot.
func observeGitHubTestBlock(ctx context.Context, observer *pgx.Conn, waiter, blocker uint32) (uint32, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return 0, "", err
		}
		var pid uint32
		var query string
		err := observer.QueryRow(ctx, githubTestBlockedSQL, blocker, waiter).Scan(&pid)
		if err == nil {
			err = observer.QueryRow(ctx, githubTestBlockedQuerySQL, blocker, pid).Scan(&query)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return pid, query, err
		}
		select {
		case <-ctx.Done():
			return 0, "", ctx.Err()
		case <-ticker.C:
		}
	}
}

func queryGitHubTestLock(ctx context.Context, conn db.Querier, statement string, args ...any) (uint32, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	var pid uint32
	var query string
	for {
		if err := ctx.Err(); err != nil {
			return 0, "", err
		}
		err := conn.QueryRow(ctx, statement, args...).Scan(&pid, &query)
		if !errors.Is(err, pgx.ErrNoRows) {
			return pid, query, err
		}
		select {
		case <-ctx.Done():
			return 0, "", ctx.Err()
		case <-ticker.C:
		}
	}
}
