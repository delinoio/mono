// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/accounts/accountstest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

const linkDispatchLookupPrefix = "SELECT EXISTS (SELECT 1 FROM billing_pending_unlinks"

// linkDispatchTrace controls the schedule around the actual Postgres queries.
type linkDispatchTrace struct {
	insert, lookupEnd  func()
	lookupStart        func(context.Context)
	afterAttemptCommit func(context.Context)
	attemptConn        atomic.Pointer[pgx.Conn]
}

type linkDispatchLookupKey struct{}
type linkDispatchCommitKey struct{}

func (q *linkDispatchTrace) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	switch {
	case strings.HasPrefix(data.SQL, "INSERT INTO billing_pending_unlinks") && strings.Contains(data.SQL, "link_attempt_id"):
		if q.insert != nil {
			q.insert()
		}
		if q.afterAttemptCommit != nil {
			q.attemptConn.Store(conn)
		}
	case data.SQL == "commit" && q.attemptConn.CompareAndSwap(conn, nil):
		return context.WithValue(ctx, linkDispatchCommitKey{}, true)
	case data.SQL == "rollback":
		q.attemptConn.CompareAndSwap(conn, nil)
	case strings.HasPrefix(data.SQL, linkDispatchLookupPrefix) && strings.Contains(data.SQL, "link_call_deadline IS NOT NULL"):
		q.lookupStart(ctx)
		return context.WithValue(ctx, linkDispatchLookupKey{}, true)
	}
	return ctx
}

func (q *linkDispatchTrace) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if data.Err != nil {
		return
	}
	if ctx.Value(linkDispatchCommitKey{}) != nil && data.CommandTag.String() == "COMMIT" {
		q.afterAttemptCommit(ctx)
	}
	if q.lookupEnd != nil && ctx.Value(linkDispatchLookupKey{}) != nil {
		q.lookupEnd()
	}
}

type linkDispatchClient struct {
	accountsv1connect.UsageServiceClient
	recorder     *linkDispatchRecorder
	observations chan linkDispatchObservation
}

var errLinkDispatchMissingDeadline = errors.New("Accounts LinkOrganization dispatch context has no deadline")

type linkDispatchObservation struct {
	hasDeadline bool
	budget      time.Duration
}

type linkDispatchRecord struct {
	calls       int
	firstBudget time.Duration
}

type linkDispatchRecorder struct {
	mu          sync.Mutex
	observation linkDispatchRecord
}

func (r *linkDispatchRecorder) record(budget time.Duration) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	first := r.observation.calls == 0
	if first {
		r.observation.firstBudget = budget
	}
	r.observation.calls++
	return first
}

func (r *linkDispatchRecorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.observation = linkDispatchRecord{}
}

func (r *linkDispatchRecorder) snapshot() linkDispatchRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.observation
}

func (c linkDispatchClient) LinkOrganization(ctx context.Context, req *connect.Request[accountsv1.LinkOrganizationRequest]) (*connect.Response[accountsv1.LinkOrganizationResponse], error) {
	deadline, ok := ctx.Deadline()
	var budget time.Duration
	if ok {
		budget = time.Until(deadline)
	}
	if c.recorder.record(budget) {
		// The fixture reads the first observation after the RPC returns.
		select {
		case c.observations <- linkDispatchObservation{hasDeadline: ok, budget: budget}:
		default:
		}
	}
	if !ok {
		return nil, errLinkDispatchMissingDeadline
	}
	return c.UsageServiceClient.LinkOrganization(ctx, req)
}

func TestLinkDispatchClientRejectsMissingDeadline(t *testing.T) {
	t.Parallel()
	fake := accountstest.New(t, nil)
	observations := make(chan linkDispatchObservation, 1)
	var recorder linkDispatchRecorder
	client := linkDispatchClient{UsageServiceClient: fake.Client(), recorder: &recorder, observations: observations}

	_, err := client.LinkOrganization(context.Background(), connect.NewRequest(&accountsv1.LinkOrganizationRequest{}))
	if !errors.Is(err, errLinkDispatchMissingDeadline) {
		t.Errorf("LinkOrganization error = %v, want %v", err, errLinkDispatchMissingDeadline)
	}
	select {
	case observation := <-observations:
		if observation.hasDeadline {
			t.Error("LinkOrganization observation reports a deadline, want no deadline")
		}
	default:
		t.Error("no LinkOrganization dispatch observation")
	}
	if calls := fake.Calls(accountstest.MethodLinkOrganization); calls != 0 {
		t.Errorf("Accounts link calls = %d, want 0", calls)
	}
}

