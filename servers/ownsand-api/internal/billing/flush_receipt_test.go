// SPDX-License-Identifier: FSL-1.1-ALv2

package billing_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgxpool"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
)

// commitProxy is a Postgres wire proxy that loses the response of a commit:
// for each armed commit, it forwards the COMMIT query to Postgres, waits for
// Postgres to answer (so the commit has run), drops that answer and closes
// the client connection. The client then sees a broken connection after it
// sent the commit, which is the outcome that Metering.Flush cannot classify.
//
// The proxy can also hold the next commit before it forwards it (see
// holdNextCommit), so that a test can run other work while a transaction is
// open but not yet committed.
type commitProxy struct {
	addr   string
	armed  atomic.Int32
	lost   atomic.Int32
	hold   atomic.Pointer[commitHold]
	wg     sync.WaitGroup
	ln     net.Listener
	ctx    context.Context
	cancel context.CancelFunc
}

// commitHold stops one commit before the proxy forwards it to Postgres.
type commitHold struct {
	entered chan struct{} // closed when the commit arrives and is held
	release chan struct{} // closed by the test to forward the commit
	once    sync.Once
}

// releaseCommit forwards the held commit. It is safe to call more than once,
// and before the commit arrives.
func (h *commitHold) releaseCommit() { h.once.Do(func() { close(h.release) }) }

// newCommitProxy starts a proxy to the PostgreSQL endpoint of upstream. The
// client side of the proxy is always plaintext on loopback. The upstream side
// follows the resolved TLS settings of upstream, see dialCommitProxyUpstream.
func newCommitProxy(t *testing.T, ctx context.Context, upstream *pgconn.Config) *commitProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(ctx)
	p := &commitProxy{addr: ln.Addr().String(), ln: ln, ctx: ctx, cancel: cancel}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			p.wg.Add(1)
			go func() {
				defer p.wg.Done()
				p.serve(ctx, c, upstream)
			}()
		}
	}()
	t.Cleanup(p.close)
	return p
}

func (p *commitProxy) close() {
	p.cancel()
	_ = p.ln.Close()
	p.wg.Wait()
}

// loseNext arms the proxy to lose the response of the next n commits.
func (p *commitProxy) loseNext(n int32) { p.armed.Store(n) }

// holdNextCommit makes the proxy stop the next COMMIT query of any
// connection before it forwards it. The returned hold reports the arrival in
// entered; the commit is forwarded after releaseCommit. Closing the proxy
// also ends the hold, so a stalled test never leaves the commit blocked.
func (p *commitProxy) holdNextCommit() *commitHold {
	h := &commitHold{entered: make(chan struct{}), release: make(chan struct{})}
	p.hold.Store(h)
	return h
}

// waitHold stops a commit that was armed with holdNextCommit.
func (p *commitProxy) waitHold(h *commitHold) {
	close(h.entered)
	select {
	case <-h.release:
	case <-p.ctx.Done():
	}
}

// claim reports whether this commit is one of the armed ones.
func (p *commitProxy) claim() bool {
	for {
		n := p.armed.Load()
		if n <= 0 {
			return false
		}
		if p.armed.CompareAndSwap(n, n-1) {
			return true
		}
	}
}

func (p *commitProxy) serve(ctx context.Context, client net.Conn, upstream *pgconn.Config) {
	// A failed connection or TLS negotiation closes the client before the
	// proxy forwards the startup message.
	server, err := dialCommitProxyUpstream(ctx, upstream)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("commit proxy upstream failed", "error", err)
		}
		_ = client.Close()
		return
	}
	var dropping atomic.Bool
	requestsDone, responsesDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(requestsDone)
		p.forwardRequests(client, server, &dropping, responsesDone)
	}()
	go func() {
		defer close(responsesDone)
		forwardCommitResponses(client, server, &dropping)
	}()
	select {
	case <-ctx.Done():
	case <-requestsDone:
	case <-responsesDone:
	}
	// Closing both sockets unblocks any pending reads and writes before joining.
	_ = client.Close()
	_ = server.Close()
	<-requestsDone
	<-responsesDone
}

// While dropping a commit response, discard messages through ReadyForQuery.
func forwardCommitResponses(client, server net.Conn, dropping *atomic.Bool) {
	for {
		typ, body, err := readTyped(server)
		if err != nil {
			return
		}
		if dropping.Load() {
			if typ == 'Z' {
				return
			}
			continue
		}
		if err := writeTyped(client, typ, body); err != nil {
			return
		}
	}
}

func (p *commitProxy) forwardRequests(client, server net.Conn, dropping *atomic.Bool, responsesDone <-chan struct{}) {
	// Client to server. The proxy refuses SSL and GSS encryption itself, so
	// every message of the server side is framed from the first byte.
	for {
		code, body, err := readStartup(client)
		if err != nil {
			return
		}
		switch code {
		case 80877103, 80877104:
			if _, err := client.Write([]byte{'N'}); err != nil {
				return
			}
			continue
		}
		var hdr [4]byte
		binary.BigEndian.PutUint32(hdr[:], uint32(len(body)+8))
		var cd [4]byte
		binary.BigEndian.PutUint32(cd[:], code)
		if _, err := server.Write(append(append(hdr[:], cd[:]...), body...)); err != nil {
			return
		}
		break
	}
	for {
		typ, body, err := readTyped(client)
		if err != nil {
			return
		}
		isCommit := typ == 'Q' && strings.EqualFold(string(bytes.TrimRight(body, "\x00")), "commit")
		if isCommit {
			if h := p.hold.Swap(nil); h != nil {
				p.waitHold(h)
			}
		}
		if isCommit && p.claim() {
			dropping.Store(true)
			p.lost.Add(1)
			if err := writeTyped(server, typ, body); err != nil {
				return
			}
			<-responsesDone
			return
		}
		if err := writeTyped(server, typ, body); err != nil {
			return
		}
	}
}

