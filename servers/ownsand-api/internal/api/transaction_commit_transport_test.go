// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"bytes"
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

func TestTransactionCommitProxyTransport(t *testing.T) {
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
	}{
		{name: "plaintext"},
		{name: "standard TLS", reply: 'S'},
		{name: "direct TLS", direct: true},
		{name: "allowed plaintext fallback", reply: 'N', fallback: true},
		{name: "refusal with fallback to another endpoint", reply: 'N', wantErr: true},
		{name: "unexpected negotiation reply", reply: 'X', fallback: true, wantErr: true},
		{name: "wrong CA", reply: 'S', fallback: true, wantErr: true, wrongCA: true},
		{name: "wrong hostname", direct: true, wantErr: true, badHost: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
			if tc.wrongCA {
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

			client, proxy := net.Pipe()
			defer client.Close()
			if err := client.SetDeadline(time.Now().Add(6 * time.Second)); err != nil {
				t.Fatal(err)
			}
			fault := newTransactionCommitFault(t, false, false, nil)
			serveDone := make(chan struct{})
			go func() {
				defer close(serveDone)
				fault.serve(proxy, upstream)
			}()
			_, writeErr := client.Write(startup)
			// Closing the loopback connection also releases the proxy's packet reader.
			_ = client.Close()
			<-serveDone
			if writeErr != nil {
				t.Fatal(writeErr)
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
		request, err := postgresPacket(conn, true)
		if err != nil {
			return err
		}
		if err := (&pgproto3.SSLRequest{}).Decode(request[4:]); err != nil {
			return fmt.Errorf("expected SSLRequest: %w", err)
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
	got, err := postgresPacket(conn, true)
	if err != nil {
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
