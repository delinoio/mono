// SPDX-License-Identifier: FSL-1.1-ALv2

package notify

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/delinoio/mono/internal/backoff"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/config"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/secrets"
	"github.com/jackc/pgx/v5"
)

type Reason string

const (
	TurnEnded           Reason = "TURN_ENDED"
	PermissionRequested Reason = "PERMISSION_REQUESTED"
	DeviceLost          Reason = "DEVICE_LOST"
	RestoreFailed       Reason = "RESTORE_FAILED"
	RetentionExpired    Reason = "PAUSED_RETENTION_EXPIRED"
	BridgeUnsupported   Reason = "BRIDGE_UNSUPPORTED"
)

type Payload struct {
	OrganizationID string `json:"organization_id"`
	SessionID      string `json:"session_id"`
	Label          string `json:"label,omitempty"`
	Reason         Reason `json:"reason"`
}
type Sender struct {
	db     *db.DB
	keys   *secrets.Keyring
	vapid  *config.VAPID
	client *http.Client
	sleep  func(context.Context, time.Duration) error
}

// New returns a sender. A nil client selects the one that refuses private
// destinations, because subscription URLs come from browsers.
func New(d *db.DB, c config.Config, client *http.Client) *Sender {
	if client == nil {
		client = pushClient()
	}
	return &Sender{d, c.Keys, c.VAPID, client, backoff.Sleep}
}

type subscription struct {
	ID, Endpoint, KeyID string
	Ciphertext          []byte
}

// Send reads the owner and label from the session. A deleted session or
// an active viewer suppresses delivery, including a retry after backoff.
func (s *Sender) Send(ctx context.Context, session string, reason Reason) error {
	if s.vapid == nil {
		return nil
	}
	switch reason {
	case TurnEnded, PermissionRequested, DeviceLost, RestoreFailed, RetentionExpired, BridgeUnsupported:
	default:
		return errors.New("invalid notification reason")
	}
	var owner string
	p := Payload{SessionID: session, Reason: reason}
	err := s.db.Pool.QueryRow(ctx, "SELECT organization_id::text,owner_user_id,label FROM sessions WHERE session_id=$1", session).Scan(&p.OrganizationID, &owner, &p.Label)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	payload, err := json.Marshal(p)
	if err != nil {
		return err
	}
	rows, err := s.db.Pool.Query(ctx, "SELECT push_subscription_id::text,endpoint,key_id,ciphertext FROM push_subscriptions WHERE user_id=$1", owner)
	if err != nil {
		return err
	}
	subs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[subscription])
	if err != nil {
		return err
	}
	var failures []error
	for _, sub := range subs {
		if err := s.deliver(ctx, sub, owner, session, payload); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.WarnContext(ctx, "push_delivery_failed", "session_id", session, "push_subscription_id", sub.ID)
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
func (s *Sender) deliver(ctx context.Context, sub subscription, owner, session string, payload []byte) error {
	raw, err := s.keys.Open(secrets.Sealed{KeyID: sub.KeyID, Ciphertext: sub.Ciphertext}, secrets.Binding{OwnerUserID: owner, Kind: secrets.PushSubscription, EntityID: sub.ID})
	if err != nil {
		return err
	}
	defer clear(raw)
	var keys Keys
	if json.Unmarshal(raw, &keys) != nil {
		return errKeys
	}
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			if err := s.sleep(ctx, time.Second<<(attempt-1)); err != nil {
				return err
			}
		}
		var active bool
		err = s.db.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sessions WHERE session_id=$1 AND owner_user_id=$2)
 AND EXISTS(SELECT 1 FROM push_subscriptions WHERE push_subscription_id=$3 AND user_id=$2 AND endpoint=$4)
 AND NOT EXISTS(SELECT 1 FROM session_viewers WHERE session_id=$1 AND user_id=$2 AND heartbeat_at>=now()-interval '90 seconds')`, session, owner, sub.ID, sub.Endpoint).Scan(&active)
		if err != nil || !active {
			return err
		}
		status, err := s.post(ctx, sub.Endpoint, keys, payload)
		if err != nil {
			continue
		}
		if status == 404 || status == 410 {
			_, err = s.db.Pool.Exec(ctx, "DELETE FROM push_subscriptions WHERE push_subscription_id=$1 AND user_id=$2 AND endpoint=$3", sub.ID, owner, sub.Endpoint)
			return err
		}
		if status >= 200 && status < 300 {
			_, err = s.db.Pool.Exec(ctx, "UPDATE push_subscriptions SET last_success_at=now() WHERE push_subscription_id=$1 AND user_id=$2", sub.ID, owner)
			return err
		}
	}
	return errors.New("push delivery retries exhausted")
}
