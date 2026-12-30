// SPDX-License-Identifier: FSL-1.1-ALv2

package billing_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/accounts/accountstest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
)

const (
	accountA = "0190f3a4-0000-7000-8000-0000000000a1"
	accountB = "0190f3a4-0000-7000-8000-0000000000b1"
	owner    = "user-owner"
)

// TestStatusPhases checks the phase rules of the cache without a database:
// the 3-day suspension of a block, the 1-hour expiry of a linked
// organization and the reported fields.
func TestStatusPhases(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	unlinked := billing.Status{OrganizationID: org1, Phase: billing.PhaseBlocked, BlockedSince: &t0}
	if got := unlinked.Enforced(t0.Add(72*time.Hour - time.Second)); got != billing.PhaseBlocked {
		t.Fatalf("before 3 days: %v", got)
	}
	if got := unlinked.Enforced(t0.Add(72 * time.Hour)); got != billing.PhaseSuspended {
		t.Fatalf("after 3 days: %v", got)
	}
	// An organization without a link never fails open.
	if unlinked.Stale(t0.Add(48 * time.Hour)) {
		t.Fatal("an unlinked status is stale")
	}
	b := unlinked.Proto(t0)
	if b.GetPhase() != billing.PhaseBlocked || b.GetReason() != ownsandv1.BillingReason_BILLING_REASON_ACCOUNT_REQUIRED || b.GetLinked() ||
		!b.GetBlockedSince().AsTime().Equal(t0) || !b.GetSuspendTime().AsTime().Equal(t0.Add(72*time.Hour)) {
		t.Fatalf("unlinked proto = %v", b)
	}
	if got := unlinked.Proto(t0.Add(73 * time.Hour)).GetReason(); got != ownsandv1.BillingReason_BILLING_REASON_SUSPENDED {
		t.Fatalf("suspended reason = %v", got)
	}

	sync := t0
	linked := billing.Status{OrganizationID: org1, BillingAccountID: accountA, Phase: billing.PhaseBlocked, BlockedSince: &t0, SyncTime: &sync}
	if b := linked.Proto(t0.Add(time.Hour)); b.GetPhase() != billing.PhaseBlocked || b.GetReason() != ownsandv1.BillingReason_BILLING_REASON_BLOCKED || !b.GetLinked() {
		t.Fatalf("linked proto = %v", b)
	}
	// A stale status must never release a block.
	late := t0.Add(time.Hour + time.Second)
	if !linked.Stale(late) || linked.Enforced(late) != billing.PhaseBlocked || linked.Confirmed(late) != billing.PhaseBlocked {
		t.Fatalf("stale: stale=%v enforced=%v confirmed=%v", linked.Stale(late), linked.Enforced(late), linked.Confirmed(late))
	}
	if b := linked.Proto(late); b.GetPhase() != billing.PhaseBlocked || b.GetReason() != ownsandv1.BillingReason_BILLING_REASON_BLOCKED ||
		b.GetBlockedSince() == nil || b.GetSuspendTime() == nil {
		t.Fatalf("stale proto = %v", b)
	}
	allowed := billing.Status{OrganizationID: org1, BillingAccountID: accountA, Phase: billing.PhaseAllowed, SyncTime: &sync}
	if allowed.Enforced(late) != billing.PhaseBlocked || allowed.Confirmed(late) != billing.PhaseAllowed {
		t.Fatal("expired approval must block new work without changing the confirmed phase")
	}
	if b := allowed.Proto(t0); b.GetPhase() != billing.PhaseAllowed || b.GetBlockedSince() != nil || b.GetReason() != ownsandv1.BillingReason_BILLING_REASON_UNSPECIFIED {
		t.Fatalf("allowed proto = %v", b)
	}
}

// statusFixture is a database with organizations, a fake Delino Accounts
// and a status cache on a fake clock.
type statusFixture struct {
	*fixture
	fake     *accountstest.Server
	statuses *billing.Statuses
	registry *testMeter
}

func newStatusFixture(t *testing.T, start time.Time) *statusFixture {
	f := &statusFixture{fixture: newFixture(t, start)}
	f.fake = accountstest.New(t, f.clock.Now)
	f.fake.AddAccount(accountA, "Account A", map[string]accountsv1.BillingAccountRole{owner: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER})
	f.fake.AddAccount(accountB, "Account B", map[string]accountsv1.BillingAccountRole{owner: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_ADMIN})
	f.registry = newTestMeter(t)
	f.statuses = billing.NewStatuses(billing.StatusOptions{DB: f.db, Logger: f.logger, Now: f.clock.Now, Client: f.fake.Client(), Metrics: f.registry})
	return f
}

// addOrg creates an organization and its status row, as CreateOrganization
// does, at the current fake time.
func (f *statusFixture) addOrg(t *testing.T, org string) {
	t.Helper()
	ctx := context.Background()
	now := f.clock.Now()
	err := f.db.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', $2)", org, now); err != nil {
			return err
		}
		return billing.InsertStatus(ctx, tx, org, now)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// link links the organization like LinkBillingAccount does.
