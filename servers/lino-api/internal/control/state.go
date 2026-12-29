// SPDX-License-Identifier: FSL-1.1-ALv2

// Package control connects the owner's durable assistant to the public API
// and background workers. Only the API validates end-user credentials.
package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/lino-api/internal/assistant"
	"github.com/delinoio/mono/servers/lino-api/internal/db"
	"github.com/delinoio/mono/servers/lino-api/internal/memory"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type store struct{ pool *pgxpool.Pool }

type stateDecodeError struct{ error }

func (e stateDecodeError) Unwrap() error { return e.error }

func decodeState(payload []byte) (assistant.State, error) {
	var state assistant.State
	if err := json.Unmarshal(payload, &state); err != nil {
		return state, stateDecodeError{err}
	}
	return state, nil
}

func (s store) read(ctx context.Context, owner string) (assistant.State, error) {
	var payload []byte
	err := s.pool.QueryRow(ctx, "SELECT state FROM assistants WHERE owner_id=$1", owner).Scan(&payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return assistant.NewState(), nil
	}
	if err != nil {
		return assistant.State{}, db.WrapError(err)
	}
	return decodeState(payload)
}

func (s store) update(ctx context.Context, owner string, fn func(*assistant.State) error) error {
	return s.change(ctx, owner, func(_ pgx.Tx, state *assistant.State) error { return fn(state) })
}

// change locks a single owner's state only for the transition. Network actions
// run between transitions. A worker with an expired lease cannot commit results.
func (s store) change(ctx context.Context, owner string, fn func(pgx.Tx, *assistant.State) error) error {
	begin := func(ctx context.Context) (pgx.Tx, error) {
		return s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	}
	return db.RunTx(ctx, begin, func(tx pgx.Tx) error {
		lease, _ := ctx.Value(leaseKey{}).(string)
		if lease == "" {
			initial, err := json.Marshal(assistant.NewState())
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO assistants (owner_id,state) VALUES ($1,$2) ON CONFLICT DO NOTHING`, owner, initial)
			if err != nil {
				return db.WrapError(err)
			}
		}
		var payload []byte
		err := tx.QueryRow(ctx, `SELECT state FROM assistants WHERE owner_id=$1
   AND ($2::text='' OR (lease_id::text=$2 AND lease_until>clock_timestamp())) FOR UPDATE`, owner, lease).Scan(&payload)
		if err != nil {
			return db.WrapError(err)
		}
		state, err := decodeState(payload)
		if err != nil {
			return err
		}
		if err = fn(tx, &state); err != nil {
			return err
		}
		updated, err := json.Marshal(state)
		if err != nil {
			return err
		}
		var wake *time.Time
		if next := state.NextWake(); !next.IsZero() {
			wake = &next
		}
		_, err = tx.Exec(ctx, `UPDATE assistants SET state=$2,next_wake=$3 WHERE owner_id=$1`, owner, updated, wake)
		return db.WrapError(err)
	})
}

// send preserves idempotency even after the conversation window rolls over.
// The receipt stores no message text. A retry already has the original body.
func (s store) send(ctx context.Context, owner, requestID, text string, ids []string) (assistant.Message, error) {
	var message assistant.Message
	if !uuidv7.Valid(requestID) || len(ids) > 24 || len(text) > 8192 {
		return message, assistant.ErrInvalid
	}
	requestID = strings.ToLower(requestID)
	ids = slices.Clone(ids)
	for i, id := range ids {
		if !uuidv7.Valid(id) {
			return message, assistant.ErrInvalid
		}
		ids[i] = strings.ToLower(id)
	}
	payload, err := json.Marshal(struct {
		Text string
		IDs  []string `json:",omitempty"`
	}{text, ids})
	if err != nil {
		return message, err
	}
	digest := sha256.Sum256(payload)
	err = s.change(ctx, owner, func(tx pgx.Tx, state *assistant.State) error {
		var fingerprint []byte
		var at time.Time
		err := tx.QueryRow(ctx, `SELECT fingerprint,created_at FROM message_receipts WHERE owner_id=$1 AND request_id=$2`, owner, requestID).Scan(&fingerprint, &at)
		if err == nil {
			if !bytes.Equal(fingerprint, digest[:]) {
				return assistant.ErrConflict
			}
			message = assistant.Message{ID: requestID, Role: "user", CreatedAt: at, Text: text, MemoryIDs: ids}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return db.WrapError(err)
		}
		ok, err := memory.InTx(tx).Exists(ctx, owner, ids)
		if err != nil {
			return err
		}
		if !ok {
			return memory.ErrNotFound
		}
		message, err = state.SendMessage(requestID, text, ids)
		if err != nil {
			return err
		}
		// Postgres timestamps have microsecond precision. Return exactly the
		// time the caller would get again after a lost reply.
		message.CreatedAt = message.CreatedAt.Truncate(time.Microsecond)
		_, err = tx.Exec(ctx, `INSERT INTO message_receipts(owner_id,request_id,fingerprint,created_at) VALUES ($1,$2,$3,$4)`, owner, requestID, digest[:], message.CreatedAt)
		return db.WrapError(err)
	})
	return message, err
}
