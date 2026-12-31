// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"sync"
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

// APIKeyHandler serves ApiKeyService. Callers manage only their own
// personal API keys. The authentication interceptor already rejects a
// personal API key on these RPCs, and ActionManageOwnAPIKeys rejects it
// again.
type APIKeyHandler struct{ *Service }

var _ sandrunv1connect.ApiKeyServiceHandler = APIKeyHandler{}

const apiKeyColumns = `api_key_id::text, organization_id::text, name, display_prefix, create_time, expire_time, last_used_time, revoke_time`

func (s *Service) scanAPIKey(row pgx.Row) (*sandrunv1.ApiKey, error) {
	var k sandrunv1.ApiKey
	var created time.Time
	var expires, lastUsed, revoked *time.Time
	if err := row.Scan(&k.ApiKeyId, &k.OrganizationId, &k.Name, &k.DisplayPrefix, &created, &expires, &lastUsed, &revoked); err != nil {
		return nil, err
	}
	k.CreatedAt = prototime.Timestamp(created)
	k.ExpiresAt = prototime.TimestampPtr(expires)
	k.LastUsedAt = prototime.TimestampPtr(lastUsed)
	k.RevokedAt = prototime.TimestampPtr(revoked)
	k.State = apiKeyState(s.NowUTC(), expires, revoked)
	return &k, nil
}

// apiKeyState returns the state of a key: a revoked key is REVOKED, a key
// whose expiry has passed is EXPIRED, any other key is ACTIVE.
func apiKeyState(now time.Time, expires, revoked *time.Time) sandrunv1.ApiKeyState {
	switch {
	case revoked != nil:
		return sandrunv1.ApiKeyState_API_KEY_STATE_REVOKED
	case expires != nil && !now.Before(*expires):
		return sandrunv1.ApiKeyState_API_KEY_STATE_EXPIRED
	default:
		return sandrunv1.ApiKeyState_API_KEY_STATE_ACTIVE
	}
}

func (h APIKeyHandler) CreateApiKey(ctx context.Context, req *connect.Request[sandrunv1.CreateApiKeyRequest]) (*connect.Response[sandrunv1.CreateApiKeyResponse], error) {
	var resp *sandrunv1.CreateApiKeyResponse
	// settled is the status that PostgreSQL reports for the transaction after
	// an uncertain COMMIT. It stays unknown when COMMIT succeeds or fails
	// without such a status, and when the callback fails before COMMIT.
	var settled db.CommitOutcome
	err := h.DB.InTx(ctx, func(tx pgx.Tx) error {
		// The callback makes InTx ask PostgreSQL for the final status of an
		// uncertain COMMIT before it returns.
		db.OnCommitSettled(tx, func(outcome db.CommitOutcome) { settled = outcome })
		c, err := h.Authorize(ctx, tx, req.Msg.GetOrganizationId(), authz.ActionManageOwnAPIKeys)
		if err != nil {
			return err
		}
		if err := ValidateName("name", req.Msg.GetName(), maxAPIKeyNameLength); err != nil {
			return err
		}
		var expires *time.Time
		if ts := req.Msg.GetExpiresAt(); ts != nil {
			if err := ts.CheckValid(); err != nil {
				return ErrInvalidf("invalid expires_at: %v", err)
			}
			// Match the microsecond precision of the stored expiry.
			t := ts.AsTime().UTC().Truncate(time.Microsecond)
			if !t.After(h.NowUTC()) {
				return ErrInvalidf("invalid expires_at: must be in the future")
			}
			expires = &t
		}
		if err := LockOrganizationShare(ctx, tx, c.OrganizationID); err != nil {
			return err
		}
		// Lock the caller's membership after the organization, the lock
		// order of RemoveMember. A removal that committed after Authorize
		// deleted the row, so the key is not created; a removal that starts
		// later waits for this commit and then revokes the new key too.
		var locked int
		err = tx.QueryRow(ctx, "SELECT 1 FROM memberships WHERE organization_id = $1 AND user_id = $2 AND membership_id=$3 FOR KEY SHARE", c.OrganizationID, c.UserID, c.MembershipID).Scan(&locked)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound("organization")
		}
		if err != nil {
			return err
		}
		now := h.NowUTC()
		if expires != nil && !expires.After(now) {
			return ErrInvalidf("invalid expires_at: must be in the future")
		}
		secret, err := auth.NewSecret(auth.SecretAPIKey)
		if err != nil {
			return err
		}
		id := NewID()
		key, err := h.scanAPIKey(tx.QueryRow(ctx, `INSERT INTO api_keys (api_key_id, organization_id, user_id, name, secret_sha256, display_prefix, create_time, expire_time,key_membership_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8,$9) RETURNING `+apiKeyColumns,
			id, c.OrganizationID, c.UserID, req.Msg.GetName(), secret.Hash, secret.DisplayPrefix, now, expires, c.MembershipID))
		if err != nil {
			return err
		}
		if err := h.WriteAudit(ctx, tx, AuditEvent{
			OrganizationID: c.OrganizationID, Action: sandrunv1.AuditAction_AUDIT_ACTION_API_KEY_CREATED, Actor: c.Principal,
			TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_API_KEY, TargetID: id, SubjectUserID: c.UserID,
		}); err != nil {
			return err
		}
		resp = &sandrunv1.CreateApiKeyResponse{ApiKey: key, Secret: secret.Value}
		return nil
	})
	if err != nil {
		// COMMIT can fail after PostgreSQL committed, for example when the
		// connection drops before the reply. The secret exists only in this
		// response, so an error for a committed key would strand an active key
		// whose secret nobody holds. The secret goes to the caller only when
		// PostgreSQL itself reports the transaction as committed.
		if db.CommitRejected(err) {
			return nil, h.Internal(ctx, "create api key", err)
		}
		switch settled {
		case db.CommitOutcomeCommitted:
			h.Logger.WarnContext(ctx, "api_key_create_commit_recovered",
				slog.String("api_key_id", resp.GetApiKey().GetApiKeyId()), slog.Any("commit_error", err))
		case db.CommitOutcomeAborted:
			// Only a transaction that PostgreSQL reported as aborted proves
			// that no key or audit event was or will be created, so a retry is
			// safe.
			return nil, ErrUnavailable("API key was not created; retry the request")
		default:
			// The outcome is unknown, or the callback failed before COMMIT.
			// The transaction may still commit, and the secret is unconfirmed,
			// so return no secret. Do not suggest a retry that could leave a
			// second active key.
			return nil, h.Internal(ctx, "create api key", err)
		}
	}
	return connect.NewResponse(resp), nil
}

