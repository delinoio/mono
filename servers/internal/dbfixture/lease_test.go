// SPDX-License-Identifier: FSL-1.1-ALv2

package dbfixture

import (
	"bytes"
	"context"
	"crypto/rand"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/internal/dbtestslot"
)

// createFault selects what leaseFaultConn does to the CREATE DATABASE.
type createFault int

const (
	createNoFault createFault = iota
	// createLoseReply lets PostgreSQL create the database and then drops the
	// connection before the client reads the reply.
	createLoseReply
	// createStayInProgress fails the client at once and lets the creator
	// session run the statement later, while the cleanup already waits.
	createStayInProgress
)

const createDelay = 500 * time.Millisecond

type leaseFault struct {
	mode    createFault
	drops   atomic.Int32
	created chan bool // the creator session ran the statement successfully
}

func (f *leaseFault) install(cfg *pgx.ConnConfig) {
	cfg.AfterNetConnect = func(_ context.Context, _ *pgconn.Config, conn net.Conn) (net.Conn, error) {
		return &leaseFaultConn{Conn: conn, fault: f}, nil
	}
}

type leaseFaultConn struct {
	net.Conn
	fault    *leaseFault
	lost     bool        // the next read loses the reply
	detached atomic.Bool // the client failed; the session still runs
}

func (c *leaseFaultConn) Write(p []byte) (int, error) {
	if c.detached.Load() {
		return len(p), nil
	}
	sql, ok := simpleQuery(p)
	if ok && bytes.HasPrefix(sql, []byte("DROP DATABASE")) {
		c.fault.drops.Add(1)
	}
	if !ok || !bytes.HasPrefix(sql, []byte("CREATE DATABASE")) || c.fault.mode == createNoFault {
		return c.Conn.Write(p)
	}
	if c.fault.mode == createLoseReply {
		c.lost = true
		return c.Conn.Write(p)
	}
	c.detached.Store(true)
	statement := bytes.Clone(p)
	go func() {
		time.Sleep(createDelay)
		_ = c.Conn.SetDeadline(time.Now().Add(cleanupTimeout))
		_, err := c.Conn.Write(statement)
		c.fault.created <- err == nil && c.awaitReply()
		_ = c.Conn.Close()
	}()
	return len(p), nil
}

// awaitReply reads the reply of one statement and reports its success.
func (c *leaseFaultConn) awaitReply() bool {
	reply := &commitReply{}
	buf := make([]byte, 4096)
	for {
		n, err := c.Conn.Read(buf)
		if reply.feed(buf[:n]) {
			return !reply.failed && !reply.malformed
		}
		if err != nil {
			return false
		}
	}
}

func (c *leaseFaultConn) Read(p []byte) (int, error) {
	if c.detached.Load() {
		return 0, net.ErrClosed
	}
	if c.lost {
		c.lost = false
		c.fault.created <- c.awaitReply()
		_ = c.Conn.Close()
		return 0, net.ErrClosed
	}
	return c.Conn.Read(p)
}

func (c *leaseFaultConn) Close() error {
	if c.detached.Load() {
		return nil
	}
	return c.Conn.Close()
}

func TestLease(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		fault    createFault
		readOnly bool // the server rejects CREATE DATABASE with an ERROR
		existing bool
		wantErr  bool
	}{
		{name: "success"},
		{name: "lost reply", fault: createLoseReply, wantErr: true},
		{name: "create in progress", fault: createStayInProgress, wantErr: true},
		{name: "server error", readOnly: true, wantErr: true},
		{name: "existing name", existing: true, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			admin := faultFixture.AdminURL(t)
			dbtestslot.Acquire(t, admin)
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			conn, err := Connect(ctx, admin)
			if err != nil {
				t.Fatal("connect to the test database failed")
			}
			// The upper case checks that the statements quote the name.
			name := "lease_test_" + rand.Text()
			identifier := pgx.Identifier{name}.Sanitize()
			t.Cleanup(func() {
				ctx := context.Background()
				_, _ = conn.Exec(ctx, "DROP DATABASE IF EXISTS "+identifier+" WITH (FORCE)")
				_ = conn.Close(ctx)
			})
			exists := func() bool {
				t.Helper()
				var found bool
				if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&found); err != nil {
					t.Fatal(err)
				}
				return found
			}
			if tc.existing {
				if _, err := conn.Exec(ctx, "CREATE DATABASE "+identifier); err != nil {
					t.Fatal(err)
				}
			}

			cfg, err := pgxpool.ParseConfig(admin)
			if err != nil {
				t.Fatal("parse the test database URL failed")
			}
			if tc.readOnly {
				cfg.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
			}
			fault := &leaseFault{mode: tc.fault, created: make(chan bool, 1)}
			fault.install(cfg.ConnConfig)
			release, err := lease(cfg.ConnConfig, name)

			if tc.fault != createNoFault {
				select {
				case created := <-fault.created:
					if !created {
						t.Fatal("the fault did not create the database")
					}
				case <-ctx.Done():
					t.Fatal("the fault did not run")
				}
			}
			if !tc.wantErr {
				if err != nil {
					t.Fatal(err)
				}
				if !exists() {
					t.Fatal("the leased database does not exist")
				}
				if err := release(); err != nil {
					t.Fatal(err)
				}
				if exists() {
					t.Error("the database remains after the release")
				}
				return
			}
			want := "Postgres failed to execute CREATE DATABASE " + identifier
			if err == nil || err.Error() != want || release != nil {
				t.Errorf("lease error = %v, want %q and no release", err, want)
			}
			if got := exists(); got != tc.existing {
				t.Errorf("database exists = %t after the failed lease, want %t", got, tc.existing)
			}
			wantDrops := int32(0)
			if tc.fault != createNoFault {
				wantDrops = 1
			}
			if got := fault.drops.Load(); got != wantDrops {
				t.Errorf("DROP DATABASE statements = %d, want %d", got, wantDrops)
			}
		})
	}
}

func TestLeaseRejectsInvalidName(t *testing.T) {
	t.Parallel()
	if _, err := Lease("postgres://fixture@127.0.0.1:1/postgres", "name'; DROP"); err == nil || err.Error() != "invalid database name" {
		t.Errorf("Lease error = %v", err)
	}
}
