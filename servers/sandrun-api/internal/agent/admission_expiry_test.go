// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/dbtesturl"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandrun-api/internal/integration"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// expiredTransactionID names the oldest normal transaction ID. PostgreSQL has
// truncated its commit status long ago, so pg_xact_status returns NULL for it.
// IDs 1 and 2 are special: PostgreSQL always reports them as committed.
const expiredTransactionID = "3"

// unimplementedVendor lets admissionVendor satisfy Vendor without a field
// named Vendor, which would collide with the Vendor method.
type unimplementedVendor = Vendor

// admissionVendor counts the vendor calls of the admission fixtures. Its
// embedded interface stays nil: a call outside Release, ObserveAdmission and Vendor fails.
type admissionVendor struct {
	unimplementedVendor
	mu       sync.Mutex
	releases []string
	observed []string
	owner    AdmissionOwner
	// holdRelease, when set, makes Release wait for its context to end and
	// then report an unconfirmed release. Closing it ends the wait.
	holdRelease chan struct{}
	// holdObserve, when set, makes ObserveAdmission signal observing and then
	// wait until holdObserve closes or its context ends. A canceled wait
	// returns after cancelDelay, like a vendor call that needs time to stop,
	// and sets observeStopped.
	holdObserve    chan struct{}
	observing      chan struct{}
	cancelDelay    time.Duration
	observeStopped atomic.Bool
}

func (v *admissionVendor) Vendor() sandrunv1.AgentVendor { return fixtureVendor }

func (v *admissionVendor) Release(ctx context.Context, _ integration.Integration, c *Claim, _ *work.Request) (bool, error) {
	v.mu.Lock()
	v.releases = append(v.releases, c.RequestID)
	hold := v.holdRelease
	v.mu.Unlock()
	if hold != nil {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-hold:
		}
	}
	return true, nil
}

func (v *admissionVendor) ObserveAdmission(ctx context.Context, _ integration.Integration, c *Claim) (AdmissionOwner, error) {
	v.mu.Lock()
	v.observed = append(v.observed, c.RequestID)
	owner, hold := v.owner, v.holdObserve
	v.mu.Unlock()
	if hold != nil {
		v.observing <- struct{}{}
		select {
		case <-ctx.Done():
			time.Sleep(v.cancelDelay)
			v.observeStopped.Store(true)
			return AdmissionUnknown, ctx.Err()
		case <-hold:
		}
	}
	return owner, nil
}

func (v *admissionVendor) calls() (releases, observed int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.releases), len(v.observed)
}

// admissionFixture is a Hub over a fresh database with one organization, one
// integration and one vendor double.
type admissionFixture struct {
	h      *Hub
	vendor *admissionVendor
	orgID  string
	inID   string
}

const fixtureVendor = sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR

// fixtureSetupTimeout bounds each fixture statement and each fixture cleanup
// step, so a starved or stalled connection fails the test instead of blocking
// it until the package timeout.
const fixtureSetupTimeout = 30 * time.Second

// admissionPoolSizes lists the application pool sizes of the outcome tests.
// Zero keeps the pool size of the test database URL. One is the smallest pool:
// the fixture must not need a second pooled connection while a transaction is
// open, because the held transaction uses a dedicated session.
var admissionPoolSizes = []int{0, 1}

func admissionPoolName(poolSize int) string {
	if poolSize == 0 {
		return "default pool"
	}
	return fmt.Sprintf("pool_max_conns=%d", poolSize)
}

func newAdmissionFixture(t *testing.T) *admissionFixture {
	t.Helper()
	return newAdmissionFixtureWithPool(t, 0)
}