func readStartup(r io.Reader) (uint32, []byte, error) {
	var hdr [8]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:4])
	body := make([]byte, int(n)-8)
	_, err := io.ReadFull(r, body)
	return binary.BigEndian.Uint32(hdr[4:]), body, err
}

func readTyped(r io.Reader) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	body := make([]byte, int(binary.BigEndian.Uint32(hdr[1:]))-4)
	_, err := io.ReadFull(r, body)
	return hdr[0], body, err
}

func writeTyped(w io.Writer, typ byte, body []byte) error {
	buf := make([]byte, 5, 5+len(body))
	buf[0] = typ
	binary.BigEndian.PutUint32(buf[1:], uint32(len(body)+4))
	_, err := w.Write(append(buf, body...))
	return err
}

// proxiedFixture is a fixture whose Metering writes through a commitProxy,
// while the test reads the same database directly.
type proxiedFixture struct {
	*fixture
	proxy *commitProxy
	ctx   context.Context
	// writer is the pool of the proxied Metering instances.
	writer *db.DB
}

func newProxiedFixture(t *testing.T, start time.Time) *proxiedFixture {
	t.Helper()
	direct := dbtest.NewURL(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	reader, err := db.Open(ctx, direct)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reader.Close)

	directConfig := reader.Pool.Config()
	proxy := newCommitProxy(t, ctx, directConfig.ConnConfig.Config.Copy())
	pool, err := pgxpool.NewWithConfig(ctx, commitProxyWriterConfig(t, directConfig, proxy.addr))
	if err != nil {
		t.Fatal(err)
	}
	writer := &db.DB{Pool: pool}
	t.Cleanup(writer.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping commit proxy writer: %v", err)
	}
	return &proxiedFixture{fixture: newFixtureWithDB(reader, start), proxy: proxy, ctx: ctx, writer: writer}
}