func (f *statusFixture) link(t *testing.T, org, account string) billing.Status {
	t.Helper()
	ctx := context.Background()
	resp, err := f.fake.Client().LinkOrganization(ctx, connect.NewRequest(&accountsv1.LinkOrganizationRequest{
		Service: billing.ServiceID, OrganizationId: org, BillingAccountId: account, UserId: owner, OrganizationName: "org",
	}))
	if err != nil {
		t.Fatal(err)
	}
	var st billing.Status
	var change billing.Change
	if err := f.db.InTx(ctx, func(tx pgx.Tx) error {
		var err error
		st, change, err = billing.LinkTx(ctx, tx, org, account, resp.Msg.GetStatus(), f.clock.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.statuses.Committed(ctx, change)
	return st
}

// fixtureReadTimeout bounds one direct fixture read of the database. A read in
// an eventual predicate uses the remaining budget of that wait instead.
const fixtureReadTimeout = 10 * time.Second

// fixtureReadContext returns the bounded context of a direct fixture read.
func fixtureReadContext(t *testing.T) (context.Context, context.CancelFunc) {
	return context.WithTimeout(t.Context(), fixtureReadTimeout)
}

// fixtureReadError adds the cause of an ended context to the error of a read,
// so the failure of a stalled read names the observation that timed out.
func fixtureReadError(ctx context.Context, err error) error {
	if ctx.Err() == nil {
		return err
	}
	return fmt.Errorf("%w (%w)", err, context.Cause(ctx))
}

// load reads the status of the organization under the fixture read budget, so
// a stalled query fails the test instead of blocking it.
func (f *statusFixture) load(t *testing.T, org string) billing.Status {
	t.Helper()
	ctx, cancel := fixtureReadContext(t)
	defer cancel()
	return f.loadContext(ctx, t, org)
}

// loadContext is load with a caller-supplied context, for reads inside an
// eventual predicate that must stay within the remaining observation budget. A
// context that ends before the query returns fails the test with the cause of
// the context.
func (f *statusFixture) loadContext(ctx context.Context, t testing.TB, org string) billing.Status {
	t.Helper()
	st, ok, err := billing.LoadStatus(ctx, f.db.Pool, org, false)
	if err != nil {
		t.Fatalf("load status for %s: %v", org, fixtureReadError(ctx, err))
		return billing.Status{}
	}
	if !ok {
		t.Fatalf("load status for %s: the status row does not exist", org)
		return billing.Status{}
	}
	return st
}

func (f *statusFixture) pollCheckpoint(t *testing.T) (int64, *time.Time) {
	t.Helper()
	var cursor int64
	var pollTime *time.Time
	if err := f.db.Pool.QueryRow(t.Context(), "SELECT after_sequence, poll_time FROM billing_status_cursor WHERE singleton").Scan(&cursor, &pollTime); err != nil {
		t.Fatal(err)
	}
	return cursor, pollTime
}

func (f *statusFixture) assertPollLog(t *testing.T, logsBefore string, wantCursor int64, wantStatuses int) {
	t.Helper()
	logs := strings.TrimPrefix(f.logText(), logsBefore)
	count := 0
	for line := range strings.Lines(logs) {
		var event struct {
			Message       string `json:"msg"`
			AfterSequence *int64 `json:"after_sequence"`
			Statuses      *int   `json:"statuses"`
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("decode poll log %q: %v", line, err)
		}
		if event.Message != "billing_status_polled" {
			continue
		}
		count++
		if event.AfterSequence == nil || *event.AfterSequence != wantCursor || event.Statuses == nil || *event.Statuses != wantStatuses {
			t.Fatalf("billing_status_polled = %s, want after_sequence=%d and statuses=%d", line, wantCursor, wantStatuses)
		}
	}
	if count != 1 {
		t.Fatalf("got %d billing_status_polled events, want 1: %s", count, logs)
	}
}

// TestStatusPollAndLinks follows one organization through the status
// sources: a new organization is blocked, a link to an account in good
// standing allows it, polled changes block and suspend it, and an unlink
// keeps the block start of the non-payment.
func TestStatusPollAndLinks(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	f := newStatusFixture(t, t0)
	ctx := context.Background()
	f.addOrg(t, org1)
	st := f.load(t, org1)
	if st.Linked() || st.Confirmed(t0) != billing.PhaseBlocked || !st.BlockedSince.Equal(t0) {
		t.Fatalf("new organization = %+v", st)
	}

	f.clock.Advance(time.Hour)
	st = f.link(t, org1, accountA)
	if st.BillingAccountID != accountA || st.Phase != billing.PhaseAllowed || st.BlockedSince != nil || st.SyncTime == nil {
		t.Fatalf("after link = %+v", st)
	}
	if !strings.Contains(f.logText(), `"msg":"billing_status_changed"`) || !strings.Contains(f.logText(), `"source":"link"`) {
		t.Fatalf("link not logged: %s", f.logText())
	}

	// The account runs out of credit; the poll applies the change.
	blockStart := f.clock.Now()
	f.fake.SetAccountStatus(accountA, accountsv1.BillingStatus_BILLING_STATUS_BLOCKED, blockStart)
	logsBefore := f.logText()
	if err := f.statuses.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	st = f.load(t, org1)
	if st.Phase != billing.PhaseBlocked || !st.BlockedSince.Equal(blockStart) || st.Sequence != f.fake.Status(org1).GetSequence() {
		t.Fatalf("after poll = %+v", st)
	}
	cursor, _ := f.pollCheckpoint(t)
	if cursor != st.Sequence {
		t.Fatalf("cursor = %d, want %d", cursor, st.Sequence)
	}
	f.assertPollLog(t, logsBefore, cursor, 1)

	// A poll without changes still refreshes the sync time, so the status
	// does not become stale.
	f.clock.Advance(50 * time.Minute)
	emptyPollTime := f.clock.Now()
	logsBefore = f.logText()
	if err := f.statuses.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if gotCursor, gotTime := f.pollCheckpoint(t); gotCursor != cursor || gotTime == nil || !gotTime.Equal(emptyPollTime) {
		t.Fatalf("empty poll checkpoint = (%d, %v), want (%d, %v)", gotCursor, gotTime, cursor, emptyPollTime)
	}
	f.assertPollLog(t, logsBefore, cursor, 0)
	f.clock.Advance(50 * time.Minute)
	if st = f.load(t, org1); st.SyncTime == nil || !st.SyncTime.Equal(emptyPollTime) || st.Stale(f.clock.Now()) {
		t.Fatalf("status after empty poll = %+v, want a fresh status synced at %v", st, emptyPollTime)
	}
	// Without a poll for more than an hour, it is stale.
	f.clock.Advance(11 * time.Minute)
	if st = f.load(t, org1); !st.Stale(f.clock.Now()) {
		t.Fatalf("not stale: %+v", st)
	}

	// A status of another billing account (one that arrives after a change
	// of the link) and an older sequence are ignored.
	for _, r := range []*accountsv1.OrganizationBillingStatus{
		{Service: billing.ServiceID, OrganizationId: org1, BillingAccountId: accountB, Status: accountsv1.BillingStatus_BILLING_STATUS_ALLOWED, Sequence: st.Sequence + 10},
		{Service: billing.ServiceID, OrganizationId: org1, BillingAccountId: accountA, Status: accountsv1.BillingStatus_BILLING_STATUS_ALLOWED, Sequence: st.Sequence - 1},
	} {
		f.statuses.ApplyReportStatuses(ctx, []*accountsv1.OrganizationBillingStatus{r})
		if got := f.load(t, org1); got.Phase != billing.PhaseBlocked {
			t.Fatalf("status %v was applied: %+v", r, got)
		}
	}

	// accounts-api suspends the organization 3 days after the block start.
	f.clock.Set(blockStart.Add(72 * time.Hour))
	f.fake.SetAccountStatus(accountA, accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED, blockStart)
	if err := f.statuses.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if st = f.load(t, org1); st.Phase != billing.PhaseSuspended || !st.BlockedSince.Equal(blockStart) {
		t.Fatalf("suspended = %+v", st)
	}

	// An unlink in non-payment keeps the block start.
	var former string
	if err := f.db.InTx(ctx, func(tx pgx.Tx) error {
		var err error
		st, former, _, err = billing.UnlinkTx(ctx, tx, org1, billing.SourceUnlink, f.clock.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if former != accountA || st.Linked() || !st.BlockedSince.Equal(blockStart) || st.Confirmed(f.clock.Now()) != billing.PhaseSuspended ||
		st.Proto(f.clock.Now()).GetReason() != ownsandv1.BillingReason_BILLING_REASON_SUSPENDED {
		t.Fatalf("unlinked = %+v (former %q)", st, former)
	}
	// A late status of the former link is ignored.
	f.statuses.ApplyReportStatuses(ctx, []*accountsv1.OrganizationBillingStatus{{Service: billing.ServiceID, OrganizationId: org1, BillingAccountId: accountA,
		Status: accountsv1.BillingStatus_BILLING_STATUS_ALLOWED, Sequence: st.Sequence + 100}})
	if got := f.load(t, org1); got.Linked() || got.Phase != billing.PhaseSuspended {
		t.Fatalf("late status applied: %+v", got)
	}
}

func TestStatusPollPagination(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		finalPageSize int
		nextOffset    int64
	}{
		{name: "advancing short final page", finalPageSize: 1, nextOffset: 1},
		{name: "stalled full page", finalPageSize: billing.StatusPageSize},
		{name: "backward short page", finalPageSize: 1, nextOffset: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStatusFixture(t, time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC))
			f.addOrg(t, org1)
			f.link(t, org1, accountA)
			f.addOrg(t, org2)
			f.link(t, org2, accountB)
			if err := f.statuses.Poll(t.Context()); err != nil {
				t.Fatal(err)
			}
			initialCursor, _ := f.pollCheckpoint(t)
			initialPollTime := f.clock.Now()
			f.clock.Advance(time.Minute)

			statuses := make([]*accountsv1.OrganizationBillingStatus, billing.StatusPageSize+tc.finalPageSize)
			for i := range statuses {
				statuses[i] = &accountsv1.OrganizationBillingStatus{
					Service: billing.ServiceID, OrganizationId: org1, BillingAccountId: accountA,
					Status: accountsv1.BillingStatus_BILLING_STATUS_ALLOWED, Sequence: initialCursor + int64(i) + 1,
				}
			}
			fullPage := statuses[:billing.StatusPageSize]
			finalPage := statuses[billing.StatusPageSize:]
			firstPageCursor := fullPage[len(fullPage)-1].GetSequence()
			pages := []*accountsv1.ListBillingStatusChangesResponse{
				{Statuses: fullPage, NextSequence: firstPageCursor},
				{Statuses: finalPage, NextSequence: firstPageCursor + tc.nextOffset},
			}
			requestCursors := []int64{initialCursor, firstPageCursor}
			var calls atomic.Int32
			handler := connect.NewUnaryHandler(accountsv1connect.UsageServiceListBillingStatusChangesProcedure,
				func(_ context.Context, req *connect.Request[accountsv1.ListBillingStatusChangesRequest]) (*connect.Response[accountsv1.ListBillingStatusChangesResponse], error) {
					i := int(calls.Add(1)) - 1
					if i >= len(pages) {
						return nil, fmt.Errorf("unexpected poll request %d with cursor %d", i+1, req.Msg.GetAfterSequence())
					}
					if got, want := req.Msg.GetAfterSequence(), requestCursors[i]; got != want {
						return nil, fmt.Errorf("poll request %d cursor = %d, want %d", i+1, got, want)
					}
					if got, want := req.Msg.GetPageSize(), int32(billing.StatusPageSize); got != want {
						return nil, fmt.Errorf("poll request %d page_size = %d, want %d", i+1, got, want)
					}
					return connect.NewResponse(pages[i]), nil
				})
			server := httptest.NewServer(handler)
			t.Cleanup(server.Close)
			client := accountsv1connect.NewUsageServiceClient(server.Client(), server.URL)
			poller := billing.NewStatuses(billing.StatusOptions{DB: f.db, Logger: f.logger, Now: f.clock.Now, Client: client})

			logsBefore := f.logText()
			err := poller.Poll(t.Context())
			if got := int(calls.Load()); got != len(pages) {
				t.Fatalf("poll requests = %d, want %d", got, len(pages))
			}
			wantCursor, wantTime := firstPageCursor+tc.nextOffset, f.clock.Now()
			if tc.nextOffset <= 0 {
				if connect.CodeOf(err) != connect.CodeDataLoss {
					t.Fatalf("Poll = %v, want data_loss", err)
				}
				wantCursor, wantTime = firstPageCursor, initialPollTime
			} else {
				if err != nil {
					t.Fatal(err)
				}
				f.assertPollLog(t, logsBefore, wantCursor, len(statuses))
			}
			if cursor, pollTime := f.pollCheckpoint(t); cursor != wantCursor || pollTime == nil || !pollTime.Equal(wantTime) {
				t.Fatalf("poll checkpoint = (%d, %v), want (%d, %v)", cursor, pollTime, wantCursor, wantTime)
			}
			if got := f.load(t, org1).Sequence; got != wantCursor {
				t.Fatalf("applied status sequence = %d, want %d", got, wantCursor)
			}
			if got := f.load(t, org2).SyncTime; got == nil || !got.Equal(wantTime) {
				t.Fatalf("untouched organization's sync time = %v, want %v", got, wantTime)
			}
		})
	}
}

// TestStatusPollRejectsCursorBeyondPage checks that a page whose next_sequence
// differs from its highest returned sequence (or from after_sequence on an
// empty page) fails the poll before it applies a status or moves the cursor
// and the poll time, and that a retry with a valid page applies the status.
func TestStatusPollRejectsCursorBeyondPage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		withStatus bool
		nextOffset int64 // added to the contract cursor of the bad page
	}{
		{name: "nonempty page with a cursor beyond its highest sequence", withStatus: true, nextOffset: 5},
		{name: "empty page with a cursor beyond after_sequence", withStatus: false, nextOffset: 5},
		{name: "empty page with a cursor below after_sequence", withStatus: false, nextOffset: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStatusFixture(t, time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC))
			f.addOrg(t, org1)
			f.link(t, org1, accountA)
			if err := f.statuses.Poll(t.Context()); err != nil {
				t.Fatal(err)
			}
			initialCursor, _ := f.pollCheckpoint(t)
			initialPollTime := f.clock.Now()
			f.clock.Advance(time.Minute)
			retryTime := f.clock.Now()

			var statuses []*accountsv1.OrganizationBillingStatus
			if tc.withStatus {
				statuses = []*accountsv1.OrganizationBillingStatus{{
					Service: billing.ServiceID, OrganizationId: org1, BillingAccountId: accountA,
					Status: accountsv1.BillingStatus_BILLING_STATUS_ALLOWED, Sequence: initialCursor + 1,
				}}
			}
			validCursor := initialCursor + int64(len(statuses))
			var bad atomic.Bool
			bad.Store(true)
			handler := connect.NewUnaryHandler(accountsv1connect.UsageServiceListBillingStatusChangesProcedure,
				func(_ context.Context, req *connect.Request[accountsv1.ListBillingStatusChangesRequest]) (*connect.Response[accountsv1.ListBillingStatusChangesResponse], error) {
					if got := req.Msg.GetAfterSequence(); got != initialCursor {
						return nil, fmt.Errorf("poll cursor = %d, want %d", got, initialCursor)
					}
					next := validCursor
					if bad.Load() {
						next += tc.nextOffset
					}
					return connect.NewResponse(&accountsv1.ListBillingStatusChangesResponse{Statuses: statuses, NextSequence: next}), nil
				})
			server := httptest.NewServer(handler)
			t.Cleanup(server.Close)
			poller := billing.NewStatuses(billing.StatusOptions{DB: f.db, Logger: f.logger, Now: f.clock.Now,
				Client: accountsv1connect.NewUsageServiceClient(server.Client(), server.URL)})

			err := poller.Poll(t.Context())
			if connect.CodeOf(err) != connect.CodeDataLoss {
				t.Fatalf("Poll = %v, want data_loss", err)
			}
			if cursor, pollTime := f.pollCheckpoint(t); cursor != initialCursor || pollTime == nil || !pollTime.Equal(initialPollTime) {
				t.Fatalf("poll checkpoint after the bad page = (%d, %v), want (%d, %v)", cursor, pollTime, initialCursor, initialPollTime)
			}
			if got := f.load(t, org1).Sequence; got != initialCursor {
				t.Fatalf("status sequence after the bad page = %d, want %d", got, initialCursor)
			}
			if got := f.load(t, org1).SyncTime; got == nil || !got.Equal(initialPollTime) {
				t.Fatalf("sync time after the bad page = %v, want %v", got, initialPollTime)
			}

			bad.Store(false)
			if err := poller.Poll(t.Context()); err != nil {
				t.Fatal(err)
			}
			if cursor, pollTime := f.pollCheckpoint(t); cursor != validCursor || pollTime == nil || !pollTime.Equal(retryTime) {
				t.Fatalf("poll checkpoint after the retry = (%d, %v), want (%d, %v)", cursor, pollTime, validCursor, retryTime)
			}
			if got := f.load(t, org1).Sequence; got != validCursor {
				t.Fatalf("status sequence after the retry = %d, want %d", got, validCursor)
			}
		})
	}
}

