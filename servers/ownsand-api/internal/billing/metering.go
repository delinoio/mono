// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
)

// MaxReportBatch is the largest ReportUsage request.
const MaxReportBatch = 500

// shutdownFlushTimeout bounds the final counter flush of a graceful
// shutdown.
const shutdownFlushTimeout = 10 * time.Second

// ErrReportingDisabled is returned by Report when no Delino Accounts client
// is configured.
var ErrReportingDisabled = errors.New("billing: usage reporting is not configured")

// StatusSink receives the billing statuses that each accepted ReportUsage
// response returns (one entry per linked organization of the request). The
// billing status cache implements it.
type StatusSink interface {
	ApplyReportStatuses(ctx context.Context, statuses []*accountsv1.OrganizationBillingStatus)
}

// NoStatusSink drops the statuses.
type NoStatusSink struct{}

// ApplyReportStatuses does nothing.
func (NoStatusSink) ApplyReportStatuses(context.Context, []*accountsv1.OrganizationBillingStatus) {}

// Timing holds the metering intervals of the contract; tests shorten them.
type Timing struct {
	// Flush is the interval of the counter writes of every instance.
	Flush time.Duration
	// Tick is the interval at which the lease holder samples the R2 storage
	// of a new window, seals ended windows and every instance refreshes the
	// outbox metrics.
	Tick time.Duration
	// Report is the interval of the reporter when nothing is due earlier and
	// this instance holds the lease. An instance without the lease checks it
	// every Tick instead.
	Report time.Duration
	// BackoffMin and BackoffMax bound the exponential retry delay of a
	// failed report.
	BackoffMin time.Duration
	BackoffMax time.Duration
}

// DefaultTiming returns the recorded intervals: counter writes every 30
// seconds, a lease holder tick every 10 seconds, reports every 5 minutes and
// after each seal, and retries from 1 second up to 5 minutes.
func DefaultTiming() Timing {
	return Timing{Flush: 30 * time.Second, Tick: 10 * time.Second, Report: 5 * time.Minute, BackoffMin: time.Second, BackoffMax: 5 * time.Minute}
}

// Options configures Metering.
type Options struct {
	DB     *db.DB
	Logger *slog.Logger
	// Now is the clock of windows, seals and retries; nil selects time.Now.
	Now func() time.Time
	// Held reports whether this instance holds the instance lease. Only the
	// lease holder samples, seals and reports; nil means always. Ownership
	// takes precedence when both are set.
	Held func() bool
	// Ownership samples the lease epoch and the held state together. A
	// report pass captures the epoch when it starts and ends before its next
	// batch when the epoch changed, even if this instance holds the lease
	// again. Each lease acquisition starts a new epoch. When it is nil, the
	// epoch is constant and Held alone decides.
	Ownership func() (epoch uint64, held bool)
	// Client reports usage to Delino Accounts. When it is nil, usage is
	// still metered and sealed into the outbox, and the reporter stays idle
	// until a later process has a client.
	Client accountsv1connect.UsageServiceClient
	// Statuses receives the statuses of accepted reports; nil drops them.
	Statuses StatusSink
	// Metrics provides the meter of the metering metrics; nil records none.
	Metrics metric.MeterProvider
	// Timing overrides DefaultTiming.
	Timing *Timing
}

// Metering meters usage on this instance and, on the lease holder, seals
// windows and reports them. Every step is idempotent and safe across
// instances: the seal state row and the storage sample rows serialize them
// in Postgres, and the report idempotency key makes a repeated report
// harmless.
type Metering struct {
	db     *db.DB
	logger *slog.Logger
	now    func() time.Time
	// ownership samples the lease epoch and held state together. held is its
	// held half.
	ownership func() (epoch uint64, held bool)
	held      func() bool
	client    accountsv1connect.UsageServiceClient
	statuses  StatusSink
	timing    Timing
	metrics   *metrics
	rec       *Recorder
	// newTimer creates the idle timer of the reporter. It is always the real
	// timer outside tests, which replace it to control when the timer fires.
	newTimer func(time.Duration) workerTimer

	flushMu  sync.Mutex
	reportMu sync.Mutex
	kick     chan struct{}
	// sampled is the start (Unix seconds) of the last window whose storage
	// sample this instance confirmed.
	sampled atomic.Int64
}

// New returns a Metering for opts.
func New(opts Options) *Metering {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Ownership == nil {
		held := opts.Held
		if held == nil {
			held = func() bool { return true }
		}
		opts.Ownership = func() (uint64, bool) { return 0, held() }
	}
	ownership := opts.Ownership
	if opts.Statuses == nil {
		opts.Statuses = NoStatusSink{}
	}
	timing := DefaultTiming()
	if opts.Timing != nil {
		timing = *opts.Timing
	}
	return &Metering{
		db: opts.DB, logger: opts.Logger, now: opts.Now, ownership: ownership,
		held: func() bool { _, held := ownership(); return held }, client: opts.Client, statuses: opts.Statuses,
		timing: timing, metrics: newMetrics(opts.Metrics), rec: NewRecorder(opts.Logger), kick: make(chan struct{}, 1),
		newTimer: newWorkerTimer,
	}
}