func commitProxyWriterConfig(t *testing.T, direct *pgxpool.Config, proxyAddr string) *pgxpool.Config {
	t.Helper()
	host, rawPort, err := net.SplitHostPort(proxyAddr)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.ParseUint(rawPort, 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	writer := direct.Copy()
	conn := writer.ConnConfig
	conn.Host, conn.Port = host, uint16(port)
	// Clear TLS and all fallback destinations after pgx has resolved the URL
	// and environment. The writer must only connect to the plaintext proxy.
	conn.TLSConfig = nil
	conn.SSLNegotiation = ""
	conn.SSLCertMode = "disable"
	conn.ChannelBinding = "disable"
	conn.Fallbacks = nil
	return writer
}

func TestCommitProxyEndpoints(t *testing.T) { //nolint:paralleltest // This test changes PostgreSQL environment variables.
	// Not parallel: pgx reads the process environment during configuration.
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGSERVICEFILE", "")

	for _, test := range []struct {
		name      string
		authority string
		pgport    string
		query     string
		network   string
		upstream  string
	}{
		{name: "default port", authority: "127.0.0.1", upstream: "127.0.0.1:5432"},
		{name: "IPv6", authority: "[::1]", upstream: "[::1]:5432"},
		{name: "PGPORT", authority: "127.0.0.1", pgport: "55432", upstream: "127.0.0.1:55432"},
		{name: "authority port overrides PGPORT", authority: "127.0.0.1:55433", pgport: "55432", upstream: "127.0.0.1:55433"},
		{name: "query port without authority port", authority: "127.0.0.1", query: "&port=55434", upstream: "127.0.0.1:55434"},
		{
			name:      "query settings override authority and PGPORT",
			authority: "127.0.0.1:55433",
			pgport:    "55432",
			query:     "&host=127.0.0.2&port=55433&%70ort=55434&ssl=true",
			upstream:  "127.0.0.2:55434",
		},
		{
			name:      "Unix socket in authority",
			authority: "%2Fvar%2Frun%2Fpostgresql:55435",
			network:   "unix",
			upstream:  filepath.Join("/var/run/postgresql", ".s.PGSQL.55435"),
		},
		{
			name:      "Unix socket in host query",
			authority: "127.0.0.1:55433",
			query:     "&host=%2Fvar%2Frun%2Fpostgresql&port=55435",
			network:   "unix",
			upstream:  filepath.Join("/var/run/postgresql", ".s.PGSQL.55435"),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("PGPORT", test.pgport)
			const database = "ownsand_test_example"
			const proxyAddr = "127.0.0.1:55555"
			direct := "postgres://fixture@" + test.authority + "/" + database +
				"?sslmode=disable&database=postgres&application_name=receipt+test" + test.query + "&dbname=" + database
			cfg, err := pgxpool.ParseConfig(direct)
			if err != nil {
				t.Fatalf("parse direct URL: %v", err)
			}
			wantNetwork := test.network
			if wantNetwork == "" {
				wantNetwork = "tcp"
			}
			network, upstream := pgconn.NetworkAddress(cfg.ConnConfig.Host, cfg.ConnConfig.Port)
			if network != wantNetwork || upstream != test.upstream {
				t.Fatalf("proxy upstream = %s %q, want %s %q", network, upstream, wantNetwork, test.upstream)
			}
			conn := commitProxyWriterConfig(t, cfg, proxyAddr).ConnConfig
			if conn.Host != "127.0.0.1" || conn.Port != 55555 {
				t.Fatalf("writer host and port = %q and %d, want %s", conn.Host, conn.Port, proxyAddr)
			}
			if conn.Database != database || conn.TLSConfig != nil {
				t.Fatalf("writer database = %q and TLS enabled = %t, want %q and plaintext", conn.Database, conn.TLSConfig != nil, database)
			}
			if len(conn.Fallbacks) != 0 {
				t.Fatalf("writer has %d fallback destinations, want none", len(conn.Fallbacks))
			}
			if name := conn.RuntimeParams["application_name"]; name != "receipt+test" {
				t.Fatalf("writer application_name = %q, want receipt+test", name)
			}
		})
	}

	const database = "ownsand_test_example"
	const proxyAddr = "127.0.0.1:15432"
	for _, test := range []struct {
		name     string
		query    string
		appName  string
		password string
	}{
		{
			name: "preserve resolved query options",
			query: "application_name=OwnSand%20billing+tests%2B&password=example%20phrase" +
				"&pool_max_conns=6&sslmode=prefer&ssl=true&dbname=discarded&database=ignored&dbname=" + database,
			appName:  "OwnSand billing+tests+",
			password: "example phrase",
		},
		{name: "dbname only", query: "dbname=" + database},
	} {
		t.Run(test.name, func(t *testing.T) {
			direct := "postgres://fixture@127.0.0.1:5432/" + database + "?" + test.query
			readerConfig, err := pgxpool.ParseConfig(direct)
			if err != nil {
				t.Fatalf("parse direct URL: %v", err)
			}
			writerConfig := commitProxyWriterConfig(t, readerConfig, proxyAddr)
			readerConn, writerConn := readerConfig.ConnConfig, writerConfig.ConnConfig
			if readerConn.Host != "127.0.0.1" || readerConn.Port != 5432 {
				t.Fatalf("reader host and port = %q and %d, want 127.0.0.1:5432", readerConn.Host, readerConn.Port)
			}
			if writerConn.Host != "127.0.0.1" || writerConn.Port != 15432 || writerConn.TLSConfig != nil {
				t.Fatalf("writer host and port = %q and %d, TLS enabled = %t, want %s and plaintext",
					writerConn.Host, writerConn.Port, writerConn.TLSConfig != nil, proxyAddr)
			}
			if readerConn.Database != database || writerConn.Database != database {
				t.Fatalf("reader and writer databases = %q and %q, want %q", readerConn.Database, writerConn.Database, database)
			}
			if test.appName != "" {
				readerName := readerConn.RuntimeParams["application_name"]
				writerName := writerConn.RuntimeParams["application_name"]
				if readerName != test.appName || writerName != readerName {
					t.Fatalf("reader and writer application names = %q and %q, want %q", readerName, writerName, test.appName)
				}
				if readerConn.Password != test.password || writerConn.Password != readerConn.Password {
					t.Fatal("reader and writer must both preserve the fixture password")
				}
				if readerConfig.MaxConns != 6 || writerConfig.MaxConns != 6 {
					t.Fatal("reader and writer must both preserve the configured pool size")
				}
			}
		})
	}
}

func TestCommitProxyWriterTLS(t *testing.T) { //nolint:paralleltest // This test changes PostgreSQL environment variables.
	// Not parallel: pgx reads the process environment during configuration.
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGSERVICEFILE", "")

	for _, source := range []string{"URL", "environment"} {
		t.Run(source, func(t *testing.T) {
			// The second host guarantees the direct config also has a TLS fallback.
			direct := "postgres://fixture@127.0.0.1:5432,127.0.0.2:5432/fixture" +
				"?sslmode=disable&sslnegotiation=direct&sslcertmode=require&channel_binding=require"
			t.Setenv("PGSSLROOTCERT", "")
			if source == "URL" {
				direct += "&sslrootcert=system"
			} else {
				t.Setenv("PGSSLROOTCERT", "system")
			}
			cfg, err := pgxpool.ParseConfig(direct)
			if err != nil {
				t.Fatalf("parse direct config: %v", err)
			}
			writer := commitProxyWriterConfig(t, cfg, "127.0.0.1:55555").ConnConfig
			if writer.TLSConfig != nil || writer.SSLNegotiation != "" ||
				writer.SSLCertMode != "disable" || writer.ChannelBinding != "disable" || len(writer.Fallbacks) != 0 {
				t.Fatal("writer must connect only to the proxy using plaintext")
			}
			conn := cfg.ConnConfig
			if conn.TLSConfig == nil || conn.TLSConfig.ServerName != "127.0.0.1" ||
				conn.SSLNegotiation != "direct" || conn.SSLCertMode != "require" || conn.ChannelBinding != "require" ||
				len(conn.Fallbacks) != 1 || conn.Fallbacks[0].TLSConfig == nil {
				t.Fatal("direct config must retain its TLS settings and fallback")
			}
		})
	}
}

