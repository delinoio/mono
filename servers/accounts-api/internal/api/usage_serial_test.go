// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/billing"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

// Keys of the test-only advisory locks that pause an insert.
const (
	pauseReportKey = 7_000_001
	pauseLinkKey   = 7_000_002
)

const usageFixtureTimeout = 15 * time.Second

// useRepeatableReadDefault sets the default for all new sessions in this test's
// database. Reset the pool so sessions opened during setup also use it.
func useRepeatableReadDefault(t *testing.T, env *testenv.Env) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), usageFixtureTimeout)
	defer cancel()
	pool := env.DB.Pool
	database := pgx.Identifier{pool.Config().ConnConfig.Database}.Sanitize()
	if _, err := pool.Exec(ctx, "ALTER DATABASE "+database+" SET default_transaction_isolation TO 'repeatable read'"); err != nil {
		t.Fatalf("set database isolation default: %v", err)
	}
	pool.Reset()

	var isolation string
	if err := pool.QueryRow(ctx, "SHOW default_transaction_isolation").Scan(&isolation); err != nil {
		t.Fatalf("read session isolation default: %v", err)
	}
	if isolation != "repeatable read" {
		t.Fatalf("session isolation default = %q, want repeatable read", isolation)
	}
}

// pauseInsert makes every insert into table wait for the shared advisory
// lock key in a BEFORE INSERT trigger, so a test pauses the transaction of
// the insert (which already holds its own locks) by holding key exclusively.
// With fail set the insert then fails, which rolls its transaction back.
func pauseInsert(t *testing.T, env *testenv.Env, table string, key int, fail bool) {
	t.Helper()
	setupCtx, cancel := context.WithTimeout(t.Context(), usageFixtureTimeout)
	defer cancel()
	for _, sql := range []string{
		`CREATE OR REPLACE FUNCTION test_pause_insert() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				PERFORM pg_advisory_xact_lock_shared(TG_ARGV[0]::bigint);
				IF TG_ARGV[1] = 'fail' THEN
					RAISE EXCEPTION 'test failure after the pause';
				END IF;
				RETURN NEW;
			END $$`,
		fmt.Sprintf(`CREATE TRIGGER test_pause_%s BEFORE INSERT ON %s FOR EACH ROW EXECUTE FUNCTION test_pause_insert('%d', '%s')`,
			table, table, key, map[bool]string{true: "fail", false: "pass"}[fail]),
	} {
		if _, err := env.DB.Pool.Exec(setupCtx, sql); err != nil {
			t.Fatalf("install insert pause for %s: %v", table, err)
		}
	}
}

// holdKey holds the advisory lock key exclusively until the returned
// function commits the holder transaction.
func holdKey(t *testing.T, env *testenv.Env, key int) (release func()) {
	t.Helper()
	lockCtx, cancel := context.WithTimeout(t.Context(), usageFixtureTimeout)
	defer cancel()
	tx := beginDedicatedHolder(t, env)
	if _, err := tx.Exec(lockCtx, `SELECT pg_advisory_xact_lock($1)`, key); err != nil {
		t.Fatalf("take advisory lock %d: %v", key, err)
	}
	return func() {
		releaseCtx, cancel := context.WithTimeout(t.Context(), usageFixtureTimeout)
		defer cancel()
		if err := tx.Commit(releaseCtx); err != nil {
			t.Fatalf("release advisory lock %d: %v", key, err)
		}
	}
}

// waitAdvisoryWaiters waits until exactly n sessions of the test database
// wait for an advisory lock.
func waitAdvisoryWaiters(t *testing.T, env *testenv.Env, n int) {
	t.Helper()
	waitForLockWaiterCount(t, env.DB.Pool, "advisory lock", n, `SELECT count(*) FROM pg_locks
			WHERE locktype = 'advisory' AND NOT granted
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`)
}

// alignToWindowEnd advances the test clock to 30 seconds before the end of a
// window and returns the window start. A report of that window is accepted
// (a window may end 1 minute after the server time), and a link that is
// created now overlaps it.
func alignToWindowEnd(env *testenv.Env) time.Time {
	now := env.Clock.Now()
	end := window(now).Add(billing.WindowLength)
	if end.Sub(now) < 2*time.Minute {
		end = end.Add(billing.WindowLength)
	}
	env.Clock.Advance(end.Add(-30 * time.Second).Sub(now))
	return end.Add(-billing.WindowLength)
}