// workerTimer lets tests control when a billing worker timer fires.
type workerTimer interface {
	C() <-chan time.Time
	Stop() bool
	Reset(d time.Duration) bool
}

type realWorkerTimer struct{ *time.Timer }

func newWorkerTimer(d time.Duration) workerTimer { return realWorkerTimer{time.NewTimer(d)} }

func (t realWorkerTimer) C() <-chan time.Time { return t.Timer.C }

// Add records quantity units of meter for the organization at the given
// time. It only updates memory; Flush writes the counts to Postgres.
func (m *Metering) Add(orgID string, meter ownsandv1.BillingMeter, at time.Time, quantity int64) {
	m.rec.Add(orgID, meter, at, quantity)
}

// Pending returns the number of in-memory counters that wait for a flush.
func (m *Metering) Pending() int { return m.rec.Pending() }

// PendingQuantitySince returns the unflushed in-memory quantity of meter for
// orgID in windows starting at or after since, saturating at math.MaxInt64.
func (m *Metering) PendingQuantitySince(orgID string, meter ownsandv1.BillingMeter, since time.Time) int64 {
	return m.rec.PendingQuantitySince(orgID, meter, since)
}

// PendingSnapshotSince returns a point-in-time snapshot of live and pending
// flush-batch quantities for orgID and meter in windows starting at or after
// since, together with the recorder's seal sequence number.
func (m *Metering) PendingSnapshotSince(orgID string, meter ownsandv1.BillingMeter, since time.Time) PendingSnapshot {
	return m.rec.PendingSnapshotSince(orgID, meter, since)
}

// SealSeq returns the number of non-empty flush batches sealed so far.
func (m *Metering) SealSeq() uint64 {
	return m.rec.SealSeq()
}

// WithFlushLock runs fn while holding the flush lock so no flush batch can be
// sealed or acknowledged concurrently with fn.
func (m *Metering) WithFlushLock(fn func() error) error {
	m.flushMu.Lock()
	defer m.flushMu.Unlock()
	return fn()
}

// ReportingEnabled reports whether a Delino Accounts client is configured.
func (m *Metering) ReportingEnabled() bool { return m.client != nil }

// Run runs the metering workers until ctx ends and then writes the
// remaining counts once more.
func (m *Metering) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); m.runFlush(ctx) }()
	go func() { defer wg.Done(); m.runTick(ctx) }()
	go func() { defer wg.Done(); m.runReport(ctx) }()
	wg.Wait()
	fctx, cancel := context.WithTimeout(context.Background(), shutdownFlushTimeout)
	defer cancel()
	_ = m.Flush(fctx)
}

func (m *Metering) runFlush(ctx context.Context) {
	t := time.NewTicker(m.timing.Flush)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		_ = m.Flush(ctx)
	}
}

func (m *Metering) runTick(ctx context.Context) {
	t := time.NewTicker(m.timing.Tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if m.held() {
			if window := WindowStart(m.now()); m.sampled.Load() != window.Unix() {
				_, _ = m.SampleStorage(ctx)
			}
			// Sampling can block while this instance loses the lease.
			if m.held() {
				if n, err := m.Seal(ctx); err == nil && n > 0 {
					m.WakeReporter()
				}
			}
		}
		_ = m.RefreshMetrics(ctx)
	}
}

// WakeReporter queues a report pass without waiting for the reporter.
// The reporter checks the lease before it sends a batch.
func (m *Metering) WakeReporter() {
	if !m.ReportingEnabled() {
		return
	}
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

func (m *Metering) runReport(ctx context.Context) {
	if m.client == nil {
		m.logger.Warn("billing_usage_reporter_disabled",
			slog.String("detail", "LOGTO_TOKEN_ENDPOINT, ACCOUNTS_M2M_CLIENT_ID and ACCOUNTS_M2M_CLIENT_SECRET are unset; metered usage stays in the outbox until a process with them reports it"))
		return
	}
	timer := m.newTimer(m.timing.Tick)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C():
		case <-m.kick:
		}
		// A lease acquisition or seal can interrupt the wait. An instance
		// without the lease, also one that lost it during its pass, checks
		// again after one Tick. The holder waits the longer Report interval or
		// until the next row is due.
		wait := m.timing.Tick
		if m.held() {
			wait = m.timing.Report
			_ = m.Report(ctx)
			if due, ok, err := m.nextDue(ctx); err == nil && ok {
				// A deadline in the future wakes the reporter at that
				// deadline: the persisted deadline already includes the
				// back-off. A due-now or overdue row that the pass could not
				// advance keeps the BackoffMin pacing, so the loop never spins.
				if d := due.Sub(m.now()); d < wait {
					if d > 0 {
						wait = d
					} else {
						wait = min(wait, m.timing.BackoffMin)
					}
				}
			}
			// The lease can end while the pass runs. The instance then waits
			// like every other instance without the lease.
			if !m.held() {
				wait = m.timing.Tick
			}
		}
		if !timer.Stop() {
			select {
			case <-timer.C():
			default:
			}
		}
		timer.Reset(wait)
	}
}

