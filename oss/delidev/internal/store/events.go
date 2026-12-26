// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

// ErrDuplicate reports a repeated delivery of an event.
var ErrDuplicate = errors.New("duplicate event")

const (
	channel = "delidev_relay"
	// listenCheck is how often an idle listener checks its connection.
	listenCheck   = 30 * time.Second
	listenTimeout = 10 * time.Second
)

// WebhookEndpoint returns the endpoint of an endpoint secret. An endpoint for
// check requests accepts no webhook, so it does not exist here.
func (s *Store) WebhookEndpoint(ctx context.Context, secret string) (Endpoint, error) {
	hash, ok := ParseSecret(secret)
	if !ok {
		return Endpoint{}, ErrNotFound
	}
	return scanEndpoint(s.pool.QueryRow(ctx, "SELECT "+endpointColumns+" FROM endpoints WHERE secret_hash = $1 AND event_source = $2",
		hash[:], delidevv1.EventSource_EVENT_SOURCE_WEBHOOK))
}

// AcceptEvent remembers the key of an event and returns the subscribed devices
// that allow accepts. It reports ErrDuplicate when it remembers the key already.
// When allow accepts no device, it reports ErrLimit and does not remember the
// key, so that the service can deliver the event again.
func (s *Store) AcceptEvent(ctx context.Context, endpointID string, key Hash, remember time.Duration, allow func(Device) bool) ([]Device, error) {
	var devices []Device
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var found string
		err := tx.QueryRow(ctx, "SELECT id::text FROM endpoints WHERE id = $1 FOR KEY SHARE", endpointID).Scan(&found)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		now := s.now()
		tag, err := tx.Exec(ctx, `INSERT INTO event_keys (endpoint_id, key, expires_at) VALUES ($1, $2, $3)
			ON CONFLICT (endpoint_id, key) DO UPDATE SET expires_at = EXCLUDED.expires_at WHERE event_keys.expires_at <= $4`,
			endpointID, key[:], now.Add(remember), now)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrDuplicate
		}
		rows, err := tx.Query(ctx, `SELECT d.id::text, d.platform, COALESCE(d.push_token, '')
			FROM subscriptions s JOIN devices d ON d.id = s.device_id WHERE s.endpoint_id = $1 ORDER BY d.id`, endpointID)
		if err != nil {
			return err
		}
		subscribed, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Device])
		if err != nil {
			return err
		}
		for _, d := range subscribed {
			if allow(d) {
				devices = append(devices, d)
			}
		}
		if len(subscribed) > 0 && len(devices) == 0 {
			return ErrLimit
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return devices, nil
}

// DeleteExpiredKeys forgets the event keys whose time is over.
func (s *Store) DeleteExpiredKeys(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, "DELETE FROM event_keys WHERE expires_at <= $1", s.now())
	return err
}

// Notify sends a payload to the listeners of every relay process.
func (s *Store) Notify(ctx context.Context, payload string) error {
	_, err := s.pool.Exec(ctx, "SELECT pg_notify($1, $2)", channel, payload)
	return err
}

// Listen calls receive for each payload of Notify until the context is done or
// the connection fails. It calls ready when it listens. It needs a session of its
// own, so the database URL must not name a pooler in transaction mode.
func (s *Store) Listen(ctx context.Context, ready func(), receive func(payload string)) error {
	conn, err := pgx.ConnectConfig(ctx, s.pool.Config().ConnConfig)
	if err != nil {
		return err
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), listenTimeout)
		defer cancel()
		_ = conn.Close(closeCtx)
	}()
	if _, err := conn.Exec(ctx, "LISTEN "+channel); err != nil {
		return err
	}
	ready()
	for {
		waitCtx, cancel := context.WithTimeout(ctx, listenCheck)
		notification, err := conn.WaitForNotification(waitCtx)
		cancel()
		switch {
		case err == nil:
			receive(notification.Payload)
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, context.DeadlineExceeded) && !conn.IsClosed():
			// An idle connection can be broken without a notice.
			pingCtx, cancel := context.WithTimeout(ctx, listenTimeout)
			err := conn.Ping(pingCtx)
			cancel()
			if err != nil {
				return err
			}
		default:
			return err
		}
	}
}
