// SPDX-License-Identifier: Apache-2.0

// Package store keeps the devices, endpoints and subscriptions of the relay in
// PostgreSQL. It stores hashes of the credentials and never an event body or
// title.
//
// Transactions lock a device before endpoints, and endpoints in the order of
// their IDs, so that concurrent changes cannot deadlock.
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/go/uuidv7"
	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

var (
	// ErrNotFound reports a device, endpoint or subscription that does not exist
	// or that the caller may not know about.
	ErrNotFound = errors.New("not found")
	// ErrLimit reports that a device has the maximum number of subscriptions.
	ErrLimit = errors.New("subscription limit reached")
)

// seenInterval limits how often a contact writes the last contact time.
const seenInterval = time.Hour

// Device is a registered installation. PushToken is empty when it has none.
type Device struct {
	ID        string
	Platform  delidevv1.Platform
	PushToken string
}

// Endpoint is an endpoint without its secrets.
type Endpoint struct {
	ID           string
	Service      delidevv1.Service
	ConnectionID string
	Source       delidevv1.EventSource
}

// Store is the relay database. Now is the clock of every stored timestamp.
type Store struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

// Open connects to PostgreSQL and applies the migrations. Errors contain no
// part of the URL.
func Open(ctx context.Context, url string, now func() time.Time) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil || url == "" {
		// The parse error can quote the URL.
		return nil, errors.New("invalid database URL")
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if err := migrate(ctx, cfg.ConnConfig); err != nil {
		pool.Close()
		return nil, fmt.Errorf("migrate database: %w", err)
	}
	return &Store{pool: pool, now: now}, nil
}

// Close closes every connection.
func (s *Store) Close() { s.pool.Close() }

// Ping reports whether the database answers.
func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// takePushToken removes a push token from every other device. A platform gives a
// token to one installation, so an older registration with it is stale. The lock
// makes concurrent transactions with one token run one after the other.
func takePushToken(ctx context.Context, tx pgx.Tx, id string, platform delidevv1.Platform, token string) error {
	if token == "" {
		return nil
	}
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, $2))", token, int64(platform)); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, "UPDATE devices SET push_token = NULL WHERE platform = $1 AND push_token = $2 AND id <> $3", platform, token, id)
	return err
}

func nullable(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}

// retryDeadlock runs a transaction again when PostgreSQL ended it to resolve a
// deadlock. Two devices that exchange their push tokens can cause one.
func (s *Store) retryDeadlock(ctx context.Context, run func(pgx.Tx) error) error {
	for attempt := 0; ; attempt++ {
		err := pgx.BeginFunc(ctx, s.pool, run)
		var pgErr *pgconn.PgError
		// 40P01 is deadlock_detected.
		if attempt < 3 && errors.As(err, &pgErr) && pgErr.Code == "40P01" {
			continue
		}
		return err
	}
}

