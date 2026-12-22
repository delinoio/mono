// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/authz"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// fakeDevSessions stands in for the later dev session layer: it is mounted
// through the Registry like a real layer and authorizes with
// ActionUseDevSessions, so the tests can check that personal API keys work
// there and nowhere else.
type fakeDevSessions struct {
	sandrunv1connect.UnimplementedDevSessionServiceHandler
	svc *api.Service
}

func (f *fakeDevSessions) ListDevSessionProfiles(ctx context.Context, req *connect.Request[sandrunv1.ListDevSessionProfilesRequest]) (*connect.Response[sandrunv1.ListDevSessionProfilesResponse], error) {
	caller, err := f.svc.Authorize(ctx, f.svc.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionUseDevSessions)
	if err != nil {
		return nil, err
	}
	f.svc.RecordAuthorizedAPIKeyUse(ctx, caller)
	return connect.NewResponse(&sandrunv1.ListDevSessionProfilesResponse{}), nil
}

func withFakeDevSessions() testenv.Option {
	return testenv.WithExtension(func(r *app.Registry) error {
		r.Handle(sandrunv1connect.NewDevSessionServiceHandler(&fakeDevSessions{svc: r.Service}, r.HandlerOptions()...))
		return nil
	})
}

func listProfiles(c *testenv.Clients, orgID string) error {
	_, err := c.DevSession.ListDevSessionProfiles(context.Background(), connect.NewRequest(&sandrunv1.ListDevSessionProfilesRequest{OrganizationId: orgID}))
	return err
}

func wantCode(t *testing.T, what string, err error, want connect.Code) {
	t.Helper()
	if got := testenv.Code(err); got != want {
		t.Fatalf("%s: code %v (%v), want %v", what, got, err, want)
	}
}

// auditActions returns the actions of the organization's audit events, newest
// first. It orders like the audit API: later create_time first, then the larger
// audit_event_id. It reads under the fixture budget; a test that already has a
// scenario deadline uses auditActionsCtx so that the read stays inside it.
func auditActions(t *testing.T, env *testenv.Env, orgID string) []sandrunv1.AuditAction {
	t.Helper()
	ctx, cancel := boundedTestContext(t)
	defer cancel()
	return auditActionsCtx(t, ctx, env, orgID, "read audit actions")
}

// auditActionsCtx is auditActions under the caller's context. ctx stays active
// through pool checkout, the query, row iteration and close, so a stalled step
// fails when ctx ends and the test still reaches its cleanup. stage names the
// read in the failure message and the failure keeps the underlying error.
func auditActionsCtx(t *testing.T, ctx context.Context, env *testenv.Env, orgID, stage string) []sandrunv1.AuditAction {
	t.Helper()
	actions, err := readAuditActions(ctx, env.DB.Pool, orgID, stage)
	if err != nil {
		t.Fatal(err)
	}
	return actions
}

// auditQuerier is the part of the connection pool that readAuditActions uses.
type auditQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// readAuditActions queries the audit actions of one organization, newest
// first. Each error names stage and wraps the underlying error, so callers
// can match a deadline with errors.Is.
func readAuditActions(ctx context.Context, q auditQuerier, orgID, stage string) ([]sandrunv1.AuditAction, error) {
	rows, err := q.Query(ctx, "SELECT action FROM audit_events WHERE organization_id = $1 ORDER BY create_time DESC, audit_event_id DESC", orgID)
	if err != nil {
		return nil, fmt.Errorf("%s: query audit actions: %w", stage, err)
	}
	defer rows.Close()

	actions, err := collectAuditActions(rows)
	if err != nil {
		return nil, fmt.Errorf("%s: read audit action rows: %w", stage, err)
	}
	return actions, nil
}

