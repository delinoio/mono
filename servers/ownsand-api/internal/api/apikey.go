// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/internal/prototime"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/authz"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
)

// The default scope preserves the organization key API. A separate scope
// lets a member manage only the keys of their current membership.
func (s *Service) keyScope(ctx context.Context, scope string) (authz.Action, string, error) {
	switch scope {
	case "", "organization":
		return authz.ActionManageAPIKeys, "", nil
	case "personal":
		if sharedGrant(ctx).MembershipID != "" {
			return authz.ActionReadOrganization, sharedGrant(ctx).MembershipID, nil
		}
	}
	return 0, "", errInvalidf("invalid Delino-Key-Scope")
}

// APIKeyHandler serves ApiKeyService.
type APIKeyHandler struct{ *Service }

var _ ownsandv1connect.ApiKeyServiceHandler = APIKeyHandler{}

const apiKeyColumns = `api_key_id::text, organization_id::text, name, key_prefix, created_by_kind, created_by_id, create_time, revoke_time`

func scanAPIKey(row pgx.Row) (*ownsandv1.ApiKey, error) {
	var k ownsandv1.ApiKey
	var kind int16
	var createdBy string
	var created time.Time
	var revoked *time.Time
	if err := row.Scan(&k.ApiKeyId, &k.OrganizationId, &k.Name, &k.KeyPrefix, &kind, &createdBy, &created, &revoked); err != nil {
		return nil, err
	}
	k.CreatedBy = principalProto(kind, createdBy)
	k.CreateTime = prototime.Timestamp(created)
	k.RevokeTime = prototime.TimestampPtr(revoked)
	k.State = ownsandv1.ApiKeyState_API_KEY_STATE_ACTIVE
	if revoked != nil {
		k.State = ownsandv1.ApiKeyState_API_KEY_STATE_REVOKED
	}
	return &k, nil
}

func (h APIKeyHandler) CreateApiKey(ctx context.Context, req *connect.Request[ownsandv1.CreateApiKeyRequest]) (*connect.Response[ownsandv1.CreateApiKeyResponse], error) {
	action, member, err := h.keyScope(ctx, req.Header().Get("Delino-Key-Scope"))
	if err != nil {
		return nil, err
	}
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	p, _, err := h.authorize(ctx, h.DB.Pool, orgID, action)
	if err != nil {
		return nil, h.internal(ctx, "create api key", err)
	}
	if err := validateName("name", req.Msg.GetName()); err != nil {
		return nil, err
	}
	issuerErr := h.checkIssuer(ctx, orgID, p.ID, action)
	var resp *ownsandv1.CreateApiKeyResponse
	id := newID()
	// auditID identifies this attempt's audit event, so commit recovery
	// credits no other creation, see resolveSecretCreateCommit.
	auditID := newID()
	var prepared bool
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		// A deletion in flight yields not_found, not a foreign key violation.
		if err := lockOrganizationShare(ctx, tx, orgID); err != nil {
			return err
		}
		if err := h.lockIssuer(ctx, tx, orgID, p.ID); err != nil {
			return err
		}
		if issuerErr != nil {
			return issuerErr
		}
		secret, err := auth.NewSecret(auth.SecretAPIKey)
		if err != nil {
			return err
		}
		// The lock is held until COMMIT or ROLLBACK finishes on the server,
		// so commit recovery can wait for a COMMIT that is still settling.
		if err := lockAPIKeyCreate(ctx, tx, id); err != nil {
			return err
		}
		key, err := scanAPIKey(tx.QueryRow(ctx, `INSERT INTO api_keys (api_key_id, organization_id, name, secret_sha256, key_prefix, created_by_kind, created_by_id, create_time,personal_membership_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8,NULLIF($9,'')::uuid) RETURNING `+apiKeyColumns,
			id, orgID, req.Msg.GetName(), secret.Hash, secret.DisplayPrefix, int16(p.Kind), p.ID, h.now(), member))
		if err != nil {
			return err
		}
		if err := h.writeAudit(ctx, tx, auditEvent{
			ID: auditID, OrganizationID: orgID, Action: ownsandv1.AuditAction_AUDIT_ACTION_API_KEY_CREATED, Actor: p,
			TargetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_API_KEY, TargetID: id,
		}); err != nil {
			return err
		}
		resp = &ownsandv1.CreateApiKeyResponse{ApiKey: key, ApiKeySecret: secret.Value}
		prepared = true
		return nil
	})
	if err != nil {
		// COMMIT can fail after PostgreSQL committed, for example when the
		// connection drops before the reply. The secret exists only in resp,
		// so returning an error would strand an active key whose secret
		// nobody holds. The callback succeeds only after its last statement,
		// so a failure of any statement is a definite rollback: pgx sent no
		// COMMIT.
		if !prepared || !db.IsCommitOutcomeUnknown(err) || !h.resolveSecretCreateCommit(ctx, secretRecordAPIKey, orgID, id, auditID, err) {
			return nil, h.internal(ctx, "create api key", err)
		}
	}
	return connect.NewResponse(resp), nil
}