func TestStatusPollKeepsNewerSuccessfulStart(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	f := newStatusFixture(t, start)
	f.addOrg(t, org1)
	f.link(t, org1, accountA)
	if cursor, pollTime := f.pollCheckpoint(t); cursor != 0 || pollTime != nil {
		t.Fatalf("initial checkpoint = (%d, %v), want (0, nil)", cursor, pollTime)
	}

	olderReachedAccounts := make(chan int64, 1)
	releaseOlder := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	handler := connect.NewUnaryHandler(accountsv1connect.UsageServiceListBillingStatusChangesProcedure,
		func(ctx context.Context, req *connect.Request[accountsv1.ListBillingStatusChangesRequest]) (*connect.Response[accountsv1.ListBillingStatusChangesResponse], error) {
			resp, err := f.fake.Client().ListBillingStatusChanges(ctx, req)
			if err != nil {
				return nil, err
			}
			olderReachedAccounts <- resp.Msg.GetNextSequence()
			select {
			case <-releaseOlder:
				return resp, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	older := billing.NewStatuses(billing.StatusOptions{DB: f.db, Logger: f.logger, Now: f.clock.Now,
		Client: accountsv1connect.NewUsageServiceClient(server.Client(), server.URL)})
	done := make(chan error, 1)
	go func() { done <- older.Poll(ctx) }()
	olderCursor := receive(t, olderReachedAccounts, "older poll's page")

	f.clock.Advance(time.Minute)
	newerStart := f.clock.Now()
	f.fake.SetAccountStatus(accountA, accountsv1.BillingStatus_BILLING_STATUS_BLOCKED, newerStart)
	newerCursor := f.fake.Status(org1).GetSequence()
	if olderCursor <= 0 || newerCursor <= olderCursor {
		t.Fatalf("poll sequence range = (%d, %d), want two advancing cursors", olderCursor, newerCursor)
	}
	if err := f.statuses.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if cursor, pollTime := f.pollCheckpoint(t); cursor != newerCursor || pollTime == nil || !pollTime.Equal(newerStart) {
		t.Fatalf("newer poll checkpoint = (%d, %v), want (%d, %v)", cursor, pollTime, newerCursor, newerStart)
	}

	close(releaseOlder)
	if err := receive(t, done, "older poll's completion"); err != nil {
		t.Fatal(err)
	}
	if cursor, pollTime := f.pollCheckpoint(t); cursor != newerCursor || pollTime == nil || !pollTime.Equal(newerStart) {
		t.Fatalf("older poll left checkpoint = (%d, %v), want (%d, %v)", cursor, pollTime, newerCursor, newerStart)
	}
	if got := f.load(t, org1).SyncTime; got == nil || !got.Equal(newerStart) {
		t.Fatalf("older poll left organization sync time = %v, want %v", got, newerStart)
	}
}

// TestLinkKeepsEarlierBlockStart checks that linking an organization in
// non-payment to a billing account in non-payment keeps the earlier block
// start, and that an unlink of an allowed organization starts a new block.
func TestLinkKeepsEarlierBlockStart(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
	f := newStatusFixture(t, t0)
	ctx := context.Background()
	f.addOrg(t, org1)
	f.fake.SetAccountStatus(accountB, accountsv1.BillingStatus_BILLING_STATUS_BLOCKED, t0.Add(-24*time.Hour))
	f.clock.Advance(2 * 24 * time.Hour)
	// accounts-api reports the link time as the block start; the
	// organization was blocked since t0.
	st := f.link(t, org1, accountB)
	if !st.BlockedSince.Equal(t0) || st.Phase != billing.PhaseBlocked {
		t.Fatalf("linked in non-payment = %+v", st)
	}
	f.clock.Set(t0.Add(72 * time.Hour))
	if got := st.Confirmed(f.clock.Now()); got != billing.PhaseSuspended {
		t.Fatalf("3 days after the first block start: %v", got)
	}
	// Advance records the suspension that time caused.
	if err := f.statuses.Advance(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.load(t, org1); got.Phase != billing.PhaseSuspended {
		t.Fatalf("stored phase = %v", got.Phase)
	}
	if !strings.Contains(f.logText(), `"source":"time"`) {
		t.Fatalf("time-based suspension not logged")
	}

	// Recovery and a new unlink: the block starts at the unlink.
	f.fake.SetAccountStatus(accountB, accountsv1.BillingStatus_BILLING_STATUS_ALLOWED, time.Time{})
	if err := f.statuses.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.load(t, org1); got.Phase != billing.PhaseAllowed {
		t.Fatalf("recovered = %+v", got)
	}
	f.clock.Advance(time.Hour)
	unlinkAt := f.clock.Now()
	var st2 billing.Status
	if err := f.db.InTx(ctx, func(tx pgx.Tx) error {
		var err error
		st2, _, _, err = billing.UnlinkTx(ctx, tx, org1, billing.SourceTransfer, unlinkAt)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !st2.BlockedSince.Equal(unlinkAt) || st2.Confirmed(unlinkAt) != billing.PhaseBlocked {
		t.Fatalf("unlinked from ALLOWED = %+v", st2)
	}
}

// removeLink removes the link of the organization like removeBillingLinkTx
// does for TransferOwnership and DeleteOrganization, and commits the change
// through Committed. It returns the former billing account ID.
func (f *statusFixture) removeLink(t *testing.T, org, source string) string {
	t.Helper()
	ctx := context.Background()
	var former string
	var change billing.Change
	if err := f.db.InTx(ctx, func(tx pgx.Tx) error {
		var err error
		_, former, change, err = billing.UnlinkTx(ctx, tx, org, source, f.clock.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.statuses.Committed(ctx, change)
	return former
}

func TestRepeatedUnlinkGrace(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	f := newStatusFixture(t, t0)
	f.addOrg(t, org1)
	check := func(phase ownsandv1.BillingPhase, lastUnlink, start time.Time) {
		t.Helper()
		got := f.load(t, org1)
		if got.Phase != phase || !equalTime(got.LastUnlinkTime, lastUnlink) {
			t.Fatalf("got phase %v and last removal %v, want %v at %v", got.Phase, got.LastUnlinkTime, phase, lastUnlink)
		}
		if got.Linked() || !equalTime(got.BlockedSince, start) || !got.SuspendTime().Equal(start.Add(72*time.Hour)) {
			t.Fatalf("unlinked status = %+v, want block from %v", got, start)
		}
	}
	relink := func() {
		t.Helper()
		got := f.link(t, org1, accountA)
		if got.Phase != billing.PhaseAllowed || got.BlockedSince != nil {
			t.Fatalf("paying relink = %+v", got)
		}
	}

	relink()
	if got := f.load(t, org1).LastUnlinkTime; got != nil {
		t.Fatalf("initial link created unlink history: %v", got)
	}
	f.removeLink(t, org1, billing.SourceUnlink)
	check(billing.PhaseBlocked, t0, t0)
	// Both paying relink and a status update must retain unlink history.
	relink()
	f.fake.SetAccountStatus(accountA, remoteAllowed, time.Time{})
	f.poll(t)
	repeatAt := t0.Add(30*24*time.Hour - time.Microsecond)
	f.clock.Set(repeatAt)
	f.removeLink(t, org1, billing.SourceTransfer)
	check(billing.PhaseSuspended, repeatAt, repeatAt.Add(-72*time.Hour))

	f.clock.Advance(time.Hour)
	if former := f.removeLink(t, org1, billing.SourceUnlink); former != "" {
		t.Fatalf("retry removed account %q", former)
	}
	check(billing.PhaseSuspended, repeatAt, repeatAt.Add(-72*time.Hour))

	boundary := repeatAt.Add(30 * 24 * time.Hour)
	f.clock.Set(boundary)
	relink()
	f.removeLink(t, org1, billing.SourceUnlink)
	check(billing.PhaseBlocked, boundary, boundary)

	relink()
	f.fake.SetAccountStatus(accountA, remoteBlocked, boundary)
	f.poll(t)
	afterBlock := boundary.Add(4 * 24 * time.Hour)
	f.clock.Set(afterBlock)
	f.removeLink(t, org1, billing.SourceUnlink)
	check(billing.PhaseSuspended, afterBlock, boundary)
}

// TestLinkRemovalIsLogged checks that every removal of a link writes one
// billing_status_changed record and runs the change hooks once, also when
// the phase stays BLOCKED or SUSPENDED, and that an organization without a
// link logs nothing and runs no hook.
func TestLinkRemovalIsLogged(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		source  string
		status  accountsv1.BillingStatus
		phase   string
		allowed bool
	}{
		{name: "blocked transfer", source: billing.SourceTransfer, status: accountsv1.BillingStatus_BILLING_STATUS_BLOCKED, phase: "blocked"},
		{name: "blocked delete", source: billing.SourceDelete, status: accountsv1.BillingStatus_BILLING_STATUS_BLOCKED, phase: "blocked"},
		{name: "suspended transfer", source: billing.SourceTransfer, status: accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED, phase: "suspended"},
		{name: "suspended delete", source: billing.SourceDelete, status: accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED, phase: "suspended"},
		{name: "allowed transfer", source: billing.SourceTransfer, status: accountsv1.BillingStatus_BILLING_STATUS_ALLOWED, phase: "allowed", allowed: true},
		{name: "allowed delete", source: billing.SourceDelete, status: accountsv1.BillingStatus_BILLING_STATUS_ALLOWED, phase: "allowed", allowed: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t0 := time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC)
			f := newStatusFixture(t, t0)
			f.addOrg(t, org1)
			// A linked organization keeps the earlier block start of its
			// non-payment, so it is SUSPENDED when the link comes 3 days after
			// the creation of the organization.
			f.clock.Advance(time.Hour)
			if tc.status == accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED {
				f.clock.Advance(3 * 24 * time.Hour)
			}
			if tc.status != accountsv1.BillingStatus_BILLING_STATUS_ALLOWED {
				f.fake.SetAccountStatus(accountA, tc.status, f.clock.Now())
			}
			f.link(t, org1, accountA)
			if got := f.load(t, org1).Confirmed(f.clock.Now()); billing.PhaseName(got) != tc.phase {
				t.Fatalf("linked phase = %v, want %s", got, tc.phase)
			}

			// Count the records and hooks of the removal only.
			var hooks int
			f.statuses.OnChange(func() { hooks++ })
			logsBefore := f.logText()
			f.clock.Advance(time.Minute)
			if former := f.removeLink(t, org1, tc.source); former != accountA {
				t.Fatalf("former billing account = %q", former)
			}
			logs := strings.TrimPrefix(f.logText(), logsBefore)
			if got := strings.Count(logs, `"msg":"billing_status_changed"`); got != 1 {
				t.Fatalf("%d billing_status_changed records, want 1: %s", got, logs)
			}
			for _, want := range []string{
				`"source":"` + tc.source + `"`, `"organization_id":"` + org1 + `"`, `"billing_account_id":"` + accountA + `"`,
				`"from_phase":"` + tc.phase + `"`, `"linked":false`,
			} {
				if !strings.Contains(logs, want) {
					t.Fatalf("record lacks %s: %s", want, logs)
				}
			}
			// An ALLOWED organization becomes BLOCKED; the others keep their phase.
			wantTo := tc.phase
			if tc.allowed {
				wantTo = "blocked"
			}
			if !strings.Contains(logs, `"to_phase":"`+wantTo+`"`) {
				t.Fatalf("record lacks to_phase %s: %s", wantTo, logs)
			}
			if hooks != 1 {
				t.Fatalf("change hooks ran %d times, want 1", hooks)
			}

			// A second removal finds no link: no record and no hook.
			f.clock.Advance(time.Minute)
			logsBefore = f.logText()
			if former := f.removeLink(t, org1, tc.source); former != "" {
				t.Fatalf("former billing account after removal = %q", former)
			}
			if got := f.logText(); got != logsBefore || hooks != 1 {
				t.Fatalf("removal without a link logged %q, hooks = %d", strings.TrimPrefix(got, logsBefore), hooks)
			}
		})
	}
}

// TestPendingUnlinkRetries checks that a pending unlink is retried with
// back-off until Delino Accounts accepts it.
func TestPendingUnlinkRetries(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 4, 9, 0, 0, 0, time.UTC)
	f := newStatusFixture(t, t0)
	ctx := context.Background()
	f.addOrg(t, org1)
	f.link(t, org1, accountA)
	if err := f.db.InTx(ctx, func(tx pgx.Tx) error {
		_, former, _, err := billing.UnlinkTx(ctx, tx, org1, billing.SourceTransfer, t0)
		if err != nil {
			return err
		}
		return billing.AddPendingUnlinkTx(ctx, tx, org1, former, t0)
	}); err != nil {
		t.Fatal(err)
	}
	pending := func() (attempts int, next time.Time, ok bool) {
		err := f.db.Pool.QueryRow(ctx, "SELECT attempts, next_attempt_time FROM billing_pending_unlinks WHERE organization_id = $1", org1).Scan(&attempts, &next)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, time.Time{}, false
		}
		if err != nil {
			t.Fatal(err)
		}
		return attempts, next, true
	}
	f.fake.Fail(accountstest.MethodUnlinkOrganization, connect.NewError(connect.CodeUnavailable, errors.New("down")))
	if err := f.statuses.RetryPendingUnlinks(ctx); err != nil {
		t.Fatal(err)
	}
	if a, next, ok := pending(); !ok || a != 1 || !next.Equal(t0.Add(time.Second)) {
		t.Fatalf("after one failure: %d %v %v", a, next, ok)
	}
	f.clock.Advance(time.Second)
	_ = f.statuses.RetryPendingUnlinks(ctx)
	if a, next, ok := pending(); !ok || a != 2 || !next.Equal(t0.Add(3*time.Second)) {
		t.Fatalf("after two failures: %d %v %v", a, next, ok)
	}
	// Not due yet: no call.
	calls := f.fake.Calls(accountstest.MethodUnlinkOrganization)
	_ = f.statuses.RetryPendingUnlinks(ctx)
	if f.fake.Calls(accountstest.MethodUnlinkOrganization) != calls {
		t.Fatal("a pending unlink was retried before its next attempt time")
	}
	if _, _, linked := f.fake.Link(org1); !linked {
		t.Fatal("the link is gone before an unlink succeeded")
	}
	f.fake.Fail(accountstest.MethodUnlinkOrganization, nil)
	f.clock.Advance(2 * time.Second)
	if err := f.statuses.RetryPendingUnlinks(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := pending(); ok {
		t.Fatal("the pending unlink stayed after a success")
	}
	if _, _, linked := f.fake.Link(org1); linked {
		t.Fatal("Delino Accounts still has the link")
	}
	if !strings.Contains(f.logText(), `"msg":"billing_unlink_confirmed"`) {
		t.Fatal("billing_unlink_confirmed not logged")
	}
}

// TestRunRetriesPendingUnlinksEveryTick checks that the status worker of the
// lease holder retries a due pending unlink at every tick, not only at a
// poll, and that an instance without the lease never retries. The delayed
// case holds the first unlink response, so the failure is recorded well after
// the call started.
func TestRunRetriesPendingUnlinksEveryTick(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		delayed bool
	}{
		{name: "immediate response"},
		{name: "delayed response", delayed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			testRunRetriesPendingUnlinksEveryTick(t, tc.delayed)
		})
	}
}

func testRunRetriesPendingUnlinksEveryTick(t *testing.T, delayed bool) {
	t.Helper()
	t0 := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	f := newStatusFixture(t, t0)
	ctx := context.Background()
	f.addOrg(t, org1)
	f.link(t, org1, accountA)
	// The poll interval and the first back-off are far longer than the test,
	// so only the tick can cause a retry.
	timing := billing.StatusTiming{Poll: time.Hour, Tick: 20 * time.Millisecond, UnlinkBackoffMin: time.Hour, UnlinkBackoffMax: 2 * time.Hour}
	var mu sync.Mutex
	isHeld := false
	ownership := func() (uint64, bool) { mu.Lock(); defer mu.Unlock(); return 0, isHeld }
	setHeld := func(v bool) { mu.Lock(); isHeld = v; mu.Unlock() }
	f.runStatuses(t, timing, f.fake.Client(), ownership, nil)

	if err := f.db.InTx(ctx, func(tx pgx.Tx) error {
		_, former, _, err := billing.UnlinkTx(ctx, tx, org1, billing.SourceTransfer, t0)
		if err != nil {
			return err
		}
		return billing.AddPendingUnlinkTx(ctx, tx, org1, former, t0)
	}); err != nil {
		t.Fatal(err)
	}
	f.fake.Fail(accountstest.MethodUnlinkOrganization, connect.NewError(connect.CodeUnavailable, errors.New("down")))
	calls := func() int { return f.fake.Calls(accountstest.MethodUnlinkOrganization) }
	// pendingRow reads the committed retry state of the pending unlink.
	pendingRow := func() (attempts int, next time.Time) {
		t.Helper()
		if err := f.db.Pool.QueryRow(ctx, "SELECT attempts, next_attempt_time FROM billing_pending_unlinks WHERE organization_id = $1", org1).Scan(&attempts, &next); err != nil {
			t.Fatal(err)
		}
		return attempts, next
	}

	// Without the lease, a due row stays untouched.
	time.Sleep(300 * time.Millisecond)
	if n := calls(); n != 0 {
		t.Fatalf("an instance without the lease retried a pending unlink %d times", n)
	}

	// With the lease, the next tick retries it although the poll interval has
	// not elapsed since the poll of the first step.
	var gate *accountstest.Gate
	if delayed {
		gate = f.fake.Hold(accountstest.MethodUnlinkOrganization)
		t.Cleanup(gate.Release)
	}
	setHeld(true)
	eventually(t, "the first retry", func() bool { return calls() == 1 })
	if gate != nil {
		// The call counts on entry and the back-off starts when it fails, so
		// the response arrives after a delay on the fixture clock's wall time.
		receive(t, gate.Entered, "the held unlink call")
		time.Sleep(100 * time.Millisecond)
		gate.Release()
	}
	eventually(t, "the poll of the first held step", func() bool {
		return f.fake.Calls(accountstest.MethodListBillingStatusChanges) == 1
	})

	// The call counts on entry, but the failure is committed only after the
	// call returns. Wait for the committed first back-off before anything
	// else, and read its deadline from the row: the clock must not advance
	// while the failed attempt could still schedule the retry.
	wantDeadline := t0.Add(timing.UnlinkBackoffMin)
	eventually(t, "the committed first back-off", func() bool {
		attempts, next := pendingRow()
		return attempts == 1 && next.Equal(wantDeadline)
	})
	_, deadline := pendingRow()

	// The failed attempt moved the row an hour ahead; later ticks skip it, and
	// no further poll runs within the poll interval.
	time.Sleep(300 * time.Millisecond)
	if n := calls(); n != 1 {
		t.Fatalf("a pending unlink that was not due was retried: %d calls", n)
	}
	if n := f.fake.Calls(accountstest.MethodListBillingStatusChanges); n != 1 {
		t.Fatalf("polls = %d, want 1: the poll interval has not elapsed", n)
	}

	// Once the back-off has elapsed, the next tick sends the unlink.
	f.fake.Fail(accountstest.MethodUnlinkOrganization, nil)
	f.clock.Set(deadline.Add(time.Second))
	eventually(t, "the confirmed unlink", func() bool {
		var n int
		if err := f.db.Pool.QueryRow(ctx, "SELECT count(*) FROM billing_pending_unlinks WHERE organization_id = $1", org1).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 0
	})
	if _, _, linked := f.fake.Link(org1); linked {
		t.Fatal("Delino Accounts still has the link")
	}
}

// blockingPolls wraps a UsageService client. Each ListBillingStatusChanges
// call reports itself on called and answers only after the test sends on
// release, so the test decides how long a poll takes.
type blockingPolls struct {
	accountsv1connect.UsageServiceClient
	called  chan struct{}
	release chan struct{}
	closed  <-chan struct{}
}

func (p *blockingPolls) ListBillingStatusChanges(ctx context.Context, req *connect.Request[accountsv1.ListBillingStatusChangesRequest]) (*connect.Response[accountsv1.ListBillingStatusChangesResponse], error) {
	select {
	case p.called <- struct{}{}:
	case <-p.closed:
	}
	select {
	case <-p.release:
	case <-p.closed:
	case <-ctx.Done():
	}
	return p.UsageServiceClient.ListBillingStatusChanges(ctx, req)
}

// receive returns the next value of ch, or fails the test after
// statusWorkerTimeout.
func receive[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	timer := time.NewTimer(statusWorkerTimeout)
	defer timer.Stop()
	select {
	case v := <-ch:
		return v
	case <-timer.C:
		t.Fatalf("timed out waiting for %s", what)
	}
	var zero T
	return zero
}

// runStatuses starts the status worker and registers its shutdown with t.
func (f *statusFixture) runStatuses(t *testing.T, timing billing.StatusTiming, client accountsv1connect.UsageServiceClient, ownership func() (uint64, bool), gate *accountstest.Gate) (*billing.Statuses, *statusWorker) {
	t.Helper()
	statuses := billing.NewStatuses(billing.StatusOptions{DB: f.db, Logger: f.logger, Now: f.clock.Now, Client: client, Timing: &timing, Ownership: ownership})
	return statuses, startStatusRun(t, statuses, gate)
}

// startStatusRunWithTimer is startStatusRun for a Run whose poll timer is the
// given fake. It gives the fake the Done channel of the run context.
func startStatusRunWithTimer(t *testing.T, statuses *billing.Statuses, timer *fakeReportTimer) *statusWorker {
	t.Helper()
	return startStatusWorker(t, "status Run", nil, func(ctx context.Context) error {
		timer.done = ctx.Done()
		statuses.Run(ctx)
		return nil
	})
}

func startStatusRun(t *testing.T, statuses *billing.Statuses, gate *accountstest.Gate) *statusWorker {
	t.Helper()
	return startStatusWorker(t, "status Run", gate, func(ctx context.Context) error {
		statuses.Run(ctx)
		return nil
	})
}

// TestRunPollCadence controls the clock, the timer and the duration of
// each poll. Both fast and slow polls leave the next poll due one Poll
// interval after their start, including when the deadline falls between ticks.
func TestRunPollCadence(t *testing.T) {
	t.Parallel()
	const (
		poll = 200 * time.Millisecond
		tick = 50 * time.Millisecond
	)
	for _, tc := range []struct {
		name     string
		pollTime time.Duration
	}{
		{"fast poll", 3 * time.Millisecond},
		{"slow poll", 113 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := time.Date(2026, 11, 6, 9, 0, 0, 3*int(time.Millisecond), time.UTC)
			f := newStatusFixture(t, base)
			closed := make(chan struct{})
			client := &blockingPolls{UsageServiceClient: f.fake.Client(), called: make(chan struct{}), release: make(chan struct{}, 1), closed: closed}
			timer := &fakeReportTimer{fire: make(chan time.Time, 1), resets: make(chan time.Duration, 1)}
			cadence := &clock{}
			cadence.Set(base)
			timing := billing.DefaultStatusTiming()
			timing.Poll, timing.Tick = poll, tick
			statuses := billing.NewStatuses(billing.StatusOptions{DB: f.db, Logger: f.logger, Client: client, Timing: &timing})
			billing.SetRunSeamsForTest(statuses, cadence.Now, func(time.Duration) billing.TestStatusPollTimer {
				return timer
			})
			startStatusRunWithTimer(t, statuses, timer)
			t.Cleanup(func() { close(closed) })

			for i := range 6 {
				receive(t, client.called, "the ListBillingStatusChanges call")
				start := cadence.Now()
				if want := base.Add(time.Duration(i) * poll); !start.Equal(want) {
					t.Fatalf("poll %d started at %v, want %v", i, start, want)
				}
				cadence.Advance(tc.pollTime)
				client.release <- struct{}{}
				deadline := start.Add(poll)
				for cadence.Now().Before(deadline) {
					want := min(tick, deadline.Sub(cadence.Now()))
					if got := receive(t, timer.resets, "the poll timer reset"); got != want {
						t.Fatalf("poll %d timer delay = %v, want %v", i, got, want)
					}
					cadence.Advance(want)
					timer.Fire(t)
				}
			}
		})
	}
}

func TestRunSlowMaintenanceDoesNotDelayPoll(t *testing.T) {
	t.Parallel()
	f := newStatusFixture(t, time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC))
	f.addOrg(t, org1)
	f.clock.Advance(billing.SuspendAfter)
	timing := billing.DefaultStatusTiming()
	timing.Tick = 20 * time.Millisecond
	timing.Poll = 3 * timing.Tick
	statuses := billing.NewStatuses(billing.StatusOptions{DB: f.db, Logger: f.logger, Now: f.clock.Now, Client: f.fake.Client(), Timing: &timing})

	// Advance commits the suspension and runs this hook before returning.
	entered, release := make(chan struct{}), make(chan struct{})
	statuses.OnChange(func() {
		close(entered)
		<-release
	})
	gate := f.fake.Hold(accountstest.MethodListBillingStatusChanges)
	startStatusRun(t, statuses, gate)
	t.Cleanup(func() { close(release) })

	receive(t, entered, "the blocked maintenance step")
	receive(t, gate.Entered, "the first poll while maintenance is blocked")
	// Make the maintenance step span several ticks before the first poll
	// can finish. The second poll must start while the hook is still blocked.
	<-time.After(3 * timing.Tick)
	gate.Release()
	eventually(t, "the second poll while maintenance is blocked", func() bool {
		return f.fake.Calls(accountstest.MethodListBillingStatusChanges) >= 2
	})
}

// TestRunPollTriggers checks the first poll in a lease period, an early
// poll from KickPoll and the absence of polls without the lease.
func TestRunPollTriggers(t *testing.T) {
	t.Parallel()
	f := newStatusFixture(t, time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC))
	var mu sync.Mutex
	isHeld := false
	ownership := func() (uint64, bool) { mu.Lock(); defer mu.Unlock(); return 0, isHeld }
	setHeld := func(v bool) { mu.Lock(); isHeld = v; mu.Unlock() }
	polls := func() int { return f.fake.Calls(accountstest.MethodListBillingStatusChanges) }

	// The poll interval is far longer than the test: only the first step and
	// a kick poll.
	statuses, _ := f.runStatuses(t, billing.StatusTiming{Poll: time.Hour, Tick: 20 * time.Millisecond, UnlinkBackoffMin: time.Hour, UnlinkBackoffMax: 2 * time.Hour}, f.fake.Client(), ownership, nil)
	time.Sleep(200 * time.Millisecond)
	if n := polls(); n != 0 {
		t.Fatalf("an instance without the lease polled %d times", n)
	}
	setHeld(true)
	eventually(t, "the poll of the first held step", func() bool { return polls() == 1 })
	time.Sleep(200 * time.Millisecond)
	if n := polls(); n != 1 {
		t.Fatalf("polls = %d, want 1 within the poll interval", n)
	}
	statuses.KickPoll()
	eventually(t, "the poll after a kick", func() bool { return polls() == 2 })
	time.Sleep(200 * time.Millisecond)
	if n := polls(); n != 2 {
		t.Fatalf("polls = %d, want 2 after the kick", n)
	}
}

