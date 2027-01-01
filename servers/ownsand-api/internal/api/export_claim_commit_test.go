// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgxpool"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/objectstore"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// transactionCommitFault intercepts COMMIT for the first transaction with a
// matching statement. By default, the proxy holds the reply until release.
// An early drop closes the API connection first and holds COMMIT until release,
// so the original transaction keeps its locks after the API sees the error.
// With deliverReply the proxy forwards the reply of the intercepted COMMIT, so
// the API sees the outcome that PostgreSQL reported. With commitError as well,
// the forwarded reply of the rolled back COMMIT is a server statement error
// (SQLSTATE 40001, which a COMMIT can report) in place of the ROLLBACK tag.
// In autocommit mode the proxy intercepts the reply of the first matching
// statement that runs outside an explicit transaction: the server applies the
// statement, and the API gets a closed connection instead of the reply.
type transactionCommitFault struct {
	ctx          context.Context
	early        bool
	rollback     bool
	autocommit   bool
	deliverReply bool
	commitError  bool
	matches      func(string) bool
	// statement, when set, fails the first matching statement itself instead
	// of the COMMIT of its transaction.
	statement statementFault
	// dropBind can also fail a statement after the intercepted COMMIT.
	dropBind    func(string) bool
	triggered   atomic.Bool
	intercepted chan struct{}
	outcome     chan string
	gate        chan struct{}
	release     func()

	// recovery injects a fault into the read-only recovery transaction of an
	// organization mutation (see armRecovery). It stays off until armed, so
	// the fixture setup and the intercepted transaction never meet it.
	recovery      recoveryFault
	recoveryLimit int32 // eligible statements that fail; negative means every one
	recoveryArmed atomic.Bool
	// recoveryHits counts the statements of the armed fault kind, whether they
	// failed or not. recoveryAuditReads counts the Bind messages of the audit
	// lookup, which shows that a completed lookup was not repeated.
	recoveryHits       atomic.Int32
	recoveryAuditReads atomic.Int32
}

// statementFault names the fault that the proxy injects into a matching
// statement before COMMIT. The statement never reaches PostgreSQL.
type statementFault int

const (
	statementFaultNone statementFault = iota
	// statementFaultDrop closes the connection when the statement is bound.
	statementFaultDrop
	// statementFaultHold never answers the statement, so only the end of the
	// request context ends it.
	statementFaultHold
)

// recoveryFault names the fault that the proxy injects into the recovery
// transaction of organizationMutationCommitted.
type recoveryFault int

const (
	recoveryFaultNone recoveryFault = iota
	// recoveryFaultLockDrop closes the connection when the recovery binds the
	// key-share lock of the organization row.
	recoveryFaultLockDrop
	// recoveryFaultAuditDrop closes the connection when the recovery binds the
	// audit lookup.
	recoveryFaultAuditDrop
	// recoveryFaultScanError lets PostgreSQL return the audit row and then
	// replaces the end of the statement with a server error, so Scan assigns
	// its destination and still returns an error.
	recoveryFaultScanError
	// recoveryFaultFinalizeError rolls the read-only transaction back and
	// returns a server error for its COMMIT, after the audit row was read.
	recoveryFaultFinalizeError
)

const (
	recoveryLockQuery  = "SELECT 1 FROM organizations WHERE organization_id = $1 FOR KEY SHARE"
	recoveryAuditQuery = "SELECT EXISTS (SELECT 1 FROM audit_events WHERE organization_id = $1 AND audit_event_id = $2)"
	// secretCreateAuditQuery is the audit lookup of resolveSecretCreateCommit,
	// which every creation with a one-time secret uses. It shares the
	// statement-level faults with the organization lookup.
	secretCreateAuditQuery = "SELECT EXISTS (SELECT 1 FROM audit_events WHERE organization_id = $1 AND audit_event_id = $2 AND action = $3"
)

// armRecovery turns on the recovery fault: limit statements of its kind fail
// (a negative limit fails every one). Call it after the proxy intercepted the
// original COMMIT and before release.
func (f *transactionCommitFault) armRecovery(fault recoveryFault, limit int32) {
	f.recovery, f.recoveryLimit = fault, limit
	f.recoveryArmed.Store(true)
}

