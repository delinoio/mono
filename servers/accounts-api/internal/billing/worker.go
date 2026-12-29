// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

// DefaultWorkerInterval is the time between two runs of the background
// tasks.
const DefaultWorkerInterval = 30 * time.Second

// workerRunTimeout bounds a periodic pass. Shutdown cancels the pass.
// A committed charge or interrupted notification can still try to record
// its result under a separate deadline.
const workerRunTimeout = 2 * time.Minute

const (
	workerTopUpTimeoutBudget   = 30 * time.Second
	notificationDeliveryBudget = 30 * time.Second
	workerMetricsReserve       = 10 * time.Second
)

// workerTask is one background task.
type workerTask struct {
	name string
	run  func(context.Context) error
}

func (s *Service) tasks() []workerTask {
	return []workerTask{
		{"reconcile_pending_subscription_cancellations", s.reconcilePendingSubscriptionCancellations},
		{"reconcile_pending_account_deletions", s.ReconcilePendingAccountDeletions},
		{"process_auto_top_ups", s.ProcessAutoTopUps},
		{"time_out_top_ups", s.timeOutWorkerTopUps},
		{"expire_grants", s.ExpireGrants},
		{"reconcile_pending_adjustments", s.ReconcilePendingAdjustments},
		{"suspend_due_organizations", func(ctx context.Context) error { return s.SuspendDue(ctx, SuspendFilter{}) }},
		{"queue_expiry_notices", s.QueueExpiryNotices},
		{"deliver_notifications", s.deliverWorkerNotifications},
		{"refresh_status_metrics", s.RefreshStatusMetrics},
		{"reconcile_polar_owners", s.reconcilePolarOwners},
	}
}

// Run the timeout task before credit expiry can block on an account lock.
// Leave at least half of the remaining pass for later tasks.
func (s *Service) timeOutWorkerTopUps(ctx context.Context) error {
	budget := workerTopUpTimeoutBudget
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)/2)
	}
	taskCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	err := s.TimeOutTopUps(taskCtx)
	if isContextErr(err) && taskCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
		s.logger.InfoContext(ctx, "billing_top_up_timeout_budget_spent", slog.Int64("budget_ms", budget.Milliseconds()))
		return nil
	}
	return err
}

// deliverWorkerNotifications limits new delivery work and leaves time for
// settlement and metrics. At the deadline a recipient write can be in
// progress, followed by a separate write to finish or defer the notice.
func (s *Service) deliverWorkerNotifications(ctx context.Context) error {
	budget := s.notificationDeliveryBudget
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)-2*notificationSettleTimeout-workerMetricsReserve)
	}
	if budget <= 0 {
		return nil
	}
	deliveryCtx, cancel := s.notificationDeliveryContext(ctx, budget)
	defer cancel()
	return s.DeliverNotifications(deliveryCtx)
}

// RunOnce runs every background task once. A failed task is logged, and the
// other tasks still run.
func (s *Service) RunOnce(ctx context.Context) {
	for _, task := range s.tasks() {
		if ctx.Err() != nil {
			return
		}
		if err := task.run(ctx); err != nil {
			var cancellations *subscriptionCancellationFailures
			if isContextErr(err) && ctx.Err() != nil && !errors.As(err, &cancellations) {
				return
			}
			s.logger.ErrorContext(ctx, "billing_worker_task_failed",
				slog.String("task", task.name), slog.Any("error", err))
		}
	}
}

// RunWorker runs the background tasks every interval and wakes for committed
// automatic top-ups and Polar owner changes, until ctx is done. Several server instances
// may run it at the same time: every task locks what it changes. It returns
// after the step in progress has finished.
func (s *Service) RunWorker(ctx context.Context, interval time.Duration) {
	if ctx.Err() != nil {
		return
	}
	if interval <= 0 {
		interval = DefaultWorkerInterval
	}
	s.logger.Info("billing_worker_started", slog.Int64("interval_ms", interval.Milliseconds()))
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	run := func(fn func(context.Context)) {
		runCtx, cancel := context.WithTimeout(ctx, workerRunTimeout)
		defer cancel()
		fn(runCtx)
	}
	run(s.RunOnce)
	for {
		select {
		case <-ctx.Done():
			s.logger.Info("billing_worker_stopped")
			return
		case <-ticker.C:
			run(s.RunOnce)
		case <-s.polarOwnerWake:
			run(func(ctx context.Context) {
				if err := s.reconcilePolarOwners(ctx); err != nil && ctx.Err() == nil {
					s.logger.ErrorContext(ctx, "billing_worker_task_failed",
						slog.String("task", "reconcile_polar_owners"), slog.Any("error", err))
				}
			})
		case <-s.wake:
			run(func(ctx context.Context) {
				if err := s.ProcessAutoTopUps(ctx); err != nil && !(isContextErr(err) && ctx.Err() != nil) {
					s.logger.ErrorContext(ctx, "billing_worker_task_failed",
						slog.String("task", "process_auto_top_ups"), slog.Any("error", err))
				}
			})
		}
	}
}