// FlushReceiptRetention is how long the receipt of a committed flush batch
// stays in Postgres before the janitor deletes it. A receipt only protects
// the retries of its own batch, and a receipt is never older than its batch,
// so a retry of a batch that is younger than this time still finds the
// receipt of a committed first attempt. After the retention, Metering
// retires the pending batch instead of applying it (see FlushBatchMaxAge).
const FlushReceiptRetention = 7 * 24 * time.Hour

// flushReceiptSafetyMargin keeps the retirement of a pending batch ahead of
// the janitor purge: the janitor may run on another instance whose clock
// differs from the clock that stamped the batch and its receipt.
const flushReceiptSafetyMargin = time.Hour

// FlushBatchMaxAge is the age at which a pending flush batch is retired. At
// this age, the receipt of a first attempt that committed but was never
// acknowledged may be gone, so applying the batch could count it twice.
// Metering discards the batch and logs `billing_usage_flush_batch_expired`
// instead: when the first attempt never committed, this loses the usage of
// the batch (an under-billing that the log makes visible); applying it
// could instead bill committed usage twice.
const FlushBatchMaxAge = FlushReceiptRetention - flushReceiptSafetyMargin

// Flush adds the in-memory counts of this instance to the shared counter
// rows. A count of a window that was sealed meanwhile moves to the oldest
// open window. The counts go in batches with a receipt ID: after a failure,
// including a commit whose outcome is unknown because the connection broke,
// the next flush retries the same batch under the same ID, and Postgres
// applies it at most once. Counts that arrive meanwhile form the next batch.
func (m *Metering) Flush(ctx context.Context) error { return m.flush(ctx, false) }

// FlushFinal writes the counts that are still in memory and closes the
// recorder in the same step: a count that an RPC adds afterwards is logged
// as `billing_usage_dropped_after_final_flush` and never written. Call it
// once, as the last write before the process exits.
func (m *Metering) FlushFinal(ctx context.Context) error { return m.flush(ctx, true) }

func (m *Metering) flush(ctx context.Context, final bool) error {
	m.flushMu.Lock()
	defer m.flushMu.Unlock()
	if final {
		// Seal the live counters and close the recorder in one step, so a
		// failed final flush keeps its batch for the retry of the caller.
		if err := m.rec.sealBatch(true, m.now()); err != nil {
			m.logger.Error("billing_usage_flush_failed", slog.Any("error", err))
			return err
		}
	}
	sealedLive := final
	for {
		b := m.rec.firstPending()
		if b == nil {
			if sealedLive {
				return nil
			}
			// Batches that failed earlier are written first; the live counters
			// become the next batch.
			if err := m.rec.sealBatch(false, m.now()); err != nil {
				m.logger.Error("billing_usage_flush_failed", slog.Any("error", err))
				return err
			}
			sealedLive = true
			continue
		}
		if err := m.applyBatch(ctx, b); err != nil {
			return err
		}
		m.rec.ack(b)
	}
}

// applyBatch writes one batch in one transaction that first records the
// batch ID as a receipt. A receipt that exists already shows that an earlier
// attempt committed this batch, so the batch adds nothing now: this keeps
// the retry of a lost commit response from counting the batch twice, and
// keeps it from adding to a window that was sealed after the first attempt.
// A batch that reached FlushBatchMaxAge is retired without a write.
func (m *Metering) applyBatch(ctx context.Context, b *flushBatch) error {
	if age := m.now().Sub(b.created); age >= FlushBatchMaxAge {
		// The janitor may have deleted the receipt of an earlier, unacknowledged
		// attempt of this batch, so a write could count the batch a second
		// time. Retire the batch without writing it; the caller acknowledges it
		// so that it does not block the batches behind it.
		m.logger.Error("billing_usage_flush_batch_expired", slog.String("batch_id", b.id), slog.Duration("age", age),
			slog.Duration("max_age", FlushBatchMaxAge), slog.Duration("receipt_retention", FlushReceiptRetention),
			slog.Int("counters", len(b.counts)),
			slog.String("detail", "the batch was discarded because its receipt may have been purged; its usage is lost if the first attempt did not commit"))
		return nil
	}
	var moved []counterKey
	var sealedBefore time.Time
	duplicate := false
	err := m.db.InTx(ctx, func(tx pgx.Tx) error {
		var err error
		if sealedBefore, err = lockSealStateShared(ctx, tx); err != nil {
			return err
		}
		fresh, err := insertFlushReceipt(ctx, tx, b.id, m.now())
		if err != nil {
			return err
		}
		if !fresh {
			duplicate = true
			return nil
		}
		moved, err = addCounters(ctx, tx, sealedBefore, b.counts)
		return err
	})
	if err != nil {
		add(m.metrics.flushFailures)
		m.logger.Warn("billing_usage_flush_failed", slog.String("batch_id", b.id), slog.Int("counters", len(b.counts)), slog.Any("error", err))
		return err
	}
	if duplicate {
		m.logger.Warn("billing_usage_flush_batch_already_applied", slog.String("batch_id", b.id), slog.Int("counters", len(b.counts)))
		return nil
	}
	for _, k := range moved {
		m.logger.Warn("billing_usage_late_count_moved", slog.String("organization_id", k.org), slog.String("meter", MeterID(k.meter)),
			slog.Time("window_start", k.windowStart()), slog.Time("moved_to_window_start", sealedBefore), slog.Int64("quantity", b.counts[k]))
	}
	m.logger.Debug("billing_usage_flushed", slog.String("batch_id", b.id), slog.Int("counters", len(b.counts)))
	return nil
}