func collectAuditActions(rows pgx.Rows) ([]sandrunv1.AuditAction, error) {
	var out []sandrunv1.AuditAction
	for rows.Next() {
		var a int16
		if err := rows.Scan(&a); err != nil {
			return nil, err
		}
		out = append(out, sandrunv1.AuditAction(a))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

type auditActionRow struct {
	action sandrunv1.AuditAction
	err    error
}

type auditActionRows struct {
	pgx.Rows
	rows         []auditActionRow
	next         int
	exhausted    bool
	iterationErr error
}

func (r *auditActionRows) Close() {}

func (r *auditActionRows) Next() bool {
	if r.next == len(r.rows) {
		r.exhausted = true
		return false
	}
	r.next++
	return true
}

func (r *auditActionRows) Scan(dest ...any) error {
	row := r.rows[r.next-1]
	if row.err != nil {
		return row.err
	}
	*dest[0].(*int16) = int16(row.action)
	return nil
}

func (r *auditActionRows) Err() error {
	if r.exhausted {
		return r.iterationErr
	}
	return nil
}

func TestCollectAuditActions(t *testing.T) {
	t.Parallel()
	iterationErr := errors.New("audit row iteration failed")
	scanErr := errors.New("audit row scan failed")
	created := auditActionRow{action: sandrunv1.AuditAction_AUDIT_ACTION_ORGANIZATION_CREATED}
	joined := auditActionRow{action: sandrunv1.AuditAction_AUDIT_ACTION_MEMBER_JOINED}

	for _, tc := range []struct {
		name         string
		rows         []auditActionRow
		iterationErr error
		want         []sandrunv1.AuditAction
		wantErr      error
	}{
		{name: "empty"},
		{name: "preserve query order", rows: []auditActionRow{joined, created}, want: []sandrunv1.AuditAction{joined.action, created.action}},
		{name: "iteration fails before any row", iterationErr: iterationErr, wantErr: iterationErr},
		{name: "iteration fails after a row", rows: []auditActionRow{created}, iterationErr: iterationErr, wantErr: iterationErr},
		{name: "scan fails after a row", rows: []auditActionRow{created, {err: scanErr}}, wantErr: scanErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := collectAuditActions(&auditActionRows{rows: tc.rows, iterationErr: tc.iterationErr})
			if err != tc.wantErr || !slices.Equal(got, tc.want) {
				t.Fatalf("collectAuditActions = %v, %v, want %v, %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

// auditQuery is a fake auditQuerier: Query returns rows and err.
type auditQuery struct {
	rows pgx.Rows
	err  error
	ctx  context.Context
}

func (q *auditQuery) Query(ctx context.Context, _ string, _ ...any) (pgx.Rows, error) {
	q.ctx = ctx
	return q.rows, q.err
}

func TestReadAuditActionsNamesStageAndKeepsError(t *testing.T) {
	t.Parallel()
	const stage = "post-acceptance MEMBER_JOINED audit read"
	queryErr := errors.New("audit query failed")
	scanErr := errors.New("audit row scan failed")
	iterationErr := errors.New("audit row iteration failed")
	for _, tc := range []struct {
		name    string
		q       *auditQuery
		wantErr error
		wantMsg string
	}{
		{name: "query fails", q: &auditQuery{err: queryErr}, wantErr: queryErr, wantMsg: stage + ": query audit actions: "},
		{name: "deadline during query", q: &auditQuery{err: context.DeadlineExceeded}, wantErr: context.DeadlineExceeded, wantMsg: stage + ": query audit actions: "},
		{name: "scan fails", q: &auditQuery{rows: &auditActionRows{rows: []auditActionRow{{err: scanErr}}}}, wantErr: scanErr, wantMsg: stage + ": read audit action rows: "},
		{name: "iteration fails", q: &auditQuery{rows: &auditActionRows{iterationErr: iterationErr}}, wantErr: iterationErr, wantMsg: stage + ": read audit action rows: "},
		{name: "deadline during iteration", q: &auditQuery{rows: &auditActionRows{iterationErr: context.DeadlineExceeded}}, wantErr: context.DeadlineExceeded, wantMsg: stage + ": read audit action rows: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			got, err := readAuditActions(ctx, tc.q, "org", stage)
			if !errors.Is(err, tc.wantErr) || got != nil {
				t.Fatalf("readAuditActions = %v, %v, want nil and an error wrapping %v", got, err, tc.wantErr)
			}
			if !strings.HasPrefix(err.Error(), tc.wantMsg) {
				t.Fatalf("error = %q, want prefix %q", err, tc.wantMsg)
			}
			if tc.q.ctx != ctx {
				t.Fatal("readAuditActions did not query under the caller's context")
			}
		})
	}
}

// TestAuditActionsOrdersByCreationTime seeds events whose ID order and
// creation-time order disagree, so a query that sorts by audit_event_id alone
// returns a, c, b instead of c, b, a.
func TestAuditActionsOrdersByCreationTime(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := t.Context()
	org := env.NewOrg("alice")

	// The UUIDs share a millisecond prefix. Event a has the earliest creation
	// time but the largest UUID; b and c share a creation time.
	const (
		a = "01900000-0000-77ff-8000-000000000001"
		b = "01900000-0000-7000-8000-000000000002"
		c = "01900000-0000-7001-8000-000000000003"
	)
	if _, err := env.DB.Pool.Exec(ctx, "DELETE FROM audit_events WHERE organization_id = $1", org.ID); err != nil {
		t.Fatal(err)
	}
	// PostgreSQL timestamps keep microseconds, so seed exact microsecond values.
	early := env.Clock.Now().Add(100 * time.Microsecond).Truncate(time.Microsecond)
	late := env.Clock.Now().Add(900 * time.Microsecond).Truncate(time.Microsecond)
	for _, event := range []struct {
		id         string
		action     sandrunv1.AuditAction
		createTime time.Time
	}{
		{a, sandrunv1.AuditAction_AUDIT_ACTION_ORGANIZATION_CREATED, early},
		{b, sandrunv1.AuditAction_AUDIT_ACTION_MEMBER_JOINED, late},
		{c, sandrunv1.AuditAction_AUDIT_ACTION_ORGANIZATION_SETTINGS_CHANGED, late},
	} {
		if _, err := env.DB.Pool.Exec(ctx, `INSERT INTO audit_events (audit_event_id, organization_id, action, actor_user_id, target_kind, target_id, subject_user_id, rpc_id, create_time)
			VALUES ($1, $2, $3, $4, $5, $2::uuid::text, '', '', $6)`,
			event.id, org.ID, int16(event.action), org.Owner, int16(sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_ORGANIZATION), event.createTime); err != nil {
			t.Fatal(err)
		}
	}

	want := []sandrunv1.AuditAction{
		sandrunv1.AuditAction_AUDIT_ACTION_ORGANIZATION_SETTINGS_CHANGED,
		sandrunv1.AuditAction_AUDIT_ACTION_MEMBER_JOINED,
		sandrunv1.AuditAction_AUDIT_ACTION_ORGANIZATION_CREATED,
	}
	if got := auditActions(t, env, org.ID); !slices.Equal(got, want) {
		t.Fatalf("auditActions = %v, want %v (later create_time first, then larger audit_event_id)", got, want)
	}
}

func countAction(actions []sandrunv1.AuditAction, a sandrunv1.AuditAction) int {
	n := 0
	for _, x := range actions {
		if x == a {
			n++
		}
	}
	return n
}

const lockWaitTimeout = 10 * time.Second

// lockHolderPoolCapacity is the application pool size that a fixture needs when one
// transaction holds a lock while two RPCs wait on it. The holder uses its own session
// (see beginLockHolder), so only the two RPC connections come from the pool. A smaller
// pool (for example pool_max_conns=1 in the test database URL) starves the second
// waiter before the staged waits are reached.
const lockHolderPoolCapacity = 2

type heldTx struct {
	pid    uint32
	commit func()
}

// holdTx runs SQL in a transaction that stays open until the test commits it.
func holdTx(t *testing.T, env *testenv.Env, sql string, args ...any) heldTx {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), lockWaitTimeout)
	defer cancel()
	tx := beginLockHolder(t, ctx, env)
	if _, err := tx.Exec(ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
	return heldTx{
		pid: tx.Conn().PgConn().PID(),
		commit: func() {
			t.Helper()
			ctx, cancel := context.WithTimeout(t.Context(), lockWaitTimeout)
			defer cancel()
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		},
	}
}

// beginLockHolder begins a transaction on a dedicated session connection, outside the
// application pool, so the holder never takes a pool slot from the waiting RPCs. Cleanups
// run last-in first-out: the rollback runs first, then the connection closes, each under
// its own short timeout, so a failed setup or race assertion cannot leave the lock held.
func beginLockHolder(t *testing.T, ctx context.Context, env *testenv.Env) pgx.Tx {
	t.Helper()
	conn, err := env.DB.ConnectSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), lockWaitTimeout)
		defer cancel()
		_ = conn.Close(ctx)
	})
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), lockWaitTimeout)
		defer cancel()
		_ = tx.Rollback(ctx)
	})
	return tx
}