type usageOutcome struct {
	Result *accountsv1.ReportUsageResponse
	Err    error
}

// fixtureRPCContext returns the context of a staged RPC that the test owns. It
// ends with the test, so a failed fixture cancels the RPC. t.Context ends
// before the cleanups of the test run, and the cleanup also cancels the
// context, so the RPC ends before the cleanup of the test server waits for its
// active requests.
func fixtureRPCContext(t *testing.T) context.Context {
	t.Helper()
	rpcCtx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	return rpcCtx
}

func reportAsync(t *testing.T, env *testenv.Env, reports ...*accountsv1.UsageReport) <-chan usageOutcome {
	t.Helper()
	return reportAsyncWithContext(fixtureRPCContext(t), env, reports...)
}

func reportAsyncWithContext(rpcCtx context.Context, env *testenv.Env, reports ...*accountsv1.UsageReport) <-chan usageOutcome {
	done := make(chan usageOutcome, 1)
	go func() {
		resp, err := env.Service().ReportUsage(rpcCtx, connect.NewRequest(&accountsv1.ReportUsageRequest{Reports: reports}))
		out := usageOutcome{Err: err}
		if err == nil {
			out.Result = resp.Msg
		}
		done <- out
	}()
	return done
}

func linkAsync(t *testing.T, env *testenv.Env, accountID, org, userID string) <-chan error {
	t.Helper()
	return linkAsyncWithContext(fixtureRPCContext(t), env, accountID, org, userID)
}

func linkAsyncWithContext(rpcCtx context.Context, env *testenv.Env, accountID, org, userID string) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := env.Service().LinkOrganization(rpcCtx, connect.NewRequest(&accountsv1.LinkOrganizationRequest{
			Service: ownsand, OrganizationId: org, BillingAccountId: accountID, UserId: userID,
		}))
		done <- err
	}()
	return done
}

func waitUsage(t *testing.T, done <-chan usageOutcome) *accountsv1.ReportUsageResponse {
	t.Helper()
	select {
	case out := <-done:
		if out.Err != nil {
			t.Fatalf("ReportUsage: %v", out.Err)
		}
		return out.Result
	case <-time.After(20 * time.Second):
		t.Fatal("ReportUsage did not finish")
		return nil
	}
}

