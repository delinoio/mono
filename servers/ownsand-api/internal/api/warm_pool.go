// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/validate"
	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/prototime"
	"github.com/delinoio/mono/servers/ownsand-api/internal/authz"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
)

// WarmPoolHandler manages ordinary organization inventory.
type WarmPoolHandler struct{ *Service }

const poolSelect = `SELECT p.configuration,
 (SELECT count(*) FROM sandboxes s JOIN devices d USING(device_id)
 WHERE s.warm_pool_id=p.warm_pool_id AND s.warm_unclaimed AND NOT s.delete_pending AND s.agent_state=2 AND d.state=1),
 (SELECT count(*) FROM sandboxes s WHERE s.warm_pool_id=p.warm_pool_id AND s.warm_unclaimed AND NOT s.delete_pending AND s.agent_state=1)
 FROM warm_pools p WHERE p.organization_id=$1 AND p.deleted_at IS NULL`

func scanPool(row pgx.Row) (*pb.WarmPool, error) {
	var data []byte
	var ready, creating int32
	if err := row.Scan(&data, &ready, &creating); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errNotFound("warm pool")
		}
		return nil, err
	}
	pool := &pb.WarmPool{}
	if err := proto.Unmarshal(data, pool); err != nil {
		return nil, err
	}
	pool.ReadyCount, pool.CreatingCount = ready, creating
	return pool, nil
}

func validatePoolSettings(p *pb.WarmPool) error {
	if p.TargetCount < 0 || p.TargetCount > 50 {
		return errInvalidf("target_count must be between 0 and 50")
	}
	if err := validate.TTL(p.IdleTtl, p.MaxTtl); err != nil {
		return errInvalid(err)
	}
	if err := validate.Labels(p.Labels); err != nil {
		return errInvalid(err)
	}
	return nil
}