func TestRunPollOnLeaseReacquisition(t *testing.T) {
	t.Parallel()
	for _, observeLoss := range []bool{true, false} {
		name := "loss between steps"
		if observeLoss {
			name = "loss observed on a step"
		}
		t.Run(name, func(t *testing.T) {
			f := newStatusFixture(t, time.Now())
			timing := billing.DefaultStatusTiming()
			timing.Poll = time.Hour
			timing.Tick = 10 * time.Millisecond

			type ownership struct {
				epoch uint64
				held  bool
			}
			first := ownership{epoch: 1, held: true}
			var mu sync.Mutex
			state, samples := first, 0
			statuses := billing.NewStatuses(billing.StatusOptions{
				DB: f.db, Logger: f.logger, Client: f.fake.Client(), Timing: &timing,
				WhileHeld: func(func(*lease.Period)) bool { return false },
				Ownership: func() (uint64, bool) {
					mu.Lock()
					defer mu.Unlock()
					samples++
					return state.epoch, state.held
				},
			})
			startStatusRun(t, statuses, nil)

			polls := func() int { return f.fake.Calls(accountstest.MethodListBillingStatusChanges) }
			eventually(t, "the first poll", func() bool { return polls() == 1 })

			// Both maintenance and an asynchronous poll sample ownership.
			// Observe several samples without requiring a particular order.
			step := func(next ownership, wantPolls int) {
				t.Helper()
				mu.Lock()
				state, samples = next, 0
				mu.Unlock()
				eventually(t, "poll count after the ownership change", func() bool { return polls() == wantPolls })
				eventually(t, "several ownership samples after the change", func() bool {
					mu.Lock()
					defer mu.Unlock()
					return samples >= 5
				})
				if got := polls(); got != wantPolls {
					t.Fatalf("with ownership %+v: got %d polls, want %d", next, got, wantPolls)
				}
			}
			step(first, 1) // Renewing the same epoch keeps the current cadence.
			if observeLoss {
				step(ownership{epoch: 2}, 1)
			}
			step(ownership{epoch: 3, held: true}, 2)
		})
	}
}

