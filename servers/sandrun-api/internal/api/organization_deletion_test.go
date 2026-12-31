// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgxpool"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestOrganizationDeletionRechecksOwnerBeforeCleanup(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	env := testenv.New(t, testenv.WithExtension(func(r *app.Registry) error {
		r.OnOrganizationDeletion(api.OrganizationDeletionHook{
			Name: "cleanup",
			Prepare: func(_ context.Context, _ api.OrganizationDeletion) (api.OrganizationDeletionSteps, error) {
				calls.Add(1)
				return api.OrganizationDeletionSteps{}, nil
			},
		})
		return nil
	}))
	replica := env.NewReplica(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	org := env.NewOrg("alice")
	tx := beginLockHolder(t, ctx, replica)
	if err := api.LockOrganization(ctx, tx, org.ID); err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	go func() {
		_, err := env.User(org.Owner).Organization.DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: org.ID}))
		deleted <- err
	}()
	waitForLockWaiter(t, ctx, env, lockWait{blockerPID: tx.Conn().PgConn().PID(), queryPrefix: "SELECT 1 FROM organizations WHERE organization_id = $1 FOR UPDATE"})
	// Commit the ownership change while the old owner's deletion waits
	// between its pre-check and its authoritative check.
	if _, err := tx.Exec(ctx, "UPDATE memberships SET role = $3 WHERE organization_id = $1 AND user_id = $2",
		org.ID, org.Owner, int16(sandrunv1.Role_ROLE_ADMIN)); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "UPDATE memberships SET role = $3 WHERE organization_id = $1 AND user_id = $2",
		org.ID, org.Admin, int16(sandrunv1.Role_ROLE_OWNER)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "former owner deletes", <-deleted, connect.CodePermissionDenied)
	if n := calls.Load(); n != 0 {
		t.Fatalf("cleanup calls after the owner check failed = %d, want 0", n)
	}
	resp, err := replica.User(org.Admin).Organization.GetOrganization(ctx, connect.NewRequest(&sandrunv1.GetOrganizationRequest{OrganizationId: org.ID}))
	if err != nil || resp.Msg.GetOrganization().GetCallerRole() != sandrunv1.Role_ROLE_OWNER {
		t.Fatalf("get organization as new owner: %v, %v", resp, err)
	}
	t.Log("Former owner's deletion returned permission_denied with zero cleanup calls. The new owner could still read the organization.")
}

func TestOrganizationDeletionSerializesWithoutOwnSandLink(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	preparing := make(chan struct{})
	allowFailure := make(chan struct{})
	ext := testenv.WithExtension(func(r *app.Registry) error {
		r.OnOrganizationDeletion(api.OrganizationDeletionHook{
			Name: "cleanup",
			Prepare: func(ctx context.Context, _ api.OrganizationDeletion) (api.OrganizationDeletionSteps, error) {
				if calls.Add(1) != 1 {
					return api.OrganizationDeletionSteps{}, nil
				}
				close(preparing)
				select {
				case <-ctx.Done():
					return api.OrganizationDeletionSteps{}, ctx.Err()
				case <-allowFailure:
					return api.OrganizationDeletionSteps{}, connect.NewError(connect.CodeUnavailable, errors.New("provider unavailable"))
				}
			},
		})
		return nil
	})
	env := testenv.New(t, ext)
	replica := env.NewReplica(t, ext)
	org := env.NewOrg("alice")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	deleteOrg := func(e *testenv.Env, user string) error {
		_, err := e.User(user).Organization.DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: org.ID}))
		return err
	}
	transfer := func() error {
		_, err := replica.User(org.Owner).Organization.TransferOwnership(ctx, connect.NewRequest(&sandrunv1.TransferOwnershipRequest{
			OrganizationId: org.ID, UserId: org.Admin,
		}))
		return err
	}
	deleted := make(chan error, 1)
	go func() { deleted <- deleteOrg(env, org.Owner) }()
	select {
	case <-preparing:
	case <-ctx.Done():
		t.Fatal("deletion did not reach cleanup")
	}
	wantCode(t, "concurrent deletion", deleteOrg(replica, org.Owner), connect.CodeFailedPrecondition)
	wantCode(t, "concurrent transfer", transfer(), connect.CodeFailedPrecondition)
	if n := calls.Load(); n != 1 {
		t.Fatalf("cleanup calls during active intent = %d, want 1", n)
	}

	close(allowFailure)
	wantCode(t, "failed preparation", <-deleted, connect.CodeUnavailable)
	if err := transfer(); err != nil {
		t.Fatalf("transfer after controlled failure: %v", err)
	}
	if err := deleteOrg(replica, org.Admin); err != nil {
		t.Fatalf("deletion by the new owner: %v", err)
	}
	t.Log("Competing deletion and transfer returned failed_precondition without an OwnSand link. After controlled failure, transfer and deletion by the new owner succeeded.")
}

func TestOrganizationDeletionSessionLimit(t *testing.T) {
	t.Parallel()
	// unroutableHost is a TEST-NET-1 address (RFC 5737). The fallback case
	// resolves the database host to this address first. The counting dialer
	// refuses it without opening a socket.
	const unroutableHost = "192.0.2.1"
	for _, tc := range []struct {
		name string
		// urlApplicationName simulates a test database URL that already carries
		// an application_name, which every non-session connection inherits.
		urlApplicationName string
		// fallbackAddress makes the first resolved address of each dedicated
		// session fail so that pgx dials a second address.
		fallbackAddress bool
	}{
		{name: "plain URL"},
		{name: "URL with the legacy fixture name", urlApplicationName: "organization-deletion-test"},
		{name: "dialer falls back to a second address", fallbackAddress: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testOrganizationDeletionSessionLimit(t, tc.urlApplicationName, tc.fallbackAddress, unroutableHost)
		})
	}
}

