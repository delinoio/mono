// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/relay"
)

// relayAgentTerminalWriteTimeout bounds Connect's final status write when
// the relay writer stopped but the peer still has no receive window.
const relayAgentTerminalWriteTimeout = 5 * time.Second

// RelayAgentHandler serves RelayAgentService.
type RelayAgentHandler struct {
	*DataPlane
	Clock relay.Clock
}

var _ ownsandv1connect.RelayAgentServiceHandler = RelayAgentHandler{}

// Connect registers the agent relay connection of the credential's device,
// bound to its current agent channel generation, and serves it until it
// closes, a newer connection replaces it or that agent channel closes.
func (h RelayAgentHandler) Connect(ctx context.Context, stream *connect.BidiStream[ownsandv1.ConnectRequest, ownsandv1.ConnectResponse]) error {
	p, err := principal(ctx)
	if err != nil {
		return err
	}
	hc := h.S.Hub.Get(p.ID)
	if hc == nil {
		return errUnavailable("the device has no agent channel on this instance")
	}
	conn := relay.NewConnWithClock(ctx, p.ID, hc.Generation, h.Limits, h.Clock)
	conn.SetWireSizeEstimator(agentWireSizeEstimator(ctx, stream))
	log := h.S.Logger.With(slog.String("device_id", p.ID), slog.Uint64("generation", hc.Generation))
	// The channel lookup above and the registration are separate steps; a
	// reconnect can install a newer channel and its relay connection between
	// them, so the registry rechecks that hc is still current under its lock.
	err = h.Relays.Register(conn, func() bool {
		cur := h.S.Hub.Get(p.ID)
		return cur != nil && cur.Generation == hc.Generation
	})
	if err != nil {
		conn.Close(err)
		if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) {
			// The request ended before registration; the registry kept the
			// existing connection.
			log.InfoContext(context.WithoutCancel(ctx), "relay_connection_canceled_before_registration", slog.String("cause", fmt.Sprint(err)))
			// An expired request deadline is not a cancellation by the peer;
			// the other handlers report it as deadline exceeded as well.
			if errors.Is(ctxErr, context.DeadlineExceeded) {
				return connect.NewError(connect.CodeDeadlineExceeded, err)
			}
			return connect.NewError(connect.CodeCanceled, err)
		}
		log.WarnContext(ctx, "relay_connection_rejected_stale_channel")
		return errUnavailable("the agent channel of this device is no longer current")
	}
	defer h.Relays.Unregister(conn)
	log.InfoContext(ctx, "relay_connection_opened")
	go func() {
		select {
		case <-hc.Done():
			conn.Close(errors.New("the agent channel closed"))
		case <-conn.Done():
		}
	}()
	err = serveRelayConn(ctx, conn, stream, h.S.now)
	log.InfoContext(context.WithoutCancel(ctx), "relay_connection_closed", slog.String("cause", fmt.Sprint(err)), slog.Int("open_streams", conn.CloseStreamCount()))
	if rc, _ := ctx.Value(relayAgentControllerKey{}).(*http.ResponseController); rc != nil && ctx.Err() == nil {
		// Connect writes and flushes the terminal envelope after this
		// handler returns. That write can also wait for flow control.
		_ = rc.SetWriteDeadline(time.Now().Add(relayAgentTerminalWriteTimeout))
	}
	return streamReadLimitError(err)
}

// relayAgentControllerKey carries the response controller of an agent relay
// request.
type relayAgentControllerKey struct{}

// RelayAgentWriteInterrupt makes the response controller of each request
// available to RelayAgentHandler.Connect. A Connect handler sees no response
// writer, but only the controller can make a blocked response write fail:
// returning from the handler does not cancel a write that waits for the
// peer's flow control, and the HTTP/2 server would finish the response while
// that write still uses it. Wrap the RelayAgentService handler with it. It
// also counts the bytes written to the response, which the relay egress of
// WriteFile request frames is measured with.
func RelayAgentWriteInterrupt(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), relayAgentControllerKey{}, http.NewResponseController(w))
		writer := &agentWireWriter{ResponseWriter: w}
		ctx = context.WithValue(ctx, agentWireWriterKey{}, writer)
		next.ServeHTTP(writer, r.WithContext(ctx))
	})
}

// relaySendInterrupt returns the function that makes a blocked response write
// of the request fail, or nil when the handler was not wrapped with
// RelayAgentWriteInterrupt (the relay then bounds its wait for the writer).
func relaySendInterrupt(ctx context.Context) func() error {
	rc, _ := ctx.Value(relayAgentControllerKey{}).(*http.ResponseController)
	if rc == nil {
		return nil
	}
	// A deadline in the past fails the pending and every later write.
	return func() error { return rc.SetWriteDeadline(time.Unix(1, 0)) }
}