func TestCommitProxyClosesStalledCommit(t *testing.T) {
	t.Parallel()

	upstream, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()

	// The peer deadlines are guards. The proxy's own deadline must close the
	// connections first, while the upstream is still holding ReadyForQuery.
	const guard = 10 * time.Second
	guardDeadline := time.Now().Add(guard)
	if err := upstream.SetDeadline(guardDeadline); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	proxy := newCommitProxy(t, ctx, &pgconn.Config{Host: "127.0.0.1", Port: uint16(upstream.Addr().(*net.TCPAddr).Port)})
	client, err := net.DialTimeout("tcp", proxy.addr, guard)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	server, err := upstream.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	for _, conn := range []net.Conn{client, server} {
		if err := conn.SetDeadline(guardDeadline); err != nil {
			t.Fatal(err)
		}
	}

	startup := pgproto3.StartupMessage{ProtocolVersion: pgproto3.ProtocolVersion30}
	packet, err := startup.Encode(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Write(packet); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readStartup(server); err != nil {
		t.Fatalf("receive forwarded startup: %v", err)
	}
	if err := writeTyped(server, 'Z', []byte{'I'}); err != nil {
		t.Fatal(err)
	}
	if typ, _, err := readTyped(client); err != nil || typ != 'Z' {
		t.Fatalf("receive startup ReadyForQuery: type %q, error %v", typ, err)
	}

	proxy.loseNext(1)
	if err := writeTyped(client, 'Q', []byte("COMMIT\x00")); err != nil {
		t.Fatal(err)
	}
	if typ, body, err := readTyped(server); err != nil || typ != 'Q' || string(body) != "COMMIT\x00" {
		t.Fatalf("receive forwarded COMMIT: type %q, body %q, error %v", typ, body, err)
	}
	if err := writeTyped(server, 'C', []byte("COMMIT\x00")); err != nil {
		t.Fatal(err)
	}
	if typ, _, err := readTyped(client); !errors.Is(err, io.EOF) {
		t.Fatalf("stalled commit client: type %q, error %v, want EOF", typ, err)
	}
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("proxy context error = %v, want deadline exceeded", ctx.Err())
	}
	if _, _, err := readTyped(server); !errors.Is(err, io.EOF) {
		t.Fatalf("stalled commit upstream: error %v, want EOF", err)
	}
	proxy.close()
}

func (f *proxiedFixture) meteringViaProxy() *billing.Metering {
	return f.metering(nil, func(o *billing.Options) { o.DB = f.writer })
}

// counter shadows the embedded fixture helper, so every counter assertion in a
// proxied case observes the fixture deadline and a stalled read fails the test
// instead of blocking it until the package timeout.
func (f *proxiedFixture) counter(t *testing.T, org string, meter ownsandv1.BillingMeter, window time.Time) int64 {
	t.Helper()
	return f.counterContext(f.ctx, t, org, meter, window)
}

// outbox shadows the embedded fixture helper for the same reason as counter.
func (f *proxiedFixture) outbox(t *testing.T, org string, meter ownsandv1.BillingMeter, window time.Time) (outboxState, bool) {
	t.Helper()
	return f.outboxContext(f.ctx, t, org, meter, window)
}