func (h APIKeyHandler) ListApiKeys(ctx context.Context, req *connect.Request[sandrunv1.ListApiKeysRequest]) (*connect.Response[sandrunv1.ListApiKeysResponse], error) {
	c, err := h.Authorize(ctx, h.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionManageOwnAPIKeys)
	if err != nil {
		return nil, err
	}
	limit, after, err := PageArgs(req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	rows, err := h.DB.Pool.Query(ctx, `SELECT `+apiKeyColumns+` FROM api_keys
		WHERE organization_id = $1 AND user_id = $2 AND api_key_id > $3 ORDER BY api_key_id LIMIT $4`, c.OrganizationID, c.UserID, AfterKey(after), limit)
	if err != nil {
		return nil, h.Internal(ctx, "list api keys", err)
	}
	resp := &sandrunv1.ListApiKeysResponse{}
	resp.ApiKeys, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*sandrunv1.ApiKey, error) {
		return h.scanAPIKey(row)
	})
	if err != nil {
		return nil, h.Internal(ctx, "list api keys", err)
	}
	last := ""
	if n := len(resp.ApiKeys); n > 0 {
		last = resp.ApiKeys[n-1].GetApiKeyId()
	}
	resp.NextPageToken = NextPageToken(len(resp.ApiKeys), limit, last)
	return connect.NewResponse(resp), nil
}

