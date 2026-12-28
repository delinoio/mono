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
	"github.com/jackc/pgx/v5/pgconn"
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

// step names the read that stopped a notification before its first delivery
// attempt.
type step string

const (
	sessionLookup     step = "SESSION_LOOKUP"
	subscriptionQuery step = "SUBSCRIPTION_QUERY"
	subscriptionRows  step = "SUBSCRIPTION_ROWS"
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

type deliveryErrorKind string

const (
	deliveryDecrypt    deliveryErrorKind = "DECRYPT"
	deliveryKeys       deliveryErrorKind = "KEYS"
	deliveryRequest    deliveryErrorKind = "REQUEST"
	deliveryTransport  deliveryErrorKind = "TRANSPORT"
	deliveryHTTPStatus deliveryErrorKind = "HTTP_STATUS"
	deliveryDatabase   deliveryErrorKind = "DATABASE"
	deliveryDeadline   deliveryErrorKind = "DEADLINE"
)

// A delivery failure carries only fields safe to log. The zero value indicates
// a successful, pruned or suppressed delivery.
type deliveryFailure struct {
	kind       deliveryErrorKind
	attempts   int
	httpStatus int
	sqlstate   string
}

func (f deliveryFailure) Error() string {
	return "push delivery failed: " + string(f.kind)
}

func (f deliveryFailure) log(ctx context.Context, sessionID, subscriptionID string) {
	fields := []any{"session_id", sessionID, "push_subscription_id", subscriptionID, "error_kind", string(f.kind), "attempts", f.attempts}
	if f.kind == deliveryHTTPStatus {
		fields = append(fields, "http_status", f.httpStatus)
	}
	if f.sqlstate != "" {
		fields = append(fields, "sqlstate", f.sqlstate)
	}
	slog.WarnContext(ctx, "push_delivery_failed", fields...)
}

func databaseFailure(attempts int, err error) deliveryFailure {
	failure := deliveryFailure{kind: deliveryDatabase, attempts: attempts}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		failure.sqlstate = pg.Code
	}
	return failure
}

// Send reads the owner and label from the session. A deleted session or
// an active viewer suppresses delivery, including a retry after backoff. Send logs
// dropped notifications and deliveries, so callers do not have to.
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
		return dropped(ctx, session, reason, sessionLookup, err)
	}
	payload, err := json.Marshal(p)
	if err != nil {
		return err
	}
	rows, err := s.db.Pool.Query(ctx, "SELECT push_subscription_id::text,endpoint,key_id,ciphertext FROM push_subscriptions WHERE user_id=$1", owner)
	if err != nil {
		return dropped(ctx, session, reason, subscriptionQuery, err)
	}
	subs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[subscription])
	if err != nil {
		// pgx can report a failed query only while it reads the rows, so only a
		// scan error means that a returned row is the failure.
		at := subscriptionQuery
		var scan pgx.ScanArgError
		if errors.As(err, &scan) {
			at = subscriptionRows
		}
		return dropped(ctx, session, reason, at, err)
	}
	var failures []error
	for i, sub := range subs {
		var failure deliveryFailure
		if ctx.Err() == nil {
			failure = s.deliver(ctx, sub, owner, session, payload)
			if failure.kind == "" {
				continue
			}
		}
		if err := ctx.Err(); err != nil {
			if err == context.DeadlineExceeded {
				deadline := deliveryFailure{kind: deliveryDeadline, attempts: failure.attempts}
				deadline.log(ctx, session, sub.ID)
				deadline.attempts = 0
				for _, remaining := range subs[i+1:] {
					deadline.log(ctx, session, remaining.ID)
				}
			}
			return err
		}
		failure.log(ctx, session, sub.ID)
		failures = append(failures, failure)
	}
	return errors.Join(failures...)
}

// dropped records a notification that no subscription receives and returns err.
// The record omits the error text, which can quote stored subscription values.
func dropped(ctx context.Context, session string, reason Reason, at step, err error) error {
	slog.WarnContext(ctx, "push_notification_failed", "session_id", session, "reason", string(reason), "step", string(at))
	return err
}
func (s *Sender) deliver(ctx context.Context, sub subscription, owner, session string, payload []byte) deliveryFailure {
	raw, err := s.keys.Open(secrets.Sealed{KeyID: sub.KeyID, Ciphertext: sub.Ciphertext}, secrets.Binding{OwnerUserID: owner, Kind: secrets.PushSubscription, EntityID: sub.ID})
	if err != nil {
		return deliveryFailure{kind: deliveryDecrypt}
	}
	defer clear(raw)
	var keys Keys
	if json.Unmarshal(raw, &keys) != nil {
		return deliveryFailure{kind: deliveryKeys}
	}
	var lastFailure deliveryFailure
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			if err := s.sleep(ctx, time.Second<<(attempt-1)); err != nil {
				return lastFailure
			}
		}
		var active bool
		err = s.db.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sessions WHERE session_id=$1 AND owner_user_id=$2)
 AND EXISTS(SELECT 1 FROM push_subscriptions WHERE push_subscription_id=$3 AND user_id=$2 AND endpoint=$4)
 AND NOT EXISTS(SELECT 1 FROM session_viewers WHERE session_id=$1 AND user_id=$2 AND heartbeat_at>=now()-interval '90 seconds')`, session, owner, sub.ID, sub.Endpoint).Scan(&active)
		if err != nil {
			return databaseFailure(attempt, err)
		}
		if !active {
			return deliveryFailure{}
		}
		status, kind := s.post(ctx, sub.Endpoint, keys, payload)
		if kind != "" {
			lastFailure = deliveryFailure{kind: kind, attempts: attempt + 1}
			continue
		}
		attempts := attempt + 1
		if status == 404 || status == 410 {
			_, err = s.db.Pool.Exec(ctx, "DELETE FROM push_subscriptions WHERE push_subscription_id=$1 AND user_id=$2 AND endpoint=$3", sub.ID, owner, sub.Endpoint)
		} else if status >= 200 && status < 300 {
			_, err = s.db.Pool.Exec(ctx, "UPDATE push_subscriptions SET last_success_at=now() WHERE push_subscription_id=$1 AND user_id=$2", sub.ID, owner)
		} else {
			lastFailure = deliveryFailure{kind: deliveryHTTPStatus, attempts: attempts, httpStatus: status}
			continue
		}
		if err != nil {
			return databaseFailure(attempts, err)
		}
		return deliveryFailure{}
	}
	return lastFailure
}