// recoveryFires counts an eligible statement and reports whether it fails.
func (f *transactionCommitFault) recoveryFires(kind recoveryFault) bool {
	if !f.recoveryArmed.Load() || f.recovery != kind {
		return false
	}
	n := f.recoveryHits.Add(1)
	return f.recoveryLimit < 0 || n <= f.recoveryLimit
}

func injectedServerError() []byte {
	pkt, _ := (&pgproto3.ErrorResponse{
		Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "40001", Message: "could not serialize access (injected by the fixture)",
	}).Encode(nil)
	return pkt
}

// commitFaultMinPoolConns is the smallest application pool of a commit fault
// fixture. The intercepted transaction keeps its checkout until the fixture
// releases the reply, and the fixture schedules RPCs that overlap with it,
// such as a replay of the same request, a GetSnapshot observation and the
// recovery of the claim. A caller with a smaller pool_max_conns would starve
// those RPCs behind the held checkout and the fixture would wait for the
// overlap that only the held checkout can end. A larger caller limit is kept.
const commitFaultMinPoolConns = 4

func newTransactionCommitFault(t *testing.T, early, rollback bool, matches func(string) bool) *transactionCommitFault {
	t.Helper()
	gate := make(chan struct{})
	return &transactionCommitFault{
		ctx: t.Context(), early: early, rollback: rollback, matches: matches, outcome: make(chan string, 1),
		intercepted: make(chan struct{}),
		gate:        gate, release: sync.OnceFunc(func() { close(gate) }),
	}
}

func newCommitReplyFault(t *testing.T, matches func(string) bool, early, rollback bool) *transactionCommitFault {
	return newTransactionCommitFault(t, early, rollback, matches)
}

func (f *transactionCommitFault) install(t *testing.T, opts *app.Options) {
	t.Helper()
	cfg := opts.DB.Pool.Config()
	upstream := cfg.ConnConfig.Config.Copy()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var connections sync.WaitGroup
	connections.Go(func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			connections.Go(func() { f.serve(client, upstream) })
		}
	})
	t.Cleanup(func() {
		// A fixture that fails during setup must not leave the proxy holding
		// the reply while the cleanup waits for its connections.
		f.release()
		_ = listener.Close()
		connections.Wait()
	})

	if cfg.MaxConns < commitFaultMinPoolConns {
		cfg.MaxConns = commitFaultMinPoolConns
	}
	cfg.ConnConfig.TLSConfig = nil
	cfg.ConnConfig.Fallbacks = nil
	// The proxy identifies the claim at Bind. The default extended mode also
	// lets PostgreSQL infer JSON parameter types during fixture setup.
	if cfg.ConnConfig.DefaultQueryExecMode == pgx.QueryExecModeSimpleProtocol {
		cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeCacheStatement
	}
	cfg.ConnConfig.DialFunc = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", listener.Addr().String())
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	opts.DB = &db.DB{Pool: pool}
}

func (f *transactionCommitFault) waitGate() bool {
	select {
	case <-f.gate:
		return true
	case <-f.ctx.Done():
		return false
	}
}

