// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
	"github.com/delinoio/mono/servers/ownsand-api/internal/scheduler"
)

// QueueWorker runs one pass at a time. A busy or incompatible device must
// not prevent later requests for other devices from making progress.
func (s *Service) QueueWorker(ctx context.Context) {
	s.placementWorker(ctx, "sandbox_queue_poll_failed", s.pollQueue)
}

// WarmPoolWorker runs separately so that a slow warm reservation cannot
// delay the next priority queue pass.
func (s *Service) WarmPoolWorker(ctx context.Context) {
	s.placementWorker(ctx, "warm_pool_poll_failed", s.pollWarmPools)
}

func (s *Service) placementWorker(ctx context.Context, event string, poll func(context.Context, *lease.Period) error) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			var period *lease.Period
			s.Lease.WhileHeld(func(p *lease.Period) { period = p })
			if period == nil {
				continue
			}
			pass, cancel := period.ContextUntilLoss(ctx)
			if err := poll(pass, period); err != nil && pass.Err() == nil {
				s.Logger.ErrorContext(pass, event, slog.Any("error", err))
			}
			cancel()
		}
	}
}

type queueEntry struct {
	org, id, device string
	host            pb.HostOs
	arch            pb.Arch
	priority        pb.SandboxPriority
	created         time.Time
	remainder       int16
}

// queueAllocations tracks locked device readings for one organization across
// all pages of a poll. Each request runs in its own transaction. If capacity
// is released between requests, let the next poll offer it to the front of
// the queue first. A nil entry defers that device for the rest of this poll.
type queueAllocations map[string]*pb.DeviceAllocation

func (q queueAllocations) candidates(devices []scheduler.Device) []scheduler.Device {
	return slices.DeleteFunc(devices, func(d scheduler.Device) bool {
		prev, seen := q[d.ID]
		now := d.Allocation
		if seen && (prev == nil || now.GetVcpuTotalCount() < prev.GetVcpuTotalCount() ||
			now.GetMemoryMib() < prev.GetMemoryMib() || now.GetDiskGib() < prev.GetDiskGib() ||
			now.GetMacosGuestCount() < prev.GetMacosGuestCount()) {
			q[d.ID] = nil
			return true
		}
		q[d.ID] = now
		return false
	})
}

func (s *Service) pollQueue(ctx context.Context, period *lease.Period) error {
	// Use a stable cursor: reservations and cancellations remove rows between
	// pages. Release the query connection before opening each transaction.
	const pageSize = 100
	var cursor *queueEntry
	var org string
	var allocations queueAllocations
	for {
		query := `SELECT organization_id::text, sandbox_id::text, COALESCE(requested_device_id::text,''),
			requested_host_os, requested_arch, priority, create_time, create_time_ns_remainder
			FROM sandboxes WHERE agent_state = 8`
		args := []any{pageSize}
		if cursor != nil {
			query += ` AND (organization_id, -priority, create_time, create_time_ns_remainder, sandbox_id) > ($2,$3,$4,$5,$6)`
			args = append(args, cursor.org, -int16(cursor.priority), cursor.created, cursor.remainder, cursor.id)
		}
		rows, err := s.DB.Pool.Query(ctx, query+` ORDER BY organization_id, priority DESC, create_time, create_time_ns_remainder, sandbox_id LIMIT $1`, args...)
		if err != nil {
			return err
		}
		page, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (queueEntry, error) {
			var e queueEntry
			err := row.Scan(&e.org, &e.id, &e.device, &e.host, &e.arch, &e.priority, &e.created, &e.remainder)
			return e, err
		})
		if err != nil {
			return err
		}
		for _, e := range page {
			if err := ctx.Err(); err != nil {
				return err
			}
			if e.org != org {
				org = e.org
				allocations = make(queueAllocations)
			}
			item, cancel := period.Context(ctx)
			err := s.tryQueuedSandbox(item, period, e, allocations)
			cancel()
			if err != nil && ctx.Err() == nil {
				s.Logger.WarnContext(ctx, "sandbox_queue_attempt_failed", slog.String("organization_id", e.org), slog.String("sandbox_id", e.id), slog.Any("error", err))
			}
		}
		if len(page) < pageSize {
			return nil
		}
		cursor = &page[len(page)-1]
	}
}

