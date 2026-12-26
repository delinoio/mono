// SPDX-License-Identifier: FSL-1.1-ALv2

package dbfixture

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const faultTestMarker = "commit-fault-test-marker"

// faultFixture gives the fault tests an empty database; they create their own
// tables. It borrows the URL of accounts-api, as the migratelock tests do.
var faultFixture = Fixture{EnvVar: "ACCOUNTS_TEST_DATABASE_URL", NamePrefix: "commitfault_test_"}

// TestCommitFault checks that the fault disrupts only the next marked COMMIT
// on the URL that the test environment configures and on a TLS connection. The
// TLS case routes the pool through a proxy that terminates TLS in front of the
// test database, so it needs no TLS server; a test environment whose URL
// itself uses TLS (sslmode=require, verify-ca or verify-full) also runs the
// first case over TLS.
func TestCommitFault(t *testing.T) {
	t.Parallel()
	t.Run("configured URL", func(t *testing.T) {
		t.Parallel()
		cfg, plain := commitFaultFixture(t)
		runCommitFaultScenarios(t, plain, cfg, cfg.ConnConfig.TLSConfig != nil)
	})
	t.Run("TLS proxy", func(t *testing.T) {
		t.Parallel()
		cfg, plain := commitFaultFixture(t)
		startTLSProxy(t, cfg)
		runCommitFaultScenarios(t, plain, cfg, true)
	})
}