func (h APIKeyHandler) ListApiKeys(ctx context.Context, req *connect.Request[ownsandv1.ListApiKeysRequest]) (*connect.Response[ownsandv1.ListApiKeysResponse], error) {
	action, member, err := h.keyScope(ctx, req.Header().Get("Delino-Key-Scope"))
	if err != nil {
		return nil, err
	}
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, action); err != nil {
		return nil, err
	}
	limit, after, err := pageArgs(req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	rows, err := h.DB.Pool.Query(ctx, `SELECT `+apiKeyColumns+` FROM api_keys
		WHERE organization_id = $1 AND api_key_id > $2 AND personal_membership_id IS NOT DISTINCT FROM NULLIF($4,'')::uuid ORDER BY api_key_id LIMIT $3`, orgID, afterKey(after), limit, member)
	if err != nil {
		return nil, h.internal(ctx, "list api keys", err)
	}
	resp := &ownsandv1.ListApiKeysResponse{}
	resp.ApiKeys, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*ownsandv1.ApiKey, error) {
		return scanAPIKey(row)
	})
	if err != nil {
		return nil, h.internal(ctx, "list api keys", err)
	}
	last := ""
	if n := len(resp.ApiKeys); n > 0 {
		last = resp.ApiKeys[n-1].GetApiKeyId()
	}
	resp.NextPageToken = nextPageToken(len(resp.ApiKeys), limit, last)
	return connect.NewResponse(resp), nil
}

func (h APIKeyHandler) RevokeApiKey(ctx context.Context, req *connect.Request[ownsandv1.RevokeApiKeyRequest]) (*connect.Response[ownsandv1.RevokeApiKeyResponse], error) {
	action, member, err := h.keyScope(ctx, req.Header().Get("Delino-Key-Scope"))
	if err != nil {
		return nil, err
	}
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	rawKeyID := req.Msg.GetApiKeyId()
	var resp *ownsandv1.RevokeApiKeyResponse
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		p, _, err := h.authorize(ctx, tx, orgID, action)
		if err != nil {
			return err
		}
		keyID, err := normalizeID("api_key_id", rawKeyID)
		if err != nil {
			return err
		}
		key, err := scanAPIKey(tx.QueryRow(ctx, "SELECT "+apiKeyColumns+" FROM api_keys WHERE organization_id = $1 AND api_key_id = $2 AND personal_membership_id IS NOT DISTINCT FROM NULLIF($3,'')::uuid FOR UPDATE", orgID, keyID, member))
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound("API key")
		}
		if err != nil {
			return err
		}
		if key.GetState() == ownsandv1.ApiKeyState_API_KEY_STATE_REVOKED {
			// Revoking a revoked key succeeds without a change or audit event.
			resp = &ownsandv1.RevokeApiKeyResponse{ApiKey: key}
			return nil
		}
		key, err = scanAPIKey(tx.QueryRow(ctx, "UPDATE api_keys SET revoke_time = $3 WHERE organization_id = $1 AND api_key_id = $2 RETURNING "+apiKeyColumns, orgID, keyID, h.now()))
		if err != nil {
			return err
		}
		if err := events.Write(ctx, tx, events.Event{Kind: events.KindAPIKeyRevoked, OrganizationID: orgID, APIKeyID: keyID}); err != nil {
			return err
		}
		if err := h.writeAudit(ctx, tx, auditEvent{
			OrganizationID: orgID, Action: ownsandv1.AuditAction_AUDIT_ACTION_API_KEY_REVOKED, Actor: p,
			TargetKind: ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_API_KEY, TargetID: keyID,
		}); err != nil {
			return err
		}
		resp = &ownsandv1.RevokeApiKeyResponse{ApiKey: key}
		return nil
	})
	if err != nil {
		return nil, h.internal(ctx, "revoke api key", err)
	}
	h.notify()
	return connect.NewResponse(resp), nil
}
