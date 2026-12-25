// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"context"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"unicode"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/oss/delidev/internal/store"
	delidevv1 "github.com/delinoio/mono/oss/delidev/proto/v1"
	"github.com/delinoio/mono/oss/delidev/proto/v1/delidevv1connect"
)

// maxPushTokenBytes is well above the tokens of both platforms, which do not
// document a fixed size.
const maxPushTokenBytes = 1024

// serviceIDs are the stable service IDs of stored connections and pushes.
var serviceIDs = map[delidevv1.Service]string{
	delidevv1.Service_SERVICE_SENTRY:         "sentry",
	delidevv1.Service_SERVICE_GLITCHTIP:      "glitchtip",
	delidevv1.Service_SERVICE_GRAFANA:        "grafana",
	delidevv1.Service_SERVICE_CLOUDFLARE:     "cloudflare",
	delidevv1.Service_SERVICE_POSTHOG:        "posthog",
	delidevv1.Service_SERVICE_SEARCH_CONSOLE: "search_console",
	delidevv1.Service_SERVICE_SUPABASE:       "supabase",
	delidevv1.Service_SERVICE_FIREBASE:       "firebase",
}

type deviceKey struct{}

// deviceFrom returns the device that the interceptor authenticated.
func deviceFrom(ctx context.Context) store.Device {
	d, _ := ctx.Value(deviceKey{}).(store.Device)
	return d
}

// authInterceptor requires a device credential for every RPC except
// RegisterDevice.
type authInterceptor struct{ relay *Relay }

func (i *authInterceptor) authenticate(ctx context.Context, procedure string, header http.Header) (context.Context, error) {
	if procedure == delidevv1connect.RelayServiceRegisterDeviceProcedure {
		return ctx, nil
	}
	unauthenticated := connect.NewError(connect.CodeUnauthenticated, errors.New("a valid device credential is required"))
	scheme, credential, ok := strings.Cut(header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "bearer") {
		return nil, unauthenticated
	}
	device, err := i.relay.store.Authenticate(ctx, credential)
	if errors.Is(err, store.ErrNotFound) {
		return nil, unauthenticated
	}
	if err != nil {
		return nil, i.relay.internal(ctx, err)
	}
	annotate(ctx, slog.String("device_id", device.ID))
	return context.WithValue(ctx, deviceKey{}, device), nil
}

func (i *authInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (res connect.AnyResponse, err error) {
		defer func() { annotateResult(ctx, err) }()
		authenticated, err := i.authenticate(ctx, req.Spec().Procedure, req.Header())
		if err != nil {
			return nil, err
		}
		return next(authenticated, req)
	}
}

func (i *authInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) (err error) {
		defer func() { annotateResult(ctx, err) }()
		authenticated, err := i.authenticate(ctx, conn.Spec().Procedure, conn.RequestHeader())
		if err != nil {
			return err
		}
		return next(authenticated, conn)
	}
}

func (i *authInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

// annotateResult adds the result of an RPC to the access log record. A stream
// reports its error after the HTTP status.
func annotateResult(ctx context.Context, err error) {
	result := "ok"
	if err != nil {
		result = connect.CodeOf(err).String()
	}
	annotate(ctx, slog.String("result", result))
}

// internal logs an unexpected error and returns one without details.
func (r *Relay) internal(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return connect.NewError(connect.CodeCanceled, errors.New("the request was canceled"))
	}
	r.log.LogAttrs(ctx, slog.LevelError, "relay_request_failed", errorAttr(err))
	return connect.NewError(connect.CodeInternal, errors.New("internal error"))
}

// service implements the RPCs. WatchEvents is not implemented yet.
type service struct {
	delidevv1connect.UnimplementedRelayServiceHandler
	relay *Relay
}

func invalid(message string) error {
	return connect.NewError(connect.CodeInvalidArgument, errors.New(message))
}

func (s *service) storeError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, errors.New("not found"))
	case errors.Is(err, store.ErrLimit):
		return connect.NewError(connect.CodeResourceExhausted, errors.New("the device has the maximum number of subscriptions"))
	default:
		return s.relay.internal(ctx, err)
	}
}