// Register creates a device and returns its ID and its credential.
func (s *Store) Register(ctx context.Context, platform delidevv1.Platform, pushToken string) (id, credential string, err error) {
	id, err = uuidv7.NewString()
	if err != nil {
		return "", "", err
	}
	credential, hash := NewSecret()
	err = s.retryDeadlock(ctx, func(tx pgx.Tx) error {
		if err := takePushToken(ctx, tx, id, platform, pushToken); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO devices (id, platform, push_token, credential_hash, created_at, last_seen_at)
			VALUES ($1, $2, $3, $4, $5, $5)`, id, platform, nullable(pushToken), hash[:], s.now())
		return err
	})
	if err != nil {
		return "", "", err
	}
	return id, credential, nil
}

// Authenticate returns the device of a credential and records the contact.
func (s *Store) Authenticate(ctx context.Context, credential string) (Device, error) {
	hash, ok := ParseSecret(credential)
	if !ok {
		return Device{}, ErrNotFound
	}
	var d Device
	var token *string
	var seen time.Time
	err := s.pool.QueryRow(ctx, "SELECT id::text, platform, push_token, last_seen_at FROM devices WHERE credential_hash = $1", hash[:]).
		Scan(&d.ID, &d.Platform, &token, &seen)
	if errors.Is(err, pgx.ErrNoRows) {
		return Device{}, ErrNotFound
	}
	if err != nil {
		return Device{}, err
	}
	if token != nil {
		d.PushToken = *token
	}
	if now := s.now(); now.Sub(seen) >= seenInterval {
		tag, err := s.pool.Exec(ctx, "UPDATE devices SET last_seen_at = GREATEST(last_seen_at, $2) WHERE id = $1", d.ID, now)
		if err != nil {
			return Device{}, err
		}
		if tag.RowsAffected() == 0 {
			return Device{}, ErrNotFound
		}
	}
	return d, nil
}

// SetPushToken replaces the push token of a device.
func (s *Store) SetPushToken(ctx context.Context, d Device, token string) error {
	return s.retryDeadlock(ctx, func(tx pgx.Tx) error {
		if err := takePushToken(ctx, tx, d.ID, d.Platform, token); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, "UPDATE devices SET push_token = $2 WHERE id = $1", d.ID, token)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return err
	})
}

// lockDevice locks a device against concurrent changes of its subscriptions.
func lockDevice(ctx context.Context, tx pgx.Tx, id string) error {
	var found string
	err := tx.QueryRow(ctx, "SELECT id::text FROM devices WHERE id = $1 FOR UPDATE", id).Scan(&found)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// deleteLockedDevice deletes a device that the transaction holds, and the
// endpoints that it leaves without a subscription.
func deleteLockedDevice(ctx context.Context, tx pgx.Tx, id string) error {
	rows, err := tx.Query(ctx, `SELECT id::text FROM endpoints
		WHERE id IN (SELECT endpoint_id FROM subscriptions WHERE device_id = $1) ORDER BY id FOR UPDATE`, id)
	if err != nil {
		return err
	}
	endpoints, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "DELETE FROM devices WHERE id = $1", id); err != nil {
		return err
	}
	return deleteUnused(ctx, tx, endpoints)
}

// deleteUnused deletes the endpoints that have no subscription. The transaction
// holds a lock on each, so no device can subscribe at the same time.
func deleteUnused(ctx context.Context, tx pgx.Tx, endpoints []string) error {
	_, err := tx.Exec(ctx, `DELETE FROM endpoints e WHERE id = ANY($1::uuid[])
		AND NOT EXISTS (SELECT 1 FROM subscriptions WHERE endpoint_id = e.id)`, endpoints)
	return err
}

// DeleteDevice deletes a device and the endpoints that only it subscribes to.
func (s *Store) DeleteDevice(ctx context.Context, id string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockDevice(ctx, tx, id); err != nil {
			return err
		}
		return deleteLockedDevice(ctx, tx, id)
	})
}

// DeleteDeviceWithToken deletes a device whose push token the platform rejected.
// It keeps the device when the app replaced the token, and reports whether it
// deleted the device.
func (s *Store) DeleteDeviceWithToken(ctx context.Context, id, token string) (bool, error) {
	deleted := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var current *string
		if err := tx.QueryRow(ctx, "SELECT push_token FROM devices WHERE id = $1 FOR UPDATE", id).Scan(&current); err != nil {
			return err
		}
		if current == nil || *current != token {
			return nil
		}
		deleted = true
		return deleteLockedDevice(ctx, tx, id)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return deleted && err == nil, err
}

func checkLimit(ctx context.Context, tx pgx.Tx, deviceID string, limit int) error {
	var count int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM subscriptions WHERE device_id = $1", deviceID).Scan(&count); err != nil {
		return err
	}
	if count >= limit {
		return ErrLimit
	}
	return nil
}

func (s *Store) subscribe(ctx context.Context, tx pgx.Tx, deviceID string, e Endpoint) error {
	_, err := tx.Exec(ctx, "INSERT INTO subscriptions (device_id, endpoint_id, created_at, next_check_at) VALUES ($1, $2, $3, $4)", deviceID, e.ID, s.now(), s.firstCheck(e))
	return err
}

// CreateEndpoint creates an endpoint and subscribes the device. A device has at
// most limit subscriptions. The ID of e is ignored.
func (s *Store) CreateEndpoint(ctx context.Context, deviceID string, e Endpoint, limit int) (id, secret, subscriptionSecret string, err error) {
	id, err = uuidv7.NewString()
	if err != nil {
		return "", "", "", err
	}
	secret, hash := NewSecret()
	subscriptionSecret, subscriptionHash := NewSecret()
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockDevice(ctx, tx, deviceID); err != nil {
			return err
		}
		if err := checkLimit(ctx, tx, deviceID, limit); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO endpoints (id, secret_hash, subscription_secret_hash, service, connection_id, event_source, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, hash[:], subscriptionHash[:], e.Service, e.ConnectionID, e.Source, s.now()); err != nil {
			return err
		}
		e.ID = id
		return s.subscribe(ctx, tx, deviceID, e)
	})
	if err != nil {
		return "", "", "", err
	}
	return id, secret, subscriptionSecret, nil
}

const endpointColumns = "id::text, service, connection_id::text, event_source"

func scanEndpoint(row pgx.Row) (Endpoint, error) {
	var e Endpoint
	err := row.Scan(&e.ID, &e.Service, &e.ConnectionID, &e.Source)
	if errors.Is(err, pgx.ErrNoRows) {
		return Endpoint{}, ErrNotFound
	}
	return e, err
}

// Subscribe subscribes a device to the endpoint of a subscription secret.
func (s *Store) Subscribe(ctx context.Context, deviceID, subscriptionSecret string, limit int) (Endpoint, error) {
	hash, ok := ParseSecret(subscriptionSecret)
	if !ok {
		return Endpoint{}, ErrNotFound
	}
	var e Endpoint
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockDevice(ctx, tx, deviceID); err != nil {
			return err
		}
		var err error
		if e, err = scanEndpoint(tx.QueryRow(ctx, "SELECT "+endpointColumns+" FROM endpoints WHERE subscription_secret_hash = $1 FOR UPDATE", hash[:])); err != nil {
			return err
		}
		var subscribed bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM subscriptions WHERE device_id = $1 AND endpoint_id = $2)", deviceID, e.ID).Scan(&subscribed); err != nil || subscribed {
			return err
		}
		if err := checkLimit(ctx, tx, deviceID, limit); err != nil {
			return err
		}
		return s.subscribe(ctx, tx, deviceID, e)
	})
	if err != nil {
		return Endpoint{}, err
	}
	return e, nil
}

// lockSubscribed locks an endpoint that the device subscribes to. Another
// endpoint gives the same result as one that does not exist.
func lockSubscribed(ctx context.Context, tx pgx.Tx, deviceID, endpointID string) error {
	_, err := scanEndpoint(tx.QueryRow(ctx, "SELECT "+endpointColumns+` FROM endpoints e WHERE id = $2
		AND EXISTS (SELECT 1 FROM subscriptions WHERE device_id = $1 AND endpoint_id = e.id) FOR UPDATE`, deviceID, endpointID))
	return err
}

// Unsubscribe ends the subscription of a device and deletes the endpoint when
// no subscription is left.
func (s *Store) Unsubscribe(ctx context.Context, deviceID, endpointID string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockDevice(ctx, tx, deviceID); err != nil {
			return err
		}
		if err := lockSubscribed(ctx, tx, deviceID, endpointID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM subscriptions WHERE device_id = $1 AND endpoint_id = $2", deviceID, endpointID); err != nil {
			return err
		}
		return deleteUnused(ctx, tx, []string{endpointID})
	})
}

// DeleteEndpoint deletes an endpoint that the device subscribes to, for all its
// devices.
func (s *Store) DeleteEndpoint(ctx context.Context, deviceID, endpointID string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockDevice(ctx, tx, deviceID); err != nil {
			return err
		}
		if err := lockSubscribed(ctx, tx, deviceID, endpointID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "DELETE FROM endpoints WHERE id = $1", endpointID)
		return err
	})
}

// DeleteInactive deletes the devices whose last contact was before the time and
// returns their IDs. Each device has a transaction of its own, and several relay
// processes can run it at the same time.
func (s *Store) DeleteInactive(ctx context.Context, before time.Time) ([]string, error) {
	var deleted []string
	for {
		var id string
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `SELECT id::text FROM devices WHERE last_seen_at < $1
				ORDER BY last_seen_at LIMIT 1 FOR UPDATE SKIP LOCKED`, before).Scan(&id); err != nil {
				return err
			}
			return deleteLockedDevice(ctx, tx, id)
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return deleted, nil
		}
		if err != nil {
			return deleted, err
		}
		deleted = append(deleted, id)
	}
}

// QueryRowForTest runs a query that a test of another package needs to look at
// the stored rows.
func (s *Store) QueryRowForTest(ctx context.Context, query string, args ...any) pgx.Row {
	return s.pool.QueryRow(ctx, query, args...)
}
