// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/uuidv7"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/internal/weborigin"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/notify"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/secrets"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sessions"
)

type notifications struct{ *Service }

func (s notifications) GetWebPushConfig(context.Context, *connect.Request[pb.GetWebPushConfigRequest]) (*connect.Response[pb.GetWebPushConfigResponse], error) {
	if s.VAPID == nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("Web Push notifications are not configured."))
	}
	return connect.NewResponse(&pb.GetWebPushConfigResponse{VapidPublicKey: s.VAPID.PublicKey}), nil
}

func pushOrigin(endpoint string) (string, bool) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || len(endpoint) > 2048 || !sessions.ValidText(endpoint, 2048) || strings.Contains(endpoint, "#") {
		return "", false
	}
	return weborigin.Canonical(u)
}

const subscriptionList = "push_subscription_id::text,label,endpoint,created_at"

func scanSubscription(row pgx.CollectableRow) (*pb.PushSubscription, error) {
	v := &pb.PushSubscription{}
	var endpoint string
	var created time.Time
	err := row.Scan(&v.PushSubscriptionId, &v.Label, &endpoint, &created)
	v.EndpointOrigin, _ = pushOrigin(endpoint)
	v.CreatedAt = timestamppb.New(created)
	return v, err
}

func (s notifications) RegisterPushSubscription(ctx context.Context, r *connect.Request[pb.RegisterPushSubscriptionRequest]) (*connect.Response[pb.RegisterPushSubscriptionResponse], error) {
	m, user := r.Msg, from(ctx).user
	if s.VAPID == nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("Web Push notifications are not configured."))
	}
	if _, ok := pushOrigin(m.Endpoint); !ok {
		return nil, invalidf("invalid endpoint: must be an https URL")
	}
	if !sessions.ValidText(m.Label, 100) {
		return nil, invalidf("invalid label: must have at most 100 characters and no control characters")
	}
	keys := notify.Keys{P256DH: strings.TrimRight(m.P256DhKey, "="), Auth: strings.TrimRight(m.AuthKey, "=")}
	public, err := base64.RawURLEncoding.DecodeString(keys.P256DH)
	if err == nil {
		_, err = ecdh.P256().NewPublicKey(public)
	}
	if err != nil {
		return nil, invalidf("invalid p256dh_key: must be a P-256 public key in base64url")
	}
	if auth, err := base64.RawURLEncoding.DecodeString(keys.Auth); err != nil || len(auth) != 16 {
		return nil, invalidf("invalid auth_key: must be 16 bytes in base64url")
	}
	raw, err := json.Marshal(keys)
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	id, err := uuidv7.NewString()
	if err != nil {
		return nil, err
	}
	summary := []rune(strings.ToValidUTF8(r.Header().Get("User-Agent"), ""))
	summary = summary[:min(len(summary), 200)]
	var out *pb.PushSubscription
	err = s.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := lock(ctx, tx, "push_subscription", m.Endpoint); err != nil {
			return err
		}
		// One browser profile has one endpoint. It belongs to the user who
		// registered it last.
		var owner string
		err := tx.QueryRow(ctx, "DELETE FROM push_subscriptions WHERE endpoint=$1 AND user_id<>$2 RETURNING user_id", m.Endpoint, user).Scan(&owner)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		err = tx.QueryRow(ctx, "SELECT push_subscription_id::text FROM push_subscriptions WHERE endpoint=$1 FOR UPDATE", m.Endpoint).Scan(&id)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		sealed := s.Keys.Seal(raw, secrets.Binding{OwnerUserID: user, Kind: secrets.PushSubscription, EntityID: id})
		rows, err := tx.Query(ctx, `INSERT INTO push_subscriptions(push_subscription_id,user_id,endpoint,ciphertext,key_id,label,user_agent_summary) VALUES($1,$2,$3,$4,$5,$6,$7)
 ON CONFLICT(push_subscription_id) DO UPDATE SET ciphertext=excluded.ciphertext,key_id=excluded.key_id,label=excluded.label,user_agent_summary=excluded.user_agent_summary RETURNING `+subscriptionList,
			id, user, m.Endpoint, sealed.Ciphertext, sealed.KeyID, m.Label, string(summary))
		if err != nil {
			return err
		}
		out, err = pgx.CollectExactlyOneRow(rows, scanSubscription)
		return err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.RegisterPushSubscriptionResponse{Subscription: out}), nil
}

func (s notifications) ListPushSubscriptions(ctx context.Context, r *connect.Request[pb.ListPushSubscriptionsRequest]) (*connect.Response[pb.ListPushSubscriptionsResponse], error) {
	limit, after, err := idPage(r.Msg.PageSize, r.Msg.PageToken)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Pool.Query(ctx, "SELECT "+subscriptionList+" FROM push_subscriptions WHERE user_id=$1 AND push_subscription_id>$2 ORDER BY push_subscription_id LIMIT $3", from(ctx).user, after, limit+1)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, scanSubscription)
	if err != nil {
		return nil, err
	}
	out := &pb.ListPushSubscriptionsResponse{}
	out.Subscriptions, out.NextPageToken = cut(list, limit, (*pb.PushSubscription).GetPushSubscriptionId)
	return connect.NewResponse(out), nil
}

func (s notifications) DeletePushSubscription(ctx context.Context, r *connect.Request[pb.DeletePushSubscriptionRequest]) (*connect.Response[pb.DeletePushSubscriptionResponse], error) {
	id, err := canonical("push_subscription_id", r.Msg.PushSubscriptionId)
	if err != nil {
		return nil, err
	}
	tag, err := s.DB.Pool.Exec(ctx, "DELETE FROM push_subscriptions WHERE push_subscription_id=$1 AND user_id=$2", id, from(ctx).user)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, notFound("push subscription")
	}
	return connect.NewResponse(&pb.DeletePushSubscriptionResponse{}), nil
}
