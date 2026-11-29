// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgxpool"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestOrganizationDeletionRechecksOwnerBeforeCleanup(t *testing.T) {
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

func TestOrganizationDeletionRecoversLostCommitResponse(t *testing.T) {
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
