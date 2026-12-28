// SPDX-License-Identifier: Apache-2.0

// Package store serializes short transitions across gateway replicas.
// Do not perform external calls while holding the installation row lock.
package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrLegacyState = errors.New("incompatible installation state. Use a new database for Delino Gateway")

type DB[T any] struct {
	pool *pgxpool.Pool
	box  cipher.AEAD
	name string
}

func Open[T any](ctx context.Context, url, name string, key []byte) (*DB[T], error) {
	if len(key) != 32 || url == "" || name == "" {
		return nil, errors.New("database URL, installation and 32-byte key required")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	box, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, errors.New("invalid database configuration")
	}
	d := &DB[T]{pool, box, name}
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(1824295131)"); err != nil {
			return err
		}
		// Never bootstrap a second owner alongside a previous installation.
		// The old ciphertext and backup format require the original binary.
		var legacy bool
		if err := tx.QueryRow(ctx, "SELECT to_regclass('openproxy_state') IS NOT NULL").Scan(&legacy); err != nil {
			return err
		}
		if legacy {
			return ErrLegacyState
		}
		if _, err := tx.Exec(ctx, "CREATE TABLE IF NOT EXISTS delino_gateway_state (installation text PRIMARY KEY, schema_version integer NOT NULL, payload bytea NOT NULL)"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, documentTable); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "INSERT INTO delino_gateway_state VALUES ($1,1,$2) ON CONFLICT DO NOTHING", name, d.encode([]byte("{}")))
		return err
	})
	if err == nil {
		err = d.View(ctx, func(*T) error { return nil })
	}
	if err != nil {
		d.Close()
		if errors.Is(err, ErrLegacyState) {
			return nil, ErrLegacyState
		}
		return nil, errors.New("cannot initialize installation state")
	}
	return d, nil
}
func (d *DB[T]) Close()                         { d.pool.Close() }
func (d *DB[T]) Ping(ctx context.Context) error { return d.pool.Ping(ctx) }
func (d *DB[T]) aad() []byte                    { return []byte("delino-gateway/v1/" + d.name) }
func (d *DB[T]) encode(b []byte) []byte         { return d.box.Seal(nil, nil, b, d.aad()) }
func (d *DB[T]) View(ctx context.Context, fn func(*T) error) error {
	return d.transaction(ctx, false, func(_ pgx.Tx, s *T) error { return fn(s) })
}
func (d *DB[T]) Update(ctx context.Context, fn func(*T) error) error {
	return d.UpdateTx(ctx, func(_ pgx.Tx, s *T) error { return fn(s) })
}

// UpdateTx includes related database writes in the same commit as the state.
func (d *DB[T]) UpdateTx(ctx context.Context, fn func(pgx.Tx, *T) error) error {
	return d.transaction(ctx, true, fn)
}
func (d *DB[T]) transaction(ctx context.Context, write bool, fn func(pgx.Tx, *T) error) error {
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		q := "SELECT payload FROM delino_gateway_state WHERE installation=$1 AND schema_version=1"
		if write {
			q += " FOR UPDATE"
		}
		var raw []byte
		if err := tx.QueryRow(ctx, q, d.name).Scan(&raw); err != nil {
			return err
		}
		payload, err := d.box.Open(nil, nil, raw, d.aad())
		if err != nil {
			return errors.New("state integrity failure")
		}
		var state T
		if err := json.Unmarshal(payload, &state); err != nil {
			return err
		}
		if err := fn(tx, &state); err != nil {
			return err
		}
		if !write {
			return nil
		}
		b, err := json.Marshal(state)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE delino_gateway_state SET payload=$1 WHERE installation=$2", d.encode(b), d.name)
		return err
	})
}