// commitFaultFixture creates a database and returns the pool configuration
// for the faulted pools and a pool for reads and lock holders that never
// passes through a fault.
func commitFaultFixture(t *testing.T) (*pgxpool.Config, *pgxpool.Pool) {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(faultFixture.NewEmptyURL(t))
	if err != nil {
		t.Fatal(err)
	}
	// A test holds a lock on one connection of plain while it reads through
	// plain, so it needs a second one although the URL can set
	// pool_max_conns=1.
	plainCfg := cfg.Copy()
	plainCfg.MaxConns = max(plainCfg.MaxConns, 2)
	plain, err := pgxpool.NewWithConfig(t.Context(), plainCfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(plain.Close)
	return cfg, plain
}

// runCommitFaultScenarios runs every fault mode through a pool of cfg. wantTLS
// requires the pool's connections to run TLS under the fault.
func runCommitFaultScenarios(t *testing.T, plain *pgxpool.Pool, cfg *pgxpool.Config, wantTLS bool) {
	t.Helper()
	newPool := func(t *testing.T) (*CommitFault, *pgxpool.Pool) {
		t.Helper()
		fault := NewCommitFault(faultTestMarker)
		c := cfg.Copy()
		fault.Install(c)
		pool, err := pgxpool.NewWithConfig(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		if wantTLS {
			requireTLSConnection(t, pool)
		}
		return fault, pool
	}
	table := func(t *testing.T, name string) {
		t.Helper()
		if _, err := plain.Exec(t.Context(), "CREATE TABLE "+name+" (id int PRIMARY KEY)"); err != nil {
			t.Fatal(err)
		}
	}
	count := func(t *testing.T, name string, id int) int {
		t.Helper()
		var n int
		if err := plain.QueryRow(t.Context(), "SELECT count(*) FROM "+name+" WHERE id = $1", id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	t.Run("unmarked COMMIT is not disrupted", func(t *testing.T) {
		t.Parallel()
		const tbl = "fault_unmarked"
		table(t, tbl)
		fault, pool := newPool(t)
		fault.Arm(CommitFaultLoseReply)
		if err := insertInTx(t.Context(), pool, tbl, 1, false); err != nil {
			t.Fatalf("unmarked transaction: %v", err)
		}
		if fault.Fired() != 0 {
			t.Fatalf("fired = %d for an unmarked COMMIT, want 0", fault.Fired())
		}
		// The arm survives the unmarked COMMIT and disrupts the next marked one.
		if err := insertInTx(t.Context(), pool, tbl, 2, true); err == nil {
			t.Fatal("marked COMMIT after an unmarked one succeeded, want a connection error")
		}
		if fault.Fired() != 1 {
			t.Fatalf("fired = %d, want 1", fault.Fired())
		}
	})
	t.Run("LoseReply commits and fails the client", func(t *testing.T) {
		t.Parallel()
		const tbl = "fault_lose_reply"
		table(t, tbl)
		fault, pool := newPool(t)
		fault.Arm(CommitFaultLoseReply)
		if err := insertInTx(t.Context(), pool, tbl, 1, true); err == nil {
			t.Fatal("marked COMMIT succeeded, want a connection error")
		}
		if fault.Fired() != 1 {
			t.Fatalf("fired = %d, want 1", fault.Fired())
		}
		if n := count(t, tbl, 1); n != 1 {
			t.Fatalf("rows after a lost reply = %d, want 1 (committed)", n)
		}
		// The fault disarms itself: the next marked COMMIT works.
		if err := insertInTx(t.Context(), pool, tbl, 2, true); err != nil {
			t.Fatalf("marked COMMIT after the fault: %v", err)
		}
		if fault.Fired() != 1 || count(t, tbl, 2) != 1 {
			t.Fatalf("fired = %d, rows = %d after the disarmed COMMIT, want 1 and 1", fault.Fired(), count(t, tbl, 2))
		}
	})
	t.Run("DropBeforeCommit rolls back", func(t *testing.T) {
		t.Parallel()
		const tbl = "fault_drop_before"
		table(t, tbl)
		fault, pool := newPool(t)
		fault.Arm(CommitFaultDropBeforeCommit)
		if err := insertInTx(t.Context(), pool, tbl, 1, true); err == nil {
			t.Fatal("marked COMMIT succeeded, want a connection error")
		}
		if fault.Fired() != 1 {
			t.Fatalf("fired = %d, want 1", fault.Fired())
		}
		// The server sees the closed connection and aborts the transaction.
		deadline := time.Now().Add(5 * time.Second)
		for count(t, tbl, 1) != 0 {
			if time.Now().After(deadline) {
				t.Fatal("the dropped transaction is visible, want a rollback")
			}
			time.Sleep(20 * time.Millisecond)
		}
		if err := insertInTx(t.Context(), pool, tbl, 2, true); err != nil || fault.Fired() != 1 {
			t.Fatalf("marked COMMIT after the fault: %v (fired %d), want success and 1", err, fault.Fired())
		}
	})
	t.Run("DropAfterSend leaves a held COMMIT running", func(t *testing.T) {
		t.Parallel()
		const (
			tbl     = "fault_drop_after"
			lockKey = 7731
		)
		table(t, tbl)
		for _, stmt := range []string{
			fmt.Sprintf(`CREATE FUNCTION wait_for_%[1]s() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_advisory_lock(%[2]d); PERFORM pg_advisory_unlock(%[2]d); RETURN NULL; END $$`, tbl, lockKey),
			fmt.Sprintf(`CREATE CONSTRAINT TRIGGER wait_for_%[1]s AFTER INSERT ON %[1]s DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION wait_for_%[1]s()`, tbl),
		} {
			if _, err := plain.Exec(t.Context(), stmt); err != nil {
				t.Fatal(err)
			}
		}
		holder, err := plain.Acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer holder.Release()
		if _, err := holder.Exec(t.Context(), "SELECT pg_advisory_lock($1)", lockKey); err != nil {
			t.Fatal(err)
		}
		released := false
		release := func() {
			if released {
				return
			}
			released = true
			if _, err := holder.Exec(context.WithoutCancel(t.Context()), "SELECT pg_advisory_unlock($1)", lockKey); err != nil {
				t.Errorf("release the COMMIT hold: %v", err)
			}
		}
		defer release()

		fault, pool := newPool(t)
		fault.Arm(CommitFaultDropAfterSend)
		if err := insertInTx(t.Context(), pool, tbl, 1, true); err == nil {
			t.Fatal("marked COMMIT succeeded, want a connection error")
		}
		if fault.Fired() != 1 {
			t.Fatalf("fired = %d, want 1", fault.Fired())
		}
		// pgx sends a cancel request while it closes the failed connection. The
		// fault must discard it, or the held COMMIT would abort.
		time.Sleep(500 * time.Millisecond)
		if n := count(t, tbl, 1); n != 0 {
			t.Fatalf("rows while the COMMIT is held = %d, want 0", n)
		}
		release()
		deadline := time.Now().Add(10 * time.Second)
		for count(t, tbl, 1) != 1 {
			if time.Now().After(deadline) {
				t.Fatal("the held COMMIT did not complete after the release; the cancel request may have reached the server")
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
}

// insertInTx inserts id into table in a transaction and commits it. A marked
// transaction makes the server send the fault marker as a NOTICE.
func insertInTx(ctx context.Context, pool *pgxpool.Pool, table string, id int, marked bool) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	if marked {
		if _, err := tx.Exec(ctx, "SET LOCAL client_min_messages = notice"); err != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
			return err
		}
		if _, err := tx.Exec(ctx, "DO $$ BEGIN RAISE NOTICE '"+faultTestMarker+"'; END $$"); err != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
			return err
		}
	}
	if _, err := tx.Exec(ctx, "INSERT INTO "+table+" (id) VALUES ($1)", id); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return err
	}
	return tx.Commit(ctx)
}

// requireTLSConnection fails the test unless the pool's connections run TLS
// under the fault wrapper.
func requireTLSConnection(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	conn, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	fc, ok := conn.Conn().PgConn().Conn().(*faultConn)
	if !ok {
		t.Fatalf("connection is %T, want the commit fault wrapper", conn.Conn().PgConn().Conn())
	}
	if _, ok := fc.Conn.(*tls.Conn); !ok {
		t.Fatalf("connection under the fault is %T, want *tls.Conn", fc.Conn)
	}
}

// startTLSProxy points cfg at a loopback proxy that speaks the PostgreSQL TLS
// negotiation with a generated certificate and forwards the decrypted stream
// to the database that cfg named. The client verifies the certificate.
func startTLSProxy(t *testing.T, cfg *pgxpool.Config) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "commit fault test proxy"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	serverTLS := &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS12}

	upNetwork, upAddr := pgconn.NetworkAddress(cfg.ConnConfig.Host, cfg.ConnConfig.Port)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				serveTLSProxyConn(c, serverTLS, upNetwork, upAddr)
			}()
		}
	}()

	host, portText, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	cc := cfg.ConnConfig
	cc.Host, cc.Port = host, uint16(port)
	cc.Fallbacks = nil
	cc.TLSConfig = &tls.Config{RootCAs: roots, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12}
}

