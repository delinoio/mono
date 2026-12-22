// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"bytes"
	"context"
	"io"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
)

// SessionCommitFault drops the response to one COMMIT on a dedicated session
// (db.ConnectSession). PostgreSQL still executes the COMMIT. The client sees
// EOF and pgx closes the session, like a network failure after the server
// committed. Ordinary pool connections are not affected. Several dedicated
// sessions can share one fault: the first session to reach the selected
// COMMIT claims the fault, and no other session drops a response.
type SessionCommitFault struct {
	// Nth is the 1-based COMMIT on one dedicated session whose response is
	// dropped. Each session counts its own COMMITs; the first session that
	// reaches the Nth one is the only one that drops a response.
	Nth int
	// AfterStatement, when set, replaces Nth: the first COMMIT that follows a
	// message containing this text is dropped. Use it when a layer's hooks add
	// transactions to the session and make the COMMIT count unstable.
	AfterStatement string
	// FailLaterSessions makes every session opened after the drop fail, so a
	// follow-up read on a fresh session cannot confirm the outcome.
	FailLaterSessions bool
	// BreakSessionsAfterStatement, when set, makes every dedicated session
	// opened after a message that contains this text fail, until
	// RepairSessions. A session that sent the text stays usable, so a final
	// transaction can fail on its own and the follow-up read on a fresh
	// session cannot confirm the outcome.
	BreakSessionsAfterStatement string
	// Acknowledged counts dropped responses to a COMMIT that PostgreSQL
	// completed.
	Acknowledged atomic.Int32

	// claimed is set when a session selects its COMMIT for the drop, so the
	// fault fires once across all sessions, even for concurrent COMMITs.
	claimed atomic.Bool
	// dropped is set when the response was dropped. It drives
	// FailLaterSessions and stays separate from claimed: a session that
	// claimed the fault has not dropped the response yet.
	dropped atomic.Bool
	// sessionsBroken is set by BreakSessionsAfterStatement; sessionsRepaired
	// disarms it for good.
	sessionsBroken   atomic.Bool
	sessionsRepaired atomic.Bool
}

// RepairSessions lets dedicated sessions connect again after
// BreakSessionsAfterStatement broke them and ends that fault: later
// statements do not break sessions again.
func (f *SessionCommitFault) RepairSessions() {
	f.sessionsRepaired.Store(true)
	f.sessionsBroken.Store(false)
}

// WithSessionCommitFault installs the fault on the dedicated sessions of the
// environment's database.
func WithSessionCommitFault(t testing.TB, f *SessionCommitFault) Option {
	commit, err := (&pgproto3.Query{String: "commit"}).Encode(nil)
	if err != nil {
		t.Fatal(err)
	}
	return func(o *app.Options) {
		cfg := o.DB.Pool.Config()
		ordinaryFrontend := cfg.ConnConfig.BuildFrontend
		cfg.BeforeConnect = func(_ context.Context, conn *pgx.ConnConfig) error {
			// ConnectSession bypasses the pool hook, so only dedicated
			// sessions receive the fault.
			conn.BuildFrontend = ordinaryFrontend
			return nil
		}
		cfg.ConnConfig.BuildFrontend = func(r io.Reader, w io.Writer) *pgproto3.Frontend {
			fault := newSessionCommitFaultConn(r, w, commit, f)
			return pgproto3.NewFrontend(fault, fault)
		}
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	}
}

// newSessionCommitFaultConn wraps one dedicated session. The session starts
// broken when an earlier session already dropped a response under
// FailLaterSessions, or when BreakSessionsAfterStatement broke sessions.
func newSessionCommitFaultConn(r io.Reader, w io.Writer, commit []byte, f *SessionCommitFault) *sessionCommitFaultConn {
	return &sessionCommitFaultConn{
		reader: r,
		writer: w,
		commit: commit,
		spec:   f,
		broken: f.FailLaterSessions && f.dropped.Load() || f.sessionsBroken.Load(),
	}
}

type sessionCommitFaultConn struct {
	reader       io.Reader
	writer       io.Writer
	commit       []byte
	spec         *SessionCommitFault
	broken       bool
	commits      int
	armed        bool
	dropResponse bool
}

func (c *sessionCommitFaultConn) Write(p []byte) (int, error) {
	if c.broken {
		return 0, io.ErrClosedPipe
	}
	n, err := c.writer.Write(p)
	if err != nil {
		return n, err
	}
	if c.spec.BreakSessionsAfterStatement != "" && !c.spec.sessionsRepaired.Load() && bytes.Contains(p, []byte(c.spec.BreakSessionsAfterStatement)) {
		c.spec.sessionsBroken.Store(true)
	}
	if c.spec.AfterStatement != "" && bytes.Contains(p, []byte(c.spec.AfterStatement)) {
		c.armed = true
	}
	if bytes.Equal(p, c.commit) {
		c.commits++
		selected := c.commits == c.spec.Nth
		if c.spec.AfterStatement != "" {
			selected = c.armed
		}
		// The compare-and-swap lets exactly one session drop a response.
		c.dropResponse = selected && c.spec.claimed.CompareAndSwap(false, true)
	}
	return n, err
}

func (c *sessionCommitFaultConn) Read(p []byte) (int, error) {
	if c.broken {
		return 0, io.ErrClosedPipe
	}
	if !c.dropResponse {
		return c.reader.Read(p)
	}
	// PostgreSQL can send NoticeResponse messages before the CommandComplete
	// of the COMMIT. Skip them and evaluate the first other message. One
	// decoder serves the whole loop, so bytes it buffered while it decoded a
	// notice stay available for the next message.
	frontend := pgproto3.NewFrontend(c.reader, io.Discard)
	for {
		msg, err := frontend.Receive()
		if err != nil {
			return 0, err
		}
		if _, ok := msg.(*pgproto3.NoticeResponse); ok {
			continue
		}
		if complete, ok := msg.(*pgproto3.CommandComplete); ok && string(complete.CommandTag) == "COMMIT" {
			c.spec.Acknowledged.Add(1)
			c.spec.dropped.Store(true)
		}
		return 0, io.EOF
	}
}