func waitLink(t *testing.T, done <-chan error, wantErr bool) {
	t.Helper()
	select {
	case err := <-done:
		if (err != nil) != wantErr {
			t.Fatalf("LinkOrganization error = %v, want error: %v", err, wantErr)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("LinkOrganization did not finish")
	}
}

// TestStalledFixtureRequestIsCanceledBeforeServerClose stages a report that
// sleeps in the database after the fixture released its staged lock. The
// sleep stands for a wait that is independent of that lock, which no fixture
// cleanup ends. The subtest ends without waiting for the report, as a failed
// fixture does. The test-owned context of the report must end the request, so
// that the cleanup of the test server, which waits for active requests, does
// not wait for the sleep.
func TestStalledFixtureRequestIsCanceledBeforeServerClose(t *testing.T) {
	t.Parallel()
	const stalledSleep = time.Minute
	var reported <-chan usageOutcome
	started := time.Now()
	if !t.Run("fixture", func(t *testing.T) {
		env := testenv.New(t, testenv.WithMinPoolConns(stagedRequestConns))
		f := newFixture(t, env)
		org := newOrg(t)
		start := alignToWindowEnd(env)
		linkedThenUnlinked(t, env, f.AccountID, org, f.Owner.ID)
		pauseInsert(t, env, "usage_reports", pauseReportKey, false)
		// Keep the staged lock, and add the wait that outlives its release.
		if _, err := env.DB.Pool.Exec(t.Context(), fmt.Sprintf(`CREATE OR REPLACE FUNCTION test_pause_insert() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				PERFORM pg_advisory_xact_lock_shared(TG_ARGV[0]::bigint);
				PERFORM pg_sleep(%d);
				RETURN NEW;
			END $$`, int(stalledSleep.Seconds()))); err != nil {
			t.Fatalf("install the independent database wait: %v", err)
		}
		release := holdKey(t, env, pauseReportKey)

		reported = reportAsync(t, env, report(org, meterEgress, start, 1000, usd))
		waitAdvisoryWaiters(t, env, 1) // the report waits in its insert for the staged lock
		release()
		waitForLockWaiterCount(t, env.DB.Pool, "database sleep", 1, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event = 'PgSleep'`) // the sleep is active after the release
		// The subtest ends here, as a failed fixture does.
	}) {
		return
	}
	if reported == nil {
		t.Skip("the fixture subtest skipped without a test database")
	}
	if elapsed := time.Since(started); elapsed >= stalledSleep/2 {
		t.Fatalf("the fixture and its cleanup took %s, the stalled report was not canceled before the test server closed", elapsed)
	}
	select {
	case out := <-reported:
		if out.Err == nil || connect.CodeOf(out.Err) != connect.CodeCanceled {
			t.Fatalf("stalled ReportUsage = (%v, %v), want a canceled error", out.Result, out.Err)
		}
	case <-time.After(usageFixtureTimeout):
		t.Fatal("the stalled ReportUsage did not finish")
	}
}

func usageLedgerEntries(t *testing.T, env *testenv.Env, accountID string) int {
	t.Helper()
	var n int
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM ledger_entries WHERE billing_account_id = $1 AND kind = 'usage'`,
		accountID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestReportUsageWaitsForConcurrentFirstLink starts a first link of an
// organization that holds the organization lock and has not committed. A
// report of a window that the link overlaps waits for it, sees the committed
// link and charges its billing account once, instead of storing the report
// as unattributed.
func TestReportUsageWaitsForConcurrentFirstLink(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	useRepeatableReadDefault(t, env)
	// The holder uses its own connection, so only the paused link and the
	// waiting report need pooled connections.
	const requiredMaxConns = 2
	if maxConns := env.DB.Pool.Config().MaxConns; maxConns < requiredMaxConns {
		t.Fatalf("fixture pool_max_conns=%d, need at least %d pooled connections", maxConns, requiredMaxConns)
	}

	f := newFixture(t, env)
	subscribe(t, env, f)
	org := newOrg(t)
	start := alignToWindowEnd(env)
	readBalance := func() int64 {
		t.Helper()
		balanceCtx, cancel := context.WithTimeout(t.Context(), usageFixtureTimeout)
		defer cancel()
		resp, err := env.Credit(f.Owner.ID).GetBalance(balanceCtx, connect.NewRequest(&accountsv1.GetBalanceRequest{
			BillingAccountId: f.AccountID,
		}))
		if err != nil {
			t.Fatalf("GetBalance: %v", err)
		}
		return resp.Msg.GetBalanceUsdMicros()
	}
	before := readBalance()

	pauseInsert(t, env, "organization_links", pauseLinkKey, false)
	release := holdKey(t, env, pauseLinkKey)

	// Allow time for both lock observations and for the holder to commit.
	rpcCtx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	linked := linkAsyncWithContext(rpcCtx, env, f.AccountID, org, f.Owner.ID)
	waitAdvisoryWaiters(t, env, 1) // the link waits in its insert, holding the organization lock
	reported := reportAsyncWithContext(rpcCtx, env, report(org, meterEgress, start, 1000, usd))
	waitAdvisoryWaiters(t, env, 2) // the report waits for the organization lock
	release()

	waitLink(t, linked, false)
	res := waitUsage(t, reported).GetResults()[0]
	if res.GetDuplicate() || res.GetUnattributed() || res.GetBillingAccountId() != f.AccountID || res.GetLedgerEntryId() == "" {
		t.Fatalf("result = %v, want charged to the new link", res)
	}
	if got := usageLedgerEntries(t, env, f.AccountID); got != 1 {
		t.Fatalf("%d usage ledger entries, want 1", got)
	}
	if b := readBalance(); b != before-usd {
		t.Fatalf("balance %d, want %d", b, before-usd)
	}
	// A retry returns the stored result and charges nothing again.
	again := reportUsage(t, env.Service(), report(org, meterEgress, start, 1000, usd)).GetResults()[0]
	if !again.GetDuplicate() || again.GetLedgerEntryId() != res.GetLedgerEntryId() {
		t.Fatalf("retry = %v, want the first result as duplicate", again)
	}
	if got := usageLedgerEntries(t, env, f.AccountID); got != 1 {
		t.Fatalf("%d usage ledger entries after the retry, want 1", got)
	}
}

// TestReportUsageWithoutLinkStaysUnattributed covers a report of an
// organization without any link: it is stored as unattributed, and a retry
// returns the stored row.
func TestReportUsageWithoutLinkStaysUnattributed(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := newOrg(t)
	start := alignToWindowEnd(env)
	res := reportUsage(t, env.Service(), report(org, meterEgress, start, 1, usd)).GetResults()[0]
	if res.GetDuplicate() || !res.GetUnattributed() || res.GetLedgerEntryId() != "" {
		t.Fatalf("result = %v, want unattributed", res)
	}
	again := reportUsage(t, env.Service(), report(org, meterEgress, start, 1, usd)).GetResults()[0]
	if !again.GetDuplicate() || !again.GetUnattributed() {
		t.Fatalf("retry = %v, want the unattributed row as duplicate", again)
	}
	if n := usageReportCount(t, env); n != 1 {
		t.Fatalf("%d usage reports, want 1", n)
	}
}

// TestFirstLinkTimeFollowsCommittedUnattributedReport pauses an unattributed
// report of a window that is about to end after it holds the organization
// lock, and starts a first link of the organization, which waits for the
// lock. The clock moves past the end of the window before the report
// commits. The link then takes its time after the report: it must not reach
// back into the window of the stored unattributed report, which a retry
// replays.
func TestFirstLinkTimeFollowsCommittedUnattributedReport(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	subscribe(t, env, f)
	org := newOrg(t)
	start := alignToWindowEnd(env)
	end := start.Add(billing.WindowLength)
	pauseInsert(t, env, "usage_reports", pauseReportKey, false)
	release := holdKey(t, env, pauseReportKey)

	reported := reportAsync(t, env, report(org, meterEgress, start, 1000, usd))
	waitAdvisoryWaiters(t, env, 1) // the report holds the organization lock and waits in its insert
	linked := linkAsync(t, env, f.AccountID, org, f.Owner.ID)
	waitAdvisoryWaiters(t, env, 2) // the link, whose time was read already, waits for the organization lock
	env.Clock.Advance(10 * time.Minute)
	release()

	res := waitUsage(t, reported).GetResults()[0]
	if res.GetDuplicate() || !res.GetUnattributed() {
		t.Fatalf("result = %v, want unattributed", res)
	}
	waitLink(t, linked, false)
	var linkTime time.Time
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT link_time FROM organization_links WHERE service = 'ownsand' AND organization_id = $1`,
		org).Scan(&linkTime); err != nil {
		t.Fatal(err)
	}
	if linkTime.Before(end) {
		t.Fatalf("link_time %s is before the end of the reported window %s", linkTime, end)
	}
	// The retry returns the stored row and does not charge the new link.
	again := reportUsage(t, env.Service(), report(org, meterEgress, start, 1000, usd)).GetResults()[0]
	if !again.GetDuplicate() || !again.GetUnattributed() {
		t.Fatalf("retry = %v, want the unattributed row as duplicate", again)
	}
	if got := usageLedgerEntries(t, env, f.AccountID); got != 0 {
		t.Fatalf("%d usage ledger entries, want none", got)
	}
}

func TestLinkRenameAuditTimeFollowsConcurrentCreation(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	org := newOrg(t)

	// Keep the holder off the application pool so both requests can reach
	// PostgreSQL even when the pool has only two connections.
	setupCtx, cancelSetup := context.WithTimeout(t.Context(), usageFixtureTimeout)
	defer cancelSetup()
	holder, err := pgx.ConnectConfig(setupCtx, env.DB.Pool.Config().ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeLockObserver(holder) })
	tx, err := holder.Begin(setupCtx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rollbackLockHolder(t, tx) })
	if err := billing.LockOrganization(setupCtx, tx, "ownsand", org); err != nil {
		t.Fatal(err)
	}

	rpcCtx, cancelRPC := context.WithTimeout(t.Context(), time.Minute)
	defer cancelRPC()
	callLink := func(name string) error {
		_, err := env.Service().LinkOrganization(rpcCtx, connect.NewRequest(&accountsv1.LinkOrganizationRequest{
			Service: ownsand, OrganizationId: org, BillingAccountId: f.AccountID, UserId: f.Owner.ID, OrganizationName: name,
		}))
		return err
	}
	created := make(chan error, 1)
	go func() { created <- callLink("Original") }()
	waitAdvisoryWaiters(t, env, 1) // creation holds the account lock and waits for the organization lock
	renamed := make(chan error, 1)
	go func() { renamed <- callLink("Renamed") }()
	waitRowLockWaiters(t, env, 1) // rename waits for creation to release the account lock
	env.Clock.Advance(time.Minute)
	releaseCtx, cancelRelease := context.WithTimeout(t.Context(), usageFixtureTimeout)
	defer cancelRelease()
	if err := tx.Commit(releaseCtx); err != nil {
		t.Fatal(err)
	}
	waitLink(t, created, false)
	waitLink(t, renamed, false)

	// Read the state right after the two contended calls and before any retry,
	// so a rename that did nothing cannot be masked by a later repeat call.
	type linkState struct {
		Name     string
		LinkTime time.Time
	}
	readLink := func() linkState {
		t.Helper()
		var st linkState
		if err := env.DB.Pool.QueryRow(rpcCtx, `SELECT organization_name, link_time FROM organization_links
			WHERE service = 'ownsand' AND organization_id = $1 AND unlink_time IS NULL`, org).Scan(&st.Name, &st.LinkTime); err != nil {
			t.Fatal(err)
		}
		return st
	}
	type auditEvent struct {
		Kind string
		Time time.Time
	}
	readEvents := func() []auditEvent {
		t.Helper()
		rows, err := env.DB.Pool.Query(rpcCtx, `SELECT kind, create_time FROM billing_audit_events
			WHERE billing_account_id = $1 AND kind IN ('organization_linked', 'organization_link_renamed')
			ORDER BY create_time, audit_event_id`, f.AccountID)
		if err != nil {
			t.Fatal(err)
		}
		events, err := pgx.CollectRows(rows, pgx.RowToStructByPos[auditEvent])
		if err != nil {
			t.Fatal(err)
		}
		return events
	}

	link := readLink()
	if link.Name != "Renamed" {
		t.Fatalf("organization_name = %q after the contended calls, want Renamed", link.Name)
	}
	events := readEvents()
	if len(events) != 2 || events[0].Kind != "organization_linked" || events[1].Kind != "organization_link_renamed" {
		t.Fatalf("link audit events = %+v, want creation followed by one rename", events)
	}
	if !events[0].Time.Equal(link.LinkTime) {
		t.Errorf("create audit time = %s, want link_time %s", events[0].Time, link.LinkTime)
	}
	if !events[1].Time.After(link.LinkTime) {
		t.Errorf("rename audit time = %s, want strictly after link_time %s", events[1].Time, link.LinkTime)
	}

	// Repeating the same-name request is a no-op: it leaves the link time and
	// the audit rows unchanged.
	if err := callLink("Renamed"); err != nil {
		t.Fatalf("repeat LinkOrganization: %v", err)
	}
	if again := readLink(); again.Name != link.Name || !again.LinkTime.Equal(link.LinkTime) {
		t.Errorf("link after repeat = %+v, want unchanged %+v", again, link)
	}
	if again := readEvents(); !slices.EqualFunc(again, events, func(a, b auditEvent) bool { return a.Kind == b.Kind && a.Time.Equal(b.Time) }) {
		t.Errorf("link audit events after repeat = %+v, want unchanged %+v", again, events)
	}
}

// TestFirstLinkStartsInsideWindowOfEarlyUnattributedReport pauses an
// unattributed report of a window that ends 30 seconds after the server time
// (a window may end up to 1 minute ahead) after it holds the organization
// lock, and starts a first link that waits for the lock. The clock moves
// only 10 seconds, which stays inside the window, before the report commits.
// The lock orders the two transactions but not the clock against the window
// end, so the link takes its time after the report committed and still
// starts before the end of the window. The retry replays the stored
// unattributed result and the later link is not charged.
func TestFirstLinkStartsInsideWindowOfEarlyUnattributedReport(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	subscribe(t, env, f)
	org := newOrg(t)
	start := alignToWindowEnd(env) // the clock is 30 seconds before the window end
	end := start.Add(billing.WindowLength)
	pauseInsert(t, env, "usage_reports", pauseReportKey, false)
	release := holdKey(t, env, pauseReportKey)

	reported := reportAsync(t, env, report(org, meterEgress, start, 1000, usd))
	waitAdvisoryWaiters(t, env, 1) // the report holds the organization lock and waits in its insert
	linked := linkAsync(t, env, f.AccountID, org, f.Owner.ID)
	waitAdvisoryWaiters(t, env, 2) // the link waits for the organization lock
	env.Clock.Advance(10 * time.Second)
	release()

	res := waitUsage(t, reported).GetResults()[0]
	if res.GetDuplicate() || !res.GetUnattributed() {
		t.Fatalf("result = %v, want unattributed", res)
	}
	waitLink(t, linked, false)
	var linkTime time.Time
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT link_time FROM organization_links WHERE service = 'ownsand' AND organization_id = $1`,
		org).Scan(&linkTime); err != nil {
		t.Fatal(err)
	}
	if !linkTime.Before(end) {
		t.Fatalf("link_time %s is not before the end of the reported window %s", linkTime, end)
	}
	if !linkTime.After(start) {
		t.Fatalf("link_time %s is not after the start of the reported window %s", linkTime, start)
	}
	// The retry returns the stored row and does not charge the later link.
	again := reportUsage(t, env.Service(), report(org, meterEgress, start, 1000, usd)).GetResults()[0]
	if !again.GetDuplicate() || !again.GetUnattributed() || again.GetBillingAccountId() != "" || again.GetLedgerEntryId() != "" {
		t.Fatalf("retry = %v, want the unattributed row as duplicate", again)
	}
	if got := usageLedgerEntries(t, env, f.AccountID); got != 0 {
		t.Fatalf("%d usage ledger entries, want none", got)
	}
}

// TestReportUsageIgnoresFirstLinkThatRollsBack starts a first link that
// holds the organization lock and then fails. The report that waited for the
// lock finds no link and is stored as unattributed.
func TestReportUsageIgnoresFirstLinkThatRollsBack(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	useRepeatableReadDefault(t, env)
	f := newFixture(t, env)
	subscribe(t, env, f)
	org := newOrg(t)
	start := alignToWindowEnd(env)
	pauseInsert(t, env, "organization_links", pauseLinkKey, true)
	release := holdKey(t, env, pauseLinkKey)

	linked := linkAsync(t, env, f.AccountID, org, f.Owner.ID)
	waitAdvisoryWaiters(t, env, 1)
	reported := reportAsync(t, env, report(org, meterEgress, start, 1000, usd))
	waitAdvisoryWaiters(t, env, 2)
	release()

	waitLink(t, linked, true)
	res := waitUsage(t, reported).GetResults()[0]
	if res.GetDuplicate() || !res.GetUnattributed() {
		t.Fatalf("result = %v, want unattributed", res)
	}
	var links int
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM organization_links WHERE organization_id = $1`, org).Scan(&links); err != nil || links != 0 {
		t.Fatalf("%d links after the failed link, %v", links, err)
	}
	if got := usageLedgerEntries(t, env, f.AccountID); got != 0 {
		t.Fatalf("%d usage ledger entries, want none", got)
	}
	again := reportUsage(t, env.Service(), report(org, meterEgress, start, 1000, usd)).GetResults()[0]
	if !again.GetDuplicate() || !again.GetUnattributed() {
		t.Fatalf("retry = %v, want the unattributed row as duplicate", again)
	}
}