func (f *proxiedFixture) receipts(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.db.Pool.QueryRow(f.ctx, "SELECT count(*) FROM usage_flush_receipts").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestFlushLostCommitResponseCountsOnce: Postgres commits the batch, the
// caller sees a connection error, and the retry adds nothing more. Counts
// that arrive while the batch is pending reach the counter exactly once.
func TestFlushLostCommitResponseCountsOnce(t *testing.T) {
	t.Parallel()
	f := newProxiedFixture(t, t0.Add(time.Minute))
	m := f.meteringViaProxy()
	ctx := f.ctx

	m.Add(org1, classA, t0.Add(time.Minute), 3)
	m.Add(org2, relay, t0.Add(time.Minute), gib)
	f.proxy.loseNext(1)
	if err := m.Flush(ctx); err == nil {
		t.Fatal("flush succeeded although its commit response was lost")
	}
	if err := ctx.Err(); err != nil {
		t.Fatalf("fixture deadline expired before the commit response was dropped: %v", err)
	}
	if f.proxy.lost.Load() != 1 {
		t.Fatalf("lost commits = %d, want 1", f.proxy.lost.Load())
	}
	// The commit ran: the counters hold the batch although the caller saw an error.
	if a, b := f.counter(t, org1, classA, t0), f.counter(t, org2, relay, t0); a != 3 || b != gib {
		t.Fatalf("counters after the lost response = %d %d, want 3 %d", a, b, gib)
	}
	if m.Pending() != 2 {
		t.Fatalf("pending = %d, want the 2 counters of the unacknowledged batch", m.Pending())
	}
	// Usage recorded while the batch is pending.
	m.Add(org1, classA, t0.Add(2*time.Minute), 4)
	m.Add(org1, classB, t0.Add(2*time.Minute), 1)
	if err := m.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if m.Pending() != 0 {
		t.Fatalf("pending after the retry = %d", m.Pending())
	}
	if a, b, c := f.counter(t, org1, classA, t0), f.counter(t, org2, relay, t0), f.counter(t, org1, classB, t0); a != 7 || b != gib || c != 1 {
		t.Fatalf("counters after the retry = %d %d %d, want 7 %d 1", a, b, c, gib)
	}
	// The retried batch and the new batch each left one receipt.
	if n := f.receipts(t); n != 2 {
		t.Fatalf("receipts = %d, want 2", n)
	}
	if !strings.Contains(f.logText(), "billing_usage_flush_batch_already_applied") {
		t.Fatal("the retry of the committed batch was not logged")
	}
	// A further flush has nothing to write.
	if err := m.Flush(ctx); err != nil || f.counter(t, org1, classA, t0) != 7 {
		t.Fatalf("idle flush: %v", err)
	}
}

// TestFlushRolledBackBatchAppliesOnce: the first attempt fails in the counter
// statement, so nothing and no receipt stays; the retry applies the whole
// batch once, together with the counts of the meantime. The failing statement
// never writes its rows, and the error must report that the receipt was
// already written: an earlier failure does not satisfy the fixture.
// TestFlushCommitFailureRollsBackBatchAppliesOnce
// covers the failure after both writes succeeded.
func TestFlushRolledBackBatchAppliesOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(time.Minute))
	m := f.metering(nil)
	ctx := context.Background()
	// A row trigger fails the counter statement, so the transaction rolls
	// back, receipt included. It reports the receipts that this transaction
	// sees, which shows that the receipt write ran before the counter write.
	for _, stmt := range []string{
		`CREATE FUNCTION fail_usage_write() RETURNS trigger LANGUAGE plpgsql AS $$
		DECLARE receipts bigint;
		BEGIN
			SELECT count(*) INTO receipts FROM usage_flush_receipts;
			RAISE EXCEPTION 'injected statement failure: receipts=%', receipts;
		END $$`,
		`CREATE TRIGGER fail_usage_write BEFORE INSERT OR UPDATE ON usage_counters FOR EACH ROW EXECUTE FUNCTION fail_usage_write()`,
	} {
		if _, err := f.db.Pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	m.Add(org1, classA, t0.Add(time.Minute), 3)
	m.Add(org1, classB, t0.Add(time.Minute), 5)
	err := m.Flush(ctx)
	if err == nil {
		t.Fatal("flush with a failing write succeeded")
	}
	if !strings.Contains(err.Error(), "injected statement failure: receipts=1") {
		t.Fatalf("flush error = %v, want the injected counter statement failure after the receipt was written", err)
	}
	if got := f.counter(t, org1, classA, t0); got != 0 {
		t.Fatalf("counter after the rollback = %d", got)
	}
	var receipts int
	if err := f.db.Pool.QueryRow(ctx, "SELECT count(*) FROM usage_flush_receipts").Scan(&receipts); err != nil || receipts != 0 {
		t.Fatalf("receipts after the rollback = %d, %v", receipts, err)
	}
	m.Add(org1, classA, t0.Add(2*time.Minute), 4) // recorded while the batch is pending
	if _, err := f.db.Pool.Exec(ctx, "DROP TRIGGER fail_usage_write ON usage_counters"); err != nil {
		t.Fatal(err)
	}
	if err := m.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if a, b := f.counter(t, org1, classA, t0), f.counter(t, org1, classB, t0); a != 7 || b != 5 {
		t.Fatalf("counters after the retry = %d %d, want 7 5", a, b)
	}
	if m.Pending() != 0 {
		t.Fatalf("pending = %d", m.Pending())
	}
}

// TestFlushCommitFailureRollsBackBatchAppliesOnce: the receipt statement and
// the counter statement both succeed and the transaction fails when it
// commits, so the rollback undoes both writes; the retry applies the whole
// batch once, together with the counts of the meantime.
func TestFlushCommitFailureRollsBackBatchAppliesOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(time.Minute))
	m := f.metering(nil)
	ctx := context.Background()
	// A deferred constraint trigger runs at the commit, after every statement
	// of the transaction succeeded. It reports the rows that this transaction
	// sees at that point, which shows that both writes ran before the failure.
	for _, stmt := range []string{
		`CREATE FUNCTION fail_usage_commit() RETURNS trigger LANGUAGE plpgsql AS $$
		DECLARE receipts bigint; counters bigint;
		BEGIN
			SELECT count(*) INTO receipts FROM usage_flush_receipts;
			SELECT count(*) INTO counters FROM usage_counters;
			RAISE EXCEPTION 'injected commit failure: receipts=% counters=%', receipts, counters;
		END $$`,
		`CREATE CONSTRAINT TRIGGER fail_usage_commit AFTER INSERT OR UPDATE ON usage_counters DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION fail_usage_commit()`,
	} {
		if _, err := f.db.Pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	m.Add(org1, classA, t0.Add(time.Minute), 3)
	m.Add(org1, classB, t0.Add(time.Minute), 5)
	err := m.Flush(ctx)
	if err == nil {
		t.Fatal("flush with a failing commit succeeded")
	}
	// One receipt and two counter rows were visible inside the transaction
	// when the commit failed: both statements had succeeded before it.
	if !strings.Contains(err.Error(), "injected commit failure: receipts=1 counters=2") {
		t.Fatalf("flush error = %v, want the injected commit failure after the receipt and both counter rows were written", err)
	}
	if got := f.counter(t, org1, classA, t0) + f.counter(t, org1, classB, t0); got != 0 {
		t.Fatalf("counters after the failed commit = %d, want 0", got)
	}
	var receipts int
	if err := f.db.Pool.QueryRow(ctx, "SELECT count(*) FROM usage_flush_receipts").Scan(&receipts); err != nil || receipts != 0 {
		t.Fatalf("receipts after the failed commit = %d, %v", receipts, err)
	}
	if m.Pending() != 2 {
		t.Fatalf("pending = %d, want the 2 counters of the rolled back batch", m.Pending())
	}
	m.Add(org1, classA, t0.Add(2*time.Minute), 4) // recorded while the batch is pending
	if _, err := f.db.Pool.Exec(ctx, "DROP TRIGGER fail_usage_commit ON usage_counters"); err != nil {
		t.Fatal(err)
	}
	if err := m.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if a, b := f.counter(t, org1, classA, t0), f.counter(t, org1, classB, t0); a != 7 || b != 5 {
		t.Fatalf("counters after the retry = %d %d, want 7 5", a, b)
	}
	// The retried batch and the batch of the meantime each left one receipt.
	if err := f.db.Pool.QueryRow(ctx, "SELECT count(*) FROM usage_flush_receipts").Scan(&receipts); err != nil || receipts != 2 {
		t.Fatalf("receipts after the retry = %d, %v, want 2", receipts, err)
	}
	if m.Pending() != 0 {
		t.Fatalf("pending = %d", m.Pending())
	}
}

