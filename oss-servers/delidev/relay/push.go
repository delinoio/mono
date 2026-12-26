// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/delinoio/mono/oss-servers/delidev/internal/push"
	"github.com/delinoio/mono/oss-servers/delidev/internal/store"
	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

// eventLifetime is how long a platform keeps an event for a device that is
// offline.
const eventLifetime = 24 * time.Hour

// APNsEnvironment selects the server of Apple Push Notification service.
type APNsEnvironment string

const (
	// APNsProduction is for apps from the App Store and TestFlight.
	APNsProduction APNsEnvironment = "production"
	// APNsSandbox is for apps with a development signature.
	APNsSandbox APNsEnvironment = "sandbox"
)

// APNsConfig has the token signing key of the Apple developer team that signs
// the app.
type APNsConfig struct {
	// Key is the text of the .p8 file.
	Key    []byte
	KeyID  string
	TeamID string
	// Topic is the bundle ID of the app.
	Topic string
	// Environment defaults to APNsProduction.
	Environment APNsEnvironment

	// url and transport replace Apple's server in tests.
	url       string
	transport http.RoundTripper
}

// FCMConfig has the service account of the Firebase project of the app.
type FCMConfig struct {
	// ServiceAccount is the text of the JSON key file.
	ServiceAccount []byte

	// url replaces Google's server in tests.
	url string
}

// pushKind is the `kind` value of the data of a push message.
type pushKind string

const (
	pushEvent pushKind = "event"
	pushCheck pushKind = "check"
)

func newSenders(cfg Config, now func() time.Time) (map[delidevv1.Platform]push.Sender, error) {
	senders := map[delidevv1.Platform]push.Sender{}
	if c := cfg.APNs; c != nil {
		url := c.url
		if url == "" {
			switch c.Environment {
			case "", APNsProduction:
				url = push.APNsProduction
			case APNsSandbox:
				url = push.APNsSandbox
			default:
				return nil, errors.New("the APNs environment must be production or sandbox")
			}
		}
		sender, err := push.NewAPNs(push.APNsConfig{Key: c.Key, KeyID: c.KeyID, TeamID: c.TeamID, Topic: c.Topic, URL: url, Now: now, Transport: c.transport})
		if err != nil {
			return nil, fmt.Errorf("configure APNs: %w", err)
		}
		senders[delidevv1.Platform_PLATFORM_IOS] = sender
	}
	if c := cfg.FCM; c != nil {
		sender, err := push.NewFCM(push.FCMConfig{ServiceAccount: c.ServiceAccount, URL: c.url, Now: now})
		if err != nil {
			return nil, fmt.Errorf("configure FCM: %w", err)
		}
		senders[delidevv1.Platform_PLATFORM_ANDROID] = sender
	}
	return senders, nil
}

// eventMessage makes the push of an event. The relay contract defines the data.
func eventMessage(event *delidevv1.Event) push.Message {
	received := event.GetReceivedAt().AsTime()
	data := map[string]string{
		"kind": string(pushEvent), "event_id": event.GetEventId(), "service_id": serviceIDs[event.GetService()],
		"connection_id": event.GetConnectionId(), "event_type": event.GetEventType().String(), "title": event.GetTitle(),
		"received_at": received.Format(time.RFC3339),
	}
	if event.ResourceId != nil {
		data["resource_id"] = event.GetResourceId()
	}
	return push.Message{Collapse: event.GetEventId(), Title: event.GetTitle(), Thread: event.GetConnectionId(), Data: data, Expires: received.Add(eventLifetime)}
}

// push queues a message for a mobile device. id is the event or check ID.
func (r *Relay) push(ctx context.Context, d store.Device, id string, m push.Message) {
	if d.PushToken == "" {
		return
	}
	if !r.pushes.Add(push.Push{DeviceID: d.ID, Platform: d.Platform, Token: d.PushToken, Message: m}) {
		reason := "queue_full"
		if !r.pushes.Supports(d.Platform) {
			reason = "platform_not_configured"
		}
		r.log.LogAttrs(ctx, slog.LevelWarn, "relay_push_dropped", slog.String("device_id", d.ID), slog.String("message_id", id),
			slog.String("platform", d.Platform.String()), slog.String("reason", reason))
	}
}

// pushed logs an attempt and deletes a device whose token is no longer valid.
func (r *Relay) pushed(ctx context.Context, a push.Attempt) {
	data := a.Push.Message.Data
	id := data["event_id"]
	if id == "" {
		id = data["check_id"]
	}
	attrs := []slog.Attr{
		slog.String("device_id", a.Push.DeviceID), slog.String("message_id", id), slog.String("platform", a.Push.Platform.String()),
		slog.Int("attempt", a.Number), slog.Duration("duration", a.Duration),
	}
	level, result := slog.LevelInfo, "sent"
	if a.Err != nil {
		level, result = slog.LevelWarn, string(a.Err.Class)
		attrs = append(attrs, slog.Int("status", a.Err.Status), slog.String("reason", a.Err.Reason), slog.Bool("retry", a.Retry))
	}
	r.log.LogAttrs(ctx, level, "relay_push", append(attrs, slog.String("result", result))...)
	if a.Err == nil || a.Err.Class != push.ClassInvalidToken {
		return
	}
	deleted, err := r.store.DeleteDeviceWithToken(ctx, a.Push.DeviceID, a.Push.Token)
	if err != nil {
		r.log.LogAttrs(ctx, slog.LevelError, "relay_device_delete_failed", slog.String("device_id", a.Push.DeviceID), errorAttr(err))
	}
	if deleted {
		r.deviceDeleted(ctx, a.Push.DeviceID, deletedToken)
	}
}