func (s *Service) tryQueuedSandbox(ctx context.Context, period *lease.Period, e queueEntry, allocations queueAllocations) error {
	var reserved *sandboxRow
	var placement sandboxPlacement
	var src *resolvedSource
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := lockOrganizationShare(ctx, tx, e.org); err != nil {
			return err
		}
		// Only lock an unassigned row before locking devices. Device reports
		// and removal never touch this row until the reservation commits.
		sb, err := scanSandbox(tx.QueryRow(ctx, sandboxPointLookup+" AND s.agent_state = 8 FOR UPDATE OF s", e.org, e.id))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		deadline := *sb.QueueDeadline
		maxTTLFirst := sb.MaxDeadline != nil && sb.MaxDeadline.Before(deadline)
		if maxTTLFirst {
			deadline = *sb.MaxDeadline
		}
		if s.now().Before(deadline) {
			if err := s.checkBilling(ctx, tx, e.org, restrictWhenBlocked); err != nil {
				if connect.CodeOf(err) == connect.CodeResourceExhausted {
					return nil
				}
				return err
			}
			if sb.ResolvedSnapshotID != "" {
				// Pin the snapshot resolved at enqueue, even if the template
				// has changed. placeSandbox refreshes its copies after locking.
				src = &resolvedSource{snapshotID: sb.ResolvedSnapshotID}
			}
			req := scheduler.Request{
				VCPUCount: sb.VCPUCount, MemoryMiB: sb.MemoryMiB, DiskGiB: sb.DiskGiB, GuestOS: sb.GuestOS,
				NetworkMode: sb.NetworkMode, BaseImage: sb.SourceBaseImage, AllowTestRuntime: s.AllowTestRuntimePlacement,
				DeviceID: e.device, HostOS: e.host, Arch: e.arch,
			}
			placement, err = s.placeSandbox(ctx, tx, e.org, sb.MachineLineage, req, src, false, allocations)
			if len(placement.evict) > 0 {
				if err := s.checkBilling(ctx, tx, e.org, restrictWhenBlocked); err != nil {
					if connect.CodeOf(err) == connect.CodeResourceExhausted {
						return nil
					}
					return err
				}
				if err := s.drainWarm(ctx, tx, e.org, placement.evict, true); err != nil {
					return err
				}
				if !s.now().Before(*sb.QueueDeadline) || (sb.MaxDeadline != nil && !s.now().Before(*sb.MaxDeadline)) {
					return errWarmWorkStale
				}
				return fenceWarmWork(ctx, tx, period)
			}
			var refusal *scheduler.Error
			if errors.As(err, &refusal) || connect.CodeOf(err) == connect.CodeFailedPrecondition || connect.CodeOf(err) == connect.CodeNotFound {
				return nil
			}
			if err != nil {
				return err
			}
			if placement.conn == nil {
				return nil
			}
			// The device locks may have waited across a billing change.
			if err := s.checkBilling(ctx, tx, e.org, restrictWhenBlocked); err != nil {
				if connect.CodeOf(err) == connect.CodeResourceExhausted {
					return nil
				}
				return err
			}
		}
		// Check ownership and the deadline after all potentially blocking
		// locks. A lease handover cannot commit through this shared lock.
		expiry, err := period.LockRow(ctx, tx)
		if err != nil || expiry.IsZero() {
			return err
		}
		var valid bool
		if err := tx.QueryRow(ctx, "SELECT clock_timestamp() < $1", expiry).Scan(&valid); err != nil || !valid {
			return err
		}
		now := s.now()
		if !now.Before(deadline) {
			if maxTTLFirst {
				return s.endSandboxTx(ctx, tx, sb, pb.SandboxState_SANDBOX_STATE_DELETED, pb.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED, auth.SystemPrincipal)
			}
			return s.endSandboxTx(ctx, tx, sb, pb.SandboxState_SANDBOX_STATE_FAILED, pb.SandboxEndReason_SANDBOX_END_REASON_QUEUE_EXPIRED, auth.SystemPrincipal)
		}
		if placement.conn == nil {
			return nil
		}
		idle, ns := db.SplitTimestamp(now.Add(sb.IdleTTL))
		if _, err := tx.Exec(ctx, `UPDATE sandboxes SET agent_state=1, device_id=$2, host_os=$3, arch=$4,
			idle_deadline=$5, idle_deadline_ns_remainder=$6, idle_deadline_precision_write=NOT idle_deadline_precision_write
			WHERE sandbox_id=$1`, e.id, placement.DeviceID, int16(placement.hostOS), int16(placement.arch), idle, ns); err != nil {
			return err
		}
		reserved, err = loadSandbox(ctx, tx, e.org, e.id, false)
		return err
	})
	if err == nil && len(placement.evict) > 0 {
		s.notify()
	}
	if reserved == nil {
		return err
	}
	if err != nil {
		if !db.CommitRejected(err) {
			s.failCreateSendNotQueued(ctx, placement.conn, commandInfo{kind: cmdCreateSandbox, orgID: e.org, sandboxID: e.id}, err)
		}
		return err
	}
	_, err = s.dispatchCreate(ctx, reserved, placement, src)
	return err
}
