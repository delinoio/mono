// SPDX-License-Identifier: FSL-1.1-ALv2

// Package billing holds the prepaid credit logic of accounts-api
// (docs/servers-accounts-api-foundation.md, Payments and credits, Polar
// webhook and Emails): the credit ledger with FIFO grants and debt, the
// Polar subscription, manual and automatic top-ups, the Polar webhook,
// billing notifications and the background worker.
//
// Concurrency: every change of the credit of a billing account locks the
// billing account row first (SELECT ... FOR UPDATE), so changes of one
// billing account serialize and billing_accounts.balance_usd_micros stays
// equal to the ledger in the same transaction.
package billing

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/accounts-api/internal/db"
	"github.com/delinoio/mono/servers/accounts-api/internal/directory"
	"github.com/delinoio/mono/servers/accounts-api/internal/email"
	"github.com/delinoio/mono/servers/accounts-api/internal/metrics"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
)

// Config holds the dependencies and the Polar product IDs.
type Config struct {
	DB        *db.DB
	Polar     *polar.Client
	Directory directory.Directory
	Email     email.Sender
	Metrics   *metrics.Metrics
	Logger    *slog.Logger
	// Now is the business clock; nil selects time.Now.
	Now func() time.Time
	// WebhookSecret is the signing key of the Polar webhook endpoint.
	// Secret: never log it.
	WebhookSecret polar.WebhookSecret
	// SubscriptionProductID is the Polar product of the $10/month
	// subscription.
	SubscriptionProductID string
	// TopUpProductID is the Polar product of top-up charges.
	TopUpProductID string
	// WebOrigin is the origin of the web app, for links in emails.
	WebOrigin string
}

// Service is the billing logic. It is safe for concurrent use.
type Service struct {
	db                    *db.DB
	polar                 *polar.Client
	directory             directory.Directory
	email                 email.Sender
	metrics               *metrics.Metrics
	logger                *slog.Logger
	now                   func() time.Time
	webhookSecret         polar.WebhookSecret
	subscriptionProductID string
	topUpProductID        string
	webOrigin             string

	// providerCallTimeout and outcomeTimeout are the deadlines of the Polar
	// call of a top-up and of the transaction that records its outcome. They
	// are fields so that tests can shorten them.
	providerCallTimeout time.Duration
	outcomeTimeout      time.Duration

	// elapsed measures the automatic top-up claim budget using monotonic
	// time. Tests can advance it without changing the business clock.
	autoTopUpBudget            time.Duration
	elapsed                    func() time.Time
	notificationDeliveryBudget time.Duration
	// notificationDeliveryContext derives the context that bounds the new
	// delivery work of a worker pass from the pass context and the budget.
	// Tests replace it to end the delivery at a chosen point, independent of
	// how fast the earlier sends run.
	notificationDeliveryContext func(context.Context, time.Duration) (context.Context, context.CancelFunc)

	// pendingReconcileRun serializes local reconciliation runs so they can
	// share a cursor. A waiting run can still stop when its context ends.
	pendingReconcileRun    chan struct{}
	pendingReconcileCursor *string

	// subscriptionCancellationRun serializes the reconciliation of saved
	// subscription cancellations so that its runs share a cursor. The budget
	// bounds the time that one run starts new attempts, and the timeout bounds
	// one attempt. They are fields so that tests can shorten them.
	subscriptionCancellationRun     chan struct{}
	subscriptionCancellationCursor  *string
	subscriptionCancellationBudget  time.Duration
	subscriptionCancellationTimeout time.Duration

	// accountDeletionReconcileBudget bounds how long one worker pass spends
	// reconciling pending account deletions, and accountDeletionCallTimeout
	// bounds one Logto DeleteUser call. They are fields so tests can shorten
	// them.
	accountDeletionReconcileBudget time.Duration
	accountDeletionCallTimeout     time.Duration

	// wake asks the worker to charge queued automatic top-ups at once.
	wake chan struct{}
	// polarOwnerWake asks the worker to process committed owner sync requests.
	polarOwnerWake chan struct{}

	// manualCharges tracks the manual top-ups that run on a public handler,
	// so that shutdown can wait for a charge that may already be committed
	// (see CreateTopUp and DrainManualTopUps). chargesMu orders admission
	// against the start of the drain: admit never calls Add after the drain
	// has started waiting.
	chargesMu     sync.Mutex
	chargesDrain  bool
	manualCharges sync.WaitGroup
}

