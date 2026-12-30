// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/uuidv7"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/analytics"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/membership"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/secrets"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sessions"
)

type credentials struct{ *Service }

const (
	maxSecrets     = 100
	maxSecretBytes = 32 << 10
	// maxKeyBytes only bounds the storage. The exec size check bounds what a
	// session can use.
	maxKeyBytes = 256 << 10
)

// lock serializes the writers of one logical entity until the transaction
// ends, also while no row exists.
func lock(ctx context.Context, tx pgx.Tx, parts ...string) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,1))", strings.Join(parts, "/"))
	return err
}

// environmentValue reports whether an environment variable can carry a value.
func environmentValue(v string) bool { return utf8.ValidString(v) && !strings.ContainsRune(v, 0) }

func validCredential(vendor pb.AgentVendor, kind pb.VendorCredentialKind, value []byte) error {
	const (
		claude = pb.AgentVendor_AGENT_VENDOR_CLAUDE_CODE
		codex  = pb.AgentVendor_AGENT_VENDOR_OPENAI_CODEX
	)
	switch {
	case kind == pb.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_API_KEY,
		vendor == claude && kind == pb.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CLAUDE_OAUTH_TOKEN:
		if len(value) == 0 || len(value) > maxKeyBytes || !environmentValue(string(value)) || strings.TrimSpace(string(value)) != string(value) {
			return invalidf("invalid value: must be a key or token without surrounding whitespace")
		}
	case vendor == codex && kind == pb.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CODEX_AUTH_JSON:
		if len(value) > sessions.MaxAuthJSON || !sessions.ValidAuthJSON(value) {
			return invalidf("invalid value: must be a JSON object of at most 64 KiB")
		}
	default:
		return invalidf("invalid kind: the vendor does not accept this credential kind")
	}
	return nil
}

const credentialList = "vendor_credential_id::text,scope,vendor,kind,coalesce(owner_user_id,''),created_at,value_set_at,update_source"

func scanCredential(row pgx.CollectableRow) (*pb.VendorCredential, error) {
	v := &pb.VendorCredential{}
	var created, set time.Time
	err := row.Scan(&v.VendorCredentialId, &v.Scope, &v.Vendor, &v.Kind, &v.OwnerUserId, &created, &set, &v.UpdatedBy)
	v.CreatedAt, v.ValueSetAt = timestamppb.New(created), timestamppb.New(set)
	return v, err
}

func (s credentials) SetVendorCredential(ctx context.Context, r *connect.Request[pb.SetVendorCredentialRequest]) (*connect.Response[pb.SetVendorCredentialResponse], error) {
	m := r.Msg
	defer clear(m.Value)
	access := membership.Member
	if m.Scope == pb.CredentialScope_CREDENTIAL_SCOPE_ORGANIZATION {
		access = membership.Manager
	}
	user, org, err := s.authorize(ctx, m.OrganizationId, access)
	if err != nil {
		return nil, err
	}
	if err := definedEnum("scope", m.Scope, pb.CredentialScope_name); err != nil {
		return nil, err
	}
	if err := definedEnum("vendor", m.Vendor, pb.AgentVendor_name); err != nil {
		return nil, err
	}
	if err := definedEnum("kind", m.Kind, pb.VendorCredentialKind_name); err != nil {
		return nil, err
	}
	if m.Scope == pb.CredentialScope_CREDENTIAL_SCOPE_ORGANIZATION && m.Kind == pb.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CODEX_AUTH_JSON {
		return nil, invalidf("Codex auth.json can only be saved as a personal credential.")
	}
	if err := validCredential(m.Vendor, m.Kind, m.Value); err != nil {
		return nil, err
	}
	var owner *string
	binding := secrets.Binding{OrganizationID: org, Kind: secrets.VendorCredential}
	if m.Scope == pb.CredentialScope_CREDENTIAL_SCOPE_USER {
		owner, binding.OwnerUserID = &user, user
	}
	var out *pb.VendorCredential
	err = s.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := lock(ctx, tx, "vendor_credential", org, binding.OwnerUserID, m.Vendor.String()); err != nil {
			return err
		}
		if err := membership.Lock(ctx, tx, from(ctx).memberID); err != nil {
			return err
		}
		// The encryption binds the value to the row ID, so a replacement keeps it.
		err := tx.QueryRow(ctx, "SELECT vendor_credential_id::text FROM vendor_credentials WHERE organization_id=$1 AND scope=$2 AND owner_user_id IS NOT DISTINCT FROM $3 AND vendor=$4",
			org, m.Scope, owner, m.Vendor).Scan(&binding.EntityID)
		if errors.Is(err, pgx.ErrNoRows) {
			binding.EntityID, err = uuidv7.NewString()
		}
		if err != nil {
			return err
		}
		sealed := s.Keys.Seal(m.Value, binding)
		rows, err := tx.Query(ctx, `INSERT INTO vendor_credentials(vendor_credential_id,organization_id,scope,owner_user_id,vendor,kind,ciphertext,key_id,updated_by_user_id)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT(vendor_credential_id) DO UPDATE SET kind=excluded.kind,ciphertext=excluded.ciphertext,key_id=excluded.key_id,
 value_set_at=clock_timestamp(),user_generation=vendor_credentials.user_generation+1,updated_by_user_id=excluded.updated_by_user_id,update_source=1 RETURNING `+credentialList,
			binding.EntityID, org, m.Scope, owner, m.Vendor, m.Kind, sealed.Ciphertext, sealed.KeyID, user)
		if err != nil {
			return err
		}
		out, err = pgx.CollectExactlyOneRow(rows, scanCredential)
		if err != nil {
			return err
		}
		return membership.QueueActivation(ctx, tx, from(ctx).memberID)
	})
	if err != nil {
		return nil, err
	}
	s.Log.InfoContext(ctx, "vendor_credential_set", "organization_id", org, "user_id", user, "vendor_credential_id", out.VendorCredentialId)
	s.capture(user, org, analytics.CredentialRegistered, analytics.Properties{Kind: m.Kind, Scope: m.Scope})
	return connect.NewResponse(&pb.SetVendorCredentialResponse{Credential: out}), nil
}

