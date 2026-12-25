// SPDX-License-Identifier: FSL-1.1-ALv2

package billing_test

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
)

// commitProxyUpstreamTimeout bounds the connection and TLS negotiation of the
// upstream side of a commit proxy.
const commitProxyUpstreamTimeout = 5 * time.Second

// dialCommitProxyUpstream connects the commit proxy to PostgreSQL. It applies
// the resolved TLS settings of the direct configuration to the upstream
// connection, so a fixture database that requires TLS accepts the proxied
// writer as well as the direct reader. A Unix socket never uses TLS. The
// writer side of the proxy stays plaintext, which keeps the messages readable.
// This transport copies the one of the API commit fault fixtures, because
// test packages cannot share it.
func dialCommitProxyUpstream(ctx context.Context, upstream *pgconn.Config) (net.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, commitProxyUpstreamTimeout)
	defer cancel()
	network, address := pgconn.NetworkAddress(upstream.Host, upstream.Port)
	conn, err := (&net.Dialer{}).DialContext(dialCtx, network, address)
	if err != nil {
		return nil, err
	}
	if network == "unix" || commitProxyTLSConfig(upstream) == nil {
		return conn, nil
	}
	// A cancelled proxy must not wait for the SSLRequest reply of PostgreSQL.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	server, err := negotiateCommitProxyTLS(dialCtx, conn, upstream)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return server, nil
}

// commitProxyTLSConfig returns the TLS settings for the upstream endpoint.
// pgx keeps the TLS settings of sslmode=allow in a fallback for the same host
// and port, behind a plaintext primary candidate, so the proxy has to look
// there as well. Candidates for another endpoint do not apply.
func commitProxyTLSConfig(upstream *pgconn.Config) *tls.Config {
	if upstream.TLSConfig != nil {
		return upstream.TLSConfig
	}
	for _, fallback := range upstream.Fallbacks {
		if fallback.Host == upstream.Host && fallback.Port == upstream.Port && fallback.TLSConfig != nil {
			return fallback.TLSConfig
		}
	}
	return nil
}

// commitProxyAllowsPlaintext reports whether the configuration lets the
// writer connect to the upstream endpoint without TLS.
func commitProxyAllowsPlaintext(upstream *pgconn.Config) bool {
	if upstream.TLSConfig == nil {
		return true
	}
	for _, fallback := range upstream.Fallbacks {
		if fallback.Host == upstream.Host && fallback.Port == upstream.Port && fallback.TLSConfig == nil {
			return true
		}
	}
	return false
}

func negotiateCommitProxyTLS(ctx context.Context, conn net.Conn, upstream *pgconn.Config) (net.Conn, error) {
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, err
	}
	server := conn
	useTLS, err := requestCommitProxyTLS(conn, upstream)
	if err != nil {
		return nil, err
	}
	if useTLS {
		tlsConn := tls.Client(conn, commitProxyTLSConfig(upstream))
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return nil, fmt.Errorf("PostgreSQL TLS handshake: %w", err)
		}
		server = tlsConn
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	return server, nil
}

func requestCommitProxyTLS(conn net.Conn, upstream *pgconn.Config) (bool, error) {
	if upstream.SSLNegotiation == "direct" {
		return true, nil
	}
	request, err := (&pgproto3.SSLRequest{}).Encode(nil)
	if err != nil {
		return false, err
	}
	if _, err := conn.Write(request); err != nil {
		return false, err
	}
	var reply [1]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return false, err
	}
	switch reply[0] {
	case 'S':
		return true, nil
	case 'N':
		if commitProxyAllowsPlaintext(upstream) {
			// PostgreSQL accepts a plaintext startup on this connection after N.
			return false, nil
		}
		return false, errors.New("PostgreSQL refused TLS without a plaintext fallback for this endpoint")
	default:
		return false, fmt.Errorf("unexpected PostgreSQL SSLRequest reply: %q", reply[0])
	}
}