func testOrganizationDeletionSessionLimit(t *testing.T, urlApplicationName string, fallbackAddress bool, unroutableHost string) {
	// Only ConnectSession sessions carry this per-test marker. Pooled
	// connections, including the observer's, keep the URL's name.
	marker := fmt.Sprintf("sandrun-deletion-session-%016x", rand.Uint64())
	// dialAttempts counts every transport dial of a ConnectSession session,
	// including failed attempts at a first address. A session can use several.
	var dialAttempts atomic.Int32
	held := holdOrganizationDeletionSessions(t, func(o *app.Options) {
		cfg := o.DB.Pool.Config()
		dial := cfg.ConnConfig.DialFunc
		lookup := cfg.ConnConfig.LookupFunc
		host := cfg.ConnConfig.Host
		if fallbackAddress && strings.HasPrefix(host, "/") {
			t.Skip("the test database listens on a Unix socket, so there is no second address to fall back to")
		}
		cfg.BeforeConnect = func(_ context.Context, conn *pgx.ConnConfig) error {
			// ConnectSession bypasses BeforeConnect. Restore the plain dialer,
			// resolver and URL application name for pooled connections.
			conn.DialFunc = dial
			conn.LookupFunc = lookup
			if urlApplicationName == "" {
				delete(conn.RuntimeParams, "application_name")
			} else {
				conn.RuntimeParams["application_name"] = urlApplicationName
			}
			return nil
		}
		cfg.ConnConfig.RuntimeParams["application_name"] = marker
		if fallbackAddress {
			// pgx resolves every configured host separately, including each
			// fallback host of a multi-host URL. Resolve the requested host
			// with the original resolver and put the refused address in front
			// of its real addresses, so each host keeps its own addresses.
			cfg.ConnConfig.LookupFunc = func(ctx context.Context, requested string) ([]string, error) {
				addrs, err := lookup(ctx, requested)
				if err != nil {
					return nil, err
				}
				return append([]string{unroutableHost}, addrs...), nil
			}
		}
		cfg.ConnConfig.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
			dialAttempts.Add(1)
			if fallbackAddress && strings.HasPrefix(address, unroutableHost+":") {
				return nil, errors.New("fixture: first address is unreachable")
			}
			return dial(ctx, network, address)
		}
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	})

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	org := held.nextOrg
	// The observer connection is excluded explicitly, so a URL name that
	// equals the marker could not inflate the count.
	countSessions := func() int {
		t.Helper()
		var sessions int
		if err := held.env.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND application_name = $1
			AND pid <> pg_backend_pid()`, marker).Scan(&sessions); err != nil {
			t.Fatal(err)
		}
		return sessions
	}
	if sessions := countSessions(); sessions != 4 {
		t.Fatalf("dedicated PostgreSQL sessions = %d, want 4", sessions)
	}
	if fallbackAddress && dialAttempts.Load() < 8 {
		t.Fatalf("dial attempts = %d, want at least 8 (a failed first address and a second address per session)", dialAttempts.Load())
	}
	dialsBefore := dialAttempts.Load()

	// Use a different spelling to check that the warning uses the canonical ID.
	err := held.deleteOrg(org.Owner, strings.ToUpper(org.ID))
	wantCode(t, "fifth deletion", err, connect.CodeUnavailable)
	var rpcErr *connect.Error
	if !errors.As(err, &rpcErr) || rpcErr.Message() != "too many organization deletions are in progress; retry later" {
		t.Fatalf("unexpected error at capacity: %v", err)
	}
	if n := dialAttempts.Load(); n != dialsBefore {
		t.Fatalf("dedicated session dial attempts after the rejected call = %d, want %d", n, dialsBefore)
	}
	if sessions := countSessions(); sessions != 4 {
		t.Fatalf("dedicated PostgreSQL sessions after the rejected call = %d, want 4", sessions)
	}
	if n := held.preparations.Load(); n != 4 {
		t.Fatalf("preparation calls = %d, want 4", n)
	}
	var attempt *string
	if err := held.env.DB.Pool.QueryRow(ctx, "SELECT deletion_attempt_id FROM organizations WHERE organization_id = $1", org.ID).Scan(&attempt); err != nil {
		t.Fatal(err)
	}
	if attempt != nil {
		t.Fatal("deletion intent was set for the rejected request")
	}
	if !strings.Contains(held.env.Logs.String(), `"level":"WARN","msg":"organization_deletion_busy","organization_id":"`+org.ID+`"`) {
		t.Fatal("missing organization_deletion_busy warning with the canonical organization ID")
	}
	t.Log("PostgreSQL reported four dedicated sessions. The fifth call returned unavailable before dialing, writing an intent or preparing. The warning used the canonical organization ID.")

	held.release <- struct{}{}
	if err := <-held.finished; err != nil {
		t.Fatalf("released deletion: %v", err)
	}
	if err := held.deleteOrg(org.Owner, org.ID); err != nil {
		t.Fatalf("retry after releasing a session: %v", err)
	}
	close(held.release)
	for range 3 {
		if err := <-held.finished; err != nil {
			t.Fatalf("remaining deletion: %v", err)
		}
	}
	t.Log("After one admitted call finished, the fifth organization deletion succeeded while the other three calls were held.")
}

func TestOrganizationDeletionSessionLimitChecksOwnerFirst(t *testing.T) {
	t.Parallel()
	held := holdOrganizationDeletionSessions(t)
	org := held.nextOrg
	wantCode(t, "admin at capacity", held.deleteOrg(org.Admin, org.ID), connect.CodePermissionDenied)
	wantCode(t, "nonmember at capacity", held.deleteOrg("nonmember", org.ID), connect.CodeNotFound)
	close(held.release)
	for range 4 {
		if err := <-held.finished; err != nil {
			t.Fatalf("admitted deletion: %v", err)
		}
	}
	t.Log("At capacity the admin received permission_denied and the nonmember received not_found.")
}

type heldOrganizationDeletions struct {
	env          *testenv.Env
	nextOrg      testenv.Org
	deleteOrg    func(user, orgID string) error
	release      chan struct{}
	finished     chan error
	preparations atomic.Int32
}

func holdOrganizationDeletionSessions(t *testing.T, opts ...testenv.Option) *heldOrganizationDeletions {
	t.Helper()
	held := &heldOrganizationDeletions{
		release:  make(chan struct{}, 1),
		finished: make(chan error, 4),
	}
	entered := make(chan struct{}, 4)
	held.env = testenv.New(t, append(opts, testenv.WithExtension(func(r *app.Registry) error {
		r.OnOrganizationDeletion(api.OrganizationDeletionHook{
			Name: "hold cleanup",
			Prepare: func(ctx context.Context, _ api.OrganizationDeletion) (api.OrganizationDeletionSteps, error) {
				if held.preparations.Add(1) <= 4 {
					entered <- struct{}{}
					select {
					case <-ctx.Done():
						return api.OrganizationDeletionSteps{}, ctx.Err()
					case <-held.release:
					}
				}
				return api.OrganizationDeletionSteps{}, nil
			},
		})
		return nil
	}))...)
	held.nextOrg = held.env.NewOrg("eve")
	orgs := make([]testenv.Org, 0, 4)
	for _, owner := range []string{"alice", "bob", "carol", "dave"} {
		orgs = append(orgs, held.env.NewOrg(owner))
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	held.deleteOrg = func(user, orgID string) error {
		_, err := held.env.User(user).Organization.DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: orgID}))
		return err
	}
	for _, org := range orgs {
		go func() { held.finished <- held.deleteOrg(org.Owner, org.ID) }()
	}
	for range 4 {
		select {
		case <-entered:
		case err := <-held.finished:
			t.Fatalf("deletion ended before it was released: %v", err)
		case <-ctx.Done():
			t.Fatal("four deletions did not reach preparation")
		}
	}
	return held
}

func TestOrganizationDeletionReleasesSlotAfterFailure(t *testing.T) {
	t.Parallel()
	const message = "provider unavailable"
	env := testenv.New(t, testenv.WithExtension(func(r *app.Registry) error {
		r.OnOrganizationDeletion(api.OrganizationDeletionHook{
			Name: "fail cleanup",
			Prepare: func(context.Context, api.OrganizationDeletion) (api.OrganizationDeletionSteps, error) {
				return api.OrganizationDeletionSteps{}, api.ErrUnavailable(message)
			},
		})
		return nil
	}))
	org := env.NewOrg("alice")
	client := env.User(org.Owner).Organization
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for range 5 {
		_, err := client.DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: org.ID}))
		wantCode(t, "failed preparation", err, connect.CodeUnavailable)
		var rpcErr *connect.Error
		if !errors.As(err, &rpcErr) || rpcErr.Message() != message {
			t.Fatalf("expected the preparation error, got %v", err)
		}
	}
	t.Log("All five consecutive attempts reached the failing preparation hook and returned its error.")
}

func TestOrganizationDeletionRecoversLostCommitResponse(t *testing.T) {
	t.Parallel()
	var prepared, acknowledged atomic.Int32
	commit, err := (&pgproto3.Query{String: "commit"}).Encode(nil)
	if err != nil {
		t.Fatal(err)
	}
	env := testenv.New(t, func(o *app.Options) {
		cfg := o.DB.Pool.Config()
		ordinaryFrontend := cfg.ConnConfig.BuildFrontend
		cfg.BeforeConnect = func(_ context.Context, conn *pgx.ConnConfig) error {
			// ConnectSession bypasses the pool hook, so only the dedicated
			// session receives the response fault.
			conn.BuildFrontend = ordinaryFrontend
			return nil
		}
		cfg.ConnConfig.BuildFrontend = func(r io.Reader, w io.Writer) *pgproto3.Frontend {
			fault := &organizationDeletionCommitFault{reader: r, writer: w, commit: commit, acknowledged: &acknowledged}
			return pgproto3.NewFrontend(fault, fault)
		}
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	}, testenv.WithExtension(func(r *app.Registry) error {
		r.OnOrganizationDeletion(api.OrganizationDeletionHook{
			Name: "cleanup",
			Prepare: func(_ context.Context, _ api.OrganizationDeletion) (api.OrganizationDeletionSteps, error) {
				prepared.Add(1)
				return api.OrganizationDeletionSteps{}, nil
			},
		})
		return nil
	}))
	org := env.NewOrg("alice")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	client := env.User(org.Owner).Organization
	_, err = client.DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{
		OrganizationId: strings.ToUpper(org.ID),
	}))
	wantCode(t, "deletion with lost commit response", err, connect.CodeInternal)
	if n := acknowledged.Load(); n != 1 {
		t.Fatalf("acknowledged commits whose responses were dropped = %d, want 1", n)
	}
	if n := prepared.Load(); n != 0 {
		t.Fatalf("preparation calls = %d, want 0", n)
	}
	var attempt *string
	if err := env.DB.Pool.QueryRow(ctx, "SELECT deletion_attempt_id FROM organizations WHERE organization_id = $1", org.ID).Scan(&attempt); err != nil {
		t.Fatal(err)
	}
	if attempt != nil {
		t.Fatalf("deletion intent still set after lost commit response: %s", *attempt)
	}
	_, err = client.TransferOwnership(ctx, connect.NewRequest(&sandrunv1.TransferOwnershipRequest{
		OrganizationId: org.ID, UserId: org.Admin,
	}))
	if err != nil {
		t.Fatalf("ownership transfer after lost commit response: %v", err)
	}
	t.Log("Postgres acknowledged the initial commit. The delete RPC returned internal with zero preparation calls, cleared the intent, and allowed ownership transfer.")
}

// organizationDeletionCommitFault lets Postgres execute COMMIT, but sends EOF
// to pgx instead of the response. pgx closes the dedicated session on EOF.
type organizationDeletionCommitFault struct {
	reader       io.Reader
	writer       io.Writer
	commit       []byte
	acknowledged *atomic.Int32
	dropResponse bool
}

func (f *organizationDeletionCommitFault) Write(p []byte) (int, error) {
	n, err := f.writer.Write(p)
	f.dropResponse = err == nil && bytes.Equal(p, f.commit)
	return n, err
}

func (f *organizationDeletionCommitFault) Read(p []byte) (int, error) {
	if !f.dropResponse {
		return f.reader.Read(p)
	}
	msg, err := pgproto3.NewFrontend(f.reader, io.Discard).Receive()
	if err != nil {
		return 0, err
	}
	if complete, ok := msg.(*pgproto3.CommandComplete); ok && string(complete.CommandTag) == "COMMIT" {
		f.acknowledged.Add(1)
	}
	return 0, io.EOF
}

// A deletion cancelled after its intent committed and before preparation
// issues SQL must clear the intent through its own session, even when the
// ordinary pool has no free connection.
func TestOrganizationDeletionClearsIntentWhilePoolIsBusy(t *testing.T) {
	t.Parallel()
	// busyPoolSize is the fixed size of the application pool in this test.
	// The test holds every ordinary connection, so a pool size taken from the
	// database URL could exceed the connections that remain next to the
	// deletion session and the observer session.
	const busyPoolSize = 4
	var appPool *pgxpool.Pool
	preparing := make(chan struct{})
	env := testenv.New(t, func(o *app.Options) {
		// Give the application its own pool of busyPoolSize connections. The
		// test holds this pool, so it holds every slot the handler can use.
		// Env.DB keeps the original pool and only supplies the endpoint of
		// the independent observer session.
		cfg := o.DB.Pool.Config()
		cfg.MaxConns = busyPoolSize
		cfg.MinConns = min(cfg.MinConns, busyPoolSize)
		cfg.MinIdleConns = min(cfg.MinIdleConns, busyPoolSize)
		poolCtx, cancelPool := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancelPool()
		pool, err := pgxpool.NewWithConfig(poolCtx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		if err := pool.Ping(poolCtx); err != nil {
			t.Fatal(err)
		}
		appPool = pool
		o.DB = &db.DB{Pool: pool}
	}, testenv.WithExtension(func(r *app.Registry) error {
		r.OnOrganizationDeletion(api.OrganizationDeletionHook{
			Name: "wait for cancellation",
			Prepare: func(ctx context.Context, _ api.OrganizationDeletion) (api.OrganizationDeletionSteps, error) {
				close(preparing)
				<-ctx.Done()
				return api.OrganizationDeletionSteps{}, ctx.Err()
			},
		})
		return nil
	}))
	if got := appPool.Config().MaxConns; got != busyPoolSize {
		t.Fatalf("application pool size = %d, want %d", got, busyPoolSize)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	org := env.NewOrg("alice")
	callCtx, cancelCall := context.WithCancel(ctx)
	defer cancelCall()
	deleted := make(chan error, 1)
	go func() {
		_, err := env.User(org.Owner).Organization.DeleteOrganization(callCtx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: org.ID}))
		deleted <- err
	}()
	select {
	case <-preparing:
	case err := <-deleted:
		t.Fatalf("deletion ended before preparation: %v", err)
	case <-ctx.Done():
		t.Fatal("deletion did not reach preparation")
	}
	// Observe the intent through a connection outside the pool, so the
	// check does not need a pooled connection while the pool is held.
	observer, err := env.DB.ConnectSession(ctx)
	if err != nil {
		t.Fatalf("open an observer connection: %v", err)
	}
	defer func() { _ = observer.Close(context.WithoutCancel(ctx)) }()
	// Take every ordinary connection of the application pool. The deletion
	// uses its own session.
	var held []*pgxpool.Conn
	defer func() {
		for _, c := range held {
			c.Release()
		}
	}()
	for range busyPoolSize {
		c, err := appPool.Acquire(ctx)
		if err != nil {
			t.Fatalf("hold an ordinary connection: %v", err)
		}
		held = append(held, c)
	}
	if n := appPool.Stat().AcquiredConns(); n != busyPoolSize {
		t.Fatalf("held ordinary connections = %d, want %d", n, busyPoolSize)
	}
	// The intent must be committed before preparation starts. Read it through
	// the independent observer, so the marker cannot be visible only to the
	// deletion's own session. Without this read, the poll below would also
	// pass when the observer never saw a committed marker.
	var preCancelMarker *string
	if err := observer.QueryRow(ctx, "SELECT deletion_attempt_id::text FROM organizations WHERE organization_id = $1", org.ID).Scan(&preCancelMarker); err != nil {
		t.Fatalf("read the deletion intent before cancellation: %v", err)
	}
	if preCancelMarker == nil {
		t.Fatal("deletion intent before cancellation = NULL, want a committed marker visible to the independent observer while preparation runs")
	}
	cancelCall()
	// The client call returns when its context is cancelled, before the
	// server handler runs its deferred release. Wait for the intent to
	// clear while every pooled connection is still held. Releasing them
	// first would let a release that falls back to the pool pass. The wait
	// ends before the 5 second timeout of that fallback, so a release
	// that needs the pool fails the test.
	var marker *string
	deadline := time.Now().Add(3 * time.Second)
	for {
		if err := observer.QueryRow(ctx, "SELECT deletion_attempt_id::text FROM organizations WHERE organization_id = $1", org.ID).Scan(&marker); err != nil {
			t.Fatal(err)
		}
		if marker == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("deletion intent while every pooled connection is held = %s, want NULL", *marker)
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case <-deleted:
	case <-ctx.Done():
		t.Fatal("cancelled deletion did not return")
	}
	for _, c := range held {
		c.Release()
	}
	held = nil

	// Ordinary admission resumes: an ownership transfer is refused while an
	// intent exists.
	if _, err := env.User(org.Owner).Organization.TransferOwnership(ctx, connect.NewRequest(&sandrunv1.TransferOwnershipRequest{
		OrganizationId: org.ID, UserId: org.Admin,
	})); err != nil {
		t.Fatalf("transfer ownership after the cancelled deletion: %v", err)
	}
}

// finalCommitHooks counts which finishing step of the deletion hooks runs.
type finalCommitHooks struct {
	prepared, afterCommit, aborted atomic.Int32
	// markerTable, when set, names a table in the test database. The InTx hook
	// inserts one row into it through the final transaction before it returns,
	// so a test can tell a rolled back transaction from a committed one. The
	// test creates the table before it deletes the organization.
	markerTable string
	// markerInserts counts the rows that the InTx hook inserted, and
	// markerInsertErr holds the first failure of that insert.
	markerInserts   atomic.Int32
	markerInsertErr atomic.Pointer[error]
}

func (h *finalCommitHooks) extension(failInTx bool) testenv.Option {
	return testenv.WithExtension(func(r *app.Registry) error {
		r.OnOrganizationDeletion(api.OrganizationDeletionHook{
			Name: "final-commit",
			Prepare: func(context.Context, api.OrganizationDeletion) (api.OrganizationDeletionSteps, error) {
				h.prepared.Add(1)
				return api.OrganizationDeletionSteps{
					InTx: func(ctx context.Context, tx pgx.Tx) error {
						if h.markerTable != "" {
							tag, err := tx.Exec(ctx, "INSERT INTO "+h.markerTable+" DEFAULT VALUES")
							switch {
							case err != nil:
								h.markerInsertErr.CompareAndSwap(nil, &err)
							case tag.RowsAffected() == 1:
								h.markerInserts.Add(1)
							}
						}
						if failInTx {
							return errors.New("injected final transaction failure")
						}
						return nil
					},
					AfterCommit: func(context.Context) { h.afterCommit.Add(1) },
					Abort:       func(context.Context) { h.aborted.Add(1) },
				}, nil
			},
		})
		return nil
	})
}

func deleteFinalCommitOrg(t *testing.T, env *testenv.Env, org testenv.Org) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	_, err := env.User(org.Owner).Organization.DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: org.ID}))
	return err
}

func organizationRow(t *testing.T, env *testenv.Env, org testenv.Org) (present bool, attempt *string) {
	t.Helper()
	err := env.DB.Pool.QueryRow(t.Context(), "SELECT deletion_attempt_id FROM organizations WHERE organization_id = $1", org.ID).Scan(&attempt)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return true, attempt
}

// PostgreSQL commits the final transaction, but the client loses the COMMIT
// reply. The handler must confirm the commit on a fresh session, run the
// after-commit hooks and return success.
func TestOrganizationDeletionConfirmsLostFinalCommitReply(t *testing.T) {
	t.Parallel()
	hooks := &finalCommitHooks{}
	fault := &testenv.SessionCommitFault{Nth: 2}
	env := testenv.New(t, testenv.WithSessionCommitFault(t, fault), hooks.extension(false))
	org := env.NewOrg("alice")
	if err := deleteFinalCommitOrg(t, env, org); err != nil {
		t.Fatalf("deletion with lost final commit reply: %v", err)
	}
	if n := fault.Acknowledged.Load(); n != 1 {
		t.Fatalf("dropped COMMIT responses = %d, want 1", n)
	}
	if present, _ := organizationRow(t, env, org); present {
		t.Fatal("organization still exists after the committed deletion")
	}
	if hooks.afterCommit.Load() != 1 || hooks.aborted.Load() != 0 {
		t.Fatalf("after-commit hooks = %d, abort hooks = %d, want 1 and 0", hooks.afterCommit.Load(), hooks.aborted.Load())
	}
	logs := env.Logs.String()
	if !strings.Contains(logs, `"msg":"organization_deleted"`) || !strings.Contains(logs, `"msg":"organization_deletion_commit_reply_lost"`) {
		t.Fatalf("missing completion logs: %s", logs)
	}
	t.Log("Postgres committed the final transaction and the reply was dropped. The RPC returned success, ran the after-commit hook once and no abort hook.")
}

// A failure inside the final transaction rolls it back. The fresh read finds
// the organization, so the abort hooks run and the RPC fails.
func TestOrganizationDeletionAbortsConfirmedFinalRollback(t *testing.T) {
	t.Parallel()
	hooks := &finalCommitHooks{markerTable: "final_rollback_marker"}
	env := testenv.New(t, hooks.extension(true))
	org := env.NewOrg("alice")
	if _, err := env.DB.Pool.Exec(t.Context(), "CREATE TABLE "+hooks.markerTable+" (marker_id bigserial PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "failed final transaction", deleteFinalCommitOrg(t, env, org), connect.CodeInternal)
	// The hook must have written through the final transaction, or the
	// rollback check below proves nothing.
	if errp := hooks.markerInsertErr.Load(); errp != nil {
		t.Fatalf("insert the rollback marker in the final transaction: %v", *errp)
	}
	if n := hooks.markerInserts.Load(); n != 1 {
		t.Fatalf("rollback markers inserted by the failing hook = %d, want 1", n)
	}
	var markers int
	if err := env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM "+hooks.markerTable).Scan(&markers); err != nil {
		t.Fatalf("count rollback markers after the RPC: %v", err)
	}
	if markers != 0 {
		t.Fatalf("rollback markers after the failed final transaction = %d, want 0 (the write survived the rollback)", markers)
	}
	present, attempt := organizationRow(t, env, org)
	if !present {
		t.Fatal("organization deleted by a rolled back transaction")
	}
	if attempt != nil {
		t.Fatalf("deletion intent still set after the rollback: %s", *attempt)
	}
	if hooks.aborted.Load() != 1 || hooks.afterCommit.Load() != 0 {
		t.Fatalf("abort hooks = %d, after-commit hooks = %d, want 1 and 0", hooks.aborted.Load(), hooks.afterCommit.Load())
	}
	if logs := env.Logs.String(); strings.Contains(logs, `"msg":"organization_deleted"`) {
		t.Fatalf("completion logged for a rolled back deletion: %s", logs)
	}
}

// When the reply is lost and no fresh session can confirm the outcome, the
// handler returns an error and must not run the abort hooks, because the
// deletion may have committed.
func TestOrganizationDeletionKeepsHooksWhenFinalOutcomeIsUnconfirmed(t *testing.T) {
	t.Parallel()
	hooks := &finalCommitHooks{}
	fault := &testenv.SessionCommitFault{Nth: 2, FailLaterSessions: true}
	env := testenv.New(t, testenv.WithSessionCommitFault(t, fault), hooks.extension(false))
	org := env.NewOrg("alice")
	wantCode(t, "unconfirmed final commit", deleteFinalCommitOrg(t, env, org), connect.CodeInternal)
	if hooks.aborted.Load() != 0 || hooks.afterCommit.Load() != 0 {
		t.Fatalf("abort hooks = %d, after-commit hooks = %d, want 0 and 0", hooks.aborted.Load(), hooks.afterCommit.Load())
	}
	logs := env.Logs.String()
	if !strings.Contains(logs, `"msg":"organization_deletion_outcome_unconfirmed"`) || strings.Contains(logs, `"msg":"organization_deleted"`) {
		t.Fatalf("unexpected logs: %s", logs)
	}
	if present, _ := organizationRow(t, env, org); present {
		t.Fatal("the fixture should have committed the deletion")
	}
}

// inFlightFinalCommit holds the final deletion transaction in COMMIT. A
// deferred constraint trigger on the deleted organization row waits for an
// advisory lock that the test holds, so the transaction has deleted the row
// but PostgreSQL has not settled it. When the lock is released, the trigger
// either lets the commit finish or, with rollback set, raises an error that
// rolls the transaction back.
type inFlightFinalCommit struct {
	t        *testing.T
	env      *testenv.Env
	observer *pgx.Conn
	fault    *dbfixture.CommitFault
	released bool
}

const inFlightCommitLockKey = 424242
const finalCommitMarker = "organization-deletion-in-flight"

func holdFinalCommit(t *testing.T, env *testenv.Env, fault *dbfixture.CommitFault) *inFlightFinalCommit {
	t.Helper()
	ctx := t.Context()
	// The test database is private to this test.
	for _, stmt := range []string{
		"CREATE TABLE final_commit_gate (rollback boolean NOT NULL)",
		// Mark the DELETE before COMMIT so the fault targets only this transaction.
		`CREATE FUNCTION mark_final_commit() RETURNS trigger LANGUAGE plpgsql SET client_min_messages TO notice AS $$
		BEGIN
			RAISE NOTICE '` + finalCommitMarker + `';
			RETURN NULL;
		END $$`,
		`CREATE TRIGGER mark_final_commit AFTER DELETE ON organizations FOR EACH ROW EXECUTE FUNCTION mark_final_commit()`,
		`CREATE FUNCTION final_commit_gate_wait() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			PERFORM pg_advisory_lock(424242);
			PERFORM pg_advisory_unlock(424242);
			IF EXISTS (SELECT 1 FROM final_commit_gate WHERE rollback) THEN
				RAISE EXCEPTION 'injected final commit rollback';
			END IF;
			RETURN NULL;
		END $$`,
		`CREATE CONSTRAINT TRIGGER final_commit_gate_wait AFTER DELETE ON organizations
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION final_commit_gate_wait()`,
	} {
		if _, err := env.DB.Pool.Exec(ctx, stmt); err != nil {
			t.Fatalf("install the final commit gate: %v", err)
		}
	}
	observer, err := env.DB.ConnectSession(ctx)
	if err != nil {
		t.Fatalf("open the gate session: %v", err)
	}
	t.Cleanup(func() { _ = observer.Close(context.WithoutCancel(ctx)) })
	if _, err := observer.Exec(ctx, "SELECT pg_advisory_lock($1)", inFlightCommitLockKey); err != nil {
		t.Fatalf("hold the final commit gate: %v", err)
	}
	// A lost connection cannot deliver pgx's cancellation to PostgreSQL.
	// Drop it at the transport so it cannot roll back the held COMMIT.
	fault.Arm(dbfixture.CommitFaultDropAfterSend)
	return &inFlightFinalCommit{t: t, env: env, observer: observer, fault: fault}
}

// release lets the held COMMIT settle: it commits, or rolls back when
// rollback is set.
func (g *inFlightFinalCommit) release(rollback bool) {
	g.t.Helper()
	ctx := g.t.Context()
	if g.released {
		return
	}
	g.released = true
	if rollback {
		if _, err := g.env.DB.Pool.Exec(ctx, "INSERT INTO final_commit_gate (rollback) VALUES (true)"); err != nil {
			g.t.Fatalf("mark the final commit for rollback: %v", err)
		}
	}
	if _, err := g.observer.Exec(ctx, "SELECT pg_advisory_unlock($1)", inFlightCommitLockKey); err != nil {
		g.t.Fatalf("release the final commit gate: %v", err)
	}
}

// waitForCommit verifies that the client lost the connection while PostgreSQL
// still holds the deletion in the deferred trigger.
func (g *inFlightFinalCommit) waitForCommit() {
	g.t.Helper()
	g.waitForBackend(`wait_event_type = 'Lock' AND wait_event = 'advisory'`, "the final COMMIT did not reach the gate")
	if n := g.fault.Fired(); n != 1 {
		g.t.Fatalf("dropped COMMIT connections = %d, want 1", n)
	}
}

// waitForRecoveryRead waits until the outcome read of the recovery is blocked
// on the row lock of the in-flight final transaction.
func (g *inFlightFinalCommit) waitForRecoveryRead() {
	g.t.Helper()
	g.waitForBackend(`wait_event_type = 'Lock' AND query LIKE '%FOR KEY SHARE%'`, "the outcome read did not wait for the in-flight final transaction")
}

// waitForBackend waits until a client backend of the test database matches
// the condition.
func (g *inFlightFinalCommit) waitForBackend(condition, failure string) {
	g.t.Helper()
	ctx := g.t.Context()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var found bool
		if err := g.observer.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE datname = current_database() AND "+condition+")").Scan(&found); err != nil {
			g.t.Fatal(err)
		}
		if found {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	g.t.Fatal(failure)
}

func inFlightFinalCommitEnv(t *testing.T, hooks *finalCommitHooks) (*testenv.Env, testenv.Org, *inFlightFinalCommit) {
	t.Helper()
	fault := dbfixture.NewCommitFault(finalCommitMarker)
	env := testenv.New(t, testenv.WithCommitFault(t, fault), hooks.extension(false))
	org := env.NewOrg("alice")
	return env, org, holdFinalCommit(t, env, fault)
}

// startFinalCommitDeletion starts the deletion in the background and returns
// the channel of its result.
func startFinalCommitDeletion(t *testing.T, env *testenv.Env, org testenv.Org) <-chan error {
	t.Helper()
	deleted := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
		defer cancel()
		_, err := env.User(org.Owner).Organization.DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: org.ID}))
		deleted <- err
	}()
	return deleted
}

// The client abandons the final COMMIT while PostgreSQL has not settled the
// transaction. The recovery read waits for it instead of reading the row
// that the uncommitted DELETE still leaves visible, so a commit is confirmed
// and runs the after-commit hooks, not the abort hooks.
func TestOrganizationDeletionWaitsForInFlightFinalCommit(t *testing.T) {
	t.Parallel()
	hooks := &finalCommitHooks{}
	env, org, gate := inFlightFinalCommitEnv(t, hooks)
	deleted := startFinalCommitDeletion(t, env, org)
	gate.waitForCommit()
	gate.waitForRecoveryRead()
	if hooks.aborted.Load() != 0 || hooks.afterCommit.Load() != 0 {
		t.Fatalf("hooks ran while the final transaction was in flight: abort = %d, after-commit = %d", hooks.aborted.Load(), hooks.afterCommit.Load())
	}
	gate.release(false)
	if err := <-deleted; err != nil {
		t.Fatalf("deletion with a settled final commit: %v", err)
	}
	if present, _ := organizationRow(t, env, org); present {
		t.Fatal("organization still exists after the committed deletion")
	}
	if hooks.afterCommit.Load() != 1 || hooks.aborted.Load() != 0 {
		t.Fatalf("after-commit hooks = %d, abort hooks = %d, want 1 and 0", hooks.afterCommit.Load(), hooks.aborted.Load())
	}
	logs := env.Logs.String()
	if !strings.Contains(logs, `"msg":"organization_deletion_commit_reply_lost"`) || strings.Contains(logs, `"msg":"organization_deletion_outcome_unconfirmed"`) {
		t.Fatalf("unexpected logs: %s", logs)
	}
}

// When the in-flight final transaction settles as a rollback, the recovery
// read finds the organization and the abort hooks run.
func TestOrganizationDeletionAbortsAfterInFlightFinalRollback(t *testing.T) {
	t.Parallel()
	hooks := &finalCommitHooks{}
	env, org, gate := inFlightFinalCommitEnv(t, hooks)
	deleted := startFinalCommitDeletion(t, env, org)
	gate.waitForCommit()
	gate.waitForRecoveryRead()
	if hooks.aborted.Load() != 0 {
		t.Fatalf("abort hooks ran while the final transaction was in flight: %d", hooks.aborted.Load())
	}
	gate.release(true)
	wantCode(t, "rolled back in-flight final transaction", <-deleted, connect.CodeInternal)
	present, attempt := organizationRow(t, env, org)
	if !present {
		t.Fatal("organization deleted by a rolled back transaction")
	}
	if attempt != nil {
		t.Fatalf("deletion intent still set after the rollback: %s", *attempt)
	}
	if hooks.aborted.Load() != 1 || hooks.afterCommit.Load() != 0 {
		t.Fatalf("abort hooks = %d, after-commit hooks = %d, want 1 and 0", hooks.aborted.Load(), hooks.afterCommit.Load())
	}
}

// When the final transaction stays in flight past the 5 second recovery
// budget, the outcome is unconfirmed: no abort hook runs, even though the
// transaction commits later.
func TestOrganizationDeletionKeepsHooksWhenInFlightFinalCommitOutlastsRecovery(t *testing.T) {
	t.Parallel()
	hooks := &finalCommitHooks{}
	env, org, gate := inFlightFinalCommitEnv(t, hooks)
	deleted := startFinalCommitDeletion(t, env, org)
	gate.waitForCommit()
	// This test does not wait for the blocked outcome read the way the other
	// in-flight tests do. The read has only the 5 second recovery budget, which
	// also covers the connection of its fresh session. On a loaded runner, the
	// budget can end before the read blocks or before a poll sees it, and the
	// outcome is unconfirmed either way. The test therefore checks that the
	// recovery ended at its time budget, and not at an early failure of the
	// read.
	deadline := time.Now().Add(15 * time.Second)
	for !strings.Contains(env.Logs.String(), `"msg":"organization_deletion_outcome_unconfirmed"`) {
		if time.Now().After(deadline) {
			t.Fatalf("recovery did not report an unconfirmed outcome: %s", env.Logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if logs := env.Logs.String(); !strings.Contains(logs, "context deadline exceeded") {
		t.Fatalf("the recovery did not end at its time budget: %s", logs)
	}
	if hooks.aborted.Load() != 0 || hooks.afterCommit.Load() != 0 {
		t.Fatalf("abort hooks = %d, after-commit hooks = %d, want 0 and 0", hooks.aborted.Load(), hooks.afterCommit.Load())
	}
	gate.release(false)
	wantCode(t, "unconfirmed in-flight final commit", <-deleted, connect.CodeInternal)
	if hooks.aborted.Load() != 0 || hooks.afterCommit.Load() != 0 {
		t.Fatalf("abort hooks = %d, after-commit hooks = %d, want 0 and 0", hooks.aborted.Load(), hooks.afterCommit.Load())
	}
	if present, _ := organizationRow(t, env, org); present {
		t.Fatal("the in-flight transaction should have committed the deletion")
	}
}

// TestOrganizationDeletionIntentIgnoresSessionDefaultIsolation sets the
// database default isolation level to REPEATABLE READ and commits a change to
// the organization row while the deletion waits for its row lock. The intent
// transaction asks for READ COMMITTED itself, so it re-reads the row after the
// wait. Under the inherited default it would fail with a serialization error
// (40001) and return Internal.
func TestOrganizationDeletionIntentIgnoresSessionDefaultIsolation(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	org := env.NewOrg("alice")
	// Only sessions that open after this statement inherit the default.
	// The test database is private to this test.
	if _, err := env.DB.Pool.Exec(ctx, "DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET default_transaction_isolation = ''repeatable read''', current_database()); END $$"); err != nil {
		t.Fatal(err)
	}
	tx := beginLockHolder(t, ctx, env)
	var isolation string
	if err := tx.QueryRow(ctx, "SHOW transaction_isolation").Scan(&isolation); err != nil || isolation != "repeatable read" {
		t.Fatalf("lock holder isolation = %q, %v; want the repeatable read database default", isolation, err)
	}
	if err := api.LockOrganization(ctx, tx, org.ID); err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	go func() {
		_, err := env.User(org.Owner).Organization.DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: org.ID}))
		deleted <- err
	}()
	waitForLockWaiter(t, ctx, env, lockWait{blockerPID: tx.Conn().PgConn().PID(), queryPrefix: "SELECT 1 FROM organizations WHERE organization_id = $1 FOR UPDATE"})
	if _, err := tx.Exec(ctx, "UPDATE organizations SET name = name || ' renamed' WHERE organization_id = $1", org.ID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-deleted; err != nil {
		t.Fatalf("deletion after a concurrent change to the organization row: code %v (%v), want success", testenv.Code(err), err)
	}
	t.Log("With a repeatable read database default, a deletion that waited for the organization row lock re-read the committed row and succeeded.")
}

// TestOrganizationDeletionFinalTransactionIgnoresSessionDefaultIsolation
// commits a change to the organization row while the final deletion
// transaction waits for its row lock. The preparation hook pauses the request
// between the intent commit and that transaction, so both default isolation
// levels reach the same lock wait. Under an inherited REPEATABLE READ default
// the transaction would fail with a serialization error (40001), run the abort
// hooks and return Internal.
func TestOrganizationDeletionFinalTransactionIgnoresSessionDefaultIsolation(t *testing.T) {
	t.Parallel()
	for _, isolation := range []pgx.TxIsoLevel{pgx.ReadCommitted, pgx.RepeatableRead} {
		t.Run(string(isolation), func(t *testing.T) {
			var committed, aborted atomic.Int32
			preparing := make(chan struct{})
			resume := make(chan struct{})
			env := testenv.New(t, testenv.WithExtension(func(r *app.Registry) error {
				r.OnOrganizationDeletion(api.OrganizationDeletionHook{
					Name: "pause before the final transaction",
					Prepare: func(ctx context.Context, _ api.OrganizationDeletion) (api.OrganizationDeletionSteps, error) {
						close(preparing)
						select {
						case <-resume:
						case <-ctx.Done():
							return api.OrganizationDeletionSteps{}, ctx.Err()
						}
						return api.OrganizationDeletionSteps{
							AfterCommit: func(context.Context) { committed.Add(1) },
							Abort:       func(context.Context) { aborted.Add(1) },
						}, nil
					},
				})
				return nil
			}))
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			org := env.NewOrg("alice")
			// Only sessions that open after this statement inherit the default.
			// The test database is private to this test.
			if _, err := env.DB.Pool.Exec(ctx, "DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET default_transaction_isolation = ''"+string(isolation)+"''', current_database()); END $$"); err != nil {
				t.Fatal(err)
			}
			deleted := make(chan error, 1)
			go func() {
				_, err := env.User(org.Owner).Organization.DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: org.ID}))
				deleted <- err
			}()
			select {
			case <-preparing:
			case err := <-deleted:
				t.Fatalf("deletion returned before preparation: %v", err)
			case <-ctx.Done():
				t.Fatal("deletion did not reach preparation")
			}
			writer := beginLockHolder(t, ctx, env)
			var writerIsolation string
			if err := writer.QueryRow(ctx, "SHOW transaction_isolation").Scan(&writerIsolation); err != nil || writerIsolation != string(isolation) {
				t.Fatalf("new session isolation = %q, %v; want the %q database default", writerIsolation, err, isolation)
			}
			if _, err := writer.Exec(ctx, "UPDATE organizations SET name = name || ' renamed' WHERE organization_id = $1", org.ID); err != nil {
				t.Fatal(err)
			}
			close(resume)
			waitForLockWaiter(t, ctx, env, lockWait{blockerPID: writer.Conn().PgConn().PID(), queryPrefix: "SELECT 1 FROM organizations WHERE organization_id = $1 FOR UPDATE"})
			if err := writer.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-deleted; err != nil {
				t.Fatalf("deletion after a concurrent change to the organization row: code %v (%v), want success", testenv.Code(err), err)
			}
			if present, _ := organizationRow(t, env, org); present {
				t.Fatal("organization still exists after the deletion")
			}
			var audits int
			if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2",
				org.ID, int16(sandrunv1.AuditAction_AUDIT_ACTION_ORGANIZATION_DELETED)).Scan(&audits); err != nil {
				t.Fatal(err)
			}
			if audits != 1 || committed.Load() != 1 || aborted.Load() != 0 {
				t.Fatalf("deletion audits = %d, after-commit hooks = %d, abort hooks = %d, want 1, 1 and 0", audits, committed.Load(), aborted.Load())
			}
		})
	}
}
