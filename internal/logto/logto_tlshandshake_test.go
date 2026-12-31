// SPDX-License-Identifier: Apache-2.0

package logto

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// newStallingTLSClient returns a client whose transport is a clone of the
// default one with a short TLS handshake timeout and the roots of srv. Its
// first dial gets a connection that never answers, so the TLS handshake
// stalls; every later dial reaches srv. The channel receives the start time of
// the second dial.
func newStallingTLSClient(t *testing.T, srv *httptest.Server, handshakeTimeout time.Duration) (*http.Client, *atomic.Int32, chan time.Time) {
	t.Helper()
	client := newDefaultClient(time.Second)
	tr := client.Transport.(*http.Transport)
	tr.Proxy = nil
	tr.TLSHandshakeTimeout = handshakeTimeout
	tr.TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	var dials atomic.Int32
	secondDialAt := make(chan time.Time, 1)
	dial := tr.DialContext
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		switch dials.Add(1) {
		case 1:
			// The peer end is never read, so every handshake write blocks
			// until the transport closes the connection.
			stalled, peer := net.Pipe()
			t.Cleanup(func() { _ = peer.Close() })
			return stalled, nil
		case 2:
			secondDialAt <- time.Now()
		}
		return dial(ctx, network, address)
	}
	t.Cleanup(client.CloseIdleConnections)
	return client, &dials, secondDialAt
}

func TestIsDialTimeoutDetectsTLSHandshakeTimeout(t *testing.T) {
	t.Parallel()
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	client, _, _ := newStallingTLSClient(t, srv, 50*time.Millisecond)
	cfg := Config{Endpoint: srv.URL, AppID: "app", HTTPClient: client}
	err := cfg.post(t.Context(), "/oidc/token", nil, &Token{})
	var ne net.Error
	if err == nil || !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("got %v, want a timeout error from the stalled TLS handshake", err)
	}
	if !isDialTimeout(err) {
		t.Fatalf("a TLS handshake timeout was not detected: %v", err)
	}
	if !isDialTimeout(fmt.Errorf("logto: %w", err)) {
		t.Fatal("a wrapped TLS handshake timeout was not detected")
	}
}

func TestIsDialTimeoutIgnoresOtherTLSFailures(t *testing.T) {
	t.Parallel()
	for name, err := range map[string]error{
		"certificate":             &tls.CertificateVerificationError{Err: errors.New("x509: certificate signed by unknown authority")},
		"alert":                   &net.OpError{Op: "remote error", Err: errors.New("tls: handshake failure")},
		"timeout with other text": &net.OpError{Op: "read", Err: timeoutError{}},
		"text without timeout":    errors.New("net/http: TLS handshake timeout"),
	} {
		if isDialTimeout(err) {
			t.Errorf("%s: detected as a dial timeout: %v", name, err)
		}
	}
}

func TestPollTokenBacksOffAfterTLSHandshakeTimeout(t *testing.T) {
	t.Parallel()
	const (
		interval = 100 * time.Millisecond
		// The timeout also bounds the real handshake of the retry, so it
		// leaves room for a loaded runner.
		handshakeTimeout = time.Second
	)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"at","token_type":"Bearer","expires_in":3600}`))
	}))
	defer srv.Close()
	client, dials, secondDialAt := newStallingTLSClient(t, srv, handshakeTimeout)
	cfg := Config{Endpoint: srv.URL, AppID: "app", HTTPClient: client}

	start := time.Now()
	tok, err := cfg.PollToken(t.Context(), &DeviceAuthorization{DeviceCode: "d", ExpiresIn: 600}, interval)
	if err != nil || tok == nil || tok.AccessToken != "at" {
		t.Fatalf("PollToken returned %v and %v, want the token after the TLS handshake timeout", tok, err)
	}
	if n := dials.Load(); n != 2 {
		t.Fatalf("%d dials, want 2", n)
	}
	// The first poll starts after one interval and ends after the handshake
	// timeout, and the retry waits for the doubled interval.
	retry := (<-secondDialAt).Sub(start)
	if want := interval + handshakeTimeout + 2*interval; retry < want {
		t.Fatalf("the retry started after %v, want at least %v", retry, want)
	}
}

func TestPollTokenEndsAtDeviceCodeExpiryAfterTLSHandshakeTimeout(t *testing.T) {
	t.Parallel()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"authorization_pending"}`))
	}))
	defer srv.Close()
	client, dials, _ := newStallingTLSClient(t, srv, 20*time.Millisecond)
	cfg := Config{Endpoint: srv.URL, AppID: "app", HTTPClient: client}
	// The second poll must start before the expiry. It is due after about
	// 170 milliseconds, and a loaded runner can spend much more than that on
	// the first poll, so the lifetime leaves a wide margin.
	da := &DeviceAuthorization{DeviceCode: "d", ExpiresAt: time.Now().Add(3 * time.Second)}
	_, err := cfg.PollToken(t.Context(), da, 50*time.Millisecond)
	if !errors.Is(err, ErrExpired) {
		t.Fatalf("PollToken returned %v, want ErrExpired", err)
	}
	if n := dials.Load(); n < 2 {
		t.Fatalf("%d dials, want polling to continue after the TLS handshake timeout", n)
	}
}
