// SPDX-License-Identifier: FSL-1.1-ALv2

package dbtest

import (
	"bytes"
	"context"
	"net"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
)

// ListenGate holds back the LISTEN statement of one channel while a test holds
// it, so the test can commit changes while no connection listens. Every other
// statement passes.
type ListenGate struct {
	statement []byte
	held      chan struct{}
	// done ends every hold when the test function returns. A test that fails
	// while the gate holds a statement then does not block the cleanups that
	// wait for the listener, whatever order they were registered in.
	done <-chan struct{}

	mu   sync.Mutex
	open chan struct{}
}

// GateListen returns a second pool for the database of d whose LISTEN
// statements for the channel pass through the gate.
func GateListen(t testing.TB, d *db.DB, channel string) (*db.DB, *ListenGate) {
	t.Helper()
	g := &ListenGate{statement: []byte("LISTEN " + channel), held: make(chan struct{}, 1), done: t.Context().Done(), open: make(chan struct{})}
	close(g.open)
	config := d.Pool.Config()
	// The gate reads the statements, so the connections must not use TLS.
	config.ConnConfig.TLSConfig, config.ConnConfig.Fallbacks = nil, nil
	dial := config.ConnConfig.DialFunc
	config.ConnConfig.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &gatedConn{Conn: conn, gate: g}, nil
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return &db.DB{Pool: pool}, g
}

// Hold blocks the next LISTEN statements until Release, or until the test
// function returns.
func (g *ListenGate) Hold() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.open = make(chan struct{})
}

// Release lets the held statements through. It is safe to call more than once.
func (g *ListenGate) Release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	select {
	case <-g.open:
	default:
		close(g.open)
	}
}

// Held receives a value when the gate holds a statement back.
func (g *ListenGate) Held() <-chan struct{} { return g.held }

type gatedConn struct {
	net.Conn
	gate *ListenGate
}

func (c *gatedConn) Write(data []byte) (int, error) {
	if bytes.Contains(data, c.gate.statement) {
		c.gate.mu.Lock()
		open := c.gate.open
		c.gate.mu.Unlock()
		select {
		case <-open:
		default:
			select {
			case c.gate.held <- struct{}{}:
			default:
			}
			select {
			case <-open:
			case <-c.gate.done:
			}
		}
	}
	return c.Conn.Write(data)
}