// TestRunFailedPollRetriesAtNextInterval controls the clock, the timer and the
// duration of each failing poll. A failed poll keeps the cadence: the retry
// starts one Poll interval after the start of the failed attempt, not after its
// end and not at every tick, whatever part of the interval the failure used.
func TestRunFailedPollRetriesAtNextInterval(t *testing.T) {
	t.Parallel()
	const (
		poll     = 300 * time.Millisecond
		tick     = 20 * time.Millisecond
		failTime = 19 * time.Millisecond
	)
	base := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	f := newStatusFixture(t, base)
	f.fake.Fail(accountstest.MethodListBillingStatusChanges, connect.NewError(connect.CodeUnavailable, errors.New("down")))
	closed := make(chan struct{})
	client := &blockingPolls{UsageServiceClient: f.fake.Client(), called: make(chan struct{}), release: make(chan struct{}, 1), closed: closed}
	timer := &fakeReportTimer{fire: make(chan time.Time, 1), resets: make(chan time.Duration, 1)}
	cadence := &clock{}
	cadence.Set(base)
	timing := billing.DefaultStatusTiming()
	timing.Poll, timing.Tick = poll, tick
	statuses := billing.NewStatuses(billing.StatusOptions{DB: f.db, Logger: f.logger, Client: client, Timing: &timing})
	billing.SetRunSeamsForTest(statuses, cadence.Now, func(time.Duration) billing.TestStatusPollTimer {
		return timer
	})
	startStatusRunWithTimer(t, statuses, timer)
	t.Cleanup(func() { close(closed) })

	// nextReset returns the next timer delay and fails at once when the worker
	// starts a poll instead, so an early retry is a deterministic failure.
	nextReset := func(what string) time.Duration {
		t.Helper()
		select {
		case d := <-timer.resets:
			return d
		case <-client.called:
			t.Fatalf("%s: a poll started at %v before the retry was due", what, cadence.Now().Sub(base))
		case <-time.After(guardTimeout):
			t.Fatalf("timed out waiting for %s", what)
		}
		return 0
	}

	for i := range 3 {
		receive(t, client.called, "the ListBillingStatusChanges call")
		start := cadence.Now()
		if want := base.Add(time.Duration(i) * poll); !start.Equal(want) {
			t.Fatalf("poll %d started at %v, want %v", i, start.Sub(base), want.Sub(base))
		}
		// The failure consumes part of the interval and must not move the
		// next start.
		cadence.Advance(failTime)
		client.release <- struct{}{}
		deadline := start.Add(poll)
		for cadence.Now().Before(deadline) {
			want := min(tick, deadline.Sub(cadence.Now()))
			if got := nextReset(fmt.Sprintf("the timer reset of poll %d", i)); got != want {
				t.Fatalf("poll %d timer delay at %v = %v, want %v", i, cadence.Now().Sub(start), got, want)
			}
			if want == time.Millisecond && cadence.Now().Sub(start) != poll-time.Millisecond {
				t.Fatalf("poll %d: the 1 ms reset happened at %v, want %v", i, cadence.Now().Sub(start), poll-time.Millisecond)
			}
			cadence.Advance(want)
			timer.Fire(t)
		}
		if got := cadence.Now().Sub(start); got != poll {
			t.Fatalf("poll %d: the retry became due at %v, want %v", i, got, poll)
		}
		if n := f.fake.Calls(accountstest.MethodListBillingStatusChanges); n != i+1 {
			t.Fatalf("polls before retry %d = %d, want %d", i+1, n, i+1)
		}
	}
}

