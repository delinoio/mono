// SPDX-License-Identifier: FSL-1.1-ALv2

package dbfixture

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
)

// TestConnectSendsNoPoolOptions reads the startup message of a standalone
// session on a fake server, so it needs no PostgreSQL.
func TestConnectSendsNoPoolOptions(t *testing.T) {
	t.Parallel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	startup := make(chan map[string]string, 1)
	go func() {
		defer close(startup)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		backend := pgproto3.NewBackend(conn, conn)
		message, err := backend.ReceiveStartupMessage()
		if err != nil {
			return
		}
		received, ok := message.(*pgproto3.StartupMessage)
		if !ok {
			return
		}
		startup <- received.Parameters
		backend.Send(&pgproto3.AuthenticationOk{})
		backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		if err := backend.Flush(); err != nil {
			return
		}
		_, _ = backend.Receive() // Terminate from Close.
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	conn, err := Connect(ctx, "postgres://fixture@"+listener.Addr().String()+"/fixture_db?sslmode=disable&application_name=fixture_app"+
		"&pool_max_conns=4&pool_min_conns=1&pool_min_idle_conns=1&pool_max_conn_lifetime=1h"+
		"&pool_max_conn_idle_time=1m&pool_health_check_period=1m&pool_max_conn_lifetime_jitter=1s")
	if err != nil {
		t.Fatalf("Connect() = %v", err)
	}
	_ = conn.Close(ctx)

	parameters := <-startup
	if parameters["database"] != "fixture_db" || parameters["application_name"] != "fixture_app" {
		t.Errorf("startup parameters = %v, want the database and session options of the URL", parameters)
	}
	for name := range parameters {
		if strings.HasPrefix(name, "pool_") {
			t.Errorf("startup parameters include the pool option %q", name)
		}
	}
}
