// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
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
	notificationDeliveryBudget = 30 * time.Second
	workerMetricsReserve       = 10 * time.Second
	deliverNotificationsTask   = "deliver_notifications"
)

// workerTask is one background task.
type workerTask struct {
	name string
	run  func(context.Context) error
}

func (s *Service) tasks() []workerTask {
	return []workerTask{
		{"reconcile_pending_account_deletions", s.ReconcilePendingAccountDeletions},
		{"process_auto_top_ups", s.ProcessAutoTopUps},
		{"expire_grants", s.ExpireGrants},
		{"reconcile_pending_adjustments", s.ReconcilePendingAdjustments},
		{"suspend_due_organizations", func(ctx context.Context) error { return s.SuspendDue(ctx, SuspendFilter{}) }},
		{"expire_pending_data_exports", s.expirePendingDataExports},
		{"queue_expiry_notices", s.QueueExpiryNotices},
		{deliverNotificationsTask, s.deliverWorkerNotifications},
		{"refresh_status_metrics", s.RefreshStatusMetrics},
		{"time_out_top_ups", s.TimeOutTopUps},
	}
}

// deliverWorkerNotifications limits new delivery work and leaves time for
// settlement and metrics. At the deadline a recipient write can be in
// progress, followed by a separate write to finish or defer the notice.
func (s *Service) deliverWorkerNotifications(ctx context.Context) error {
	budget := s.notificationDeliveryBudget
	deadline, hasDeadline := ctx.Deadline()
	if hasDeadline {
		budget = min(budget, time.Until(deadline)-2*notificationSettleTimeout-workerMetricsReserve)
	}
	if budget <= 0 {
		if hasDeadline && ctx.Err() != context.Canceled {
			s.logger.WarnContext(ctx, "billing_worker_task_skipped",
				slog.String("task", deliverNotificationsTask),
				slog.String("reason", "insufficient_pass_time"))
		}
		return nil
	}
	deliveryCtx, cancel := s.notificationDeliveryContext(ctx, budget)
	defer cancel()
	return s.DeliverNotifications(deliveryCtx)
}

// RunOnce runs the background tasks until the context ends or every task has
// run once. It logs task failures and reports which work the deadline stops.
func (s *Service) RunOnce(ctx context.Context) {
	s.runOnce(ctx, s.tasks())
}

func (s *Service) runOnce(ctx context.Context, tasks []workerTask) {
	for i, task := range tasks {
		if ctxErr := ctx.Err(); ctxErr != nil {
			if ctxErr == context.DeadlineExceeded {
				s.logWorkerPassTimeout(ctx, "", tasks[i:])
			}
			return
		}
		if err := task.run(ctx); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil && isContextErr(err) {
				if ctxErr == context.DeadlineExceeded {
					s.logWorkerPassTimeout(ctx, task.name, tasks[i+1:])
				}
				return
			}
			s.logger.ErrorContext(ctx, "billing_worker_task_failed",
				slog.String("task", task.name), slog.Any("error", err))
		}
	}
}

func (s *Service) logWorkerPassTimeout(ctx context.Context, interrupted string, skipped []workerTask) {
	names := make([]string, len(skipped))
	for i, task := range skipped {
		names[i] = task.name
	}
	attrs := []slog.Attr{slog.Any("skipped_tasks", names)}
	if interrupted != "" {
		attrs = append(attrs, slog.String("interrupted_task", interrupted))
	}
	s.logger.LogAttrs(ctx, slog.LevelWarn, "billing_worker_pass_timed_out", attrs...)
}

// RunWorker runs the background tasks every interval, and the automatic
// top-ups at once after Wake, until ctx is done. Several server instances
// may run it at the same time: every task locks what it changes. It returns
// after the step in progress has finished.
func (s *Service) RunWorker(ctx context.Context, interval time.Duration) {
	s.runWorker(ctx, interval, s.tasks())
}

func (s *Service) runWorker(ctx context.Context, interval time.Duration, tasks []workerTask) {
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
	pass := func(ctx context.Context) { s.runOnce(ctx, tasks) }
	run(pass)
	for {
		select {
		case <-ctx.Done():
			s.logger.Info("billing_worker_stopped")
			return
		case <-ticker.C:
			run(pass)
		case <-s.wake:
			run(func(ctx context.Context) {
				if err := s.ProcessAutoTopUps(ctx); err != nil && !(isContextErr(err) && ctx.Err() == context.Canceled) {
					s.logger.ErrorContext(ctx, "billing_worker_task_failed",
						slog.String("task", "process_auto_top_ups"), slog.Any("error", err))
				}
			})
		}
	}
}