// newAdmissionFixtureWithPool is like newAdmissionFixture with an application
// pool of poolSize connections. Zero keeps the pool size of the test database
// URL.
func newAdmissionFixtureWithPool(t *testing.T, poolSize int) *admissionFixture {
	t.Helper()
	var database *db.DB
	if poolSize == 0 {
		database = dbtest.New(t)
	} else {
		url := dbtesturl.AppendParams(dbtest.NewURL(t), fmt.Sprintf("pool_max_conns=%d", poolSize))
		var err error
		database, err = dbtest.OpenWithin(t.Context(), url, dbtest.OpenTimeout)
		if err != nil {
			t.Fatalf("open test database: %v", err)
		}
		t.Cleanup(database.Close)
		if got := database.Pool.Config().MaxConns; got != int32(poolSize) {
			t.Fatalf("pool MaxConns = %d, want %d", got, poolSize)
		}
	}
	f := &admissionFixture{orgID: api.NewID(), inID: api.NewID(), vendor: &admissionVendor{owner: AdmissionOurs}}
	ctx, cancel := context.WithTimeout(t.Context(), fixtureSetupTimeout)
	defer cancel()
	if _, err := database.Pool.Exec(ctx, `INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', now())`, f.orgID); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Pool.Exec(ctx, `INSERT INTO agent_integrations (agent_integration_id, organization_id, vendor, name, create_time, update_time)
		VALUES ($1, $2, $3, 'integration', now(), now())`, f.inID, f.orgID, int16(fixtureVendor)); err != nil {
		t.Fatal(err)
	}
	f.h = &Hub{
		svc:               &api.Service{DB: database, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))},
		integrations:      &integration.Store{},
		log:               slog.New(slog.NewTextHandler(io.Discard, nil)),
		vendors:           map[sandrunv1.AgentVendor]Vendor{fixtureVendor: f.vendor},
		claimLocks:        map[vendorRequestKey]*claimLock{},
		pendingAdmissions: map[vendorRequestKey]pendingAdmission{},
	}
	return f
}

