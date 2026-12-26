// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"unicode"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/oss-servers/gateway"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/delinoio/mono/servers/gateway-api/internal/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
)

type controlPlane struct {
	pool   *pgxpool.Pool
	box    cipher.AEAD
	limits limits
}

func openControl(ctx context.Context, url string, key []byte, limits limits) (*controlPlane, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	box, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	pool, err := db.Open(ctx, url)
	if err != nil {
		return nil, err
	}
	return &controlPlane{pool, box, limits}, nil
}

func invalid() error {
	return connect.NewError(connect.CodeInvalidArgument, errors.New("invalid installation input"))
}
func missing() error {
	return connect.NewError(connect.CodeNotFound, errors.New("installation not found"))
}
func storageError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return missing()
	}
	slog.Error("hybrid_storage_failed", "kind", fmt.Sprintf("%T", err))
	return connect.NewError(connect.CodeUnavailable, errors.New("installation state unavailable"))
}

// transactionError keeps the RPC error that a transaction returned and hides
// every other cause.
func transactionError(err error) error {
	var rpc *connect.Error
	if errors.As(err, &rpc) {
		return rpc
	}
	return storageError(err)
}

func installationID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.Version() == 7 && parsed.String() == id
}

func policyContext(id string, version uint64) []byte {
	return fmt.Appendf(nil, "gateway/policy/%s/%d", id, version)
}

func (c *controlPlane) credentials(id string) (*v1.InstallationCredentials, []byte, []byte) {
	key := make([]byte, 32)
	rand.Read(key)
	credentials := &v1.InstallationCredentials{InstallationId: id, Token: "dgh_" + rand.Text(), SigningKey: key}
	digest := sha256.Sum256([]byte(credentials.Token))
	return credentials, digest[:], c.box.Seal(nil, nil, key, []byte("gateway/signing/"+id))
}

// registrationLock is the advisory lock class of installation registration.
const registrationLock int32 = 1

type rejection string

const (
	rejectedName  rejection = "name_in_use"
	rejectedLimit rejection = "installation_limit"
)

func rejectRegistration(ctx context.Context, owner string, reason rejection) error {
	slog.WarnContext(ctx, "hybrid_registration_rejected", "reason", string(reason), "subject", owner)
	if reason == rejectedName {
		return connect.NewError(connect.CodeAlreadyExists, errors.New("installation name is in use. Rotate its credentials or use another name"))
	}
	return connect.NewError(connect.CodeResourceExhausted, errors.New("installation limit reached"))
}