// SampleStorage samples the R2 storage of exported snapshots for the window
// that contains now, once per window across all instances, and reports
// whether this call took the sample.
func (m *Metering) SampleStorage(ctx context.Context) (bool, error) {
	now := m.now()
	window := WindowStart(now)
	var counts map[counterKey]int64
	var moved []counterKey
	sampled := false
	sealedWindow := false
	err := m.db.InTx(ctx, func(tx pgx.Tx) error {
		sealedBefore, err := lockSealStateShared(ctx, tx)
		if err != nil {
			return err
		}
		// A seal that committed after the window was computed (a delayed
		// sample) closed this window. A sample taken now would add its
		// quantity to the oldest open window, which another sample of that
		// window also fills, so the storage would count twice there.
		if window.Before(sealedBefore) {
			sealedWindow = true
			return nil
		}
		tag, err := tx.Exec(ctx, "INSERT INTO usage_storage_samples (window_start, sample_time) VALUES ($1, $2) ON CONFLICT (window_start) DO NOTHING", window, now)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		sampled = true
		if counts, err = storageCounts(ctx, tx, window); err != nil {
			return err
		}
		moved, err = addCounters(ctx, tx, sealedBefore, counts)
		return err
	})
	if err != nil {
		m.logger.Warn("billing_storage_sample_failed", slog.Time("window_start", window), slog.Any("error", err))
		return false, err
	}
	m.sampled.Store(window.Unix())
	if sealedWindow {
		m.logger.Warn("billing_storage_sample_skipped", slog.Time("window_start", window), slog.String("cause", "the window was sealed before the sample took the seal lock"))
		return false, nil
	}
	if !sampled {
		return false, nil
	}
	for k, v := range counts {
		m.logger.Debug("billing_storage_sampled", slog.String("organization_id", k.org), slog.String("meter", MeterID(k.meter)),
			slog.Time("window_start", k.windowStart()), slog.Int64("quantity", v))
	}
	for _, k := range moved {
		m.logger.Warn("billing_usage_late_count_moved", slog.String("organization_id", k.org), slog.String("meter", MeterID(k.meter)),
			slog.Time("window_start", k.windowStart()), slog.String("cause", "the window was already sealed"))
	}
	m.logger.Info("billing_storage_sample_taken", slog.Time("window_start", window), slog.Int("organizations", len(counts)))
	return true, nil
}