func (s credentials) ListVendorCredentials(ctx context.Context, r *connect.Request[pb.ListVendorCredentialsRequest]) (*connect.Response[pb.ListVendorCredentialsResponse], error) {
	user, org, err := s.authorize(ctx, r.Msg.OrganizationId, membership.Member)
	if err != nil {
		return nil, err
	}
	limit, after, err := idPage(r.Msg.PageSize, r.Msg.PageToken)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Pool.Query(ctx, "SELECT "+credentialList+` FROM vendor_credentials
 WHERE organization_id=$1 AND (owner_user_id=$2 OR (owner_user_id IS NULL AND kind<>$3))
 AND vendor_credential_id>$4 ORDER BY vendor_credential_id LIMIT $5`, org, user, pb.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CODEX_AUTH_JSON, after, limit+1)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, scanCredential)
	if err != nil {
		return nil, err
	}
	out := &pb.ListVendorCredentialsResponse{}
	out.Credentials, out.NextPageToken = cut(list, limit, (*pb.VendorCredential).GetVendorCredentialId)
	return connect.NewResponse(out), nil
}

func (s credentials) DeleteVendorCredential(ctx context.Context, r *connect.Request[pb.DeleteVendorCredentialRequest]) (*connect.Response[pb.DeleteVendorCredentialResponse], error) {
	user, org, err := s.authorize(ctx, r.Msg.OrganizationId, membership.Member)
	if err != nil {
		return nil, err
	}
	id, err := canonical("vendor_credential_id", r.Msg.VendorCredentialId)
	if err != nil {
		return nil, err
	}
	var owner *string
	err = s.DB.Pool.QueryRow(ctx, "SELECT owner_user_id FROM vendor_credentials WHERE vendor_credential_id=$1 AND organization_id=$2", id, org).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && owner != nil && *owner != user {
		return nil, notFound("vendor credential")
	}
	if err != nil {
		return nil, err
	}
	if owner == nil {
		if err := s.require(ctx, membership.Manager); err != nil {
			return nil, err
		}
	}
	tag, err := s.DB.Pool.Exec(ctx, "DELETE FROM vendor_credentials WHERE vendor_credential_id=$1 AND organization_id=$2", id, org)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, notFound("vendor credential")
	}
	s.Log.InfoContext(ctx, "vendor_credential_deleted", "organization_id", org, "user_id", user, "vendor_credential_id", id)
	return connect.NewResponse(&pb.DeleteVendorCredentialResponse{}), nil
}

var secretName = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]{0,127}$")

// reservedNames belong to the bridge. Windows compares names without case.
var reservedNames = []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN", "OPENAI_API_KEY", "CODEX_API_KEY", "CODEX_HOME", "IS_SANDBOX"}

const secretList = "session_secret_id::text,name,created_at,value_set_at"

func scanSecret(row pgx.CollectableRow) (*pb.SessionSecret, error) {
	v := &pb.SessionSecret{}
	var created, set time.Time
	err := row.Scan(&v.SessionSecretId, &v.Name, &created, &set)
	v.CreatedAt, v.ValueSetAt = timestamppb.New(created), timestamppb.New(set)
	return v, err
}