type lockWait struct {
	blockerPID       uint32
	waiterPID        uint32 // Zero if the RPC owns the connection.
	queryPrefix      string
	excludeWaiterPID uint32
}

func waitForLockWaiter(t *testing.T, ctx context.Context, env *testenv.Env, wait lockWait) uint32 {
	t.Helper()
	pid, err := observeLockWaiter(ctx, env.DB.ConnectSession, wait)
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func observeLockWaiter(ctx context.Context, connectSession func(context.Context) (*pgx.Conn, error), wait lockWait) (uint32, error) {
	ctx, cancel := context.WithTimeout(ctx, lockWaitTimeout)
	defer cancel()

	observer, err := connectLockObserver(ctx, connectSession, wait)
	if err != nil {
		return 0, err
	}
	defer closeLockObserver(observer)
	pid, _, err := pollLockWaiter(ctx, observer, wait)
	return pid, err
}

// connectLockObserver opens the observer connection. The holder and waiting RPCs can occupy
// every connection in the application pool, so the observer uses its own session.
func connectLockObserver(ctx context.Context, connectSession func(context.Context) (*pgx.Conn, error), wait lockWait) (*pgx.Conn, error) {
	observer, err := connectSession(ctx)
	if err != nil {
		return nil, wait.failure(fmt.Errorf("connect observer: %w", err))
	}
	return observer, nil
}

func closeLockObserver(observer *pgx.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = observer.Close(ctx)
}

// lockQueryFunc runs one observation query and returns pgx.ErrNoRows when no waiter matches.
// pollLockWaiter and checkUnobservedLock take it as a seam, so tests can script query outcomes
// and deadlines without PostgreSQL.
type lockQueryFunc func(ctx context.Context) (uint32, error)

// pollLockWaiter queries until it finds a matching waiter or ctx ends. It also returns how
// many queries completed with no matching row, so a caller that expects no match can tell a
// real negative observation from a deadline that expired before any query finished.
func pollLockWaiter(ctx context.Context, observer *pgx.Conn, wait lockWait) (uint32, int, error) {
	return pollLockQuery(ctx, func(ctx context.Context) (uint32, error) {
		return queryLockWaiter(ctx, observer, wait)
	}, wait)
}

// pollLockQuery implements pollLockWaiter on a query function. It handles the outcome of each
// query before it consults ctx, because a query that completed (with a waiter PID or with an
// independent error) before the deadline must not be replaced by the deadline error when the
// goroutine resumes after the deadline.
func pollLockQuery(ctx context.Context, query lockQueryFunc, wait lockWait) (uint32, int, error) {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	noMatchQueries := 0
	for {
		pid, err := query(ctx)
		switch {
		case err == nil:
			return pid, noMatchQueries, nil
		case !errors.Is(err, pgx.ErrNoRows):
			// This includes a query that the context interrupted: its error wraps the
			// context error and does not count as a completed no-match query.
			return 0, noMatchQueries, wait.failure(err)
		}
		noMatchQueries++
		select {
		case <-ctx.Done():
			return 0, noMatchQueries, wait.failure(ctx.Err())
		case <-ticker.C:
		}
	}
}

// queryLockWaiter runs one observation query. It returns pgx.ErrNoRows when no waiter matches.
func queryLockWaiter(ctx context.Context, observer *pgx.Conn, wait lockWait) (uint32, error) {
	var pid uint32
	// Each query runs outside a transaction so it sees a fresh activity snapshot.
	//
	// pg_stat_activity.query holds the statement text that the client sent. With the default
	// extended protocol that is the statement with its $n placeholders, which starts_with
	// matches. Under default_query_exec_mode=simple_protocol pgx sends each argument as a
	// literal instead, so the second alternative matches the rendered form of a prefix that
	// contains placeholders.
	err := observer.QueryRow(ctx, `
		SELECT pid FROM pg_stat_activity
		WHERE datname = current_database() AND wait_event_type = 'Lock'
		  AND $1 = ANY(pg_blocking_pids(pid))
		  AND ($2::int = 0 OR pid = $2)
		  AND (starts_with(query, $3) OR ($5::text <> '' AND query ~ $5::text))
		  AND pid <> $4
		LIMIT 1`, wait.blockerPID, wait.waiterPID, wait.queryPrefix, wait.excludeWaiterPID,
		wait.simpleProtocolPattern()).Scan(&pid)
	return pid, err
}

var (
	// placeholderPattern matches the $n parameter markers in a statement prefix.
	placeholderPattern = regexp.MustCompile(`\$[0-9]+`)

	// simpleProtocolLiteral matches one argument as pgx v5 renders it into the statement text
	// under simple protocol: a quoted string or bytea literal (with doubled quotes), a number,
	// a boolean or null. Timestamps render as quoted strings.
	simpleProtocolLiteral = `(?:'(?:[^']|'')*'|-?[0-9][0-9.eE+-]*|null|true|false)`
)

// simpleProtocolPattern returns a POSIX regular expression that matches the statement text
// that pgx sends under simple protocol for queryPrefix. It anchors at the start of the text,
// keeps the fixed text between and after the parameters exact, and lets each $n match a
// rendered literal with the whitespace that pgx adds around it. It returns an empty string
// when queryPrefix has no placeholder, so a literal prefix keeps its plain prefix semantics.
func (wait lockWait) simpleProtocolPattern() string {
	locations := placeholderPattern.FindAllStringIndex(wait.queryPrefix, -1)
	if len(locations) == 0 {
		return ""
	}
	var pattern strings.Builder
	pattern.WriteByte('^')
	last := 0
	for _, loc := range locations {
		pattern.WriteString(regexp.QuoteMeta(wait.queryPrefix[last:loc[0]]))
		pattern.WriteString(`\s*` + simpleProtocolLiteral + `\s*`)
		last = loc[1]
	}
	pattern.WriteString(regexp.QuoteMeta(wait.queryPrefix[last:]))
	return pattern.String()
}

func (wait lockWait) failure(err error) error {
	return fmt.Errorf("observe PostgreSQL lock held by PID %d (waiter PID %d, SQL prefix %q): %w",
		wait.blockerPID, wait.waiterPID, wait.queryPrefix, err)
}