// TestFlushLostCommitThenSealAddsNothingToTheOpenWindow: the batch committed,
// its window is sealed before the retry, and the retry must not add the
// quantity to the oldest open window.
func TestFlushLostCommitThenSealAddsNothingToTheOpenWindow(t *testing.T) {
	t.Parallel()
	f := newProxiedFixture(t, t0.Add(time.Minute))
	m := f.meteringViaProxy()
	ctx := f.ctx
	m.Add(org1, classA, t0.Add(time.Minute), 3)
	f.proxy.loseNext(1)
	if err := m.Flush(ctx); err == nil {
		t.Fatal("flush succeeded although its commit response was lost")
	}
	if m.Pending() != 1 {
		t.Fatalf("pending after the lost response = %d, want the 1 counter of the unacknowledged batch", m.Pending())
	}
	f.clock.Set(t0.Add(6 * time.Minute))
	if n, err := f.metering(nil).Seal(ctx); err != nil || n != 1 {
		t.Fatalf("seal: %d %v", n, err)
	}
	if err := m.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if m.Pending() != 0 {
		t.Fatalf("pending after the retry = %d", m.Pending())
	}
	if !strings.Contains(f.logText(), "billing_usage_flush_batch_already_applied") {
		t.Fatal("the retry of the committed batch was not logged")
	}
	s, ok := f.outbox(t, org1, classA, t0)
	if !ok || s.quantity != 3 {
		t.Fatalf("sealed row = %+v, %v; want quantity 3", s, ok)
	}
	for _, w := range []time.Time{t0, t0.Add(5 * time.Minute), t0.Add(10 * time.Minute)} {
		if got := f.counter(t, org1, classA, w); got != 0 {
			t.Fatalf("counter of window %s = %d, want 0 (the batch was counted already)", w, got)
		}
	}
	if strings.Contains(f.logText(), "billing_usage_late_count_moved") {
		t.Fatal("a committed batch was moved as a late count")
	}
}

// TestFlushRolledBackBatchAfterSealMovesLateCounts: the first attempt rolled
// back and the window is sealed before the retry, so the whole batch goes to
// the oldest open window and the sealed quantity stays what it was.
func TestFlushRolledBackBatchAfterSealMovesLateCounts(t *testing.T) {
	t.Parallel()
	f := newFixture(t, t0.Add(time.Minute))
	m := f.metering(nil)
	ctx := context.Background()
	m.Add(org1, classA, t0.Add(time.Minute), 2)
	if err := m.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	m.Add(org1, classA, t0.Add(2*time.Minute), 3)
	if err := m.Flush(canceled); err == nil {
		t.Fatal("flush with a canceled context succeeded")
	}
	f.clock.Set(t0.Add(6 * time.Minute))
	if n, err := m.Seal(ctx); err != nil || n != 1 {
		t.Fatalf("seal: %d %v", n, err)
	}
	if err := m.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if s, ok := f.outbox(t, org1, classA, t0); !ok || s.quantity != 2 {
		t.Fatalf("sealed row = %+v, %v; want the 2 that were flushed before the seal", s, ok)
	}
	if got := f.counter(t, org1, classA, t0.Add(5*time.Minute)); got != 3 {
		t.Fatalf("late count in the oldest open window = %d, want 3", got)
	}
	if !strings.Contains(f.logText(), "billing_usage_late_count_moved") {
		t.Fatal("the late count was not logged")
	}
}

