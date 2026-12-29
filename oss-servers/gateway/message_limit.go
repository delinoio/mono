// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/schema"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
)

const (
	// managementReadLimit bounds a management message.
	managementReadLimit = 16 << 20
	// restoreReadLimit bounds a backup.restore message, which carries a
	// complete workspace archive.
	restoreReadLimit = 64 << 20
	// archiveTextLimit is the most Base64 text of an archive that backup.create
	// returns, so that backup.restore accepts every returned archive. The rest
	// of restoreReadLimit holds the envelope, the password, the confirmation and
	// the grant mappings of the restore.
	archiveTextLimit = restoreReadLimit - 1<<20
)

var (
	errRequestTooLarge = errors.New("request too large")
	errArchiveTooLarge = errors.New("archive too large")
)

// countedBody counts the bytes of a request body that Connect read.
type countedBody struct {
	io.ReadCloser
	read int64
}

func (b *countedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.read += int64(n)
	return n, err
}

type countedBodyKey struct{}

type prefixedBody struct {
	io.Reader
	io.Closer
}

type bodyReadError struct{ err error }

func (e bodyReadError) Read([]byte) (int, error) { return 0, e.err }

// managementHandler serves the management API. Connect reads a message before
// the gateway knows the caller and the action. A message above
// managementReadLimit is therefore read only for a signed-in caller, and
// Execute then accepts it only for backup.restore. A compressed message keeps
// managementReadLimit, because its body does not show the size of the message.
func (g *gateway) managementHandler() (string, http.Handler) {
	path, common := gatewayv1connect.NewManagementServiceHandler(g, connect.WithReadMaxBytes(managementReadLimit))
	_, large := gatewayv1connect.NewManagementServiceHandler(g, connect.WithReadMaxBytes(restoreReadLimit))
	refusals := connect.NewErrorWriter()
	return path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A negative length is unknown.
		declared := r.ContentLength > managementReadLimit
		if r.URL.Path != gatewayv1connect.ManagementServiceExecuteProcedure || !uncompressed(r.Header) || (!declared && r.ContentLength >= 0) {
			common.ServeHTTP(w, r)
			return
		}
		if !declared {
			// For an unknown length, only check the session if the body actually
			// crosses the normal limit. Small password calls must reach admission
			// without loading the installation, even over chunked HTTP.
			if r.Header.Get("Authorization") == "" && r.Header.Get(consoleHeader) == "" {
				common.ServeHTTP(w, r)
				return
			}
			prefix, err := io.ReadAll(io.LimitReader(r.Body, managementReadLimit+1))
			body := io.MultiReader(bytes.NewReader(prefix), r.Body)
			if err != nil {
				body = io.MultiReader(bytes.NewReader(prefix), bodyReadError{err})
			}
			r.Body = &prefixedBody{Reader: body, Closer: r.Body}
			if len(prefix) <= managementReadLimit || err != nil {
				common.ServeHTTP(w, r)
				return
			}
		}
		signedIn := false
		err := g.db.View(r.Context(), func(s *state) error {
			_, e := managementActor(s, r.Header, time.Now().UTC())
			signedIn = e == nil
			return nil
		})
		// Answer a refusal of a declared large message here, with a typed reason.
		var refusal error
		switch {
		case err != nil:
			refusal = errManagementStore
		case !signedIn:
			refusal = schema.New(identity.ErrUnauthenticated, "", "Only a signed-in caller can send more than "+mebibytes(managementReadLimit)+".", "Sign in again or check the service account token.")
		case r.ContentLength > restoreReadLimit:
			refusal = schema.New(errRequestTooLarge, "", "The request is larger than the "+mebibytes(restoreReadLimit)+" limit of backup.restore, the largest of a management request.", "")
		}
		if refusal != nil && declared && refusals.IsSupported(r) {
			id := newID()
			slog.WarnContext(r.Context(), "management request refused", "request_id", id, "bytes", r.ContentLength, "outcome", managementError(id, refusal).Message())
			_ = refusals.Write(w, r, managementError(id, refusal))
			return
		}
		if err != nil || !signedIn {
			common.ServeHTTP(w, r)
			return
		}
		body := &countedBody{ReadCloser: r.Body}
		r = r.WithContext(context.WithValue(r.Context(), countedBodyKey{}, body))
		r.Body = body
		large.ServeHTTP(w, r)
	})
}

func uncompressed(h http.Header) bool {
	for _, name := range []string{"Content-Encoding", "Grpc-Encoding"} {
		if v := h.Get(name); v != "" && v != "identity" {
			return false
		}
	}
	return true
}

// checkMessageSize keeps managementReadLimit for every action except
// backup.restore when the larger handler read the message.
func checkMessageSize(ctx context.Context, action string) error {
	body, ok := ctx.Value(countedBodyKey{}).(*countedBody)
	if !ok || action == "backup.restore" || body.read <= managementReadLimit {
		return nil
	}
	return schema.New(errRequestTooLarge, "", "The request is larger than the "+mebibytes(managementReadLimit)+" limit of this action.", "Only backup.restore accepts up to "+mebibytes(restoreReadLimit)+".")
}

func mebibytes(bytes int) string { return strconv.Itoa(bytes>>20) + " MiB" }
