// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/integration"
)

type admissionPhase int16

const (
	admissionReserved admissionPhase = 1
	admissionCalling  admissionPhase = 2
	admissionAccepted admissionPhase = 3
)

// AdmissionOwner is what the vendor can confirm about a pending admission.
type AdmissionOwner uint8

const (
	AdmissionUnknown AdmissionOwner = iota
	AdmissionNotOurs
	AdmissionOurs
)

// AdmissionObserver checks the ownership of the exact vendor request and worker.
type AdmissionObserver interface {
	ObserveAdmission(context.Context, integration.Integration, *Claim) (AdmissionOwner, error)
}

// recoverAdmissions uses durable rows even if their integration has no watcher.
func (h *Hub) recoverAdmissions(ctx context.Context) {
	rows, err := h.svc.DB.Pool.Query(ctx, `SELECT organization_id::text, vendor, vendor_request_id
		FROM pending_agent_claims ORDER BY request_id`)
	if err != nil {
		h.log.WarnContext(ctx, "agent_pending_claims_load_failed", slog.Any("error", err))
		return
	}
	keys, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (vendorRequestKey, error) {
		var key vendorRequestKey
		var vendor int16
		err := row.Scan(&key.orgID, &vendor, &key.vendorRequestID)
		key.vendor = sandrunv1.AgentVendor(vendor)
		return key, err
	})
	if err != nil {
		h.log.WarnContext(ctx, "agent_pending_claims_load_failed", slog.Any("error", err))
		return
	}
	for _, key := range keys {
		unlock, ok := h.tryLockVendorRequest(key)
		if !ok {
			continue
		}
		h.claimLocksMu.Lock()
		_, local := h.pendingAdmissions[key]
		h.claimLocksMu.Unlock()
		if !local {
			if err := h.recoverAdmission(ctx, key); err != nil && ctx.Err() == nil {
				h.log.WarnContext(ctx, "agent_pending_claim_recovery_failed", slog.String("organization_id", key.orgID),
					slog.String("vendor", VendorLabel(key.vendor)), slog.String("vendor_request_id", key.vendorRequestID), slog.Any("error", err))
			}
		}
		unlock()
	}
}

func (h *Hub) recoverAdmission(ctx context.Context, key vendorRequestKey) error {
	v := h.vendors[key.vendor]
	observer, ok := v.(AdmissionObserver)
	if !ok {
		return nil
	}
	c := &Claim{OrganizationID: key.orgID, Vendor: key.vendor, VendorRequestID: key.vendorRequestID}
	p := pendingAdmission{claim: c, lease: ctx}
	err := h.inTx(ctx, func(tx pgx.Tx) error {
		var phase admissionPhase
		err := tx.QueryRow(ctx, `SELECT request_id::text, agent_integration_id::text, phase, renewal, demand_marker, scope,
			COALESCE(runner_profile_id::text, ''), COALESCE(ownsand_link_id::text, ''), worker_id
			FROM pending_agent_claims WHERE organization_id = $1 AND vendor = $2 AND vendor_request_id = $3
			FOR UPDATE SKIP LOCKED`, key.orgID, int16(key.vendor), key.vendorRequestID).
			Scan(&c.RequestID, &c.IntegrationID, &phase, &p.renewal, &c.DemandMarker, &c.Scope, &p.profileID, &p.linkID, &c.WorkerID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if phase == admissionReserved {
			return deletePendingAdmission(ctx, tx, c.RequestID)
		}
		if c.WorkerID == "" {
			c.WorkerID = "sandrun-" + c.RequestID
		}
		p.integration, err = h.integrations.Get(ctx, tx, c.OrganizationID, c.IntegrationID)
		if err != nil {
			return err
		}
		// The transaction holds a pool connection; credential reads of the vendor
		// call must use it, not a second connection.
		txCtx := integration.WithQuerier(ctx, tx)
		owner, err := observer.ObserveAdmission(txCtx, p.integration, c)
		if err != nil || owner == AdmissionUnknown {
			return err
		}
		if owner == AdmissionNotOurs {
			return deletePendingAdmission(ctx, tx, c.RequestID)
		}
		c.State = ClaimHeld
		if p.renewal {
			if _, err := h.claim(ctx, tx, c.RequestID); !errors.Is(err, errNoClaim) {
				if err != nil {
					return err
				}
				return h.settleRenewal(ctx, tx, c)
			}
		} else if p.profileID != "" && p.linkID != "" {
			p.transactionID, err = h.storeAdmission(ctx, tx, v, p)
			if (err != nil && !errors.Is(err, ErrNoActiveLink)) || p.transactionID != "" {
				return err
			}
		}
		// No request can use the recovered claim. Keep the marker until
		// release completes so deletion cannot remove the credential.
		if h.releaseUnusedClaim(txCtx, p) {
			return deletePendingAdmission(ctx, tx, c.RequestID)
		}
		return nil
	})
	if p.transactionID == "" {
		return err
	}
	if err == nil {
		h.admissionCommitted(ctx, p)
	} else if !errors.Is(err, pgx.ErrTxCommitRollback) {
		h.recordPendingAdmission(key, p)
	}
	return err
}