type byteCountWriter int64

func (w *byteCountWriter) Write(p []byte) (int, error) {
	*w += byteCountWriter(len(p))
	return len(p), nil
}

func isJSONContentType(contentType string) bool {
	if contentType == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType = strings.TrimSpace(strings.Split(contentType, ";")[0])
	}
	mediaType = strings.ToLower(mediaType)
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}

// agentWireSizeEstimator returns a function that computes the exact wire
// envelope size of a ConnectResponse carrying f on the agent's negotiated
// Connect, gRPC, or gRPC-Web stream encoding and compression.
func agentWireSizeEstimator(ctx context.Context, stream *connect.BidiStream[ownsandv1.ConnectRequest, ownsandv1.ConnectResponse]) func(*ownsandv1.DataFrame) (int64, error) {
	var contentType, encoding string
	if writer, ok := ctx.Value(agentWireWriterKey{}).(*agentWireWriter); ok {
		h := writer.Header()
		contentType = h.Get("Content-Type")
		encoding = h.Get("Connect-Content-Encoding")
		if encoding == "" {
			encoding = h.Get("Grpc-Encoding")
		}
	}
	if stream != nil {
		if contentType == "" {
			contentType = stream.ResponseHeader().Get("Content-Type")
		}
		if contentType == "" {
			contentType = stream.RequestHeader().Get("Content-Type")
		}
		if encoding == "" {
			encoding = stream.ResponseHeader().Get("Connect-Content-Encoding")
		}
		if encoding == "" {
			encoding = stream.ResponseHeader().Get("Grpc-Encoding")
		}
	}
	return newConnectResponseWireSizer(contentType, encoding)
}

func newConnectResponseWireSizer(contentType, encoding string) func(*ownsandv1.DataFrame) (int64, error) {
	useJSON := isJSONContentType(contentType)
	useGzip := strings.EqualFold(strings.TrimSpace(encoding), "gzip")
	return func(f *ownsandv1.DataFrame) (int64, error) {
		msg := &ownsandv1.ConnectResponse{Frame: f}
		if !useJSON && !useGzip {
			return connectEnvelopePrefixLen + int64(proto.Size(msg)), nil
		}
		var raw []byte
		var err error
		if useJSON {
			raw, err = protojson.MarshalOptions{}.Marshal(msg)
		} else {
			raw, err = proto.Marshal(msg)
		}
		if err != nil {
			return 0, err
		}
		if !useGzip {
			return connectEnvelopePrefixLen + int64(len(raw)), nil
		}
		var n byteCountWriter
		gz := gzip.NewWriter(&n)
		if _, err := gz.Write(raw); err != nil {
			return 0, err
		}
		if err := gz.Close(); err != nil {
			return 0, err
		}
		return connectEnvelopePrefixLen + int64(n), nil
	}
}

// serveRelayConn runs conn over the Connect stream until it closes. It
// returns only after the last stream.Send ended, so the handler never returns
// while a send still writes to the response.
func serveRelayConn(ctx context.Context, conn *relay.Conn, stream *connect.BidiStream[ownsandv1.ConnectRequest, ownsandv1.ConnectResponse], now func() time.Time) error {
	conn.SetWireSizeEstimator(agentWireSizeEstimator(ctx, stream))
	return serveRelayConnWith(ctx, conn, now, func() (*ownsandv1.DataFrame, error) {
		req, err := stream.Receive()
		if err != nil {
			return nil, err
		}
		return req.GetFrame(), nil
	}, func(f *ownsandv1.DataFrame) error {
		return stream.Send(&ownsandv1.ConnectResponse{Frame: f})
	})
}

// serveRelayConnWith is serveRelayConn over explicit transport receive and
// send functions. Production passes the Connect stream's; a test wraps them to
// observe when each transport send starts and ends relative to Run returning.
func serveRelayConnWith(ctx context.Context, conn *relay.Conn, now func() time.Time,
	recv func() (*ownsandv1.DataFrame, error), send func(*ownsandv1.DataFrame) error) error {
	conn.SetSendInterrupt(relaySendInterrupt(ctx))
	if writer, ok := ctx.Value(agentWireWriterKey{}).(*agentWireWriter); ok {
		writer.now = now
		conn.SetWireWriteMeter(writer.meterWrites)
	}
	return conn.Run(recv, send)
}
