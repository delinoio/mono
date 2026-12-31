// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"slices"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
	"github.com/delinoio/mono/servers/ownsand-api/internal/scheduler"
)

var errWarmWorkStale = errors.New("warm pool work is no longer current")

func fenceWarmWork(ctx context.Context, tx pgx.Tx, period *lease.Period) error {
	expiry, err := period.LockRow(ctx, tx)
	if err != nil {
		return err
	}
	var valid bool
	if err := tx.QueryRow(ctx, "SELECT clock_timestamp() < $1", expiry).Scan(&valid); err != nil {
		return err
	}
	if !valid {
		return errWarmWorkStale
	}
	return nil
}

type warmVictim struct{ id, device string }

// drainWarm uses the normal durable delete path. Keep accounting for every
// reservation until the device confirms deletion, including in-flight boots.
func (s *Service) drainWarm(ctx context.Context, tx pgx.Tx, org string, victims []warmVictim, evict bool) error {
	var evictedAt *time.Time
	if evict {
		now := s.now()
		evictedAt = &now
	}
	for _, v := range victims {
		tag, err := tx.Exec(ctx, `UPDATE sandboxes SET delete_pending=true,delete_end_reason=$3,delete_actor_kind=$4,delete_actor_id='',warm_evicted_at=$5
 WHERE organization_id=$1 AND sandbox_id=$2 AND warm_unclaimed AND NOT delete_pending AND agent_state IN (1,2,3) AND `+tryWarmLock,
			org, v.id, int16(pb.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER), int16(auth.SystemPrincipal.Kind), evictedAt)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			continue
		}
		if err := events.Write(ctx, tx, events.Event{Kind: events.KindSandboxDeleteRequested, OrganizationID: org, SandboxID: v.id, DeviceID: v.device}); err != nil {
			return err
		}
	}
	return nil
}

// warmVictims simulates releasing inventory on one eligible device. A
// mismatch, paused device or permanent limit must not cause a drain.
// Account for deletes already in progress before requesting more.
func (s *Service) warmVictims(ctx context.Context, tx pgx.Tx, org, lineage string, req scheduler.Request, devices []scheduler.Device) ([]warmVictim, error) {
	type slot struct {
		warmVictim
		cpu                                         int32
		memory, disk                                int64
		pending, mac, unreported, base, ownsLineage bool
	}
	rows, err := tx.Query(ctx, `SELECT sandbox_id::text,device_id::text,vcpu_count,memory_mib,disk_gib,
 delete_pending OR agent_state=4 AS pending_release,guest_os=2,
 agent_state=1 AND revision_epoch='' AND source_base_image IS NULL,source_base_image IS NOT NULL,
 COALESCE(machine_lineage::text=$2,false)
 FROM sandboxes WHERE organization_id=$1 AND warm_unclaimed AND agent_state IN (1,2,4)
 ORDER BY pending_release DESC, agent_state, sandbox_id`, org, lineage)
	if err != nil {
		return nil, err
	}
	slots, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (slot, error) {
		var v slot
		err := row.Scan(&v.id, &v.device, &v.cpu, &v.memory, &v.disk, &v.pending, &v.mac, &v.unreported, &v.base, &v.ownsLineage)
		return v, err
	})
	if err != nil || len(slots) == 0 {
		return nil, err
	}
	var best []warmVictim
	for _, d := range devices {
		if req.DeviceID != "" && req.DeviceID != d.ID {
			continue
		}
		d.Allocation = proto.CloneOf(d.Allocation)
		d.Capabilities = proto.CloneOf(d.Capabilities)
		d.HostLoad = proto.CloneOf(d.HostLoad)
		d.PendingBaseImageCreates = slices.Clone(d.PendingBaseImageCreates)
		if d.Capabilities == nil {
			continue
		}
		var victims []warmVictim
		for _, v := range slots {
			if v.device != d.ID {
				continue
			}
			if !v.pending {
				victims = append(victims, v.warmVictim)
			}
			memory := scheduler.EffectiveMemoryMiB(d.HostOS, v.memory)
			*d.Allocation.VcpuTotalCount -= int64(v.cpu)
			d.Allocation.MemoryMib -= memory
			d.Allocation.DiskGib -= v.disk
			if v.mac {
				d.Allocation.MacosGuestCount--
			}
			if v.ownsLineage {
				d.MachineIdentifierReserved = false
			}
			if d.HostLoad != nil && d.HostLoad.AvailableMemoryMib != nil {
				*d.HostLoad.AvailableMemoryMib = min(math.MaxInt64-memory, *d.HostLoad.AvailableMemoryMib) + memory
			}
			pending := v.base && slices.ContainsFunc(d.PendingBaseImageCreates, func(c scheduler.PendingCreate) bool { return c.SandboxID == v.id }) &&
				!slices.Contains(d.Capabilities.DiskSetupCompleteSandboxIds, v.id)
			switch {
			case pending:
				d.PendingBaseImageCreates = slices.DeleteFunc(d.PendingBaseImageCreates, func(c scheduler.PendingCreate) bool { return c.SandboxID == v.id })
			case v.unreported:
				d.UnreportedCreatingDiskGiB -= v.disk
			default:
				freed := min(v.disk, int64(math.MaxInt64>>30)) << 30
				d.Capabilities.FreeDiskBytes = min(math.MaxInt64-freed, d.Capabilities.FreeDiskBytes) + freed
			}
			if outcome, _ := scheduler.Evaluate(req, d, s.now()); outcome == scheduler.Eligible {
				if len(victims) == 0 {
					return nil, nil
				}
				if best == nil || len(victims) < len(best) {
					best = victims
				}
				break
			}
		}
	}
	return best, nil
}