func (h APIKeyHandler) RevokeApiKey(ctx context.Context, req *connect.Request[sandrunv1.RevokeApiKeyRequest]) (*connect.Response[sandrunv1.RevokeApiKeyResponse], error) {
	var resp *sandrunv1.RevokeApiKeyResponse
	err := h.DB.InTx(ctx, func(tx pgx.Tx) error {
		c, err := h.Authorize(ctx, tx, req.Msg.GetOrganizationId(), authz.ActionManageOwnAPIKeys)
		if err != nil {
			return err
		}
		keyID, err := NormalizeID("api_key_id", req.Msg.GetApiKeyId())
		if err != nil {
			return err
		}
		if err := LockOrganizationShare(ctx, tx, c.OrganizationID); err != nil {
			return err
		}
		// A key of another user is not found: each user sees only their own
		// keys.
		key, err := h.scanAPIKey(tx.QueryRow(ctx, "SELECT "+apiKeyColumns+" FROM api_keys WHERE organization_id = $1 AND user_id = $2 AND api_key_id = $3 FOR UPDATE",
			c.OrganizationID, c.UserID, keyID))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound("API key")
		}
		if err != nil {
			return err
		}
		if key.GetState() == sandrunv1.ApiKeyState_API_KEY_STATE_REVOKED {
			// Revoking a revoked key succeeds without a change or audit event.
			resp = &sandrunv1.RevokeApiKeyResponse{ApiKey: key}
			return nil
		}
		key, err = h.scanAPIKey(tx.QueryRow(ctx, "UPDATE api_keys SET revoke_time = $2 WHERE api_key_id = $1 RETURNING "+apiKeyColumns, keyID, h.NowUTC()))
		if err != nil {
			return err
		}
		if err := h.WriteAudit(ctx, tx, AuditEvent{
			OrganizationID: c.OrganizationID, Action: sandrunv1.AuditAction_AUDIT_ACTION_API_KEY_REVOKED, Actor: c.Principal,
			TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_API_KEY, TargetID: keyID, SubjectUserID: c.UserID,
		}); err != nil {
			return err
		}
		resp = &sandrunv1.RevokeApiKeyResponse{ApiKey: key}
		return nil
	})
	if err != nil {
		return nil, h.Internal(ctx, "revoke api key", err)
	}
	return connect.NewResponse(resp), nil
}

// apiKeyUseCache tracks each key's latest pending or successful write so most
// calls skip the database update.
type apiKeyUseCache struct {
	mu           sync.Mutex
	reservations map[string]*time.Time
}

// RecordAuthorizedAPIKeyUse records personal key use after all applicable
// access checks. Call it outside the business transaction. The UPDATE
// condition enforces the one-minute interval across instances. A failed
// write is logged and does not fail the RPC.
func (s *Service) RecordAuthorizedAPIKeyUse(ctx context.Context, caller Caller) {
	if !caller.Principal.IsAPIKey() {
		return
	}
	keyID := caller.Principal.APIKeyID
	now := s.NowUTC()
	c := &s.apiKeyUses
	c.mu.Lock()
	if last := c.reservations[keyID]; last != nil && now.Sub(*last) < apiKeyUseWriteInterval {
		c.mu.Unlock()
		return
	}
	if c.reservations == nil || len(c.reservations) > 100_000 {
		c.reservations = map[string]*time.Time{}
	}
	c.reservations[keyID] = &now
	c.mu.Unlock()
	// The UPDATE writes only when the stored time is at least one interval
	// old. When it matches no row, another instance wrote recently, so a
	// second statement reads the stored time. The reservation then follows
	// that time and the next write is due one interval after the stored write,
	// not one interval after this instance's skipped attempt.
	//
	// The read must be a separate statement. Under Read Committed, an UPDATE
	// that waits for another instance's uncommitted write re-checks its
	// condition against the committed row, but a SELECT in the same statement
	// keeps the snapshot from before the wait and can still see the older
	// timestamp, or NULL for a first use.
	var persisted *time.Time
	err := s.DB.Pool.QueryRow(ctx, `UPDATE api_keys SET last_used_time = $2
			WHERE api_key_id = $1 AND (last_used_time IS NULL OR last_used_time <= $2::timestamptz - interval '1 minute')
			RETURNING last_used_time`, keyID, now).Scan(&persisted)
	if errors.Is(err, pgx.ErrNoRows) {
		err = s.DB.Pool.QueryRow(ctx, "SELECT last_used_time FROM api_keys WHERE api_key_id = $1", keyID).Scan(&persisted)
	}
	switch {
	case err == nil && persisted != nil:
		utc := persisted.UTC()
		c.mu.Lock()
		// Replace only this attempt's reservation; a newer attempt may hold
		// the slot, even with the same timestamp if the cache was cleared in
		// the meantime.
		if c.reservations[keyID] == &now {
			c.reservations[keyID] = &utc
		}
		c.mu.Unlock()
	case err == nil:
		// The key row exists but no write is stored, so no other instance
		// holds the interval. Drop this attempt's reservation so the next
		// authorized call tries to write again.
		c.mu.Lock()
		if c.reservations[keyID] == &now {
			delete(c.reservations, keyID)
		}
		c.mu.Unlock()
	case errors.Is(err, pgx.ErrNoRows):
		// The key row no longer exists, so no write is due for it.
	default:
		c.mu.Lock()
		if c.reservations[keyID] == &now {
			delete(c.reservations, keyID)
		}
		c.mu.Unlock()
		s.Logger.WarnContext(ctx, "api_key_last_use_write_failed", slog.String("api_key_id", keyID), slog.Any("error", err))
	}
}