// canonicalPushToken checks a push token and returns its canonical form. APNs
// tokens are hexadecimal, so both cases name the same device.
func canonicalPushToken(platform delidevv1.Platform, token string) (string, error) {
	if len(token) > maxPushTokenBytes {
		return "", invalid("the push token is too long")
	}
	switch platform {
	case delidevv1.Platform_PLATFORM_IOS:
		if _, err := hex.DecodeString(token); err != nil {
			return "", invalid("an iOS push token must be hexadecimal")
		}
		return strings.ToLower(token), nil
	case delidevv1.Platform_PLATFORM_ANDROID:
		if strings.ContainsFunc(token, func(r rune) bool { return r > unicode.MaxASCII || !unicode.IsGraphic(r) || r == ' ' }) {
			return "", invalid("the push token has an invalid character")
		}
		return token, nil
	case delidevv1.Platform_PLATFORM_MACOS, delidevv1.Platform_PLATFORM_WINDOWS, delidevv1.Platform_PLATFORM_LINUX:
		if token != "" {
			return "", invalid("a desktop device has no push token")
		}
		return "", nil
	default:
		return "", invalid("the platform is not supported")
	}
}

func (s *service) RegisterDevice(ctx context.Context, req *connect.Request[delidevv1.RegisterDeviceRequest]) (*connect.Response[delidevv1.RegisterDeviceResponse], error) {
	token, err := canonicalPushToken(req.Msg.GetPlatform(), req.Msg.GetPushToken())
	if err != nil {
		return nil, err
	}
	if !s.relay.registrations.Allow(sourceAddress(s.relay.proxies, req.Peer().Addr, req.Header())) {
		return nil, connect.NewError(connect.CodeResourceExhausted, errors.New("too many registrations"))
	}
	id, credential, err := s.relay.store.Register(ctx, req.Msg.GetPlatform(), token)
	if err != nil {
		return nil, s.relay.internal(ctx, err)
	}
	annotate(ctx, slog.String("device_id", id), slog.String("platform", req.Msg.GetPlatform().String()))
	return connect.NewResponse(&delidevv1.RegisterDeviceResponse{DeviceId: id, DeviceCredential: credential}), nil
}

func (s *service) UpdatePushToken(ctx context.Context, req *connect.Request[delidevv1.UpdatePushTokenRequest]) (*connect.Response[delidevv1.UpdatePushTokenResponse], error) {
	device := deviceFrom(ctx)
	if isDesktop(device.Platform) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("a desktop device has no push token"))
	}
	token, err := canonicalPushToken(device.Platform, req.Msg.GetPushToken())
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, invalid("a push token is required")
	}
	if err := s.relay.store.SetPushToken(ctx, device, token); err != nil {
		return nil, s.storeError(ctx, err)
	}
	return connect.NewResponse(&delidevv1.UpdatePushTokenResponse{}), nil
}

func (s *service) DeleteDevice(ctx context.Context, _ *connect.Request[delidevv1.DeleteDeviceRequest]) (*connect.Response[delidevv1.DeleteDeviceResponse], error) {
	id := deviceFrom(ctx).ID
	if err := s.relay.store.DeleteDevice(ctx, id); err != nil {
		return nil, s.storeError(ctx, err)
	}
	s.relay.logDeviceDeleted(ctx, id, deletedByDevice)
	return connect.NewResponse(&delidevv1.DeleteDeviceResponse{}), nil
}

func isDesktop(platform delidevv1.Platform) bool {
	switch platform {
	case delidevv1.Platform_PLATFORM_MACOS, delidevv1.Platform_PLATFORM_WINDOWS, delidevv1.Platform_PLATFORM_LINUX:
		return true
	default:
		return false
	}
}

