// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/internal/prototime"
	"github.com/delinoio/mono/servers/sandrun-api/internal/auth"
	"github.com/delinoio/mono/servers/sandrun-api/internal/authz"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
)

// AuditEvent is one audit record. It never holds credentials, command
// arguments, environment values, command output or file contents.
type AuditEvent struct {
	// ID is the audit event ID. WriteAudit generates one when it is empty. A
	// caller that must confirm after an uncertain COMMIT that its own attempt
	// committed allocates the ID before the transaction and passes it here, so
	// ConfirmAuditEvent can look the event up by that ID.
	ID             string
	OrganizationID string
	Action         sandrunv1.AuditAction
	// Actor is the acting principal; the zero value is SandRun itself.
	Actor      auth.Principal
	TargetKind sandrunv1.AuditTargetKind
	TargetID   string
	// SubjectUserID is the dev session owner for dev session events and the
	// affected member for membership and API key events.
	SubjectUserID string
}

// WriteAudit inserts an audit event. Call it in the transaction of the
// action, so a rejected or failed action writes nothing.
func (s *Service) WriteAudit(ctx context.Context, q db.Querier, e AuditEvent) error {
	var actorKey any
	if e.Actor.APIKeyID != "" {
		actorKey = e.Actor.APIKeyID
	}
	id := e.ID
	if id == "" {
		id = NewID()
	}
	_, err := q.Exec(ctx, `INSERT INTO audit_events (audit_event_id, organization_id, action, actor_user_id, actor_api_key_id, target_kind, target_id, subject_user_id, rpc_id, create_time, actor_client_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, NULLIF($11, ''))`,
		id, e.OrganizationID, int16(e.Action), e.Actor.UserID, actorKey, int16(e.TargetKind), e.TargetID, e.SubjectUserID, RPCID(ctx), s.NowUTC(), e.Actor.ClientID)
	return err
}

// auditConfirmTimeout bounds the lookup of ConfirmAuditEvent, including its
// wait for the lock of the transaction that it confirms.
const auditConfirmTimeout = 5 * time.Second

// ConfirmAuditEvent reports whether the audit event with the given ID,
// organization and action is committed. It resolves a transaction whose
// COMMIT outcome is uncertain: the transaction wrote the event, so a committed
// event proves that this attempt committed, while roles or other rows cannot,
// because another attempt can produce or change them. The lookup uses a fresh
// read-committed transaction from the pool and ignores cancellation of the
// request, because a canceled context is a common cause of the uncertainty.
// It takes the organization key-share lock first, so it waits for a COMMIT that
// is still in progress and holds the organization row. A missing organization
// does not matter, because the event survives a later deletion. It returns an
// error when the lookup cannot finish; the outcome is then unknown.
func (s *Service) ConfirmAuditEvent(ctx context.Context, id, orgID string, action sandrunv1.AuditAction) (bool, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditConfirmTimeout)
	defer cancel()
	var found bool
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := LockOrganizationShare(ctx, tx, orgID); err != nil {
			var ce *connect.Error
			if !errors.As(err, &ce) || ce.Code() != connect.CodeNotFound {
				return err
			}
		}
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM audit_events
			WHERE audit_event_id = $1 AND organization_id = $2 AND action = $3)`,
			id, orgID, int16(action)).Scan(&found)
	})
	return found, err
}

// ConfirmMemberRemoval reports whether the removal attempt that wrote the
// MEMBER_REMOVED audit event with the given ID for the given membership is
// committed. It resolves a RemoveMember transaction whose COMMIT outcome is
// uncertain. Only this attempt's own event proves that it committed: the
// membership state cannot, because a later removal or an organization deletion
// can also end the membership, and the same user can rejoin under a new
// membership ID. The lookup uses a fresh read-committed transaction from the
// pool and ignores cancellation of the request, because a canceled context is a
// common cause of the uncertainty. It takes a key-share lock on the membership
// row first, so it waits for a DELETE whose COMMIT is still in progress; the
// organization lock would not wait, because RemoveMember takes only the shared
// organization lock. A membership row that is already gone does not matter. It
// returns an error when the lookup cannot finish; the outcome is then unknown.
func (s *Service) ConfirmMemberRemoval(ctx context.Context, auditID, orgID, membershipID string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditConfirmTimeout)
	defer cancel()
	var found bool
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		// The result is the row lock; a missing row means the removal is
		// complete or never happened, which the audit lookup decides.
		var locked int
		err := tx.QueryRow(ctx, "SELECT 1 FROM memberships WHERE membership_id = $1 FOR KEY SHARE", membershipID).Scan(&locked)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM audit_events
			WHERE audit_event_id = $1 AND organization_id = $2 AND action = $3 AND target_id = $4)`,
			auditID, orgID, int16(sandrunv1.AuditAction_AUDIT_ACTION_MEMBER_REMOVED), membershipID).Scan(&found)
	})
	return found, err
}