type linkDispatchStub struct {
	accountsv1connect.UsageServiceClient
	link func(*connect.Request[accountsv1.LinkOrganizationRequest]) (*connect.Response[accountsv1.LinkOrganizationResponse], error)
}

func (s linkDispatchStub) LinkOrganization(_ context.Context, req *connect.Request[accountsv1.LinkOrganizationRequest]) (*connect.Response[accountsv1.LinkOrganizationResponse], error) {
	return s.link(req)
}

func TestLinkDispatchClientRecordsBothCalls(t *testing.T) {
	t.Parallel()

	firstDeadline := time.Now().Add(time.Minute)
	firstCtx, cancelFirst := context.WithDeadline(t.Context(), firstDeadline)
	defer cancelFirst()
	secondCtx, cancelSecond := context.WithDeadline(t.Context(), firstDeadline.Add(time.Minute))
	defer cancelSecond()

	firstReq := connect.NewRequest(&accountsv1.LinkOrganizationRequest{})
	secondReq := connect.NewRequest(&accountsv1.LinkOrganizationRequest{})
	wantResponse := connect.NewResponse(&accountsv1.LinkOrganizationResponse{})
	wantErr := errors.New("delegate rejected the second call")
	var forwarded []*connect.Request[accountsv1.LinkOrganizationRequest]
	stub := linkDispatchStub{link: func(req *connect.Request[accountsv1.LinkOrganizationRequest]) (*connect.Response[accountsv1.LinkOrganizationResponse], error) {
		forwarded = append(forwarded, req)
		if req == firstReq {
			return wantResponse, nil
		}
		return nil, wantErr
	}}

	var recorder linkDispatchRecorder
	observations := make(chan linkDispatchObservation, 1)
	client := linkDispatchClient{UsageServiceClient: stub, recorder: &recorder, observations: observations}
	var firstResp, secondResp *connect.Response[accountsv1.LinkOrganizationResponse]
	var firstErr, secondErr error
	done := make(chan struct{})
	before := time.Until(firstDeadline)
	go func() {
		defer close(done)
		firstResp, firstErr = client.LinkOrganization(firstCtx, firstReq)
		secondResp, secondErr = client.LinkOrganization(secondCtx, secondReq)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		// Release a sender if the observation channel filled.
		select {
		case <-observations:
		default:
		}
		t.Fatal("two link dispatches did not return before reading the observation")
	}
	after := time.Until(firstDeadline)

	if got := len(forwarded); got != 2 {
		t.Fatalf("forwarded calls = %d, want 2", got)
	}
	if forwarded[0] != firstReq || forwarded[1] != secondReq {
		t.Error("delegate did not receive the original requests in order")
	}
	if firstResp != wantResponse || firstErr != nil {
		t.Errorf("first dispatch = %v, %v, want %v, nil", firstResp, firstErr, wantResponse)
	}
	if secondResp != nil || secondErr != wantErr {
		t.Errorf("second dispatch = %v, %v, want nil, %v", secondResp, secondErr, wantErr)
	}
	observation := recorder.snapshot()
	if observation.calls != 2 {
		t.Fatalf("recorded calls = %d, want 2", observation.calls)
	}
	if budget := observation.firstBudget; budget < after || budget > before {
		t.Errorf("first recorded budget = %v, want [%v, %v]", budget, after, before)
	}
	select {
	case first := <-observations:
		if !first.hasDeadline || first.budget != observation.firstBudget {
			t.Errorf("first dispatch observation = %+v, want deadline with budget %v", first, observation.firstBudget)
		}
	default:
		t.Error("no first LinkOrganization dispatch observation")
	}
}

