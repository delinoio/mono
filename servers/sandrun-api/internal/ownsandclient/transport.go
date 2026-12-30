// SPDX-License-Identifier: FSL-1.1-ALv2

package ownsandclient

import (
	"bytes"
	"compress/gzip"
	"crypto/tls"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/servers/internal/productaccess"
)

// newHTTPClient returns the HTTP client that SDKFactory gives to the OwnSand
// SDK.
func newHTTPClient(baseURL, ownsandOrganizationID string, logger *slog.Logger) *http.Client {
	// ownsand.New rejects a URL that does not parse, so the scheme of such a
	// URL does not matter here.
	origin, err := url.Parse(baseURL)
	h2c := err == nil && origin.Scheme == "http"
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &http.Client{Transport: &authErrorTransport{
		next:           newBaseTransport(h2c),
		organizationID: ownsandOrganizationID,
		logger:         logger,
	}}
}

// newBaseTransport repeats the default transport of the OwnSand SDK: HTTP/2
// with prior knowledge (h2c) for an http origin, which the relay needs, and
// ALPN for an https origin.
//
// Workaround: the SDK uses a supplied transport in place of its default one
// and cannot wrap the default one, and authErrorTransport must wrap it.
// Scope: the SandRun OwnSand client. Remove this with authErrorTransport,
// or when the SDK can wrap its default transport.
func newBaseTransport(h2c bool) *http.Transport {
	t := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   10 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		ExpectContinueTimeout: time.Second,
		ForceAttemptHTTP2:     true,
		Protocols:             new(http.Protocols),
	}
	if h2c {
		t.Protocols.SetUnencryptedHTTP2(true)
	} else {
		t.Protocols.SetHTTP1(true)
		t.Protocols.SetHTTP2(true)
	}
	return t
}

// maxAuthErrorBody bounds the body that authErrorTransport inspects, both as
// received and decompressed. An OwnSand error is a short JSON object.
const maxAuthErrorBody = 64 << 10

// authErrorTransport checks for an explicit Connect code before SandRun uses
// the wire flag as proof that OwnSand rejected a key.
//
// Workaround: connect-go (v1.21.1) can infer a code from the HTTP status of
// a JSON response and still mark it as a wire error. This transport gives a
// response without a Connect code a text Content-Type so that Connect treats
// it like a plain HTTP error. This applies to HTTP 401 across the SandRun
// OwnSand client and HTTP 403 from GetCapacity's device listing. Remove this
// when connect-go marks errors with inferred codes as non-wire errors.
type authErrorTransport struct {
	next           http.RoundTripper
	organizationID string
	logger         *slog.Logger
}

func (t *authErrorTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := t.next.RoundTrip(req)
	if err != nil {
		return res, err
	}
	capacityForbidden := res.StatusCode == http.StatusForbidden && req.Context().Value(capacityListDevicesKey{}) != nil
	if res.StatusCode != http.StatusUnauthorized && !capacityForbidden {
		return res, err
	}
	// The two values for which connect-go reads an error body.
	switch res.Header.Get("Content-Type") {
	case "application/json", "application/json; charset=utf-8":
	default:
		return res, nil
	}
	body, readErr := io.ReadAll(io.LimitReader(res.Body, maxAuthErrorBody+1))
	// The client still receives every byte, also the ones that were read here.
	res.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(body), res.Body), res.Body}
	if readErr == nil && hasConnectCode(res.Header.Get("Content-Encoding"), body) {
		return res, nil
	}
	res.Header.Set("Content-Type", "text/plain; charset=utf-8")
	event := "ownsand_unauthorized_without_connect_code"
	if capacityForbidden {
		event = "ownsand_forbidden_without_connect_code"
	}
	t.logger.LogAttrs(req.Context(), slog.LevelWarn, event,
		slog.String("procedure", req.URL.Path), slog.String("ownsand_organization_id", t.organizationID))
	return res, nil
}

// hasConnectCode reports whether the body of an error response is a JSON
// object with a Connect code.
func hasConnectCode(contentEncoding string, body []byte) bool {
	if len(body) > maxAuthErrorBody {
		return false
	}
	// connect-go asks for gzip only, and OwnSand compresses its errors.
	switch contentEncoding {
	case "", "identity":
	case "gzip":
		zr, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return false
		}
		defer func() { _ = zr.Close() }()
		body, err = io.ReadAll(io.LimitReader(zr, maxAuthErrorBody+1))
		if err != nil || len(body) > maxAuthErrorBody {
			return false
		}
	default:
		return false
	}
	var wire struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(body, &wire) != nil {
		return false
	}
	// connect-go also replaces a zero code and an unknown code name with the
	// code of the HTTP status.
	var code connect.Code
	return code.UnmarshalText([]byte(wire.Code)) == nil && code != 0
}

type managedTransport struct {
	next         http.RoundTripper
	organization string
}

func (t managedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	copy.Header.Set(productaccess.ManagedOrganizationHeader, t.organization)
	return t.next.RoundTrip(copy)
}
