// SPDX-License-Identifier: FSL-1.1-ALv2

package billing_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"testing"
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

// TestCommitProxyUpstreamTLS runs the proxy against a fake PostgreSQL endpoint
// with a self-signed certificate. It needs no database.
func TestCommitProxyUpstreamTLS(t *testing.T) {
	t.Parallel()
	cert, roots := commitProxyTestCertificate(t)
	for _, tc := range []struct {
		name     string
		reply    byte
		direct   bool
		fallback bool
		wantErr  bool
		wrongCA  bool
		badHost  bool
		// allow keeps the TLS settings in a fallback, as pgx does for
		// sslmode=allow, behind a plaintext primary candidate.
		allow    bool
		otherEnd bool
	}{
		{name: "plaintext"},
		{name: "standard TLS", reply: 'S'},
		{name: "direct TLS", direct: true},
		{name: "allowed plaintext fallback", reply: 'N', fallback: true},
		{name: "refusal with fallback to another endpoint", reply: 'N', wantErr: true},
		{name: "unexpected negotiation reply", reply: 'X', fallback: true, wantErr: true},
		{name: "wrong CA", reply: 'S', fallback: true, wantErr: true, wrongCA: true},
		{name: "wrong hostname", direct: true, wantErr: true, badHost: true},
		{name: "plaintext first with same-endpoint TLS fallback", reply: 'S', allow: true},
		{name: "plaintext first with same-endpoint TLS fallback refused", reply: 'N', allow: true},
		{name: "plaintext first with TLS fallback on another endpoint", allow: true, otherEnd: true},
		{name: "plaintext first with same-endpoint TLS fallback and wrong CA", reply: 'S', allow: true, wantErr: true, wrongCA: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			if err := listener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}

			port := uint16(listener.Addr().(*net.TCPAddr).Port)
			upstream := &pgconn.Config{Host: "127.0.0.1", Port: port}
			serverTLS := &tls.Config{Certificates: []tls.Certificate{cert}}
			if tc.reply != 0 || tc.direct {
				upstream.TLSConfig = &tls.Config{RootCAs: roots, ServerName: "fixture.test"}
			}
			if tc.direct {
				upstream.SSLNegotiation = "direct"
				upstream.TLSConfig.NextProtos = []string{"postgresql"}
				serverTLS.NextProtos = []string{"postgresql"}
			}
			if tc.fallback {
				upstream.Fallbacks = []*pgconn.FallbackConfig{{Host: upstream.Host, Port: port}}
			} else {
				upstream.Fallbacks = []*pgconn.FallbackConfig{{Host: "another.fixture.test", Port: port}}
			}
			if tc.allow {
				fallback := &pgconn.FallbackConfig{Host: upstream.Host, Port: port, TLSConfig: &tls.Config{RootCAs: roots, ServerName: "fixture.test"}}
				if tc.otherEnd {
					fallback.Host = "another.fixture.test"
				}
				if tc.wrongCA {
					fallback.TLSConfig.RootCAs = x509.NewCertPool()
				}
				upstream.TLSConfig = nil
				upstream.Fallbacks = []*pgconn.FallbackConfig{fallback}
			}
			if tc.wrongCA && upstream.TLSConfig != nil {
				upstream.TLSConfig.RootCAs = x509.NewCertPool()
			}
			if tc.badHost {
				upstream.TLSConfig.ServerName = "other.test"
			}

			startup, err := (&pgproto3.StartupMessage{
				ProtocolVersion: pgproto3.ProtocolVersion30,
				Parameters:      map[string]string{"database": "generated_db"},
			}).Encode(nil)
			if err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() {
				result <- observeCommitProxyStartup(listener, serverTLS, tc.reply, tc.direct, tc.wantErr, startup)
			}()

			proxy := newCommitProxy(t, t.Context(), upstream)
			client, err := net.DialTimeout("tcp", proxy.addr, 5*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if err := client.SetDeadline(time.Now().Add(6 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := client.Write(startup); err != nil {
				t.Fatal(err)
			}
			if tc.wantErr {
				// A failed negotiation closes the client before startup. The close is
				// an EOF, or a reset when the proxy closed with the startup unread.
				var timeout net.Error
				if _, err := client.Read(make([]byte, 1)); err == nil || (errors.As(err, &timeout) && timeout.Timeout()) {
					t.Fatalf("client read after failed negotiation returned %v, want a closed connection", err)
				}
			}
			if err := <-result; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func observeCommitProxyStartup(listener net.Listener, serverTLS *tls.Config, reply byte, direct, wantErr bool, startup []byte) error {
	conn, err := listener.Accept()
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	if reply != 0 {
		var header [8]byte
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			return err
		}
		request, _ := (&pgproto3.SSLRequest{}).Encode(nil)
		if !bytes.Equal(header[:], request) {
			return fmt.Errorf("expected SSLRequest, got %x", header)
		}
		if _, err := conn.Write([]byte{reply}); err != nil {
			return err
		}
	}
	if direct || reply == 'S' {
		secured := tls.Server(conn, serverTLS)
		if err := secured.Handshake(); err != nil {
			var alert *net.OpError
			if wantErr && errors.As(err, &alert) && alert.Op == "remote error" {
				return nil
			}
			return fmt.Errorf("server TLS handshake: %w", err)
		}
		if direct && secured.ConnectionState().NegotiatedProtocol != "postgresql" {
			return errors.New("direct TLS did not negotiate the postgresql ALPN protocol")
		}
		conn = secured
	}
	if wantErr {
		if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
			return fmt.Errorf("expected connection close before startup, read returned %v", err)
		}
		return nil
	}
	got := make([]byte, len(startup))
	if _, err := io.ReadFull(conn, got); err != nil {
		return fmt.Errorf("read startup: %w", err)
	}
	if !bytes.Equal(got, startup) {
		return errors.New("proxy changed the startup packet")
	}
	return nil
}

func commitProxyTestCertificate(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		DNSNames:     []string{"fixture.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, roots
}