func TestBillingLinkDispatchAfterOwnershipLookup(t *testing.T) {
	t.Parallel()
	const replacementID = "01900000-0000-7000-8000-00000000ff01"
	type ownershipChange int
	const (
		keepAttempt ownershipChange = iota
		removeBeforeLookup
		replaceBeforeLookup
		replaceAfterLookup
	)
	for _, tc := range []struct {
		name                string
		lookupStartSeconds  int
		lookupEndSeconds    int
		change              ownershipChange
		wantCode            connect.Code
		wantExpiry          bool
		wantRemainingBudget time.Duration
	}{
		{name: "at cutoff", lookupStartSeconds: 14, lookupEndSeconds: 15, wantCode: connect.CodeUnavailable, wantExpiry: true},
		{name: "after cutoff", lookupStartSeconds: 14, lookupEndSeconds: 16, wantCode: connect.CodeUnavailable, wantExpiry: true},
		{name: "replacement during expiry", lookupStartSeconds: 14, lookupEndSeconds: 16, change: replaceAfterLookup, wantCode: connect.CodeUnavailable, wantExpiry: true},
		{name: "missing at cutoff", lookupStartSeconds: 14, lookupEndSeconds: 15, change: removeBeforeLookup, wantCode: connect.CodeAborted},
		{name: "replaced at cutoff", lookupStartSeconds: 14, lookupEndSeconds: 15, change: replaceBeforeLookup, wantCode: connect.CodeAborted},
		{name: "before cutoff", lookupStartSeconds: 10, lookupEndSeconds: 12, wantCode: connect.CodeUnavailable, wantRemainingBudget: 3 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var f *linkAttemptFixture
			var testDB *db.DB
			replace := func() {
				if _, err := testDB.Pool.Exec(t.Context(), "UPDATE billing_pending_unlinks SET link_attempt_id = $2 WHERE organization_id = $1", f.org.ID, replacementID); err != nil {
					t.Error(err)
				}
			}
			trace := &linkDispatchTrace{
				insert: func() {
					f.env.Clock.Advance(time.Duration(tc.lookupStartSeconds) * time.Second)
				},
				lookupStart: func(context.Context) {
					switch tc.change {
					case removeBeforeLookup:
						if _, err := testDB.Pool.Exec(t.Context(), "DELETE FROM billing_pending_unlinks WHERE organization_id = $1", f.org.ID); err != nil {
							t.Error(err)
						}
					case replaceBeforeLookup:
						replace()
					}
				},
				lookupEnd: func() {
					f.env.Clock.Advance(time.Duration(tc.lookupEndSeconds-tc.lookupStartSeconds) * time.Second)
					if tc.change == replaceAfterLookup {
						replace()
					}
				},
			}
			var recorder linkDispatchRecorder
			observations := make(chan linkDispatchObservation, 1)
			f = newLinkAttemptFixture(t, "dispatch-owner", func(o *app.Options) {
				testDB = o.DB
				o.DB = linkDispatchDB(t, testDB, trace)
				o.UsageClient = linkDispatchClient{UsageServiceClient: o.UsageClient, recorder: &recorder, observations: observations}
			})

			wantCalls := 0
			if tc.wantRemainingBudget > 0 {
				wantCalls = 1
				gate := f.fake.Hold(accountstest.MethodLinkOrganization)
				t.Cleanup(gate.Release)
			}
			err := f.link(f.org.OwnerClient, billingAccountA)
			record := recorder.snapshot()
			var dispatchObservation linkDispatchObservation
			dispatched := false
			select {
			case dispatchObservation = <-observations:
				dispatched = true
				if !dispatchObservation.hasDeadline {
					t.Fatal(errLinkDispatchMissingDeadline)
				}
			default:
			}
			if record.calls != wantCalls {
				t.Errorf("recorded Accounts link calls = %d, want %d", record.calls, wantCalls)
			}
			if calls := f.fake.Calls(accountstest.MethodLinkOrganization); calls != wantCalls {
				t.Errorf("fake Accounts link calls = %d, want %d", calls, wantCalls)
			}
			if dispatched != (wantCalls == 1) {
				t.Errorf("Accounts link dispatch observed = %t, want %t", dispatched, wantCalls == 1)
			}
			if testenv.Code(err) != tc.wantCode {
				t.Fatalf("link = %v, want %v", err, tc.wantCode)
			}
			if logged := strings.Contains(f.env.Logs.String(), "billing_link_attempt_expired_before_dispatch"); logged != tc.wantExpiry {
				t.Errorf("expiration logged = %t, want %t", logged, tc.wantExpiry)
			}
			if record.calls == 1 && wantCalls == 1 {
				if budget := record.firstBudget; budget <= 0 || budget > tc.wantRemainingBudget {
					t.Errorf("Accounts call budget = %v, want (0, %v]", budget, tc.wantRemainingBudget)
				}
				if budget := dispatchObservation.budget; budget <= 0 || budget > tc.wantRemainingBudget {
					t.Errorf("Accounts observed call budget = %v, want (0, %v]", budget, tc.wantRemainingBudget)
				}
			}
			if wantCalls == 1 {
				f.wantRows(t, 1, 1)
			} else {
				switch tc.change {
				case replaceBeforeLookup, replaceAfterLookup:
					var got string
					if err := testDB.Pool.QueryRow(t.Context(), "SELECT link_attempt_id::text FROM billing_pending_unlinks WHERE organization_id = $1", f.org.ID).Scan(&got); err != nil || got != replacementID {
						t.Errorf("replacement attempt = %q, %v, want %q", got, err, replacementID)
					}
				default:
					f.wantRows(t, 0, 0)
				}
			}
			f.wantLocalLink(t, false)
		})
	}
}