// TestStatusMetrics checks the organizations-per-phase gauge.
func TestStatusMetrics(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC)
	f := newStatusFixture(t, t0)
	ctx := context.Background()
	f.addOrg(t, org1)
	f.addOrg(t, org2)
	f.link(t, org2, accountA)
	if err := f.statuses.RefreshMetrics(ctx); err != nil {
		t.Fatal(err)
	}
	expect := func(phase string, want float64) {
		t.Helper()
		got, ok := f.registry.gauge(t, "ownsand_billing_organizations", attribute.String("phase", phase))
		if !ok {
			t.Fatalf("no %s sample", phase)
		}
		if got != want {
			t.Fatalf("%s = %v, want %v", phase, got, want)
		}
	}
	expect("allowed", 1)
	expect("blocked", 1)
	expect("suspended", 0)
	// The unlinked organization counts as suspended 3 days after its
	// creation, before Advance stores the phase.
	f.clock.Advance(72 * time.Hour)
	if err := f.statuses.RefreshMetrics(ctx); err != nil {
		t.Fatal(err)
	}
	expect("blocked", 0)
	expect("suspended", 1)
	if _, ok := f.registry.gauge(t, "ownsand_billing_pending_unlinks"); !ok {
		t.Fatal("ownsand_billing_pending_unlinks is not recorded")
	}
}