// sslRequest is the SSLRequest message that starts the PostgreSQL TLS
// negotiation: its length and the request code 80877103.
var sslRequest = []byte{0, 0, 0, 8, 0x04, 0xd2, 0x16, 0x2f}

func serveTLSProxyConn(client net.Conn, serverTLS *tls.Config, upNetwork, upAddr string) {
	defer func() { _ = client.Close() }()
	_ = client.SetDeadline(time.Now().Add(10 * time.Second))
	first := make([]byte, len(sslRequest))
	if _, err := io.ReadFull(client, first); err != nil || string(first) != string(sslRequest) {
		return
	}
	if _, err := client.Write([]byte{'S'}); err != nil {
		return
	}
	secured := tls.Server(client, serverTLS)
	if err := secured.Handshake(); err != nil {
		return
	}
	_ = client.SetDeadline(time.Time{})
	upstream, err := net.DialTimeout(upNetwork, upAddr, 10*time.Second)
	if err != nil {
		return
	}
	defer func() { _ = upstream.Close() }()
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(upstream, secured); done <- struct{}{} }()
	go func() { _, _ = io.Copy(secured, upstream); done <- struct{}{} }()
	<-done
	// Closing both sides ends the other copy; wait for it so no goroutine
	// outlives the proxy connection.
	_ = upstream.Close()
	_ = client.Close()
	<-done
}