// supports reports whether the events of a service can start in this way.
func supports(service delidevv1.Service, source delidevv1.EventSource) bool {
	switch source {
	case delidevv1.EventSource_EVENT_SOURCE_WEBHOOK:
		return serviceIDs[service] != "" && service != delidevv1.Service_SERVICE_SEARCH_CONSOLE
	case delidevv1.EventSource_EVENT_SOURCE_CHECK_REQUEST:
		return service == delidevv1.Service_SERVICE_SEARCH_CONSOLE || service == delidevv1.Service_SERVICE_SUPABASE
	default:
		return false
	}
}

func (s *service) CreateEndpoint(ctx context.Context, req *connect.Request[delidevv1.CreateEndpointRequest]) (*connect.Response[delidevv1.CreateEndpointResponse], error) {
	endpoint := store.Endpoint{Service: req.Msg.GetService(), ConnectionID: req.Msg.GetConnectionId(), Source: req.Msg.GetEventSource()}
	if serviceIDs[endpoint.Service] == "" {
		return nil, invalid("the service is not supported")
	}
	if !supports(endpoint.Service, endpoint.Source) {
		return nil, invalid("the service does not support this event source")
	}
	if !uuidv7.Valid(endpoint.ConnectionID) {
		return nil, invalid("the connection ID must be a UUID v7")
	}
	device := deviceFrom(ctx)
	if !s.relay.creations.Allow(device.ID) {
		return nil, connect.NewError(connect.CodeResourceExhausted, errors.New("too many new endpoints"))
	}
	id, secret, subscriptionSecret, err := s.relay.store.CreateEndpoint(ctx, device.ID, endpoint, s.relay.limits.Subscriptions)
	if err != nil {
		return nil, s.storeError(ctx, err)
	}
	annotate(ctx, slog.String("endpoint_id", id), slog.String("service_id", serviceIDs[endpoint.Service]))
	return connect.NewResponse(&delidevv1.CreateEndpointResponse{EndpointId: id, EndpointSecret: secret, SubscriptionSecret: subscriptionSecret}), nil
}

func (s *service) SubscribeEndpoint(ctx context.Context, req *connect.Request[delidevv1.SubscribeEndpointRequest]) (*connect.Response[delidevv1.SubscribeEndpointResponse], error) {
	endpoint, err := s.relay.store.Subscribe(ctx, deviceFrom(ctx).ID, req.Msg.GetSubscriptionSecret(), s.relay.limits.Subscriptions)
	if err != nil {
		return nil, s.storeError(ctx, err)
	}
	annotate(ctx, slog.String("endpoint_id", endpoint.ID), slog.String("service_id", serviceIDs[endpoint.Service]))
	return connect.NewResponse(&delidevv1.SubscribeEndpointResponse{
		EndpointId: endpoint.ID, Service: endpoint.Service, ConnectionId: endpoint.ConnectionID, EventSource: endpoint.Source,
	}), nil
}

func (s *service) UnsubscribeEndpoint(ctx context.Context, req *connect.Request[delidevv1.UnsubscribeEndpointRequest]) (*connect.Response[delidevv1.UnsubscribeEndpointResponse], error) {
	id := req.Msg.GetEndpointId()
	if !uuidv7.Valid(id) {
		return nil, invalid("the endpoint ID must be a UUID v7")
	}
	annotate(ctx, slog.String("endpoint_id", id))
	if err := s.relay.store.Unsubscribe(ctx, deviceFrom(ctx).ID, id); err != nil {
		return nil, s.storeError(ctx, err)
	}
	return connect.NewResponse(&delidevv1.UnsubscribeEndpointResponse{}), nil
}

func (s *service) DeleteEndpoint(ctx context.Context, req *connect.Request[delidevv1.DeleteEndpointRequest]) (*connect.Response[delidevv1.DeleteEndpointResponse], error) {
	id := req.Msg.GetEndpointId()
	if !uuidv7.Valid(id) {
		return nil, invalid("the endpoint ID must be a UUID v7")
	}
	annotate(ctx, slog.String("endpoint_id", id))
	if err := s.relay.store.DeleteEndpoint(ctx, deviceFrom(ctx).ID, id); err != nil {
		return nil, s.storeError(ctx, err)
	}
	return connect.NewResponse(&delidevv1.DeleteEndpointResponse{}), nil
}