// pending creates the durable pending row of an accepted admission and, when
// local is set, the matching in-memory entry of the lease holder.
func (f *admissionFixture) pending(t *testing.T, transactionID string, local bool) vendorRequestKey {
	t.Helper()
	requestID := api.NewID()
	key := vendorRequestKey{f.orgID, fixtureVendor, "vendor-" + requestID}
	ctx, cancel := context.WithTimeout(t.Context(), fixtureSetupTimeout)
	defer cancel()
	if _, err := f.h.svc.DB.Pool.Exec(ctx, `INSERT INTO pending_agent_claims
		(request_id, organization_id, agent_integration_id, vendor, vendor_request_id, phase, worker_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, requestID, f.orgID, f.inID, int16(fixtureVendor), key.vendorRequestID,
		int16(admissionAccepted), "sandrun-"+requestID); err != nil {
		t.Fatal(err)
	}
	if local {
		f.h.recordPendingAdmission(key, pendingAdmission{
			claim:         &Claim{RequestID: requestID, OrganizationID: f.orgID, IntegrationID: f.inID, Vendor: fixtureVendor, VendorRequestID: key.vendorRequestID, WorkerID: "sandrun-" + requestID},
			integration:   integration.Integration{ID: f.inID, OrganizationID: f.orgID, Vendor: fixtureVendor},
			lease:         t.Context(),
			transactionID: transactionID,
		})
	}
	return key
}

func (f *admissionFixture) hasPendingRow(t *testing.T, key vendorRequestKey) bool {
	t.Helper()
	var count int
	if err := f.h.svc.DB.Pool.QueryRow(t.Context(), `SELECT count(*) FROM pending_agent_claims
		WHERE organization_id = $1 AND vendor = $2 AND vendor_request_id = $3`, key.orgID, int16(key.vendor), key.vendorRequestID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count == 1
}

func (f *admissionFixture) hasLocalEntry(key vendorRequestKey) bool {
	f.h.claimLocksMu.Lock()
	defer f.h.claimLocksMu.Unlock()
	_, found := f.h.pendingAdmissions[key]
	return found
}

// transactionID runs a transaction that takes an ID and ends in the given
// way. For "open" it keeps the transaction open until the test ends, on a
// dedicated session, so the held transaction does not occupy a pooled
// connection that the fixture's later statements need.
func (f *admissionFixture) transactionID(t *testing.T, end string) string {
	t.Helper()
	var id string
	var err error
	if end == "open" {
		id, err = holdTransactionID(t, f.h.svc.DB)
	} else {
		id, err = takeTransactionID(t, f.h.svc.DB.Pool, "SELECT pg_current_xact_id()::text", end)
	}
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// holdTransactionID begins a transaction on a dedicated session outside the
// pool, reads its ID and leaves the transaction open until the test ends. The
// cleanup rolls the transaction back and closes the session, also when the
// ID read failed. It runs under its own bounded context, because the test
// context is already canceled when cleanups run.
func holdTransactionID(t *testing.T, database *db.DB) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), fixtureSetupTimeout)
	defer cancel()
	holder, err := database.ConnectSession(ctx)
	if err != nil {
		return "", err
	}
	var tx pgx.Tx
	t.Cleanup(func() {
		cleanupCtx, cancelCleanup := context.WithTimeout(context.WithoutCancel(t.Context()), fixtureSetupTimeout)
		defer cancelCleanup()
		if tx != nil {
			_ = tx.Rollback(cleanupCtx)
		}
		_ = holder.Close(cleanupCtx)
	})
	tx, err = holder.Begin(ctx)
	if err != nil {
		return "", err
	}
	var id string
	if err := tx.QueryRow(ctx, "SELECT pg_current_xact_id()::text").Scan(&id); err != nil {
		return "", err
	}
	// Another session must see the transaction as running, so a fixture that
	// held nothing cannot pass the in-progress cases for the wrong reason.
	var status *string
	if err := database.Pool.QueryRow(ctx, "SELECT pg_xact_status($1::text::xid8)", id).Scan(&status); err != nil {
		return "", err
	}
	if status == nil || *status != "in progress" {
		return "", fmt.Errorf("held transaction %s status = %v, want in progress", id, status)
	}
	return id, nil
}

// takeTransactionID begins a transaction, reads its ID with query and ends the
// transaction as end says: "commit", "rollback" or "open". It registers a
// rollback for the end of the test right after Begin succeeds, so every
// failure path releases the pool checkout before the pool closes. A rollback
// after a commit or an earlier rollback only returns pgx.ErrTxClosed, which
// the cleanup ignores. The cleanup context must outlive the canceled test
// context.
func takeTransactionID(t *testing.T, pool *pgxpool.Pool, query, end string) (string, error) {
	t.Helper()
	tx, err := pool.Begin(t.Context())
	if err != nil {
		return "", err
	}
	t.Cleanup(func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) })
	var id string
	if err := tx.QueryRow(t.Context(), query).Scan(&id); err != nil {
		return "", err
	}
	switch end {
	case "open":
		return id, nil
	case "commit":
		return id, tx.Commit(context.WithoutCancel(t.Context()))
	default:
		return id, tx.Rollback(context.WithoutCancel(t.Context()))
	}
}

// TestTakeTransactionIDReleasesCheckoutAfterFailedRead covers a failed first
// read: the transaction must roll back at the end of the test, before the
// pool closes. The subtest runs its cleanup before t.Run returns.
func TestTakeTransactionIDReleasesCheckoutAfterFailedRead(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t).Pool
	t.Run("failed read", func(t *testing.T) {
		if _, err := takeTransactionID(t, pool, "SELECT 1 / 0", "open"); err == nil {
			t.Fatal("the failing read returned no error")
		}
		if got := pool.Stat().AcquiredConns(); got != 1 {
			t.Fatalf("checked-out connections before cleanup = %d, want 1", got)
		}
	})
	if got := pool.Stat().AcquiredConns(); got != 0 {
		t.Fatalf("checked-out connections after a failed read = %d, want 0", got)
	}
}

func TestProbeAdmissionClassifiesTransactionStatus(t *testing.T) {
	t.Parallel()
	for _, poolSize := range admissionPoolSizes {
		t.Run(admissionPoolName(poolSize), func(t *testing.T) {
			t.Parallel()
			for _, tc := range []struct {
				name string
				id   func(*admissionFixture, *testing.T) string
				want admissionOutcome
			}{
				{"committed", func(f *admissionFixture, t *testing.T) string { return f.transactionID(t, "commit") }, admissionCommitted},
				{"aborted", func(f *admissionFixture, t *testing.T) string { return f.transactionID(t, "rollback") }, admissionAborted},
				{"in progress", func(f *admissionFixture, t *testing.T) string { return f.transactionID(t, "open") }, admissionUnresolved},
				{"expired", func(*admissionFixture, *testing.T) string { return expiredTransactionID }, admissionExpired},
			} {
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					f := newAdmissionFixtureWithPool(t, poolSize)
					key := f.pending(t, tc.id(f, t), true)
					p := f.h.pendingAdmissions[key]
					if got := f.h.probeAdmission(t.Context(), p); got != tc.want {
						t.Fatalf("probe = %q, want %q", got, tc.want)
					}
				})
			}
		})
	}
}

func TestProbeAdmissionLookupFailureStaysUnresolved(t *testing.T) {
	// Not parallel: newClosedPool calls t.Setenv.
	h := &Hub{svc: &api.Service{DB: &db.DB{Pool: newClosedPool(t)}}}
	p := pendingAdmission{claim: &Claim{RequestID: api.NewID()}, transactionID: expiredTransactionID}
	if got := h.probeAdmission(t.Context(), p); got != admissionUnresolved {
		t.Fatalf("probe with an unavailable database = %q, want %q", got, admissionUnresolved)
	}
}

// TestReconcileAdmissionExpiredStatusHandsOverToRecovery covers a missing
// claim row, a retained pending row and an expired transaction status. The
// reconcile step drops the local entry without a vendor call. Recovery then
// settles the durable row under its worker binding checks, in the same pass.
func TestReconcileAdmissionExpiredStatusHandsOverToRecovery(t *testing.T) {
	t.Parallel()
	f := newAdmissionFixture(t)
	key := f.pending(t, expiredTransactionID, true)

	// While the local entry exists, recovery leaves the row to its owner.
	f.h.recoverAdmissions(t.Context())
	if releases, observed := f.vendor.calls(); releases != 0 || observed != 0 {
		t.Fatalf("recovery acted on a locally owned row: releases = %d, observations = %d", releases, observed)
	}

	unlock, err := f.h.lockVendorRequest(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	outcome := f.h.reconcileAdmission(key)
	unlock()
	if outcome != admissionExpired {
		t.Fatalf("outcome = %q, want %q", outcome, admissionExpired)
	}
	if f.hasLocalEntry(key) {
		t.Fatal("the expired local entry is still pending")
	}
	if !f.hasPendingRow(t, key) {
		t.Fatal("reconcile removed the durable pending row")
	}
	if releases, observed := f.vendor.calls(); releases != 0 || observed != 0 {
		t.Fatalf("reconcile called the vendor: releases = %d, observations = %d", releases, observed)
	}

	f.h.recoverAdmissions(t.Context())
	if releases, observed := f.vendor.calls(); observed != 1 || releases != 1 {
		t.Fatalf("recovery: releases = %d, observations = %d, want one observation and one release", releases, observed)
	}
	if f.hasPendingRow(t, key) {
		t.Fatal("recovery kept the settled pending row")
	}
}

func TestReconcileAdmissionExpiredStatusKeepsForeignBindingUntouched(t *testing.T) {
	t.Parallel()
	f := newAdmissionFixture(t)
	f.vendor.owner = AdmissionNotOurs
	key := f.pending(t, expiredTransactionID, true)
	unlock, err := f.h.lockVendorRequest(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	f.h.reconcileAdmission(key)
	unlock()
	f.h.recoverAdmissions(t.Context())
	if releases, observed := f.vendor.calls(); releases != 0 || observed != 1 {
		t.Fatalf("recovery: releases = %d, observations = %d, want the exact binding checked and no release", releases, observed)
	}
	if f.hasPendingRow(t, key) {
		t.Fatal("a binding that is not ours must settle the pending row")
	}
}

func TestReconcileAdmissionOutcomes(t *testing.T) {
	t.Parallel()
	for _, poolSize := range admissionPoolSizes {
		t.Run(admissionPoolName(poolSize), func(t *testing.T) {
			t.Parallel()
			for _, tc := range []struct {
				name         string
				id           func(*admissionFixture, *testing.T) string
				want         admissionOutcome
				wantLocal    bool
				wantRow      bool
				wantReleases int
			}{
				// A committed outcome settles in the transaction that stored the
				// request. This fixture has no such transaction, so the row stays.
				{"committed", func(f *admissionFixture, t *testing.T) string { return f.transactionID(t, "commit") }, admissionCommitted, false, true, 0},
				{"aborted", func(f *admissionFixture, t *testing.T) string { return f.transactionID(t, "rollback") }, admissionAborted, false, false, 1},
				{"in progress", func(f *admissionFixture, t *testing.T) string { return f.transactionID(t, "open") }, admissionUnresolved, true, true, 0},
				{"expired", func(*admissionFixture, *testing.T) string { return expiredTransactionID }, admissionExpired, false, true, 0},
			} {
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					f := newAdmissionFixtureWithPool(t, poolSize)
					key := f.pending(t, tc.id(f, t), true)
					unlock, err := f.h.lockVendorRequest(t.Context(), key)
					if err != nil {
						t.Fatal(err)
					}
					got := f.h.reconcileAdmission(key)
					unlock()
					if got != tc.want {
						t.Fatalf("outcome = %q, want %q", got, tc.want)
					}
					if local := f.hasLocalEntry(key); local != tc.wantLocal {
						t.Fatalf("local entry = %t, want %t", local, tc.wantLocal)
					}
					if row := f.hasPendingRow(t, key); row != tc.wantRow {
						t.Fatalf("pending row = %t, want %t", row, tc.wantRow)
					}
					if releases, _ := f.vendor.calls(); releases != tc.wantReleases {
						t.Fatalf("releases = %d, want %d", releases, tc.wantReleases)
					}
				})
			}
		})
	}
}

func TestReconcileAdmissionLookupFailureKeepsLocalEntry(t *testing.T) {
	// Not parallel: newClosedPool calls t.Setenv.
	vendor := &admissionVendor{}
	h := &Hub{
		svc:               &api.Service{DB: &db.DB{Pool: newClosedPool(t)}},
		log:               slog.New(slog.NewTextHandler(io.Discard, nil)),
		vendors:           map[sandrunv1.AgentVendor]Vendor{fixtureVendor: vendor},
		claimLocks:        map[vendorRequestKey]*claimLock{},
		pendingAdmissions: map[vendorRequestKey]pendingAdmission{},
	}
	key := vendorRequestKey{api.NewID(), fixtureVendor, "vendor-request"}
	h.recordPendingAdmission(key, pendingAdmission{
		claim:         &Claim{RequestID: api.NewID(), OrganizationID: key.orgID, Vendor: fixtureVendor, VendorRequestID: key.vendorRequestID},
		lease:         t.Context(),
		transactionID: expiredTransactionID,
	})
	if got := h.reconcileAdmission(key); got != admissionUnresolved {
		t.Fatalf("outcome = %q, want %q", got, admissionUnresolved)
	}
	h.claimLocksMu.Lock()
	_, found := h.pendingAdmissions[key]
	h.claimLocksMu.Unlock()
	if !found {
		t.Fatal("a failed lookup dropped the local entry")
	}
	if releases, _ := vendor.calls(); releases != 0 {
		t.Fatalf("a failed lookup released the claim %d times", releases)
	}
}

// TestRecoverAdmissionsWithoutPendingRow checks that a key without a durable
// row leads to no vendor action, and that the retained local entry of an
// in-progress status stays out of recovery.
func TestRecoverAdmissionsWithoutPendingRow(t *testing.T) {
	t.Parallel()
	f := newAdmissionFixture(t)
	key := vendorRequestKey{f.orgID, fixtureVendor, "vendor-without-row"}
	if err := f.h.recoverAdmission(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	f.h.recoverAdmissions(t.Context())
	if releases, observed := f.vendor.calls(); releases != 0 || observed != 0 {
		t.Fatalf("a missing pending row caused vendor calls: releases = %d, observations = %d", releases, observed)
	}

	// An expired local entry without a durable row is only dropped.
	key = f.pending(t, expiredTransactionID, true)
	if _, err := f.h.svc.DB.Pool.Exec(t.Context(), "DELETE FROM pending_agent_claims WHERE vendor_request_id = $1", key.vendorRequestID); err != nil {
		t.Fatal(err)
	}
	unlock, err := f.h.lockVendorRequest(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	f.h.reconcileAdmission(key)
	unlock()
	f.h.recoverAdmissions(t.Context())
	if releases, observed := f.vendor.calls(); releases != 0 || observed != 0 {
		t.Fatalf("an expired entry without a pending row caused vendor calls: releases = %d, observations = %d", releases, observed)
	}
	if f.hasLocalEntry(key) {
		t.Fatal("the expired local entry is still pending")
	}
}

// TestReconcileAdmissionWithinStopsAtBound checks that the inline reconcile
// of admit does not outlive the stream context while a vendor release hangs,
// keeps the entry, and that the poller's reconcile settles it later.
func TestReconcileAdmissionWithinStopsAtBound(t *testing.T) {
	t.Parallel()
	f := newAdmissionFixture(t)
	f.vendor.holdRelease = make(chan struct{})
	key := f.pending(t, f.transactionID(t, "rollback"), true)
	unlock, err := f.h.lockVendorRequest(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	bound, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	started := time.Now()
	got := f.h.reconcileAdmissionWithin(bound, key)
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("reconcile took %s, want it to stop near the bound", elapsed)
	}
	if got != admissionReleasePending {
		t.Fatalf("outcome = %q, want %q", got, admissionReleasePending)
	}
	if !f.hasLocalEntry(key) || !f.hasPendingRow(t, key) {
		t.Fatalf("a release cut short must keep the local entry and the pending row")
	}
	if !f.h.pendingAdmissions[key].releaseAttempted {
		t.Fatal("a release cut short must be marked as attempted")
	}

	// The poller reconciles under the lease alone and settles the marker
	// after it observes the exact worker identity.
	close(f.vendor.holdRelease)
	if got := f.h.reconcileAdmission(key); got != admissionAborted {
		t.Fatalf("poller outcome = %q, want %q", got, admissionAborted)
	}
	if f.hasLocalEntry(key) || f.hasPendingRow(t, key) {
		t.Fatal("the poller left the entry or the pending row")
	}
	if _, observed := f.vendor.calls(); observed != 1 {
		t.Fatalf("observations = %d, want one before the repeated release", observed)
	}
}

// TestReconcileAdmissionWithinEndedBoundKeepsEntry checks that a stream
// context that has already ended leaves a committed admission to the poller
// instead of dropping it.
func TestReconcileAdmissionWithinEndedBoundKeepsEntry(t *testing.T) {
	t.Parallel()
	f := newAdmissionFixture(t)
	key := f.pending(t, f.transactionID(t, "commit"), true)
	unlock, err := f.h.lockVendorRequest(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	bound, cancel := context.WithCancel(t.Context())
	cancel()
	if got := f.h.reconcileAdmissionWithin(bound, key); got != admissionUnresolved {
		t.Fatalf("outcome with an ended bound = %q, want %q", got, admissionUnresolved)
	}
	if !f.hasLocalEntry(key) {
		t.Fatal("an ended bound dropped the local entry")
	}
	if got := f.h.reconcileAdmission(key); got != admissionCommitted {
		t.Fatalf("poller outcome = %q, want %q", got, admissionCommitted)
	}
	if f.hasLocalEntry(key) {
		t.Fatal("the poller kept the committed entry")
	}
}