func (s *Service) pollWarmPools(ctx context.Context, period *lease.Period) error {
	type key struct{ org, id string }
	var after string
	for {
		rows, err := s.DB.Pool.Query(ctx, `SELECT organization_id::text,warm_pool_id::text FROM warm_pools
 WHERE warm_pool_id>$1 ORDER BY warm_pool_id LIMIT 100`, afterKey(after))
		if err != nil {
			return err
		}
		keys, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (key, error) {
			var k key
			err := row.Scan(&k.org, &k.id)
			return k, err
		})
		if err != nil {
			return err
		}
		for _, k := range keys {
			if err := ctx.Err(); err != nil {
				return err
			}
			item, cancel := period.Context(ctx)
			err := s.reconcilePool(item, period, k.org, k.id)
			cancel()
			if err != nil && ctx.Err() == nil {
				s.Logger.WarnContext(ctx, "warm_pool_reconcile_failed", slog.String("warm_pool_id", k.id), slog.Any("error", err))
			}
			after = k.id
		}
		if len(keys) < 100 {
			return nil
		}
	}
}

// Reserve at most one new VM per pool per pass so that large targets cannot
// monopolize dispatch. Drain all excess inventory in one transaction.
func (s *Service) reconcilePool(ctx context.Context, period *lease.Period, org, id string) error {
	var reserved *sandboxRow
	var placement sandboxPlacement
	var src *resolvedSource
	var drained bool
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := lockOrganizationShare(ctx, tx, org); err != nil {
			return err
		}
		var data []byte
		var deleted bool
		err := tx.QueryRow(ctx, `SELECT configuration,deleted_at IS NOT NULL FROM warm_pools
 WHERE organization_id=$1 AND warm_pool_id=$2 FOR UPDATE SKIP LOCKED`, org, id).Scan(&data, &deleted)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		pool := &pb.WarmPool{}
		if err := proto.Unmarshal(data, pool); err != nil {
			return err
		}
		if !deleted {
			src, err = s.resolveSource(ctx, tx, org, pool.Source)
			if connect.CodeOf(err) == connect.CodeNotFound {
				deleted = true
				if _, err := tx.Exec(ctx, "UPDATE warm_pools SET deleted_at=$2 WHERE warm_pool_id=$1", id, s.now()); err != nil {
					return err
				}
			} else if err != nil {
				return err
			}
		}
		if deleted {
			pool.TargetCount = 0
		}
		rows, err := tx.Query(ctx, `SELECT sandbox_id::text,s.device_id::text,agent_state=3 OR COALESCE(d.state,3)<>1
 FROM sandboxes s LEFT JOIN devices d USING(device_id)
 WHERE warm_pool_id=$1 AND warm_unclaimed AND agent_state IN (1,2,3) AND NOT delete_pending
 ORDER BY agent_state DESC,sandbox_id`, id)
		if err != nil {
			return err
		}
		var keep int32
		var excess []warmVictim
		for rows.Next() {
			var v warmVictim
			var unavailable bool
			if err := rows.Scan(&v.id, &v.device, &unavailable); err != nil {
				rows.Close()
				return err
			}
			if unavailable || !s.supportsWarmClaim(v.device) || keep >= pool.TargetCount {
				excess = append(excess, v)
			} else {
				keep++
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(excess) > 0 {
			drained = true
			if err := s.drainWarm(ctx, tx, org, excess, false); err != nil {
				return err
			}
			return fenceWarmWork(ctx, tx, period)
		}
		if deleted {
			if _, err := tx.Exec(ctx, "DELETE FROM warm_pools WHERE warm_pool_id=$1", id); err != nil {
				return err
			}
			return fenceWarmWork(ctx, tx, period)
		}
		if keep >= pool.TargetCount {
			return nil
		}
		if err := s.checkBilling(ctx, tx, org, restrictWhenBlocked); err != nil {
			if connect.CodeOf(err) == connect.CodeResourceExhausted {
				return nil
			}
			return err
		}
		m := &pb.CreateSandboxRequest{OrganizationId: org, Source: pool.Source, Resources: pool.Resources, Network: pool.Network, Placement: pool.Placement,
			IdleTtl: pool.IdleTtl, MaxTtl: pool.MaxTtl, Labels: pool.Labels, Priority: pb.SandboxPriority_SANDBOX_PRIORITY_LOW}
		req, lineage, err := s.sandboxRequest(m, src)
		if err != nil {
			return err
		}
		placement, err = s.placeSandbox(ctx, tx, org, lineage, req, src, true, nil)
		var refusal *scheduler.Error
		if errors.As(err, &refusal) {
			return nil
		}
		if err != nil || placement.conn == nil {
			return err
		}
		// Allow the immediate caller to retry after an eviction before refilling.
		var waiting bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sandboxes WHERE organization_id=$1 AND
 (agent_state=8 OR warm_evicted_at>$2))`, org, s.now().Add(-10*time.Second)).Scan(&waiting); err != nil || waiting {
			return err
		}
		if err := s.checkBilling(ctx, tx, org, restrictWhenBlocked); err != nil {
			return err
		}
		if err := fenceWarmWork(ctx, tx, period); err != nil {
			return err
		}
		sandboxID := newID()
		if err := insertSandbox(ctx, tx, m, auth.SystemPrincipal, sandboxID, id, s.now(), req, src, lineage, placement, pb.SandboxState_SANDBOX_STATE_CREATING); err != nil {
			return err
		}
		reserved, err = loadSandbox(ctx, tx, org, sandboxID, false)
		return err
	})
	if drained && err == nil {
		s.notify()
	}
	if reserved == nil {
		return err
	}
	if err != nil {
		if !db.CommitRejected(err) {
			s.failCreateSendNotQueued(ctx, placement.conn, commandInfo{kind: cmdCreateSandbox, orgID: org, sandboxID: reserved.ID}, err)
		}
		return err
	}
	_, err = s.dispatchCreate(ctx, reserved, placement, src)
	return err
}
