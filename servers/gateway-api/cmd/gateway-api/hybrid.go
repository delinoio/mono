// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"

	"connectrpc.com/connect"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
)

func unauthorized() error {
	return connect.NewError(connect.CodeUnauthenticated, errors.New("installation authentication required"))
}

func tokenDigest(h http.Header) []byte {
	token := bearer(h)
	if !strings.HasPrefix(token, "dgh_") {
		return nil
	}
	digest := sha256.Sum256([]byte(token))
	return digest[:]
}

func (s *server) Fetch(ctx context.Context, req *connect.Request[v1.HybridFetchRequest]) (*connect.Response[v1.HybridRevision], error) {
	id := req.Msg.InstallationId
	digest := tokenDigest(req.Header())
	if !installationID(id) || digest == nil {
		return nil, unauthorized()
	}
	var version uint64
	var sealed []byte
	err := s.control.pool.QueryRow(ctx, `SELECT version,configuration FROM hybrid_installations
  WHERE id=$1 AND token_digest=$2 AND NOT revoked`, id, digest).Scan(&version, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, unauthorized()
	}
	if err != nil {
		return nil, storageError(err)
	}
	if version == 0 {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("policy not published"))
	}
	raw, err := s.control.box.Open(nil, nil, sealed, policyContext(id, version))
	if err != nil {
		return nil, storageError(err)
	}
	return connect.NewResponse(&v1.HybridRevision{InstallationId: id, Version: version, Configuration: raw, ExpiresUnix: time.Now().Add(5 * time.Minute).Unix()}), nil
}

func validEvent(event *v1.HybridEvent, now time.Time) bool {
	if event.EventId == "" || len(event.EventId) > 128 || strings.ContainsFunc(event.EventId, unicode.IsControl) || len(event.ProtoReflect().GetUnknown()) > 0 {
		return false
	}
	if u := event.GetUsage(); u != nil {
		return len(u.ProtoReflect().GetUnknown()) == 0 && u.HourUnix > 0 && u.HourUnix%3600 == 0 && u.HourUnix < now.UTC().Truncate(time.Hour).Unix() && u.Requests > 0 && u.InputTokens >= 0 && u.OutputTokens >= 0 && u.MicroUsd >= 0
	}
	status := event.GetStatus()
	return status != nil && len(status.ProtoReflect().GetUnknown()) == 0 && status.LastSyncUnix >= 0 && status.ExpiresUnix >= 0
}

func (s *server) Deliver(ctx context.Context, req *connect.Request[v1.HybridEvent]) (*connect.Response[v1.HybridReceipt], error) {
	event := req.Msg
	id := event.InstallationId
	digest := tokenDigest(req.Header())
	sigs := req.Header().Values("X-Delino-Gateway-Signature")
	if !installationID(id) || digest == nil || len(sigs) != 1 {
		return nil, unauthorized()
	}
	if !validEvent(event, time.Now()) {
		return nil, invalid()
	}
	raw, err := (proto.MarshalOptions{Deterministic: true}).Marshal(event)
	if err != nil {
		return nil, invalid()
	}
	err = pgx.BeginFunc(ctx, s.control.pool, func(tx pgx.Tx) error {
		// Serialize credential changes with receipt creation and aggregation.
		var sealed []byte
		var receipts int64
		err := tx.QueryRow(ctx, `SELECT signing_key,receipt_count FROM hybrid_installations
   WHERE id=$1 AND token_digest=$2 AND NOT revoked FOR UPDATE`, id, digest).Scan(&sealed, &receipts)
		if errors.Is(err, pgx.ErrNoRows) {
			return unauthorized()
		}
		if err != nil {
			return err
		}
		key, err := s.control.box.Open(nil, nil, sealed, []byte("gateway/signing/"+id))
		if err != nil {
			return err
		}
		mac := hmac.New(sha256.New, key)
		mac.Write(raw)
		if !hmac.Equal([]byte(sigs[0]), []byte("sha256="+hex.EncodeToString(mac.Sum(nil)))) {
			return unauthorized()
		}
		// The row lock keeps this count current until the transaction ends.
		return storeEvent(ctx, tx, event, sha256.Sum256(raw), receipts >= s.control.limits.receipts)
	})
	if err != nil {
		return nil, transactionError(err)
	}
	return connect.NewResponse(&v1.HybridReceipt{InstallationId: id, EventId: event.EventId}), nil
}

// storeEvent records the receipt of one event and applies the event once. A
// full installation accepts only event IDs that it already stored.
func storeEvent(ctx context.Context, tx pgx.Tx, event *v1.HybridEvent, digest [32]byte, full bool) error {
	id := event.InstallationId
	tag, err := tx.Exec(ctx, `INSERT INTO hybrid_receipts VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, id, event.EventId, digest[:])
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		var matches bool
		if err := tx.QueryRow(ctx, `SELECT digest=$3 FROM hybrid_receipts WHERE installation_id=$1 AND event_id=$2`, id, event.EventId, digest[:]).Scan(&matches); err != nil {
			return err
		}
		if !matches {
			return connect.NewError(connect.CodeAlreadyExists, errors.New("event ID has different data"))
		}
		return nil
	}
	if full {
		// The error rolls back the new receipt. The installation keeps the
		// event and can deliver it after the capacity is raised.
		slog.WarnContext(ctx, "hybrid_receipt_capacity_reached", "installation_id", id)
		return connect.NewError(connect.CodeResourceExhausted, errors.New("installation event capacity reached"))
	}
	if u := event.GetUsage(); u != nil {
		_, err = tx.Exec(ctx, `INSERT INTO hybrid_usage VALUES ($1,$2,$3,$4,$5,$6)
   ON CONFLICT (installation_id,hour_unix) DO UPDATE SET
   requests=hybrid_usage.requests+EXCLUDED.requests,
   input_tokens=hybrid_usage.input_tokens+EXCLUDED.input_tokens,
   output_tokens=hybrid_usage.output_tokens+EXCLUDED.output_tokens,
   cost_usd_micros=hybrid_usage.cost_usd_micros+EXCLUDED.cost_usd_micros`,
			id, u.HourUnix, u.Requests, u.InputTokens, u.OutputTokens, u.MicroUsd)
		return err
	}
	status, err := proto.Marshal(event.GetStatus())
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE hybrid_installations SET status=$2,reported_unix=$3 WHERE id=$1`, id, status, time.Now().Unix())
	return err
}