func (s *server) RegisterInstallation(ctx context.Context, req *connect.Request[v1.RegisterInstallationRequest]) (*connect.Response[v1.RegisterInstallationResponse], error) {
	owner, err := s.authenticate(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Msg.Name)
	if name == "" || len(name) > 128 || strings.ContainsFunc(name, unicode.IsControl) {
		return nil, invalid()
	}
	id := uuid.Must(uuid.NewV7()).String()
	credentials, digest, key := s.control.credentials(id)
	err = pgx.BeginFunc(ctx, s.control.pool, func(tx pgx.Tx) error {
		// Serialize the registrations of one owner across replicas, so that
		// concurrent calls cannot pass the checks together. The two-key lock
		// space is separate from the one-key locks of migrations and state.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1,hashtext($2))`, registrationLock, owner); err != nil {
			return err
		}
		// This statement starts after the lock, so it sees every registration
		// that committed before.
		var total, sameName int64
		if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE name=$2 AND NOT revoked)
   FROM hybrid_installations WHERE owner_subject=$1`, owner, name).Scan(&total, &sameName); err != nil {
			return err
		}
		// A repeated registration creates nothing. The credentials are never
		// disclosed again, so the owner rotates them instead.
		if sameName > 0 {
			return rejectRegistration(ctx, owner, rejectedName)
		}
		if total >= s.control.limits.installations {
			return rejectRegistration(ctx, owner, rejectedLimit)
		}
		_, err := tx.Exec(ctx, `INSERT INTO hybrid_installations (id,owner_subject,name,token_digest,signing_key) VALUES ($1,$2,$3,$4,$5)`, id, owner, name, digest, key)
		return err
	})
	if err != nil {
		return nil, transactionError(err)
	}
	slog.InfoContext(ctx, "hybrid_registered", "installation_id", id, "subject", owner)
	return connect.NewResponse(&v1.RegisterInstallationResponse{Credentials: credentials}), nil
}

func (s *server) RotateInstallation(ctx context.Context, req *connect.Request[v1.RotateInstallationRequest]) (*connect.Response[v1.RotateInstallationResponse], error) {
	owner, err := s.authenticate(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	id := req.Msg.InstallationId
	if !installationID(id) {
		return nil, invalid()
	}
	credentials, digest, key := s.control.credentials(id)
	tag, err := s.control.pool.Exec(ctx, `UPDATE hybrid_installations SET token_digest=$3,signing_key=$4 WHERE id=$1 AND owner_subject=$2 AND NOT revoked`, id, owner, digest, key)
	if err != nil {
		return nil, storageError(err)
	}
	if tag.RowsAffected() == 0 {
		return nil, missing()
	}
	slog.InfoContext(ctx, "hybrid_rotated", "installation_id", id, "subject", owner)
	return connect.NewResponse(&v1.RotateInstallationResponse{Credentials: credentials}), nil
}

func (s *server) RevokeInstallation(ctx context.Context, req *connect.Request[v1.RevokeInstallationRequest]) (*connect.Response[v1.RevokeInstallationResponse], error) {
	owner, err := s.authenticate(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	id := req.Msg.InstallationId
	if !installationID(id) {
		return nil, invalid()
	}
	tag, err := s.control.pool.Exec(ctx, `UPDATE hybrid_installations SET token_digest=NULL,signing_key=NULL,revoked=true WHERE id=$1 AND owner_subject=$2`, id, owner)
	if err != nil {
		return nil, storageError(err)
	}
	if tag.RowsAffected() == 0 {
		return nil, missing()
	}
	slog.InfoContext(ctx, "hybrid_revoked", "installation_id", id, "subject", owner)
	return connect.NewResponse(&v1.RevokeInstallationResponse{}), nil
}

func (s *server) PublishPolicy(ctx context.Context, req *connect.Request[v1.PublishPolicyRequest]) (*connect.Response[v1.PublishPolicyResponse], error) {
	owner, err := s.authenticate(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	id, version, raw := req.Msg.InstallationId, req.Msg.ExpectedVersion, []byte(req.Msg.ConfigurationJson)
	if !installationID(id) || version >= math.MaxInt64 || len(raw) > 2<<20 || gateway.ValidateHybridConfiguration(raw) != nil {
		return nil, invalid()
	}
	sealed := s.control.box.Seal(nil, nil, raw, policyContext(id, version+1))
	tag, err := s.control.pool.Exec(ctx, `UPDATE hybrid_installations SET version=version+1,configuration=$4
   WHERE id=$1 AND owner_subject=$2 AND version=$3 AND NOT revoked`, id, owner, version, sealed)
	if err != nil {
		return nil, storageError(err)
	}
	if tag.RowsAffected() == 0 {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("refresh installation before publishing"))
	}
	slog.InfoContext(ctx, "hybrid_published", "installation_id", id, "version", version+1, "subject", owner)
	return connect.NewResponse(&v1.PublishPolicyResponse{Version: version + 1}), nil
}

const summaryColumns = `id::text,name,version,revoked,status,reported_unix`

func scanInstallation(row pgx.Row, extra ...any) (*v1.Installation, error) {
	item := new(v1.Installation)
	var status []byte
	fields := []any{&item.InstallationId, &item.Name, &item.Version, &item.Revoked, &status, &item.ReportedUnix}
	if err := row.Scan(append(fields, extra...)...); err != nil {
		return nil, err
	}
	if item.ReportedUnix != 0 {
		item.Status = new(v1.HybridStatus)
		if err := proto.Unmarshal(status, item.Status); err != nil {
			return nil, err
		}
	}
	return item, nil
}

func (s *server) ListInstallations(ctx context.Context, req *connect.Request[v1.ListInstallationsRequest]) (*connect.Response[v1.ListInstallationsResponse], error) {
	owner, err := s.authenticate(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	rows, err := s.control.pool.Query(ctx, `SELECT `+summaryColumns+` FROM hybrid_installations WHERE owner_subject=$1 ORDER BY id DESC`, owner)
	if err != nil {
		return nil, storageError(err)
	}
	defer rows.Close()
	result := new(v1.ListInstallationsResponse)
	for rows.Next() {
		item, err := scanInstallation(rows)
		if err != nil {
			return nil, storageError(err)
		}
		result.Installations = append(result.Installations, item)
	}
	if err := rows.Err(); err != nil {
		return nil, storageError(err)
	}
	return connect.NewResponse(result), nil
}

func (s *server) GetInstallation(ctx context.Context, req *connect.Request[v1.GetInstallationRequest]) (*connect.Response[v1.GetInstallationResponse], error) {
	owner, err := s.authenticate(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	id, before := req.Msg.InstallationId, req.Msg.BeforeUnix
	if !installationID(id) || before < 0 {
		return nil, invalid()
	}
	var sealed []byte
	item, err := scanInstallation(s.control.pool.QueryRow(ctx, `SELECT `+summaryColumns+`,configuration FROM hybrid_installations WHERE id=$1 AND owner_subject=$2`, id, owner), &sealed)
	if err != nil {
		return nil, storageError(err)
	}
	result := &v1.GetInstallationResponse{Installation: item}
	if item.Version > 0 {
		raw, err := s.control.box.Open(nil, nil, sealed, policyContext(id, item.Version))
		if err != nil {
			return nil, storageError(err)
		}
		result.ConfigurationJson = string(raw)
	}
	if before == 0 {
		before = math.MaxInt64
	}
	rows, err := s.control.pool.Query(ctx, `SELECT hour_unix,requests,input_tokens,output_tokens,cost_usd_micros
  FROM hybrid_usage WHERE installation_id=$1 AND hour_unix<$2 ORDER BY hour_unix DESC LIMIT 168`, id, before)
	if err != nil {
		return nil, storageError(err)
	}
	defer rows.Close()
	for rows.Next() {
		u := new(v1.HybridUsage)
		if err := rows.Scan(&u.HourUnix, &u.Requests, &u.InputTokens, &u.OutputTokens, &u.MicroUsd); err != nil {
			return nil, storageError(err)
		}
		result.Usage = append(result.Usage, u)
	}
	if err := rows.Err(); err != nil {
		return nil, storageError(err)
	}
	return connect.NewResponse(result), nil
}