func (s credentials) SetSessionSecret(ctx context.Context, r *connect.Request[pb.SetSessionSecretRequest]) (*connect.Response[pb.SetSessionSecretResponse], error) {
	m := r.Msg
	user, org, err := s.authorize(ctx, m.OrganizationId, membership.Member)
	if err != nil {
		return nil, err
	}
	// UNSPECIFIED is valid: it keeps the create-or-replace behavior.
	if _, ok := pb.SessionSecretWriteMode_name[int32(m.WriteMode)]; !ok {
		return nil, invalidf("invalid write_mode: must be a defined value")
	}
	upper := strings.ToUpper(m.Name)
	switch {
	case !secretName.MatchString(m.Name):
		return nil, invalidf("invalid name: must match %s", secretName)
	case strings.HasPrefix(upper, "SANDCREW_") || slices.Contains(reservedNames, upper):
		return nil, invalidf("invalid name: the name is reserved")
	case len(m.Value) > maxSecretBytes:
		return nil, invalidf("invalid value: must have at most 32 KiB")
	case !environmentValue(m.Value):
		return nil, invalidf("invalid value: must not contain a NUL character")
	}
	binding := secrets.Binding{OrganizationID: org, OwnerUserID: user, Kind: secrets.SessionSecret}
	var out *pb.SessionSecret
	err = s.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := lock(ctx, tx, "session_secret", org, user); err != nil {
			return err
		}
		if err := membership.Lock(ctx, tx, from(ctx).memberID); err != nil {
			return err
		}
		var count int
		var id *string
		if err := tx.QueryRow(ctx, "SELECT count(*),(max(session_secret_id::text) FILTER (WHERE name=$3)) FROM session_secrets WHERE organization_id=$1 AND owner_user_id=$2", org, user, m.Name).Scan(&count, &id); err != nil {
			return err
		}
		var err error
		if id != nil && m.WriteMode == pb.SessionSecretWriteMode_SESSION_SECRET_WRITE_MODE_CREATE {
			// The lock makes this check and the write one step, so a stale
			// client list cannot turn an add into a replacement.
			return connect.NewError(connect.CodeAlreadyExists, errors.New("A session secret with this name already exists."))
		} else if id != nil {
			binding.EntityID = *id
		} else if count >= maxSecrets {
			return connect.NewError(connect.CodeResourceExhausted, errors.New("You have reached the limit of 100 session secrets. Delete a secret first."))
		} else if binding.EntityID, err = uuidv7.NewString(); err != nil {
			return err
		}
		sealed := s.Keys.Seal([]byte(m.Value), binding)
		rows, err := tx.Query(ctx, `INSERT INTO session_secrets(session_secret_id,organization_id,owner_user_id,name,ciphertext,key_id) VALUES($1,$2,$3,$4,$5,$6)
 ON CONFLICT(session_secret_id) DO UPDATE SET ciphertext=excluded.ciphertext,key_id=excluded.key_id,value_set_at=clock_timestamp() RETURNING `+secretList,
			binding.EntityID, org, user, m.Name, sealed.Ciphertext, sealed.KeyID)
		if err != nil {
			return err
		}
		out, err = pgx.CollectExactlyOneRow(rows, scanSecret)
		return err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.SetSessionSecretResponse{Secret: out}), nil
}

func (s credentials) ListSessionSecrets(ctx context.Context, r *connect.Request[pb.ListSessionSecretsRequest]) (*connect.Response[pb.ListSessionSecretsResponse], error) {
	user, org, err := s.authorize(ctx, r.Msg.OrganizationId, membership.Member)
	if err != nil {
		return nil, err
	}
	limit, after, err := idPage(r.Msg.PageSize, r.Msg.PageToken)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Pool.Query(ctx, "SELECT "+secretList+" FROM session_secrets WHERE organization_id=$1 AND owner_user_id=$2 AND session_secret_id>$3 ORDER BY session_secret_id LIMIT $4", org, user, after, limit+1)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, scanSecret)
	if err != nil {
		return nil, err
	}
	out := &pb.ListSessionSecretsResponse{}
	out.Secrets, out.NextPageToken = cut(list, limit, (*pb.SessionSecret).GetSessionSecretId)
	return connect.NewResponse(out), nil
}

func (s credentials) DeleteSessionSecret(ctx context.Context, r *connect.Request[pb.DeleteSessionSecretRequest]) (*connect.Response[pb.DeleteSessionSecretResponse], error) {
	user, org, err := s.authorize(ctx, r.Msg.OrganizationId, membership.Member)
	if err != nil {
		return nil, err
	}
	id, err := canonical("session_secret_id", r.Msg.SessionSecretId)
	if err != nil {
		return nil, err
	}
	tag, err := s.DB.Pool.Exec(ctx, "DELETE FROM session_secrets WHERE session_secret_id=$1 AND organization_id=$2 AND owner_user_id=$3", id, org, user)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, notFound("session secret")
	}
	return connect.NewResponse(&pb.DeleteSessionSecretResponse{}), nil
}
