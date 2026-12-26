// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

type guestReadTracer func(context.Context, pgx.TraceQueryStartData)

func (f guestReadTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	f(ctx, data)
	return ctx
}

func (guestReadTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// admissionProxy drops one query or COMMIT reply after the matching statement.
type admissionProxy struct {
	commitAfterQuery string
	dropReplyToQuery string
	onQueryReady     func()
	armed            atomic.Bool
}

func newAdmissionProxy() *admissionProxy {
	p := &admissionProxy{}
	p.armed.Store(true)
	return p
}
func (p *admissionProxy) databaseOption(t *testing.T) testenv.Option {
	t.Helper()
	return func(opts *app.Options) {
		cfg := opts.DB.Pool.Config()
		if cfg.ConnConfig.TLSConfig != nil || len(cfg.ConnConfig.Fallbacks) != 0 {
			t.Skip("the PostgreSQL wire fault fixture requires sslmode=disable")
		}
		// Match parameterized statements by their Parse message. pgx sends
		// the parameterless COMMIT as a simple Query.
		cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
		cfg.ConnConfig.DialFunc = p.dial
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		opts.DB = &db.DB{Pool: pool}
	}
}
func (p *admissionProxy) dial(ctx context.Context, network, address string) (net.Conn, error) {
	upstream, err := (&net.Dialer{}).DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	driver, relay := net.Pipe()
	go p.relay(relay, upstream)
	return driver, nil
}

func (p *admissionProxy) relay(driver, postgres net.Conn) {
	defer driver.Close()
	defer postgres.Close()
	startup, err := readPGFrame(driver, false)
	// Ignore pgx's CancelRequest for this disconnected socket. Only this
	// fixture decides when the original backend may finish.
	if err != nil || binary.BigEndian.Uint32(startup[4:8]) == 80877102 {
		return
	}
	if _, err := postgres.Write(startup); err != nil {
		return
	}

	var dropAck atomic.Bool
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		defer driver.Close()
		for {
			msg, err := readPGFrame(postgres, true)
			if err != nil {
				return
			}
			if dropAck.Load() {
				if msg[0] == 'Z' { // ReadyForQuery follows the transaction outcome.
					if p.onQueryReady != nil {
						p.onQueryReady()
					}
					return
				}
			} else if _, err := driver.Write(msg); err != nil {
				return
			}
		}
	}()
	matchedQuery := false
	for {
		msg, err := readPGFrame(driver, true)
		if err != nil {
			return
		}
		if msg[0] == 'P' {
			if p.dropReplyToQuery == "" {
				matchedQuery = matchedQuery || bytes.Contains(msg, []byte(p.commitAfterQuery))
			} else if bytes.Contains(msg, []byte(p.dropReplyToQuery)) && p.armed.CompareAndSwap(true, false) {
				dropAck.Store(true)
			}
		}
		if matchedQuery && msg[0] == 'Q' && string(msg[5:]) == "commit\x00" && p.armed.CompareAndSwap(true, false) {
			dropAck.Store(true)
			if _, err := postgres.Write(msg); err == nil {
				<-serverDone
			}
			return
		}
		if _, err := postgres.Write(msg); err != nil {
			return
		}
	}
}

func readPGFrame(r io.Reader, typed bool) ([]byte, error) {
	lengthOffset := 0
	if typed {
		lengthOffset = 1
	}
	header := make([]byte, lengthOffset+4)
	if _, err := io.ReadFull(r, header); err != nil {
		return nil, err
	}
	length := binary.BigEndian.Uint32(header[lengthOffset:])
	if length < 4 || length > 1<<24 || (!typed && length < 8) {
		return nil, errors.New("invalid PostgreSQL frame length")
	}
	msg := make([]byte, int(length)+lengthOffset)
	copy(msg, header)
	_, err := io.ReadFull(r, msg[len(header):])
	return msg, err
}