// New returns the billing service.
func New(cfg Config) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Service{
		db:                    cfg.DB,
		polar:                 cfg.Polar,
		directory:             cfg.Directory,
		email:                 cfg.Email,
		metrics:               cfg.Metrics,
		logger:                cfg.Logger,
		now:                   cfg.Now,
		webhookSecret:         cfg.WebhookSecret,
		subscriptionProductID: cfg.SubscriptionProductID,
		topUpProductID:        cfg.TopUpProductID,
		webOrigin:             cfg.WebOrigin,

		providerCallTimeout:         providerCallTimeout,
		outcomeTimeout:              topUpOutcomeTimeout,
		autoTopUpBudget:             autoTopUpBudget,
		elapsed:                     time.Now,
		notificationDeliveryBudget:  notificationDeliveryBudget,
		notificationDeliveryContext: context.WithTimeout,
		wake:                        make(chan struct{}, 1),
		polarOwnerWake:              make(chan struct{}, 1),

		pendingReconcileRun: make(chan struct{}, 1),

		subscriptionCancellationRun:     make(chan struct{}, 1),
		subscriptionCancellationBudget:  subscriptionCancellationBudget,
		subscriptionCancellationTimeout: subscriptionCancellationTimeout,

		accountDeletionReconcileBudget: accountDeletionReconcileBudget,
		accountDeletionCallTimeout:     accountDeletionCallTimeout,
	}
}

// Wake asks the worker to process queued automatic top-ups now. Callers of
// Deduct call it after their transaction committed with AutoTopUpQueued.
func (s *Service) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// WakePolarOwnerSync asks the worker to reconcile Polar customer owners.
// Call it only after the transaction that queued the request committed.
func (s *Service) WakePolarOwnerSync() {
	select {
	case s.polarOwnerWake <- struct{}{}:
	default:
	}
}

// admitManualTopUp registers one manual top-up with the shutdown drain and
// returns the function that ends the registration. It fails with an
// unavailable error once the drain has started, so no new top-up can commit
// after the drain stopped waiting for them.
func (s *Service) admitManualTopUp() (func(), error) {
	s.chargesMu.Lock()
	defer s.chargesMu.Unlock()
	if s.chargesDrain {
		return nil, unavailable("the server is shutting down; try again later")
	}
	s.manualCharges.Add(1)
	return s.manualCharges.Done, nil
}

// DrainManualTopUps rejects new manual top-ups and waits until every admitted
// one has returned or ctx is done. A manual top-up that committed its
// charging row runs its Polar call and writes the outcome with deadlines
// that are independent of the HTTP request, so the wait is bounded by
// ManualTopUpDrainTimeout. The caller must run it before it closes the
// database, because the outcome write needs the pool.
func (s *Service) DrainManualTopUps(ctx context.Context) error {
	s.chargesMu.Lock()
	s.chargesDrain = true
	s.chargesMu.Unlock()

	done := make(chan struct{})
	go func() {
		s.manualCharges.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// timestamp returns the current business time at the precision of Postgres.
func (s *Service) timestamp() time.Time {
	return s.now().UTC().Truncate(time.Microsecond)
}

func newID() (string, error) { return uuidv7.NewString() }

// Connect errors returned to RPC callers. Messages never contain payment
// data.
func failedPrecondition(msg string) error {
	return connect.NewError(connect.CodeFailedPrecondition, errors.New(msg))
}

func invalidArgument(msg string) error {
	return connect.NewError(connect.CodeInvalidArgument, errors.New(msg))
}

func alreadyExists(msg string) error {
	return connect.NewError(connect.CodeAlreadyExists, errors.New(msg))
}

func unavailable(msg string) error {
	return connect.NewError(connect.CodeUnavailable, errors.New(msg))
}

func notFound(msg string) error {
	return connect.NewError(connect.CodeNotFound, errors.New(msg))
}

// errAccountMissing is returned when a billing account row does not exist.
var errAccountMissing = errors.New("billing account does not exist")

// isContextErr reports whether err comes from a canceled context.
func isContextErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
