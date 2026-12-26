// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/oss-servers/delidev/internal/hooks"
	"github.com/delinoio/mono/oss-servers/delidev/internal/store"
	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

const (
	hookPrefix = "/v1/hooks/"
	// maxWebhookBytes is the maximum size of a webhook body.
	maxWebhookBytes = 1 << 20
	// identifiedTime is how long the relay detects a repeated delivery by the
	// identifiers of the service.
	identifiedTime = time.Hour
	// unidentifiedTime applies to a body without an identifier. An equal body can
	// be a new event, for example when a monitor fails again, so it is short.
	unidentifiedTime = time.Minute
	// storeTimeout lets the relay finish an accepted webhook when the service
	// closes the connection early.
	storeTimeout = 10 * time.Second
)

// hookResult is the result of a webhook in the log.
type hookResult string

const (
	hookAccepted    hookResult = "accepted"
	hookDuplicate   hookResult = "duplicate"
	hookUnknown     hookResult = "unknown_endpoint"
	hookTooLarge    hookResult = "too_large"
	hookUnreadable  hookResult = "unreadable"
	hookInvalid     hookResult = "invalid_format"
	hookRateLimited hookResult = "rate_limited"
	hookFailed      hookResult = "failed"
)

var hookResponses = map[hookResult]struct {
	status int
	text   string
}{
	hookAccepted:    {http.StatusOK, "ok"},
	hookDuplicate:   {http.StatusOK, "ok"},
	hookUnknown:     {http.StatusNotFound, "not found"},
	hookTooLarge:    {http.StatusRequestEntityTooLarge, "the body is larger than 1 MiB"},
	hookUnreadable:  {http.StatusBadRequest, "the body could not be read"},
	hookInvalid:     {http.StatusBadRequest, "the body is not in the format of the service"},
	hookRateLimited: {http.StatusTooManyRequests, "too many events"},
	hookFailed:      {http.StatusInternalServerError, "internal error"},
}

func (r *Relay) webhook(w http.ResponseWriter, req *http.Request) {
	result := r.acceptWebhook(w, req)
	annotate(req.Context(), slog.Any("result", result))
	response := hookResponses[result]
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(response.status)
	_, _ = io.WriteString(w, response.text+"\n")
}

func (r *Relay) acceptWebhook(w http.ResponseWriter, req *http.Request) hookResult {
	ctx := req.Context()
	// Every unknown endpoint gets the same response, before the relay reads the
	// body.
	endpoint, err := r.store.WebhookEndpoint(ctx, req.PathValue("secret"))
	if errors.Is(err, store.ErrNotFound) {
		return hookUnknown
	}
	if err != nil {
		_ = r.internal(ctx, err)
		return hookFailed
	}
	annotate(ctx, slog.String("endpoint_id", endpoint.ID), slog.String("service_id", serviceIDs[endpoint.Service]))
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxWebhookBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return hookTooLarge
	}
	if err != nil {
		return hookUnreadable
	}
	parsed, err := hooks.Parse(endpoint.Service, body)
	if err != nil {
		return hookInvalid
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancel()
	remember := unidentifiedTime
	if parsed.Identified {
		remember = identifiedTime
	}
	devices, err := r.store.AcceptEvent(ctx, endpoint.ID, store.Hash(parsed.Key), remember, func(d store.Device) bool { return r.events.Allow(d.ID) })
	switch {
	case errors.Is(err, store.ErrDuplicate):
		return hookDuplicate
	case errors.Is(err, store.ErrLimit):
		return hookRateLimited
	case errors.Is(err, store.ErrNotFound):
		return hookUnknown
	case err != nil:
		_ = r.internal(ctx, err)
		return hookFailed
	}
	id, err := uuidv7.NewString()
	if err != nil {
		_ = r.internal(ctx, err)
		return hookFailed
	}
	event := &delidevv1.Event{
		EventId: id, Service: endpoint.Service, ConnectionId: endpoint.ConnectionID,
		EventType: parsed.Type, Title: parsed.Title, ReceivedAt: timestamppb.New(r.now()),
	}
	if parsed.ResourceID != "" {
		event.ResourceId = proto.String(parsed.ResourceID)
	}
	annotate(ctx, slog.String("event_id", id), slog.String("event_type", parsed.Type.String()), slog.Int("devices", len(devices)))
	r.deliver(ctx, event, devices)
	return hookAccepted
}

// deliver sends an event to the devices.
func (r *Relay) deliver(ctx context.Context, event *delidevv1.Event, devices []store.Device) {
	message := eventMessage(event)
	var desktops []string
	for _, d := range devices {
		if isDesktop(d.Platform) {
			desktops = append(desktops, d.ID)
		} else {
			r.push(ctx, d, event.GetEventId(), message)
		}
	}
	r.bus.send(desktops, event.GetEventId(), &delidevv1.WatchEventsResponse{Message: &delidevv1.WatchEventsResponse_Event{Event: event}})
}