// Seal seals every window that ended at least one minute ago: it moves the
// counters of those windows to the usage outbox with their amounts and
// returns the number of outbox rows it wrote. A window with a quantity of 0
// produces no row.
func (m *Metering) Seal(ctx context.Context) (int, error) {
	now := m.now()
	cutoff := sealCutoff(now)
	var sealed []outboxRow
	var conflicts map[counterKey]bool
	var unknown []counterKey
	err := m.db.InTx(ctx, func(tx pgx.Tx) error {
		sealed, conflicts, unknown = nil, nil, nil
		var sealedBefore time.Time
		if err := tx.QueryRow(ctx, "SELECT sealed_before FROM usage_seal_state WHERE singleton FOR UPDATE").Scan(&sealedBefore); err != nil {
			return err
		}
		if !cutoff.After(sealedBefore) {
			return nil
		}
		rows, err := tx.Query(ctx, "DELETE FROM usage_counters WHERE window_start < $1 RETURNING organization_id::text, meter, window_start, quantity", cutoff)
		if err != nil {
			return err
		}
		keep := map[counterKey]int64{}
		for rows.Next() {
			var r outboxRow
			var meter int16
			if err := rows.Scan(&r.org, &meter, &r.windowStart, &r.quantity); err != nil {
				rows.Close()
				return err
			}
			r.meter, r.windowStart = ownsandv1.BillingMeter(meter), r.windowStart.UTC()
			if r.quantity <= 0 {
				continue
			}
			amount, err := Amount(r.meter, r.quantity)
			if err != nil {
				// A meter that this release does not know (for example a row
				// written by a newer release before a rollback) stays in the
				// counters until a release that knows it seals it.
				k := counterKey{org: r.org, meter: r.meter, window: r.windowStart.Unix()}
				keep[k] = r.quantity
				unknown = append(unknown, k)
				continue
			}
			r.amount = amount
			sealed = append(sealed, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if conflicts, err = insertOutbox(ctx, tx, sealed, now); err != nil {
			return err
		}
		// A row that is already in the outbox keeps its amount; the count
		// moves to the oldest open window instead of being lost.
		late := map[counterKey]int64{}
		for _, r := range sealed {
			if k := (counterKey{org: r.org, meter: r.meter, window: r.windowStart.Unix()}); conflicts[k] {
				late[k] = r.quantity
			}
		}
		if _, err := addCounters(ctx, tx, cutoff, late); err != nil {
			return err
		}
		if len(keep) > 0 {
			// Re-insert below the cutoff on purpose: addCounters would move
			// these counts, which no amount can be computed for, to the open
			// window.
			if _, err := addCounters(ctx, tx, time.Unix(0, 0), keep); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, "UPDATE usage_seal_state SET sealed_before = $1 WHERE singleton", cutoff)
		return err
	})
	if err != nil {
		m.logger.Warn("billing_usage_seal_failed", slog.Time("sealed_before", cutoff), slog.Any("error", err))
		return 0, err
	}
	n := 0
	for _, r := range sealed {
		k := counterKey{org: r.org, meter: r.meter, window: r.windowStart.Unix()}
		if conflicts[k] {
			m.logger.Error("billing_usage_seal_conflict", slog.String("organization_id", r.org), slog.String("meter", MeterID(r.meter)),
				slog.Time("window_start", r.windowStart), slog.Int64("quantity", r.quantity), slog.Time("moved_to_window_start", cutoff))
			continue
		}
		n++
		add(m.metrics.sealedRows, attribute.String("meter", MeterID(r.meter)))
		m.logger.Info("billing_usage_sealed", slog.String("organization_id", r.org), slog.String("meter", MeterID(r.meter)),
			slog.Time("window_start", r.windowStart), slog.Int64("quantity", r.quantity), slog.Int64("amount_usd_micros", r.amount))
	}
	for _, k := range unknown {
		m.logger.Error("billing_usage_unknown_meter", slog.String("organization_id", k.org), slog.Int("meter", int(k.meter)), slog.Time("window_start", k.windowStart()))
	}
	return n, nil
}

// Report sends the due unreported outbox rows of the OwnSand meters to
// Delino Accounts in batches of at most MaxReportBatch until none is due, a
// batch fails or this pass no longer holds the lease. A failed batch is
// retried with exponential back-off. The pass captures the lease epoch when it
// starts and checks it immediately before each batch RPC: a pass whose epoch
// ended, because the instance lost the lease or lost and acquired it again,
// ends without an error and sends no later batch, and it leaves the unsent
// rows due with their attempts and next attempt time unchanged for the next
// pass. A batch RPC that has already started finishes, and its
// acknowledgement or retry handling applies.
func (m *Metering) Report(ctx context.Context) error {
	if m.client == nil {
		return ErrReportingDisabled
	}
	m.reportMu.Lock()
	defer m.reportMu.Unlock()
	// A pass belongs to the lease period in which it started. A later period
	// of the same instance has its own pass, which the acquisition wakes. The
	// epoch is captured before the diagnostic read, which can block while the
	// lease changes.
	epoch, _ := m.ownership()
	m.logUnsupportedOutbox(ctx)
	for {
		rows, err := dueRows(ctx, m.db.Pool, m.now(), MaxReportBatch)
		if err != nil {
			if ctx.Err() == nil {
				m.logger.Warn("billing_usage_report_load_failed", slog.Any("error", err))
			}
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		if !m.leaseContinues(epoch) {
			m.logger.Info("billing_usage_report_lease_lost", slog.Int("skipped_due_rows", len(rows)))
			return nil
		}
		if err := m.reportBatch(ctx, rows, epoch); err != nil {
			return err
		}
		if len(rows) < MaxReportBatch {
			return nil
		}
	}
}

// leaseContinues reports whether this instance holds the lease in the epoch
// that a report pass started in.
func (m *Metering) leaseContinues(epoch uint64) bool {
	current, held := m.ownership()
	return held && current == epoch
}

// reportBatch sends rows. A report that accounts-api rejects because the
// balance would fall below its minimum is deferred alone (see rejectedIndex);
// the rows after it are sent again in a new request without it, so one
// account at its lower bound does not hold back the other accounts.
func (m *Metering) reportBatch(ctx context.Context, rows []outboxRow, epoch uint64) error {
	for len(rows) > 0 {
		rejected, err := m.sendBatch(ctx, rows)
		if err != nil {
			return err
		}
		if rejected < 0 {
			return nil
		}
		rows = rows[rejected+1:]
		if len(rows) > 0 && !m.leaseContinues(epoch) {
			m.logger.Info("billing_usage_report_lease_lost", slog.Int("skipped_due_rows", len(rows)))
			return nil
		}
	}
	return nil
}

// sendBatch makes one ReportUsage request for rows. It returns the index of
// a row that accounts-api rejected for the balance lower bound, after it
// acknowledged the rows before that index and deferred that row, or -1.
func (m *Metering) sendBatch(ctx context.Context, rows []outboxRow) (int, error) {
	req := &accountsv1.ReportUsageRequest{Reports: make([]*accountsv1.UsageReport, len(rows))}
	for i, r := range rows {
		req.Reports[i] = &accountsv1.UsageReport{
			Service: ServiceID, OrganizationId: r.org, Meter: AccountsMeter(r.meter),
			WindowStart: timestamppb.New(r.windowStart), Quantity: r.quantity, AmountUsdMicros: r.amount,
		}
	}
	resp, err := m.client.ReportUsage(ctx, connect.NewRequest(req))
	if err == nil {
		err = checkResults(req.Reports, resp.Msg.GetResults())
	}
	if err != nil {
		if ctx.Err() != nil {
			return -1, err
		}
		if index, ok := rejectedIndex(err, len(rows)); ok {
			return index, m.deferRejected(ctx, rows, index, err)
		}
		// The pass ends with the request error either way; recordFailure logs
		// a retry update that did not persist.
		_ = m.recordFailure(ctx, rows, err)
		return -1, err
	}
	now := m.now()
	acknowledged, err := m.markReported(ctx, rows, now)
	if err != nil {
		// accounts-api accepted the reports; the next attempt is a duplicate
		// that deducts nothing again.
		m.logger.Warn("billing_usage_report_mark_failed", slog.Int("reports", len(rows)), slog.Any("error", err))
		// The accepted statuses can still be applied in separate transactions.
		m.statuses.ApplyReportStatuses(ctx, resp.Msg.GetStatuses())
		return -1, err
	}
	for _, ack := range acknowledged {
		i := ack.ReportNumber - 1
		res := resp.Msg.GetResults()[i]
		result := resultCharged
		switch {
		case res.GetDuplicate():
			result = resultDuplicate
		case res.GetUnattributed():
			result = resultUnattributed
		}
		m.recordAcknowledged(rows[i], result, res.GetBillingAccountId(), ack.Attempt)
	}
	m.statuses.ApplyReportStatuses(ctx, resp.Msg.GetStatuses())
	_ = m.RefreshMetrics(ctx)
	return -1, nil
}

// recordAcknowledged emits the success telemetry of one row that this attempt
// acknowledged: one count of reports_total and one billing_usage_reported
// event. billingAccountID is empty when accounts-api supplied no result for
// the row.
func (m *Metering) recordAcknowledged(r outboxRow, result, billingAccountID string, attempt int) {
	add(m.metrics.reports, attribute.String("result", result))
	m.logger.Info("billing_usage_reported", slog.String("organization_id", r.org), slog.String("meter", MeterID(r.meter)),
		slog.Time("window_start", r.windowStart), slog.Int64("quantity", r.quantity), slog.Int64("amount_usd_micros", r.amount),
		slog.String("result", result), slog.String("billing_account_id", billingAccountID), slog.Int("attempt", attempt))
}

// acknowledgement is the position of an acknowledged row in the request
// (starting at 1) with the attempt number that the outbox stored for it.
type acknowledgement struct {
	ReportNumber int
	Attempt      int
}

// markReported marks the unreported rows as reported at now. It returns the
// request position with the stored attempt: a previous holder's response can
// arrive after another holder has updated some rows.
func (m *Metering) markReported(ctx context.Context, rows []outboxRow, now time.Time) ([]acknowledgement, error) {
	orgs, meters, windows := rowKeys(rows)
	updated, err := m.db.Pool.Query(ctx, `UPDATE usage_outbox o SET report_time = $4, attempts = o.attempts + 1
		FROM unnest($1::uuid[], $2::smallint[], $3::timestamptz[]) WITH ORDINALITY AS t(org, meter, w, report_number)
		WHERE o.organization_id = t.org AND o.meter = t.meter AND o.window_start = t.w AND o.report_time IS NULL
		RETURNING t.report_number, o.attempts`,
		orgs, meters, windows, now)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(updated, pgx.RowToStructByPos[acknowledgement])
}

// rejectedIndex returns the zero-based index of the report that accounts-api
// rejected with failed_precondition and a UsageReportRejection detail whose
// reason is BALANCE_BELOW_MINIMUM (the deduction would take the balance of
// the billing account below its minimum). For that reason only, accounts-api
// applied the reports before that index and none after it, and the rejected
// report left no trace, so only that report needs a later retry. ok is false
// for every other error, for an unspecified or unrecognized reason (the
// contract does not name the applied reports, so none may be acknowledged)
// and for an index outside the request.
func rejectedIndex(err error, reports int) (int, bool) {
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeFailedPrecondition {
		return 0, false
	}
	for _, detail := range connectErr.Details() {
		value, derr := detail.Value()
		if derr != nil {
			continue
		}
		if rejection, ok := value.(*accountsv1.UsageReportRejection); ok {
			if rejection.GetReason() != accountsv1.UsageReportRejectionReason_USAGE_REPORT_REJECTION_REASON_BALANCE_BELOW_MINIMUM {
				return 0, false
			}
			index := int(rejection.GetReportIndex())
			return index, index >= 0 && index < reports
		}
	}
	return 0, false
}

// deferRejected handles a report that accounts-api rejected for the balance
// lower bound: it acknowledges the rows before it, which accounts-api
// committed, counts and logs each row that this update acknowledged with the
// unavailable result (the rejection carries no per-row Accounts result), and
// records a failure with the bounded back-off only for the rejected row. The row keeps its key, quantity and amount and is never
// deleted unreported, so it is sent again after the back-off, and accounts-api
// accepts it once credit restores headroom. It returns an error when the prefix
// acknowledgement or the retry update does not persist, which ends the pass: a
// rejected row without a stored back-off is still due and would be selected
// again immediately.
func (m *Metering) deferRejected(ctx context.Context, rows []outboxRow, index int, cause error) error {
	// The rejected request failed whatever happens to the prefix
	// acknowledgement, so it is counted before that update can end the pass.
	m.countFailure(cause)
	acknowledged := 0
	if index > 0 {
		acks, err := m.markReported(ctx, rows[:index], m.now())
		if err != nil {
			// The next attempt returns those reports as duplicates.
			m.logger.Warn("billing_usage_report_mark_failed", slog.Int("reports", index), slog.Any("error", err))
			return err
		}
		// Count only the rows that this update acknowledged. A row that
		// another lease holder acknowledged first is not in acks. The
		// rejection carries no per-row Accounts result for these rows.
		acknowledged = len(acks)
		for _, ack := range acks {
			m.recordAcknowledged(rows[ack.ReportNumber-1], resultUnavailable, "", ack.Attempt)
		}
	}
	r := rows[index]
	m.logger.Warn("billing_usage_report_rejected", slog.String("organization_id", r.org), slog.String("meter", MeterID(r.meter)),
		slog.Time("window_start", r.windowStart), slog.Int64("quantity", r.quantity), slog.Int64("amount_usd_micros", r.amount),
		slog.Int("report_index", index), slog.Int("acknowledged_before", acknowledged))
	if err := m.storeRetry(ctx, rows[index:index+1], cause); err != nil {
		return err
	}
	_ = m.RefreshMetrics(ctx)
	return nil
}

// checkResults checks that accounts-api returned one result per report, in
// request order, with the echoed key. The echoed window start must be present
// and a valid timestamp: AsTime reads a missing timestamp as the Unix epoch
// and normalizes out-of-range nanoseconds, so comparing it unchecked could
// accept a malformed echo as the reported window.
func checkResults(reports []*accountsv1.UsageReport, results []*accountsv1.UsageReportResult) error {
	if len(results) != len(reports) {
		return fmt.Errorf("accounts-api returned %d results for %d reports", len(results), len(reports))
	}
	for i, rep := range reports {
		res := results[i]
		if res.GetService() != rep.GetService() || res.GetOrganizationId() != rep.GetOrganizationId() || res.GetMeter() != rep.GetMeter() ||
			!echoesWindowStart(res.GetWindowStart(), rep.GetWindowStart()) {
			return fmt.Errorf("accounts-api result %d does not match its report", i)
		}
	}
	return nil
}

// echoesWindowStart reports whether echoed is a present, valid timestamp that
// equals the reported window start.
func echoesWindowStart(echoed, reported *timestamppb.Timestamp) bool {
	if echoed == nil || echoed.CheckValid() != nil || reported.CheckValid() != nil {
		return false
	}
	return echoed.AsTime().Equal(reported.AsTime())
}

// countFailure counts one failed ReportUsage request by the Connect code of
// its cause.
func (m *Metering) countFailure(cause error) {
	add(m.metrics.reportFailures, attribute.String("code", connect.CodeOf(cause).String()))
}

// recordFailure counts a failed report of rows and stores their next attempt.
// It logs and returns an error of the retry update.
func (m *Metering) recordFailure(ctx context.Context, rows []outboxRow, cause error) error {
	m.countFailure(cause)
	return m.storeRetry(ctx, rows, cause)
}

// storeRetry stores the next attempt of the rows of a failed report with the
// bounded back-off. The caller has already counted the failed request. It logs
// and returns an error of the retry update.
func (m *Metering) storeRetry(ctx context.Context, rows []outboxRow, cause error) error {
	code := connect.CodeOf(cause).String()
	now := m.now()
	maxDelay := m.timing.BackoffMax
	delay := min(m.timing.BackoffMin, maxDelay)
	deadlines := []time.Time{now.Add(delay)}
	for delay > 0 && delay < maxDelay {
		delay += min(delay, maxDelay-delay)
		deadlines = append(deadlines, now.Add(delay))
	}

	// Index the deadlines by the attempt being stored on the current row.
	// Another lease holder can finish its RPC after these rows were loaded.
	orgs, meters, windows := rowKeys(rows)
	updated, err := m.db.Pool.Query(ctx, `UPDATE usage_outbox o
		SET attempts = o.attempts + 1,
		    next_attempt_time = ($4::timestamptz[])[GREATEST(1, LEAST(o.attempts + 1, cardinality($4::timestamptz[])))]
		FROM unnest($1::uuid[], $2::smallint[], $3::timestamptz[]) AS t(org, meter, w)
		WHERE o.organization_id = t.org AND o.meter = t.meter AND o.window_start = t.w AND o.report_time IS NULL
		RETURNING o.organization_id::text, o.meter, o.window_start, o.attempts, o.next_attempt_time`,
		orgs, meters, windows, deadlines)
	type retry struct {
		Org         string
		Meter       ownsandv1.BillingMeter
		WindowStart time.Time
		Attempt     int
		Next        time.Time
	}
	var retries []retry
	if err == nil {
		retries, err = pgx.CollectRows(updated, pgx.RowToStructByPos[retry])
	}
	if err != nil {
		m.logger.Warn("billing_usage_report_retry_store_failed", slog.Int("reports", len(rows)), slog.Any("error", err))
		return err
	}
	for _, r := range retries {
		m.logger.Warn("billing_usage_report_failed", slog.String("organization_id", r.Org), slog.String("meter", MeterID(r.Meter)),
			slog.Time("window_start", r.WindowStart.UTC()), slog.Int("attempt", r.Attempt), slog.String("code", code),
			slog.String("error", cause.Error()), slog.Time("next_attempt_time", r.Next))
	}
	return nil
}

// nextDue returns the earliest next attempt time of an unreported row of a
// supported meter (a row of another meter is never reported, so it must not
// keep the reporter waking up).
func (m *Metering) nextDue(ctx context.Context) (time.Time, bool, error) {
	var due *time.Time
	if err := m.db.Pool.QueryRow(ctx,
		"SELECT min(next_attempt_time) FROM usage_outbox WHERE report_time IS NULL AND meter = ANY($1::smallint[])", supportedMeters()).Scan(&due); err != nil {
		return time.Time{}, false, err
	}
	if due == nil {
		return time.Time{}, false, nil
	}
	return *due, true, nil
}

// OutboxStats returns the number of unreported outbox rows of a supported
// meter and the start of the oldest such window. Rows of another meter value
// are counted by unsupportedOutbox instead, so they do not raise the report
// lag that no report can lower.
func (m *Metering) OutboxStats(ctx context.Context) (int64, *time.Time, error) {
	var depth int64
	var oldest *time.Time
	err := m.db.Pool.QueryRow(ctx, "SELECT count(*), min(window_start) FROM usage_outbox WHERE report_time IS NULL AND meter = ANY($1::smallint[])",
		supportedMeters()).Scan(&depth, &oldest)
	return depth, oldest, err
}

// unsupportedOutbox returns the number of unreported outbox rows whose meter
// is not an OwnSand meter, the start of the oldest such window and the
// distinct meter values.
func (m *Metering) unsupportedOutbox(ctx context.Context) (int64, *time.Time, []int16, error) {
	var count int64
	var oldest *time.Time
	var meters []int16
	err := m.db.Pool.QueryRow(ctx, `SELECT count(*), min(window_start), COALESCE(array_agg(DISTINCT meter), '{}'::smallint[])
		FROM usage_outbox WHERE report_time IS NULL AND NOT (meter = ANY($1::smallint[]))`, supportedMeters()).Scan(&count, &oldest, &meters)
	return count, oldest, meters, err
}

// logUnsupportedOutbox logs the unreported rows that the reporter skips
// because their meter is not an OwnSand meter. The rows stay in the outbox
// unchanged, so a later version that supports the meter can report them.
// Report calls it once per pass, which rate-limits the record.
func (m *Metering) logUnsupportedOutbox(ctx context.Context) {
	count, oldest, meters, err := m.unsupportedOutbox(ctx)
	if err != nil || count == 0 {
		return
	}
	attrs := []any{slog.Int64("rows", count), slog.Any("meters", meters)}
	if oldest != nil {
		attrs = append(attrs, slog.Time("oldest_window_start", oldest.UTC()))
	}
	m.logger.Error("billing_usage_unknown_meter_unsent", attrs...)
}

// RefreshMetrics updates the outbox depth and report lag gauges.
func (m *Metering) RefreshMetrics(ctx context.Context) error {
	depth, oldest, err := m.OutboxStats(ctx)
	if err != nil {
		return err
	}
	m.metrics.outboxDepth.Record(ctx, depth)
	lag := 0.0
	if oldest != nil {
		if d := m.now().Sub(oldest.Add(WindowLength)); d > 0 {
			lag = d.Seconds()
		}
	}
	m.metrics.reportLag.Record(ctx, lag)
	unsupported, _, _, err := m.unsupportedOutbox(ctx)
	if err != nil {
		return err
	}
	m.metrics.unsupportedDepth.Record(ctx, unsupported)
	return nil
}