func (h WarmPoolHandler) CreateWarmPool(ctx context.Context, req *connect.Request[pb.CreateWarmPoolRequest]) (*connect.Response[pb.CreateWarmPoolResponse], error) {
	m := req.Msg
	actor, _, err := h.authorize(ctx, h.DB.Pool, m.OrganizationId, authz.ActionUseSandboxes)
	if err != nil {
		return nil, err
	}
	org := canonicalID(m.OrganizationId)
	if err := h.checkBilling(ctx, h.DB.Pool, org, restrictWhenBlocked); err != nil {
		return nil, err
	}
	if err := validateName("name", m.Name); err != nil {
		return nil, err
	}
	if err := validate.SandboxSource(m.Source); err != nil {
		return nil, errInvalid(err)
	}
	if err := validate.Resources(m.Resources); err != nil {
		return nil, errInvalid(err)
	}
	if err := validate.Placement(m.Placement); err != nil {
		return nil, errInvalid(err)
	}
	mode, err := validate.NetworkMode(m.Network)
	if err != nil {
		return nil, errInvalid(err)
	}
	canonicalizeSource(m.Source, m.Placement)
	now := prototime.Timestamp(h.now())
	pool := &pb.WarmPool{WarmPoolId: newID(), OrganizationId: org, Name: m.Name, Source: m.Source, Resources: m.Resources,
		Network: &pb.Network{Mode: mode}, Placement: m.Placement, TargetCount: m.TargetCount, IdleTtl: m.IdleTtl, MaxTtl: m.MaxTtl, Labels: m.Labels,
		CreatedBy: actor.Proto(), CreateTime: now, UpdateTime: now, GuestOs: guestOfBaseImage(m.Source.GetBaseImage())}
	if err := validatePoolSettings(pool); err != nil {
		return nil, err
	}
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := lockOrganizationShare(ctx, tx, org); err != nil {
			return err
		}
		if device := m.Placement.GetDeviceId(); device != "" {
			var exists bool
			if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM devices WHERE organization_id=$1 AND device_id=$2 AND state<>$3)", org, device, int16(pb.DeviceState_DEVICE_STATE_REMOVED)).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return errNotFound("device")
			}
		}
		// Serialize source references with explicit deletes. Automatic loss of the
		// final snapshot copy is handled by the reconciler.
		src, err := h.resolveSource(ctx, tx, org, m.Source)
		if err != nil {
			return err
		}
		var snapshot, template any
		if src != nil {
			sn, err := loadSnapshotShared(ctx, tx, org, src.snapshotID)
			if err != nil {
				return err
			}
			snapshot = src.snapshotID
			if src.templateID != "" {
				var locked int
				err = tx.QueryRow(ctx, "SELECT 1 FROM templates WHERE organization_id=$1 AND template_id=$2 AND snapshot_id=$3 FOR SHARE", org, src.templateID, snapshot).Scan(&locked)
				if errors.Is(err, pgx.ErrNoRows) {
					return errNotFound("template")
				}
				if err != nil {
					return err
				}
				template = src.templateID
			}
			if m.Resources.DiskGib < sn.pb.GetResources().GetDiskGib() {
				return errInvalidf("disk_gib must be at least the snapshot's disk size")
			}
			pool.GuestOs = sn.pb.GuestOs
		}
		if pool.GuestOs == pb.GuestOs_GUEST_OS_WINDOWS && mode != pb.NetworkMode_NETWORK_MODE_NONE {
			return errPrecondition("Windows guests require NONE networking")
		}
		data, err := proto.Marshal(pool)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO warm_pools (warm_pool_id,organization_id,name,snapshot_id,template_id,configuration)
 VALUES ($1,$2,$3,$4,$5,$6)`, pool.WarmPoolId, org, pool.Name, snapshot, template, data)
		if db.IsUniqueViolation(err) {
			return errAlreadyExists("a warm pool with this name already exists")
		}
		return err
	})
	if err != nil {
		return nil, h.internal(ctx, "create warm pool", err)
	}
	return connect.NewResponse(&pb.CreateWarmPoolResponse{WarmPool: pool}), nil
}

func (h WarmPoolHandler) GetWarmPool(ctx context.Context, req *connect.Request[pb.GetWarmPoolRequest]) (*connect.Response[pb.GetWarmPoolResponse], error) {
	m := req.Msg
	if _, _, err := h.authorize(ctx, h.DB.Pool, m.OrganizationId, authz.ActionUseSandboxes); err != nil {
		return nil, err
	}
	if err := validateID("warm_pool_id", m.WarmPoolId); err != nil {
		return nil, err
	}
	p, err := scanPool(h.DB.Pool.QueryRow(ctx, poolSelect+" AND p.warm_pool_id=$2", m.OrganizationId, m.WarmPoolId))
	if err != nil {
		return nil, h.internal(ctx, "get warm pool", err)
	}
	return connect.NewResponse(&pb.GetWarmPoolResponse{WarmPool: p}), nil
}

func (h WarmPoolHandler) ListWarmPools(ctx context.Context, req *connect.Request[pb.ListWarmPoolsRequest]) (*connect.Response[pb.ListWarmPoolsResponse], error) {
	m := req.Msg
	if _, _, err := h.authorize(ctx, h.DB.Pool, m.OrganizationId, authz.ActionUseSandboxes); err != nil {
		return nil, err
	}
	limit, after, err := pageArgs(m.PageSize, m.PageToken)
	if err != nil {
		return nil, err
	}
	rows, err := h.DB.Pool.Query(ctx, poolSelect+" AND p.warm_pool_id>$2 ORDER BY p.warm_pool_id LIMIT $3", m.OrganizationId, afterKey(after), limit)
	if err != nil {
		return nil, h.internal(ctx, "list warm pools", err)
	}
	pools, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*pb.WarmPool, error) { return scanPool(row) })
	if err != nil {
		return nil, h.internal(ctx, "list warm pools", err)
	}
	resp := &pb.ListWarmPoolsResponse{WarmPools: pools}
	if n := len(pools); n > 0 {
		resp.NextPageToken = nextPageToken(n, limit, pools[n-1].WarmPoolId)
	}
	return connect.NewResponse(resp), nil
}

func (h WarmPoolHandler) UpdateWarmPool(ctx context.Context, req *connect.Request[pb.UpdateWarmPoolRequest]) (*connect.Response[pb.UpdateWarmPoolResponse], error) {
	m := req.Msg
	if _, _, err := h.authorize(ctx, h.DB.Pool, m.OrganizationId, authz.ActionUseSandboxes); err != nil {
		return nil, err
	}
	if err := validateID("warm_pool_id", m.WarmPoolId); err != nil {
		return nil, err
	}
	if m.MaxTtl != nil && m.ClearMaxTtl {
		return nil, errInvalidf("max_ttl and clear_max_ttl are mutually exclusive")
	}
	if m.TargetCount == nil && m.IdleTtl == nil && m.MaxTtl == nil && !m.ClearMaxTtl && m.Labels == nil {
		return nil, errInvalidf("at least one warm pool setting is required")
	}
	var updated *pb.WarmPool
	err := h.DB.InTx(ctx, func(tx pgx.Tx) error {
		p, err := scanPool(tx.QueryRow(ctx, poolSelect+" AND p.warm_pool_id=$2 FOR UPDATE OF p", m.OrganizationId, m.WarmPoolId))
		if err != nil {
			return err
		}
		if m.TargetCount != nil {
			if *m.TargetCount > p.TargetCount {
				if err := h.checkBilling(ctx, tx, p.OrganizationId, restrictWhenBlocked); err != nil {
					return err
				}
			}
			p.TargetCount = *m.TargetCount
		}
		if m.IdleTtl != nil {
			p.IdleTtl = m.IdleTtl
		}
		if m.MaxTtl != nil || m.ClearMaxTtl {
			p.MaxTtl = m.MaxTtl
		}
		if m.Labels != nil {
			p.Labels = m.Labels.Labels
		}
		if err := validatePoolSettings(p); err != nil {
			return err
		}
		p.UpdateTime = prototime.Timestamp(h.now())
		p.ReadyCount, p.CreatingCount = 0, 0
		data, err := proto.Marshal(p)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "UPDATE warm_pools SET configuration=$2 WHERE warm_pool_id=$1", p.WarmPoolId, data); err != nil {
			return err
		}
		updated, err = scanPool(tx.QueryRow(ctx, poolSelect+" AND p.warm_pool_id=$2", p.OrganizationId, p.WarmPoolId))
		return err
	})
	if err != nil {
		return nil, h.internal(ctx, "update warm pool", err)
	}
	return connect.NewResponse(&pb.UpdateWarmPoolResponse{WarmPool: updated}), nil
}

func (h WarmPoolHandler) DeleteWarmPool(ctx context.Context, req *connect.Request[pb.DeleteWarmPoolRequest]) (*connect.Response[pb.DeleteWarmPoolResponse], error) {
	m := req.Msg
	if _, _, err := h.authorize(ctx, h.DB.Pool, m.OrganizationId, authz.ActionUseSandboxes); err != nil {
		return nil, err
	}
	if err := validateID("warm_pool_id", m.WarmPoolId); err != nil {
		return nil, err
	}
	tag, err := h.DB.Pool.Exec(ctx, "UPDATE warm_pools SET deleted_at=$3 WHERE organization_id=$1 AND warm_pool_id=$2 AND deleted_at IS NULL", m.OrganizationId, m.WarmPoolId, h.now())
	if err != nil {
		return nil, h.internal(ctx, "delete warm pool", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, errNotFound("warm pool")
	}
	return connect.NewResponse(&pb.DeleteWarmPoolResponse{}), nil
}

func checkPoolReferences(ctx context.Context, tx pgx.Tx, org, snapshot, template string) error {
	var used bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM warm_pools WHERE organization_id=$1 AND deleted_at IS NULL AND
 (snapshot_id=NULLIF($2,'')::uuid OR template_id=NULLIF($3,'')::uuid))`, org, snapshot, template).Scan(&used)
	if err != nil {
		return err
	}
	if used {
		return errPrecondition("an active warm pool references this source")
	}
	return nil
}