func (f *transactionCommitFault) serve(client net.Conn, upstream *pgconn.Config) {
	closeClient := closeCommitFaultConnOnCancel(f.ctx, client)
	defer closeClient()
	startup, err := postgresPacket(client, true)
	// Suppress CancelRequest. Losing the application connection must not
	// cancel the independent server connection that still owns the claim.
	if err != nil || binary.BigEndian.Uint32(startup[4:8])>>16 != pgproto3.ProtocolVersion30>>16 {
		return
	}
	server, closeServer, err := dialCommitFaultUpstream(f.ctx, upstream)
	if err != nil {
		return
	}
	deliverReply := f.deliverReply
	var intercepting, scanFault, finalizeFault atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer closeClient()
		var outcome string
		for {
			pkt, err := postgresPacket(server, false)
			if err != nil {
				return
			}
			intercepted := intercepting.Load()
			if intercepted {
				switch pkt[0] {
				case 'C': // CommandComplete
					outcome = string(bytes.TrimRight(pkt[5:], "\x00"))
				case 'Z': // ReadyForQuery
					f.outcome <- outcome
					if !deliverReply {
						if !f.early {
							f.waitGate()
						}
						return
					}
					intercepting.Store(false)
				}
			}
			if intercepted && deliverReply && f.commitError && pkt[0] == 'C' {
				pkt, _ = (&pgproto3.ErrorResponse{
					Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "40001", Message: "could not serialize access (injected by the fixture)",
				}).Encode(nil)
			}
			if !intercepted {
				switch {
				case scanFault.Load() && pkt[0] == 'C':
					// The audit row went to the client; the statement then fails.
					scanFault.Store(false)
					pkt = injectedServerError()
				case finalizeFault.Load():
					switch pkt[0] {
					case 'C':
						pkt = injectedServerError()
					case 'Z':
						finalizeFault.Store(false)
					}
				}
			}
			if !intercepted || deliverReply {
				if _, err := client.Write(pkt); err != nil {
					return
				}
			}
		}
	}()
	defer func() {
		closeServer()
		closeClient()
		<-done
	}()
	if _, err := server.Write(startup); err != nil {
		return
	}
	claim := false
	auditRead := false // this connection bound the recovery's audit lookup
	statements := make(map[string]string)
	for {
		pkt, err := postgresPacket(client, false)
		if err != nil {
			return
		}
		switch pkt[0] {
		case 'P': // Parse
			name, rest, _ := strings.Cut(string(pkt[5:]), "\x00")
			query, _, _ := strings.Cut(rest, "\x00")
			statements[name] = query
		case 'B': // Bind
			// pgx can execute a cached statement without another Parse.
			_, rest, _ := strings.Cut(string(pkt[5:]), "\x00")
			name, _, _ := strings.Cut(rest, "\x00")
			if f.dropBind != nil && f.dropBind(statements[name]) {
				return
			}
			switch query := statements[name]; {
			case strings.HasPrefix(query, recoveryLockQuery):
				if f.recoveryFires(recoveryFaultLockDrop) {
					return
				}
			case strings.HasPrefix(query, recoveryAuditQuery), strings.HasPrefix(query, secretCreateAuditQuery):
				f.recoveryAuditReads.Add(1)
				auditRead = true
				if f.recoveryFires(recoveryFaultAuditDrop) {
					return
				}
				if f.recoveryFires(recoveryFaultScanError) {
					scanFault.Store(true)
				}
			}
			if f.statement != statementFaultNone && f.matches(statements[name]) && f.triggered.CompareAndSwap(false, true) {
				close(f.intercepted)
				if f.statement == statementFaultHold {
					// Discard the rest until the API gives the connection up,
					// which it announces with Terminate.
					for {
						next, err := postgresPacket(client, false)
						if err != nil || next[0] == 'X' {
							break
						}
					}
				}
				return
			}
			if f.matches(statements[name]) {
				claim = true
				if f.autocommit && f.triggered.CompareAndSwap(false, true) {
					intercepting.Store(true)
					close(f.intercepted)
				}
			}
		case 'Q': // Query
			query := string(bytes.TrimRight(pkt[5:], "\x00"))
			if claim && query == "commit" && f.triggered.CompareAndSwap(false, true) {
				intercepting.Store(true)
				close(f.intercepted)
				if f.early {
					closeClient()
					if !f.waitGate() {
						return
					}
				}
				if f.rollback {
					pkt, _ = (&pgproto3.Query{String: "rollback"}).Encode(nil)
				}
				if _, err := server.Write(pkt); err != nil {
					return
				}
				if !deliverReply {
					<-done
					return
				}
				claim = false
				continue
			}
			if query == "commit" && auditRead && f.recoveryFires(recoveryFaultFinalizeError) {
				// The recovery's lookup finished; its COMMIT reports an error.
				pkt, _ = (&pgproto3.Query{String: "rollback"}).Encode(nil)
				finalizeFault.Store(true)
			}
			if query == "commit" || query == "rollback" {
				claim = false
				auditRead = false
			}
		}
		if _, err := server.Write(pkt); err != nil {
			return
		}
	}
}