// AuditHandler serves AuditService.
type AuditHandler struct{ *Service }

var _ sandrunv1connect.AuditServiceHandler = AuditHandler{}

// ListAuditEvents lists the events of the organization, newest first.
func (h AuditHandler) ListAuditEvents(ctx context.Context, req *connect.Request[sandrunv1.ListAuditEventsRequest]) (*connect.Response[sandrunv1.ListAuditEventsResponse], error) {
	c, err := h.Authorize(ctx, h.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionRead)
	if err != nil {
		return nil, err
	}
	limit, after, err := PageArgs(req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	var q db.Querier = h.DB.Pool
	query := `SELECT audit_event_id::text, action, actor_user_id, COALESCE(actor_api_key_id::text, ''), COALESCE(actor_client_id, ''), target_kind, target_id, subject_user_id, create_time
		FROM audit_events WHERE organization_id = $1`
	args := []any{c.OrganizationID, limit}
	if after != "" {
		// Read the anchor and the page from the same snapshot so retention
		// cannot remove the anchor between the two reads.
		tx, err := h.DB.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if err != nil {
			return nil, h.Internal(ctx, "begin audit events page", err)
		}
		defer tx.Rollback(ctx)

		var anchorTime time.Time
		err = tx.QueryRow(ctx, `SELECT create_time FROM audit_events
			WHERE organization_id = $1 AND audit_event_id = $2`, c.OrganizationID, after).Scan(&anchorTime)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrInvalidf("invalid page_token")
		}
		if err != nil {
			return nil, h.Internal(ctx, "find audit events page anchor", err)
		}
		q = tx
		query += " AND (create_time, audit_event_id) < ($3, $4)"
		args = append(args, anchorTime, after)
	}
	rows, err := q.Query(ctx, query+" ORDER BY create_time DESC, audit_event_id DESC LIMIT $2", args...)
	if err != nil {
		return nil, h.Internal(ctx, "list audit events", err)
	}
	defer rows.Close()
	resp := &sandrunv1.ListAuditEventsResponse{}
	last := ""
	for rows.Next() {
		e := &sandrunv1.AuditEvent{OrganizationId: c.OrganizationID}
		var action, kind int16
		var created time.Time
		if err := rows.Scan(&e.AuditEventId, &action, &e.ActorUserId, &e.ActorApiKeyId, &e.ActorClientId, &kind, &e.TargetId, &e.SubjectUserId, &created); err != nil {
			return nil, h.Internal(ctx, "list audit events", err)
		}
		e.Action = sandrunv1.AuditAction(action)
		e.TargetKind = sandrunv1.AuditTargetKind(kind)
		e.CreateTime = prototime.Timestamp(created)
		resp.Events = append(resp.Events, e)
		last = e.AuditEventId
	}
	if err := rows.Err(); err != nil {
		return nil, h.Internal(ctx, "list audit events", err)
	}
	resp.NextPageToken = NextPageToken(len(resp.Events), limit, last)
	return connect.NewResponse(resp), nil
}