// addPendingUnlink gives the organization a pending unlink that is due at
// the current fake time, as TransferOwnership does.
func (f *statusFixture) addPendingUnlink(t *testing.T, org string) {
	t.Helper()
	ctx := context.Background()
	now := f.clock.Now()
	if err := f.db.InTx(ctx, func(tx pgx.Tx) error {
		_, former, _, err := billing.UnlinkTx(ctx, tx, org, billing.SourceTransfer, now)
		if err != nil {
			return err
		}
		return billing.AddPendingUnlinkTx(ctx, tx, org, former, now)
	}); err != nil {
		t.Fatal(err)
	}
}

// pendingUnlink returns the retry state of the pending unlink of the
// organization. It runs under the fixture read budget, so a stalled query
// fails the test instead of blocking it.
func (f *statusFixture) pendingUnlink(t *testing.T, org string) (attempts int, next time.Time, ok bool) {
	t.Helper()
	ctx, cancel := fixtureReadContext(t)
	defer cancel()
	return f.pendingUnlinkContext(ctx, t, org)
}

// pendingUnlinkContext is pendingUnlink with a caller-supplied context, for
// reads inside an eventual predicate that must stay within the remaining
// observation budget. A missing row is the ordinary ok=false result; any
// other error, including an ended context, fails the test.
func (f *statusFixture) pendingUnlinkContext(ctx context.Context, t testing.TB, org string) (attempts int, next time.Time, ok bool) {
	t.Helper()
	err := f.db.Pool.QueryRow(ctx, "SELECT attempts, next_attempt_time FROM billing_pending_unlinks WHERE organization_id = $1", org).Scan(&attempts, &next)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, time.Time{}, false
	}
	if err != nil {
		t.Fatalf("read pending unlink for %s: %v", org, fixtureReadError(ctx, err))
		return 0, time.Time{}, false
	}
	return attempts, next, true
}

// lockOrganization starts a transaction that holds the organization row lock
// until the returned function ends it. Statements that the test runs through
// the returned transaction happen under the lock.
func (f *statusFixture) lockOrganization(t *testing.T, org string) (tx pgx.Tx, finish func()) {
	t.Helper()
	// A dedicated connection keeps the pool free for the workers that wait.
	tx = beginFixtureLock(t, f.db.Pool)
	if err := execFixtureLockWithin(tx, fixtureLockTimeout, "acquire the organization lock", "SELECT 1 FROM organizations WHERE organization_id = $1 FOR NO KEY UPDATE", org); err != nil {
		// Best effort under its own deadline, so that a stalled holder cannot
		// delay the bounded cleanup of beginFixtureLock.
		_ = rollbackFixtureLockTx(tx, fixtureLockCleanupTimeout)
		t.Fatal(err)
	}
	var once sync.Once
	finish = func() {
		once.Do(func() {
			if err := commitFixtureLockWithin(tx, fixtureLockTimeout, "release the organization lock"); err != nil {
				t.Error(err)
			}
		})
	}
	t.Cleanup(func() {
		once.Do(func() { _ = rollbackFixtureLockTx(tx, fixtureLockCleanupTimeout) })
	})
	return tx, finish
}

// waitForLockWaiter blocks until a database session waits for a lock.
func (f *statusFixture) waitForLockWaiter(t *testing.T) {
	t.Helper()
	waitForFixtureLockWaiter(t, f.db.Pool, "a database session to wait for a lock",
		"SELECT count(*) > 0 FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database()")
}

const statusWorkerTimeout = 10 * time.Second

type statusWorker struct {
	operation string
	gate      *accountstest.Gate
	cancel    context.CancelFunc
	results   <-chan error
	exited    <-chan struct{}
}

func startStatusWorker(t *testing.T, operation string, gate *accountstest.Gate, run func(context.Context) error) *statusWorker {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	results := make(chan error, 1)
	exited := make(chan struct{})
	worker := &statusWorker{operation: operation, gate: gate, cancel: cancel, results: results, exited: exited}
	// Register after the fixtures so the worker stops before they close.
	t.Cleanup(func() {
		if err := worker.stop(statusWorkerTimeout); err != nil {
			t.Error(err)
		}
	})
	go func() {
		// Gate entry can consume the result. Cleanup always joins on exited.
		defer close(exited)
		defer close(results)
		results <- run(ctx)
	}()
	return worker
}

func (w *statusWorker) stop(timeout time.Duration) error {
	if w.gate != nil {
		w.gate.Release()
	}
	w.cancel()
	return w.join(timeout)
}

func (w *statusWorker) join(timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-w.exited:
		return nil
	case <-timer.C:
		return fmt.Errorf("timed out waiting for %s to exit", w.operation)
	}
}

func (w *statusWorker) waitForResult(t *testing.T) error {
	t.Helper()
	if err := w.join(statusWorkerTimeout); err != nil {
		t.Fatal(err)
	}
	err, ok := <-w.results
	if !ok {
		t.Fatalf("%s exited without a result", w.operation)
	}
	return err
}

// TestPendingUnlinkLockWait checks a retry that selected a due pending unlink
// and then waited for the organization lock: it decides after the lock, with
// the row as the lock holder left it and a clock reading that it takes after
// the wait.
func TestPendingUnlinkLockWait(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 4, 9, 0, 0, 0, time.UTC)
	ctx := context.Background()

	t.Run("moved into the future", func(t *testing.T) {
		f := newStatusFixture(t, t0)
		f.addOrg(t, org1)
		f.link(t, org1, accountA)
		f.addPendingUnlink(t, org1)
		tx, finish := f.lockOrganization(t, org1)
		worker := startStatusWorker(t, "RetryPendingUnlinks", nil, f.statuses.RetryPendingUnlinks)
		f.waitForLockWaiter(t)
		moved := t0.Add(time.Minute)
		if _, err := tx.Exec(ctx, "UPDATE billing_pending_unlinks SET attempts = 1, next_attempt_time = $2 WHERE organization_id = $1", org1, moved); err != nil {
			t.Fatal(err)
		}
		finish()
		if err := worker.waitForResult(t); err != nil {
			t.Fatal(err)
		}
		if got := f.fake.Calls(accountstest.MethodUnlinkOrganization); got != 0 {
			t.Fatalf("UnlinkOrganization calls = %d, want 0", got)
		}
		if a, next, ok := f.pendingUnlink(t, org1); !ok || a != 1 || !next.Equal(moved) {
			t.Fatalf("pending unlink after the wait: %d %v %v", a, next, ok)
		}
		if _, _, linked := f.fake.Link(org1); !linked {
			t.Fatal("the link is gone before an unlink succeeded")
		}
	})

	t.Run("removed", func(t *testing.T) {
		f := newStatusFixture(t, t0)
		f.addOrg(t, org1)
		f.link(t, org1, accountA)
		f.addPendingUnlink(t, org1)
		tx, finish := f.lockOrganization(t, org1)
		worker := startStatusWorker(t, "RetryPendingUnlinks", nil, f.statuses.RetryPendingUnlinks)
		f.waitForLockWaiter(t)
		if _, err := tx.Exec(ctx, "DELETE FROM billing_pending_unlinks WHERE organization_id = $1", org1); err != nil {
			t.Fatal(err)
		}
		finish()
		if err := worker.waitForResult(t); err != nil {
			t.Fatal(err)
		}
		if got := f.fake.Calls(accountstest.MethodUnlinkOrganization); got != 0 {
			t.Fatalf("UnlinkOrganization calls = %d, want 0", got)
		}
		if _, _, ok := f.pendingUnlink(t, org1); ok {
			t.Fatal("the removed pending unlink came back")
		}
	})

	t.Run("due while waiting", func(t *testing.T) {
		f := newStatusFixture(t, t0)
		f.addOrg(t, org1)
		f.link(t, org1, accountA)
		f.addPendingUnlink(t, org1)
		due := t0.Add(10 * time.Second)
		if _, err := f.db.Pool.Exec(ctx, "UPDATE billing_pending_unlinks SET attempts = 1, next_attempt_time = $2 WHERE organization_id = $1", org1, due); err != nil {
			t.Fatal(err)
		}
		_, finish := f.lockOrganization(t, org1)
		// The worker starts before the deadline and reads the clock again
		// after the lock, when the deadline has passed.
		worker := startStatusWorker(t, "UnlinkPending", nil, func(ctx context.Context) error {
			return f.statuses.UnlinkPending(ctx, org1)
		})
		f.waitForLockWaiter(t)
		if got := f.fake.Calls(accountstest.MethodUnlinkOrganization); got != 0 {
			t.Fatalf("UnlinkOrganization calls before the lock = %d, want 0", got)
		}
		f.clock.Set(due)
		finish()
		if err := worker.waitForResult(t); err != nil {
			t.Fatal(err)
		}
		if got := f.fake.Calls(accountstest.MethodUnlinkOrganization); got != 1 {
			t.Fatalf("UnlinkOrganization calls = %d, want 1", got)
		}
		if _, _, ok := f.pendingUnlink(t, org1); ok {
			t.Fatal("the pending unlink stayed after a success")
		}
		if _, _, linked := f.fake.Link(org1); linked {
			t.Fatal("Delino Accounts still has the link")
		}
	})

	testConcurrentPendingUnlinks(t, t0, func(t *testing.T) *statusFixture {
		f := newStatusFixture(t, t0)
		f.addOrg(t, org1)
		f.link(t, org1, accountA)
		f.addPendingUnlink(t, org1)
		return f
	})
}