// Close the socket on fixture cancellation even when its handler is waiting
// for I/O or for the other goroutine to return.
func closeCommitFaultConnOnCancel(ctx context.Context, conn net.Conn) func() {
	closeConn := sync.OnceFunc(func() { _ = conn.Close() })
	stop := context.AfterFunc(ctx, closeConn)
	return func() {
		stop()
		closeConn()
	}
}

// dialCommitFaultUpstream establishes the transport before the proxy forwards
// startup. The application-facing connection stays plaintext for inspection.
func dialCommitFaultUpstream(ctx context.Context, upstream *pgconn.Config) (net.Conn, func(), error) {
	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	network, address := pgconn.NetworkAddress(upstream.Host, upstream.Port)
	conn, err := (&net.Dialer{}).DialContext(dialCtx, network, address)
	if err != nil {
		return nil, nil, err
	}
	closeServer := closeCommitFaultConnOnCancel(ctx, conn)
	if network == "unix" || commitFaultTLSConfig(upstream) == nil {
		return conn, closeServer, nil
	}

	server, err := negotiateCommitFaultTLS(dialCtx, conn, upstream)
	if err != nil {
		closeServer()
		return nil, nil, err
	}
	return server, closeServer, nil
}

// commitFaultTLSConfig returns the TLS settings for the upstream endpoint.
// pgx keeps the TLS settings of sslmode=allow in a fallback for the same host
// and port, behind a plaintext primary candidate, so the proxy has to look
// there as well. Candidates for another endpoint do not apply.
func commitFaultTLSConfig(upstream *pgconn.Config) *tls.Config {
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

// commitFaultAllowsPlaintext reports whether the configuration lets the
// application connect to the upstream endpoint without TLS.
func commitFaultAllowsPlaintext(upstream *pgconn.Config) bool {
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

func negotiateCommitFaultTLS(ctx context.Context, conn net.Conn, upstream *pgconn.Config) (net.Conn, error) {
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, err
	}

	server := conn
	useTLS, err := requestCommitFaultTLS(conn, upstream)
	if err != nil {
		return nil, err
	}
	if useTLS {
		tlsConn := tls.Client(conn, commitFaultTLSConfig(upstream))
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

func requestCommitFaultTLS(conn net.Conn, upstream *pgconn.Config) (bool, error) {
	if upstream.SSLNegotiation == "direct" {
		return true, nil
	}
	request, _ := (&pgproto3.SSLRequest{}).Encode(nil)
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
		if commitFaultAllowsPlaintext(upstream) {
			// PostgreSQL accepts a plaintext startup on this connection after N.
			return false, nil
		}
		return false, fmt.Errorf("PostgreSQL refused TLS without a plaintext fallback for this endpoint")
	default:
		return false, fmt.Errorf("unexpected PostgreSQL SSLRequest reply: %q", reply[0])
	}
}

func postgresPacket(r io.Reader, startup bool) ([]byte, error) {
	headerSize, sizeOffset := 5, 1
	if startup {
		headerSize, sizeOffset = 8, 0
	}
	header := make([]byte, headerSize)
	if _, err := io.ReadFull(r, header); err != nil {
		return nil, err
	}
	size := int(binary.BigEndian.Uint32(header[sizeOffset:])) + sizeOffset
	if size < headerSize || size > 16<<20 {
		return nil, fmt.Errorf("invalid PostgreSQL packet size: %d", size)
	}
	pkt := make([]byte, size)
	copy(pkt, header)
	_, err := io.ReadFull(r, pkt[headerSize:])
	return pkt, err
}

func (f *transactionCommitFault) wantOutcome(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-f.outcome:
		if got != want {
			t.Fatalf("PostgreSQL commit outcome = %q, want %q", got, want)
		}
		t.Logf("PostgreSQL reported %s for the intercepted transaction", got)
	case <-time.After(10 * time.Second):
		t.Fatal("the proxy did not observe the intercepted transaction outcome")
	}
}

// exportClaimDrainHeartbeatSequence is the heartbeat sequence that
// TestExportClaimCommitRecovery uses to wait for the commands that are already
// queued for the agent channel.
const exportClaimDrainHeartbeatSequence uint64 = 1_252_002

func TestExportClaimCommitRecovery(t *testing.T) {
	t.Parallel()
	const (
		notExported = ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_NOT_EXPORTED
		exporting   = ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING
		failed      = ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED
	)
	for _, name := range []string{"committed", "rolled back", "acknowledged rollback", "commit error", "still committing", "deleted", "settled by replacement", "newer attempt", "budget expires", "budget expires after replacement"} {
		t.Run(name, func(t *testing.T) {
			expires := strings.HasPrefix(name, "budget expires")
			early := name == "still committing" || expires
			// An acknowledged rollback and a commit error deliver the reply of
			// the rolled back COMMIT, so PostgreSQL confirmed the failure and
			// the claim needs no recovery. The other rollback case drops the
			// reply and leaves the outcome unknown to the API.
			confirmed := name == "acknowledged rollback" || name == "commit error"
			fault := newTransactionCommitFault(t, early, name == "rolled back" || confirmed, func(query string) bool {
				return strings.HasPrefix(query, "UPDATE snapshots SET export_state =") && strings.Contains(query, "export_part_size_bytes =")
			})
			fault.deliverReply = confirmed
			fault.commitError = name == "commit error"
			budget := 8 * time.Second
			if expires {
				budget = 2 * time.Second
			}
			gate := &gateStore{}
			env := testenv.New(t, exportFailTiming(budget, 20*time.Millisecond),
				func(o *app.Options) {
					fault.install(t, o)
					if name == "committed" {
						// Keep the signer's expiry ahead of the cleanup clock.
						gate.Memory = objectstore.NewMemory(func() time.Time { return o.Now().Add(time.Minute) })
						o.Objects = gate
					}
				})
			org := env.NewOrg("alice")
			ctx := t.Context()
			c := org.OwnerClient
			dev, agent := setupAgent(t, env, org, nil)
			created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
			if err != nil {
				t.Fatal(err)
			}
			sandbox := created.Msg.GetSandbox().GetSandboxId()
			waitState(t, c, org.ID, sandbox, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
			snap := plainSnapshot(t, org, sandbox)
			original := env.App.Service.Hub.Live(dev.ID)
			if original == nil {
				t.Fatal("the original agent channel is missing")
			}
			holdExports(agent)
			result := make(chan error, 1)
			go func() {
				_, err := c.Snapshot.ExportSnapshot(ctx, connect.NewRequest(&ownsandv1.ExportSnapshotRequest{OrganizationId: org.ID, SnapshotId: snap}))
				result <- err
			}()
			select {
			case <-fault.intercepted:
			case <-time.After(10 * time.Second):
				t.Fatal("the export claim did not arm the commit fault proxy")
			}
			var originalCommand, newerCommand string
			switch {
			case early:
				waitForLockWaiterCount(t, env, 1)
				t.Log("PostgreSQL held the claim transaction open and blocked recovery on its lock")
			case fault.rollback:
				fault.wantOutcome(t, "ROLLBACK")
			default:
				fault.wantOutcome(t, "COMMIT")
				var owner string
				originalCommand, owner = exportColumns(t, env, snap)
				if originalCommand == "" || owner != original.ID || snapshotExportState(t, c, org.ID, snap) != exporting {
					t.Fatalf("lost commit did not leave an EXPORTING claim for the original channel, command=%q owner=%q", originalCommand, owner)
				}
			}
			if ids := exportCommandIDs(agent); len(ids) != 0 {
				t.Fatalf("export commands before releasing the fault = %v", ids)
			}

			stay := original
			retryAgent := agent
			switch name {
			case "committed":
				// An owner can request URLs as soon as the claim commits,
				// while the API still waits for the COMMIT reply.
				gate.arm()
				defer gate.open()
				requestUploadURLs(agent, snap, "before-claim-recovery")
				gate.waitEntered(t)
				fault.release()
				waitForLockWaiterCount(t, env, 1)
				gate.open()
				grant := waitGrant(agent, "before-claim-recovery")
				if grant.GetError() != nil || len(grant.GetPartUrls()) != 2 {
					t.Fatalf("upload URL grant before recovery: code=%v, parts=%d", grant.GetError().GetCode(), len(grant.GetPartUrls()))
				}
			case "deleted":
				if _, err := c.Snapshot.DeleteSnapshot(ctx, connect.NewRequest(&ownsandv1.DeleteSnapshotRequest{OrganizationId: org.ID, SnapshotId: snap})); err != nil {
					t.Fatal(err)
				}
			case "settled by replacement", "newer attempt":
				reconnect(agent)
				waitExportState(t, c, org.ID, snap, failed)
				stay = env.App.Service.Hub.Live(dev.ID)
				if stay == nil || stay == original {
					t.Fatal("the replacement agent channel is missing")
				}
				if name == "newer attempt" {
					exportSnapshotRPC(t, c, org.ID, snap)
					newerCommand = waitExportCommands(t, agent, 1)[0]
				}
			case "budget expires after replacement":
				retryAgent = env.NewFakeAgent(dev)
				holdExports(retryAgent)
				retryAgent.SetSandbox(sandbox, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED)
				retryAgent.AddSnapshot(&ownsandv1.SnapshotStateEntry{SnapshotId: snap, State: ownsandv1.SnapshotState_SNAPSHOT_STATE_READY})
				// The replacement registers before its state report waits
				// on the snapshot lock. Keep the claim pending until the
				// recovery budget ends on that new channel.
				retryAgent.OpenChannel()
				testenv.Eventually(t, "replacement channel registered", func() bool {
					stay = env.App.Service.Hub.Get(dev.ID)
					return stay != nil && stay != original
				})
			}
			if !expires {
				fault.release()
			}
			select {
			case err := <-result:
				if connect.CodeOf(err) != connect.CodeInternal {
					t.Fatalf("ExportSnapshot commit error = %v, want internal", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("ExportSnapshot did not return its transaction error")
			}

			logs := env.Logs.String()
			if confirmed {
				// A confirmed rejection ran no recovery: no failed-claim
				// outcome, no retry of the release and no channel closure.
				for _, unwanted := range []string{`"reason":"claim_commit_failed"`, `"commit_error"`, `"msg":"export_failed"`, `"msg":"export_fail_transition_retry"`, `"msg":"export_fail_transition_failed"`} {
					if strings.Contains(logs, unwanted) {
						t.Fatalf("a confirmed commit rejection ran the claim recovery: the log contains %s", unwanted)
					}
				}
				if name == "acknowledged rollback" && !strings.Contains(logs, pgx.ErrTxCommitRollback.Error()) {
					t.Fatal("pgx did not report the confirmed rollback")
				}
				if name == "commit error" && !strings.Contains(logs, "could not serialize access") {
					t.Fatal("the injected commit error did not reach the API")
				}
			} else if !strings.Contains(logs, `"reason":"claim_commit_failed"`) || !strings.Contains(logs, `"commit_error"`) {
				t.Fatal("no outcome was logged for the failed claim commit")
			}
			if expires {
				waitConnClosed(t, original)
				wantClosed := stay == original
				if !strings.Contains(logs, fmt.Sprintf(`"channel_closed":%t`, wantClosed)) {
					t.Fatalf("the recovery fallback did not report channel_closed=%t", wantClosed)
				}
				fault.release()
				fault.wantOutcome(t, "COMMIT")
				originalCommand, _ = exportColumns(t, env, snap)
				if wantClosed {
					if got := snapshotExportState(t, c, org.ID, snap); got != exporting {
						t.Fatalf("state after budget expiry = %s, want EXPORTING", got)
					}
					reconnect(agent)
				} else {
					connStaysOpen(t, stay)
				}
				waitExportState(t, c, org.ID, snap, failed)
			} else {
				connStaysOpen(t, stay)
			}
			if name == "still committing" {
				fault.wantOutcome(t, "COMMIT")
				originalCommand, _ = exportColumns(t, env, snap)
			}
			prefix := "organizations/" + org.ID + "/snapshots/" + snap + "/"
			wantJob := prefix + "attempts/" + originalCommand + "/"
			switch {
			case name == "deleted":
				wantJob = prefix
			case fault.rollback:
				wantJob = ""
			}
			var jobCount int
			if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM r2_cleanup_jobs").Scan(&jobCount); err != nil {
				t.Fatal(err)
			}
			jobs := cleanupJobs(t, env)
			if wantJob == "" {
				if jobCount != 0 {
					t.Fatalf("a rolled back claim left cleanup jobs: %v", jobs)
				}
			} else if jobCount != 1 || jobs[wantJob].IsZero() {
				t.Fatalf("cleanup jobs = %v (%d rows), want one job for %s", jobs, jobCount, wantJob)
			}
			if name == "committed" {
				requestUploadURLs(agent, snap, "after-claim-recovery")
				grant := waitGrant(agent, "after-claim-recovery")
				if code := grant.GetError().GetCode(); code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION || len(grant.GetPartUrls()) != 0 {
					t.Fatalf("upload URL grant after recovery: code=%v, parts=%d", code, len(grant.GetPartUrls()))
				}
				assertSweepCoversURLs(t, env, gate, wantJob)
				assertCleanupKeepsJobUntil(t, env, gate, wantJob)
			}
			wantState := failed
			switch name {
			case "deleted":
				_, err := c.Snapshot.GetSnapshot(ctx, connect.NewRequest(&ownsandv1.GetSnapshotRequest{OrganizationId: org.ID, SnapshotId: snap}))
				if connect.CodeOf(err) != connect.CodeNotFound {
					t.Fatalf("GetSnapshot after deletion = %v, want not_found", err)
				}
				// A command that the commit error path sent for the deleted
				// attempt would still be queued for the writer, so drain it.
				syncAgentChannel(agent, exportClaimDrainHeartbeatSequence)
				if ids := exportCommandIDs(agent); len(ids) != 0 {
					t.Fatalf("export commands for the deleted snapshot = %v, want none", ids)
				}
				return
			case "rolled back", "acknowledged rollback", "commit error":
				wantState = notExported
			case "newer attempt":
				wantState = exporting
			}
			if got := snapshotExportState(t, c, org.ID, snap); got != wantState {
				t.Fatalf("export state = %s, want %s", got, wantState)
			}
			if command, _ := exportColumns(t, env, snap); name == "newer attempt" {
				if command != newerCommand || command == originalCommand {
					t.Fatalf("the newer attempt was changed, command = %q, want %q", command, newerCommand)
				}
				// Only the command of the newer attempt may reach the agent; a
				// resend of the original command after the commit error would
				// still be queued for the writer, so drain it first.
				syncAgentChannel(agent, exportClaimDrainHeartbeatSequence)
				if ids := exportCommandIDs(agent); len(ids) != 1 || ids[0] != newerCommand {
					t.Fatalf("export commands after the newer attempt = %v, want only %q", ids, newerCommand)
				}
				return
			} else if command != originalCommand {
				t.Fatalf("stored command = %q, want %q", command, originalCommand)
			}
			if ids := exportCommandIDs(agent); len(ids) != 0 {
				t.Fatalf("export commands before explicit retry = %v", ids)
			}
			if ids := exportCommandIDs(retryAgent); len(ids) != 0 {
				t.Fatalf("retry channel already received export commands: %v", ids)
			}
			if got := exportSnapshotRPC(t, c, org.ID, snap); got != exporting {
				t.Fatalf("retry state = %s, want EXPORTING", got)
			}
			if retry := waitExportCommands(t, retryAgent, 1)[0]; retry == originalCommand {
				t.Fatalf("retry reused the unsent command ID %q", retry)
			}
		})
	}
}
