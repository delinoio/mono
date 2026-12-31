// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/uuidv7"
	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/internal/prototime"
)

const keyPrefix = "sandflow_"
const keyColumns = `api_key_id::text,organization_id::text,name,display_prefix,created_at,expires_at,last_used_at,revoked_at`

type keyIdentity struct {
	owner string
	grant productaccess.Grant
}

func (s *Service) authenticateKey(ctx context.Context, secret string, orgs []string) (keyIdentity, error) {
	var key keyIdentity
	invalidKey := rpcError(connect.CodeUnauthenticated, "invalid personal API key")
	if len(secret) != len(keyPrefix)+base64.RawURLEncoding.EncodedLen(32) {
		return key, invalidKey
	}
	digest := sha256.Sum256([]byte(secret))
	var org, member string
	err := s.DB.Pool.QueryRow(ctx, `SELECT owner_id,organization_id::text,membership_id::text FROM personal_api_keys
        WHERE secret_hash=$1 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at>now())`, digest[:]).Scan(&key.owner, &org, &member)
	if errors.Is(err, pgx.ErrNoRows) {
		return key, invalidKey
	}
	if err != nil {
		return key, internal()
	}
	if len(orgs) != 1 || orgs[0] != org {
		return key, rpcError(connect.CodePermissionDenied, "API key organization mismatch")
	}
	key.grant, err = s.authorize(ctx, key.owner, orgs)
	if connect.CodeOf(err) == connect.CodePermissionDenied || err == nil && member != key.grant.MembershipID {
		if _, dbErr := s.DB.Pool.Exec(ctx, `UPDATE personal_api_keys SET revoked_at=now() WHERE membership_id=$1 AND owner_id=$2 AND revoked_at IS NULL`, member, key.owner); dbErr != nil {
			return key, internal()
		}
		return key, rpcError(connect.CodePermissionDenied, "membership ended")
	}
	if err != nil {
		return key, err
	}
	updated, err := s.DB.Pool.Exec(ctx, `UPDATE personal_api_keys SET last_used_at=now()
        WHERE secret_hash=$1 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at>now())`, digest[:])
	if err != nil {
		return key, internal()
	}
	if updated.RowsAffected() != 1 {
		return key, invalidKey
	}
	return key, nil
}

func scanKey(row pgx.Row) (*v1.ApiKey, error) {
	k := new(v1.ApiKey)
	var created time.Time
	var expires, last, revoked *time.Time
	if err := row.Scan(&k.ApiKeyId, &k.OrganizationId, &k.Name, &k.DisplayPrefix, &created, &expires, &last, &revoked); err != nil {
		return nil, err
	}
	k.CreatedAt, k.ExpiresAt, k.LastUsedAt, k.RevokedAt = prototime.TimestampPtr(&created), prototime.TimestampPtr(expires), prototime.TimestampPtr(last), prototime.TimestampPtr(revoked)
	switch {
	case revoked != nil:
		k.State = v1.ApiKeyState_API_KEY_STATE_REVOKED
	case expires != nil && !expires.After(time.Now()):
		k.State = v1.ApiKeyState_API_KEY_STATE_EXPIRED
	default:
		k.State = v1.ApiKeyState_API_KEY_STATE_ACTIVE
	}
	return k, nil
}

func (s *Service) CreateApiKey(ctx context.Context, r *connect.Request[v1.CreateApiKeyRequest]) (*connect.Response[v1.CreateApiKeyResponse], error) {
	m := r.Msg
	if m.OrganizationId != grantFor(ctx).OrganizationID {
		return nil, rpcError(connect.CodePermissionDenied, "organization mismatch")
	}
	name := strings.TrimSpace(m.Name)
	if name == "" || !validText(name, 256) || utf8.RuneCountInString(name) > 64 {
		return nil, invalid("invalid key name")
	}
	var expiry *time.Time
	if m.ExpiresAt != nil {
		t := m.ExpiresAt.AsTime()
		if !m.ExpiresAt.IsValid() || !t.After(time.Now()) {
			return nil, invalid("expiry must be in the future")
		}
		expiry = &t
	}
	id, err := uuidv7.NewString()
	if err != nil {
		return nil, err
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	secret := keyPrefix + base64.RawURLEncoding.EncodeToString(raw[:])
	digest := sha256.Sum256([]byte(secret))
	key, err := scanKey(s.DB.Pool.QueryRow(ctx, `INSERT INTO personal_api_keys
        (api_key_id,organization_id,membership_id,owner_id,name,display_prefix,secret_hash,expires_at)
        VALUES($1,$2,$3,$4,$5,$6,$7,$8) RETURNING `+keyColumns, id, m.OrganizationId, membership(ctx), owner(ctx), name, secret[:len(keyPrefix)+6], digest[:], expiry))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.CreateApiKeyResponse{ApiKey: key, Secret: secret}), nil
}

func (s *Service) ListApiKeys(ctx context.Context, r *connect.Request[v1.ListApiKeysRequest]) (*connect.Response[v1.ListApiKeysResponse], error) {
	m := r.Msg
	if m.OrganizationId != grantFor(ctx).OrganizationID {
		return nil, rpcError(connect.CodePermissionDenied, "organization mismatch")
	}
	cursor, err := beforeID(m.PageToken)
	if err != nil {
		return nil, err
	}
	limit := int(m.PageSize)
	if limit < 0 || limit > 100 {
		return nil, invalid("invalid page size")
	}
	if limit == 0 {
		limit = pageSize
	}
	rows, err := s.DB.Pool.Query(ctx, `SELECT `+keyColumns+` FROM personal_api_keys
        WHERE owner_id=$1 AND organization_id=$2 AND membership_id=$3 AND ($4::uuid IS NULL OR api_key_id<$4)
        ORDER BY api_key_id DESC LIMIT $5`, owner(ctx), m.OrganizationId, membership(ctx), cursor, limit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := new(v1.ListApiKeysResponse)
	for rows.Next() {
		if len(out.ApiKeys) == limit {
			out.NextPageToken = out.ApiKeys[limit-1].ApiKeyId
			break
		}
		k, err := scanKey(rows)
		if err != nil {
			return nil, err
		}
		out.ApiKeys = append(out.ApiKeys, k)
	}
	return connect.NewResponse(out), rows.Err()
}

func (s *Service) RevokeApiKey(ctx context.Context, r *connect.Request[v1.RevokeApiKeyRequest]) (*connect.Response[v1.RevokeApiKeyResponse], error) {
	m := r.Msg
	if m.OrganizationId != grantFor(ctx).OrganizationID {
		return nil, rpcError(connect.CodePermissionDenied, "organization mismatch")
	}
	if !validID(m.ApiKeyId) {
		return nil, invalid("invalid API key ID")
	}
	k, err := scanKey(s.DB.Pool.QueryRow(ctx, `UPDATE personal_api_keys SET revoked_at=coalesce(revoked_at,now())
        WHERE owner_id=$1 AND organization_id=$2 AND membership_id=$3 AND api_key_id=$4 RETURNING `+keyColumns, owner(ctx), m.OrganizationId, membership(ctx), m.ApiKeyId))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.RevokeApiKeyResponse{ApiKey: k}), nil
}