func TestPendingUnlinkDeletedOrganizationLockWait(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 4, 9, 0, 0, 0, time.UTC)
	ctx := context.Background()
	newDeletedFixture := func(t *testing.T) *statusFixture {
		t.Helper()
		f := newStatusFixture(t, t0)
		f.addOrg(t, org1)
		f.link(t, org1, accountA)
		f.addPendingUnlink(t, org1)
		if _, err := f.db.Pool.Exec(ctx, "DELETE FROM organizations WHERE organization_id = $1", org1); err != nil {
			t.Fatal(err)
		}
		return f
	}
	testConcurrentPendingUnlinks(t, t0, newDeletedFixture)

	t.Run("due and guard expires while waiting", func(t *testing.T) {
		f := newDeletedFixture(t)
		due := t0.Add(10 * time.Second)
		if _, err := f.db.Pool.Exec(ctx, "UPDATE billing_pending_unlinks SET next_attempt_time = $2, unlink_not_before = $2 WHERE organization_id = $1", org1, due); err != nil {
			t.Fatal(err)
		}
		holder := beginFixtureLock(t, f.db.Pool)
		execFixtureLock(t, holder, "acquire the pending unlink lock", "SELECT 1 FROM billing_pending_unlinks WHERE organization_id = $1 FOR UPDATE", org1)
		worker := startStatusWorker(t, "UnlinkPending", nil, func(ctx context.Context) error {
			return f.statuses.UnlinkPending(ctx, org1)
		})
		f.waitForLockWaiter(t)
		if got := f.fake.Calls(accountstest.MethodUnlinkOrganization); got != 0 {
			t.Fatalf("UnlinkOrganization calls before releasing the lock = %d, want 0", got)
		}
		f.clock.Set(due)
		commitFixtureLock(t, holder, "release the pending unlink lock")
		if err := worker.waitForResult(t); err != nil {
			t.Fatal(err)
		}
		if got := f.fake.Calls(accountstest.MethodUnlinkOrganization); got != 1 {
			t.Fatalf("UnlinkOrganization calls = %d, want 1", got)
		}
		if _, _, ok := f.pendingUnlink(t, org1); ok {
			t.Fatal("the pending unlink stayed after a success")
		}
	})
}

func testConcurrentPendingUnlinks(t *testing.T, t0 time.Time, newFixture func(*testing.T) *statusFixture) {
	t.Helper()
	ctx := context.Background()
	// The immediate attempt after a commit holds the lock during its call. A
	// worker that selected the same row waits for it.
	immediate := func(t *testing.T, f *statusFixture) (*accountstest.Gate, <-chan error, <-chan error) {
		t.Helper()
		gate := f.fake.Hold(accountstest.MethodUnlinkOrganization)
		attempt := startStatusWorker(t, "UnlinkPending", gate, func(ctx context.Context) error {
			return f.statuses.UnlinkPending(ctx, org1)
		})
		gate.WaitForEntry(t, attempt.results)
		retry := startStatusWorker(t, "RetryPendingUnlinks", gate, f.statuses.RetryPendingUnlinks)
		f.waitForLockWaiter(t)
		return gate, attempt.results, retry.results
	}

	t.Run("immediate attempt failed", func(t *testing.T) {
		f := newFixture(t)
		f.fake.Fail(accountstest.MethodUnlinkOrganization, connect.NewError(connect.CodeUnavailable, errors.New("down")))
		gate, attemptDone, workerDone := immediate(t, f)
		gate.Release()
		if err := gate.WaitForResult(t, attemptDone); err != nil {
			t.Fatal(err)
		}
		if err := gate.WaitForResult(t, workerDone); err != nil {
			t.Fatal(err)
		}
		if got := f.fake.Calls(accountstest.MethodUnlinkOrganization); got != 1 {
			t.Fatalf("UnlinkOrganization calls = %d, want 1", got)
		}
		next := t0.Add(time.Second)
		if a, got, ok := f.pendingUnlink(t, org1); !ok || a != 1 || !got.Equal(next) {
			t.Fatalf("pending unlink after the failed attempt: %d %v %v", a, got, ok)
		}
		// Once the new deadline passes, the next retry sends the call.
		f.fake.Fail(accountstest.MethodUnlinkOrganization, nil)
		f.clock.Set(next)
		if err := f.statuses.RetryPendingUnlinks(ctx); err != nil {
			t.Fatal(err)
		}
		if got := f.fake.Calls(accountstest.MethodUnlinkOrganization); got != 2 {
			t.Fatalf("UnlinkOrganization calls after the deadline = %d, want 2", got)
		}
		if _, _, ok := f.pendingUnlink(t, org1); ok {
			t.Fatal("the pending unlink stayed after a success")
		}
	})

	t.Run("immediate attempt succeeded", func(t *testing.T) {
		f := newFixture(t)
		gate, attemptDone, workerDone := immediate(t, f)
		gate.Release()
		if err := gate.WaitForResult(t, attemptDone); err != nil {
			t.Fatal(err)
		}
		if err := gate.WaitForResult(t, workerDone); err != nil {
			t.Fatal(err)
		}
		if got := f.fake.Calls(accountstest.MethodUnlinkOrganization); got != 1 {
			t.Fatalf("UnlinkOrganization calls = %d, want 1", got)
		}
		if _, _, ok := f.pendingUnlink(t, org1); ok {
			t.Fatal("the pending unlink stayed after a success")
		}
	})
}

// TestLoadWithoutStatusRow separates the two causes of a missing status row.
// An organization that still exists is treated as unlinked and blocked, and
// the missing row is logged. A deleted organization, whose deletion removed
// the row, returns ErrOrganizationNotFound: a gated RPC that authorized
// before the deletion committed reports not_found, not a billing block.
func TestLoadWithoutStatusRow(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	f := newStatusFixture(t, t0)
	ctx := context.Background()
	f.addOrg(t, org1)
	f.addOrg(t, org2)
	if _, err := f.db.Pool.Exec(ctx, "DELETE FROM organization_billing WHERE organization_id = $1", org1); err != nil {
		t.Fatal(err)
	}
	st, phase, err := f.statuses.Enforced(ctx, f.db.Pool, org1)
	if err != nil || st.Linked() || phase != billing.PhaseBlocked {
		t.Fatalf("existing organization without a status row: status=%+v phase=%v err=%v, want unlinked and blocked", st, phase, err)
	}
	if !strings.Contains(f.logText(), `"msg":"billing_status_missing"`) {
		t.Fatalf("missing status row of an existing organization not logged: %s", f.logText())
	}

	if _, err := f.db.Pool.Exec(ctx, "DELETE FROM organizations WHERE organization_id = $1", org2); err != nil {
		t.Fatal(err)
	}
	logsBefore := f.logText()
	if _, err := f.statuses.Load(ctx, f.db.Pool, org2); !errors.Is(err, billing.ErrOrganizationNotFound) {
		t.Fatalf("Load of a deleted organization: %v, want ErrOrganizationNotFound", err)
	}
	if _, _, err := f.statuses.Enforced(ctx, f.db.Pool, org2); !errors.Is(err, billing.ErrOrganizationNotFound) {
		t.Fatalf("Enforced of a deleted organization: %v, want ErrOrganizationNotFound", err)
	}
	if logs := strings.TrimPrefix(f.logText(), logsBefore); strings.Contains(logs, "billing_status_missing") {
		t.Fatalf("deleted organization logged as a missing status row: %s", logs)
	}
}
