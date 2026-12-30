// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	v1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/billing"
)

var sharedServices = []string{"sandrun", "sandflow", "gateway", "ownsand"}

// SetProductBilling changes the shared directory links in one transaction.
// An existing partial link is completed only with the owner’s consent.
func (h *BillingUsageHandler) SetProductBilling(ctx context.Context, req *connect.Request[v1.SetProductBillingRequest]) (*connect.Response[v1.SetProductBillingResponse], error) {
	user, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	account, err := normalizeID("billing_account_id", m.BillingAccountId)
	if err != nil {
		return nil, err
	}
	link := m.Action == v1.ProductBillingAction_PRODUCT_BILLING_ACTION_LINK
	if !link && m.Action != v1.ProductBillingAction_PRODUCT_BILLING_ACTION_UNLINK {
		return nil, invalidArgument("link or unlink required")
	}
	if m.OrganizationSlug == "" || len(m.OrganizationSlug) > 63 {
		return nil, invalidArgument("organization slug required")
	}
	audit := &auditLog{}
	err = h.billing.InObservedTx(ctx, func(tx pgx.Tx, obs *billing.TxObservations) error {
		deleting, err := lockAndCheckAccountNotDeleting(ctx, tx, user)
		if err != nil {
			return err
		}
		if deleting {
			return failedPrecondition("account deletion is in progress")
		}
		a, err := loadAccess(ctx, tx, account, user, lockNone)
		if err != nil {
			return err
		}
		if err = require(a, PermissionManage); err != nil {
			return err
		}
		var id, name string
		err = tx.QueryRow(ctx, `SELECT organization_id::text,name FROM organizations WHERE slug=$1 AND delete_time IS NULL FOR UPDATE`, m.OrganizationSlug).Scan(&id, &name)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("organization not found")
		}
		if err != nil {
			return err
		}
		// Match DeleteAccount's organization-before-payer lock order even
		// when another member is deleting their account. Recheck permissions
		// after acquiring the payer lock because a role can change while waiting.
		a, err = loadAccess(ctx, tx, account, user, lockAccount)
		if err != nil {
			return err
		}
		if err = require(a, PermissionManage); err != nil {
			return err
		}
		if link {
			org, err := findOrganization(ctx, tx, user, id, "")
			if err != nil {
				return err
			}
			if org.Membership.Role != orgOwner {
				return permissionDenied("organization owner required")
			}
			for _, service := range sharedServices {
				if _, _, err = h.link(ctx, tx, audit, service, id, account, user, name); err != nil {
					return err
				}
			}
			return h.billing.SyncStatusesAt(ctx, tx, obs, account, h.timestamp())
		}
		// A payer can stop spending even if they have lost directory access.
		for _, service := range sharedServices {
			now := h.timestamp()
			tag, err := tx.Exec(ctx, `UPDATE organization_links SET unlink_time=GREATEST(link_time,$4)
 WHERE billing_account_id=$1 AND service=$2 AND organization_id=$3 AND unlink_time IS NULL`, account, service, id, now)
			if err != nil {
				return err
			}
			if tag.RowsAffected() > 0 {
				if err = h.recordAudit(ctx, tx, audit, now, auditEvent{BillingAccountID: account, Kind: AuditOrganizationUnlinked, ActorUserID: user, Details: map[string]string{"service": service, "organization_id": id}}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, h.internal(ctx, "set_product_billing", err)
	}
	h.flushAudit(ctx, audit)
	return connect.NewResponse(&v1.SetProductBillingResponse{}), nil
}

func requireProductsUnlinked(ctx context.Context, tx pgx.Tx, id string) error {
	var linked bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM organization_links WHERE organization_id=$1 AND service=ANY($2) AND unlink_time IS NULL)`, id, sharedServices).Scan(&linked)
	if err != nil {
		return err
	}
	if linked {
		return failedPrecondition("unlink product billing first")
	}
	return nil
}