// TestFlushFinalRetriesTheLostBatchOnce: a lost commit response of the final
// flush leaves the batch pending, and a repeated final flush applies nothing
// twice. A count after the close is dropped.
func TestFlushFinalRetriesTheLostBatchOnce(t *testing.T) {
	t.Parallel()
	f := newProxiedFixture(t, t0.Add(time.Minute))
	m := f.meteringViaProxy()
	ctx := f.ctx
	m.Add(org1, classA, t0.Add(time.Minute), 3)
	f.proxy.loseNext(1)
	if err := m.FlushFinal(ctx); err == nil {
		t.Fatal("final flush succeeded although its commit response was lost")
	}
	if m.Pending() != 1 {
		t.Fatalf("pending after the lost response = %d, want the 1 counter of the unacknowledged batch", m.Pending())
	}
	m.Add(org1, classA, t0.Add(time.Minute), 9) // the recorder is closed
	if err := m.FlushFinal(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.counter(t, org1, classA, t0); got != 3 {
		t.Fatalf("counter = %d, want 3", got)
	}
	if m.Pending() != 0 {
		t.Fatalf("pending = %d", m.Pending())
	}
	if !strings.Contains(f.logText(), "billing_usage_flush_batch_already_applied") {
		t.Fatal("the retry of the committed batch was not logged")
	}
}

// TestFlushLostCommitsWithConcurrentAdds: usage that writers record while a
// commit response is lost reaches the counter exactly once. The schedule is
// gated by channels, so exactly one response is lost while the writers still
// have adds pending, and the retry is not armed. The proxy holds the commit
// of the retry, so the writers add usage while the retry is in progress:
//
//  1. The writers add the first part and wait at a checkpoint.
//  2. One flush loses its commit response: it fails, the batch stays pending
//     although the database holds it, and lost == 1.
//  3. The writers add the first half of the second part. The next flush
//     retries the lost batch; the proxy holds its commit, so the retry is open
//     and the batch is still pending.
//  4. While the retry is held, the writers add the second half of the second
//     part. The test releases the retry only after it saw such an add. The
//     retry finds its receipt and acknowledges the batch without counting it
//     again, and flushes that lose nothing continue while the writers add.
//  5. At the next checkpoint a flush persists the second part, so the counter
//     shows both parts, and lost is still 1.
//  6. The writers add the rest and a last flush writes the exact total.
//
// Every wait of the test has a timeout, and the cleanup releases the held
// commit and joins the flusher and the writers after a failure.
func TestFlushLostCommitsWithConcurrentAdds(t *testing.T) {
	t.Parallel()
	f := newProxiedFixture(t, t0.Add(time.Minute))
	m := f.meteringViaProxy()
	ctx := f.ctx
	const writers, adds = 8, 200
	const first, second = 50, 100 // the rest of the adds is the third part
	const secondHead = second / 2 // added before the retry commit is held
	// added counts the adds that the writers recorded.
	var added atomic.Int64
	gate2, gate2Tail, gate3 := make(chan struct{}), make(chan struct{}), make(chan struct{})
	// teardown stops and joins the writers when the test ends before a gate
	// opens (a failed assertion between the phases): they select on the gates
	// and on teardown, so none stays blocked on a gate that never opens. It
	// runs before the fixture cleanup that was registered earlier.
	teardown := make(chan struct{})
	var started sync.WaitGroup
	stop, flushed := make(chan struct{}), make(chan struct{})
	var flusherStarted bool
	var stopOnce sync.Once
	var hold *commitHold
	t.Cleanup(func() {
		// Release the held retry commit and end the flusher first: the flusher
		// can wait for that commit, and the fixture cleanup closes the proxy
		// only after this function returned.
		if hold != nil {
			hold.releaseCommit()
		}
		stopOnce.Do(func() { close(stop) })
		if flusherStarted {
			<-flushed
		}
		close(teardown)
		started.Wait()
	})
	for range writers {
		started.Add(1)
		go func() {
			defer started.Done()
			add := func(n int) bool {
				for range n {
					select {
					case <-teardown:
						return false
					default:
					}
					m.Add(org1, classA, t0.Add(time.Minute), 1)
					added.Add(1)
					time.Sleep(50 * time.Microsecond)
				}
				return true
			}
			wait := func(gate <-chan struct{}) bool {
				select {
				case <-gate:
					return true
				case <-teardown:
					return false
				}
			}
			_ = add(first) && wait(gate2) && add(secondHead) && wait(gate2Tail) &&
				add(second-secondHead) && wait(gate3) && add(adds-first-second)
		}()
	}
	// await waits for a channel with a timeout, also when the fixture ends.
	await := func(ch <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for %s", what)
		case <-ctx.Done():
			t.Fatalf("fixture ended while waiting for %s: %v", what, ctx.Err())
		}
	}
	// awaitAdds waits until the writers recorded at least want adds.
	awaitAdds := func(want int64, what string) {
		t.Helper()
		deadline := time.After(10 * time.Second)
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for added.Load() < want {
			select {
			case <-tick.C:
			case <-deadline:
				t.Fatalf("timed out waiting for %s: %d of %d adds", what, added.Load(), want)
			case <-ctx.Done():
				t.Fatalf("fixture ended while waiting for %s: %v", what, ctx.Err())
			}
		}
	}

	awaitAdds(writers*first, "the writers to add the first part")
	f.proxy.loseNext(1)
	if err := m.Flush(ctx); err == nil {
		t.Fatal("flush succeeded although its commit response was lost")
	}
	f.proxy.loseNext(0)
	if got := f.proxy.lost.Load(); got != 1 {
		t.Fatalf("lost commits = %d, want 1 before the writers continue", got)
	}
	if m.Pending() == 0 {
		t.Fatal("the batch with the lost response is not pending")
	}
	if got := f.counter(t, org1, classA, t0); got != writers*first {
		t.Fatalf("counter after the lost response = %d, want %d (the commit succeeded)", got, writers*first)
	}

	// The flusher below is the only flush from here on, and its first flush
	// retries the lost batch. Hold the commit of that retry.
	hold = f.proxy.holdNextCommit()
	close(gate2)
	flusherStarted = true
	var flushErr error
	go func() {
		defer close(flushed)
		for {
			// The retry is not armed: it must succeed, also while writers add.
			if err := m.Flush(ctx); err != nil {
				flushErr = err
				return
			}
			select {
			case <-stop:
				return
			default:
			}
			time.Sleep(time.Millisecond)
		}
	}()
	awaitAdds(writers*(first+secondHead), "the writers to add the head of the second part")
	await(hold.entered, "the commit of the retry")
	// The retry is open and its batch is not acknowledged. The writers still
	// hold their tail of the second part, so any add from here on happens
	// while the retry is in progress.
	if m.Pending() == 0 {
		t.Fatal("the retry commit arrived but no batch is pending")
	}
	if got := f.proxy.lost.Load(); got != 1 {
		t.Fatalf("lost commits = %d, want 1 while the retry is held", got)
	}
	addedAtRetry := added.Load()
	close(gate2Tail)
	// The proof of the overlap: an add reached the recorder while the retry
	// was in progress, before the retry commit was forwarded.
	awaitAdds(addedAtRetry+1, "an add that reached the recorder while the retry was held")
	hold.releaseCommit()
	awaitAdds(writers*(first+second), "the writers to add the second part")
	stopOnce.Do(func() { close(stop) })
	await(flushed, "the flusher to stop")
	if flushErr != nil {
		t.Fatalf("retry of the lost batch failed: %v", flushErr)
	}
	// The writers are at the checkpoint: a flush persists what they added
	// after the loss, and the lost batch is counted once.
	if err := m.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.proxy.lost.Load(); got != 1 {
		t.Fatalf("lost commits = %d, want 1 in the live phase", got)
	}
	if m.Pending() != 0 {
		t.Fatalf("pending = %d after the retry and a live flush", m.Pending())
	}
	if got := f.counter(t, org1, classA, t0); got != writers*(first+second) {
		t.Fatalf("counter = %d, want %d (the lost batch once, then the counts added after the loss)", got, writers*(first+second))
	}

	close(gate3)
	awaitAdds(writers*adds, "the writers to add the third part")
	if err := m.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.counter(t, org1, classA, t0); got != writers*adds {
		t.Fatalf("counter = %d, want %d (lost commit responses: %d)", got, writers*adds, f.proxy.lost.Load())
	}
	if got := f.proxy.lost.Load(); got != 1 {
		t.Fatalf("lost commits = %d, want 1", got)
	}
}