func linkDispatchDB(t *testing.T, database *db.DB, trace *linkDispatchTrace) *db.DB {
	t.Helper()
	cfg := database.Pool.Config()
	cfg.ConnConfig.Tracer = trace
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return &db.DB{Pool: pool}
}

// newLinkAttemptFixtureAdvancingAfterInsert returns a fixture and a function
// that arms a one-shot clock advance. The clock moves right after the next
// link attempt row is inserted, that is after the attempt deadline is
// computed and before the call is dispatched. The recorder observes the
// context budget of each LinkOrganization call at the Accounts client.
func newLinkAttemptFixtureAdvancingAfterInsert(t *testing.T, owner string) (*linkAttemptFixture, func(time.Duration), *linkDispatchRecorder) {
	t.Helper()
	var f *linkAttemptFixture
	recorder := &linkDispatchRecorder{}
	var pending atomic.Int64
	trace := &linkDispatchTrace{
		insert: func() {
			if d := pending.Swap(0); d > 0 {
				f.env.Clock.Advance(time.Duration(d))
			}
		},
		lookupStart: func(context.Context) {},
	}
	f = newLinkAttemptFixture(t, owner, manualUnlinkRetry, func(o *app.Options) {
		o.DB = linkDispatchDB(t, o.DB, trace)
		// A nil observations channel drops the observation; the tests read
		// the recorder.
		o.UsageClient = linkDispatchClient{UsageServiceClient: o.UsageClient, recorder: recorder}
	})
	return f, func(d time.Duration) { pending.Store(int64(d)) }, recorder
}

// TestBillingLinkDeadlineStartsAfterPendingUnlinkCleanup checks that a slow
// pending-unlink cleanup does not use up the call window of the new attempt:
// the persisted deadline and the LinkOrganization call budget derive from the
// time after the cleanup. The expired control is
// TestBillingLinkExpiredBeforeDispatchStartsNoCall.
func TestBillingLinkDeadlineStartsAfterPendingUnlinkCleanup(t *testing.T) {
	t.Parallel()
	var recorder linkDispatchRecorder
	observations := make(chan linkDispatchObservation, 1)
	var testDB *db.DB
	f := newLinkAttemptFixture(t, "wanda", manualUnlinkRetry, func(o *app.Options) {
		testDB = o.DB
		o.UsageClient = linkDispatchClient{UsageServiceClient: o.UsageClient, recorder: &recorder, observations: observations}
	})
	unlinkGate, done := f.holdPendingUnlinkOfNewOwner(t)
	// The pending unlink call takes a minute, longer than the whole call window.
	f.env.Clock.Advance(time.Minute)
	linkGate := f.fake.Hold(accountstest.MethodLinkOrganization)
	t.Cleanup(linkGate.Release)
	// Forget the call of the lost earlier attempt; only the new one counts.
	recorder.reset()
	unlinkGate.Release()
	linkGate.WaitForEntry(t, done)

	wantDeadline := f.env.Clock.Now().Add(billing.LinkCallTimeout + 15*time.Second).Truncate(time.Microsecond)
	var deadline time.Time
	if err := testDB.Pool.QueryRow(t.Context(), "SELECT link_call_deadline FROM billing_pending_unlinks WHERE organization_id = $1", f.org.ID).Scan(&deadline); err != nil {
		t.Fatal(err)
	}
	if !deadline.Equal(wantDeadline) {
		t.Errorf("persisted attempt deadline = %v, want %v (after the pending unlink)", deadline, wantDeadline)
	}
	record := recorder.snapshot()
	if record.calls != 1 {
		t.Fatalf("recorded Accounts link calls = %d, want 1", record.calls)
	}
	if budget := record.firstBudget; budget <= billing.LinkCallTimeout-5*time.Second || budget > billing.LinkCallTimeout {
		t.Errorf("Accounts call budget = %v, want the normal budget of about %v", budget, billing.LinkCallTimeout)
	}
	linkGate.Release()
	if err := linkGate.WaitForResult(t, done); err != nil {
		t.Fatalf("link after a slow pending unlink: %v", err)
	}
	if account, _, ok := f.fake.Link(f.org.ID); !ok || account != billingAccountB {
		t.Fatalf("remote link = %q, %v, want the new owner's account", account, ok)
	}
	f.wantRows(t, 0, 0)
}