// purgeReceipts deletes every flush receipt, as the janitor does after the
// receipt retention.
func (f *proxiedFixture) purgeReceipts(t *testing.T) {
	t.Helper()
	if _, err := f.db.Pool.Exec(f.ctx, "DELETE FROM usage_flush_receipts"); err != nil {
		t.Fatal(err)
	}
}

// TestFlushRetiresAnExpiredBatchWithoutCountingItTwice: the first attempt
// commits but its response is lost, the janitor purges the receipt, and the
// retry comes after the receipt retention. The retry must not add the batch
// a second time; it retires the batch with an error log, and later batches
// still flush.
func TestFlushRetiresAnExpiredBatchWithoutCountingItTwice(t *testing.T) {
	t.Parallel()
	f := newProxiedFixture(t, t0.Add(time.Minute))
	m := f.meteringViaProxy()
	ctx := f.ctx
	m.Add(org1, classA, t0.Add(time.Minute), 3)
	f.proxy.loseNext(1)
	if err := m.Flush(ctx); err == nil {
		t.Fatal("flush succeeded although its commit response was lost")
	}
	if got := f.counter(t, org1, classA, t0); got != 3 {
		t.Fatalf("counter after the lost response = %d, want 3 (the commit succeeded)", got)
	}
	f.clock.Advance(billing.FlushReceiptRetention + time.Hour)
	f.purgeReceipts(t)
	m.Add(org1, classB, f.clock.Now(), 5)
	if err := m.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.counter(t, org1, classA, t0); got != 3 {
		t.Fatalf("counter after the expired retry = %d, want 3 (no duplicate)", got)
	}
	if m.Pending() != 0 {
		t.Fatalf("pending after the retirement = %d, want 0", m.Pending())
	}
	logs := f.logText()
	if !strings.Contains(logs, "billing_usage_flush_batch_expired") {
		t.Fatalf("the expired batch was not logged: %s", logs)
	}
	if strings.Contains(logs, "billing_usage_flush_batch_already_applied") {
		t.Fatal("the expired batch was applied instead of retired")
	}
	// The batch behind the expired one is written.
	if got := f.counter(t, org1, classB, billing.WindowStart(f.clock.Now())); got != 5 {
		t.Fatalf("counter of the later batch = %d, want 5", got)
	}
	// Only the later batch left a receipt: the expired one was never written.
	if n := f.receipts(t); n != 1 {
		t.Fatalf("receipts = %d, want 1", n)
	}
}

// TestFlushRetriesAYoungBatchWithinRetention: a retry within the receipt
// retention stays idempotent through the receipt of the first attempt.
func TestFlushRetriesAYoungBatchWithinRetention(t *testing.T) {
	t.Parallel()
	f := newProxiedFixture(t, t0.Add(time.Minute))
	m := f.meteringViaProxy()
	ctx := f.ctx
	m.Add(org1, classA, t0.Add(time.Minute), 3)
	f.proxy.loseNext(1)
	if err := m.Flush(ctx); err == nil {
		t.Fatal("flush succeeded although its commit response was lost")
	}
	f.clock.Advance(billing.FlushBatchMaxAge - time.Minute)
	if err := m.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.counter(t, org1, classA, t0); got != 3 {
		t.Fatalf("counter after the retry = %d, want 3", got)
	}
	logs := f.logText()
	if !strings.Contains(logs, "billing_usage_flush_batch_already_applied") {
		t.Fatal("the retry within the retention did not find the receipt")
	}
	if strings.Contains(logs, "billing_usage_flush_batch_expired") {
		t.Fatal("a batch within the retention was retired")
	}
}
