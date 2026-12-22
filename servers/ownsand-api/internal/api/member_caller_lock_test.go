// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// memberChangeRPCs are the cross-member RPCs that authorize on the caller's
// membership: an admin changes the role of, or removes, another member.
var memberChangeRPCs = []struct {
	name string
	call func(ctx context.Context, c *testenv.Clients, orgID, target string) error
}{
	{"UpdateMemberRole", func(ctx context.Context, c *testenv.Clients, orgID, target string) error {
		_, err := c.Member.UpdateMemberRole(ctx, connect.NewRequest(&ownsandv1.UpdateMemberRoleRequest{
			OrganizationId: orgID, UserId: target, Role: ownsandv1.Role_ROLE_ADMIN,
		}))
		return err
	}},
	{"RemoveMember", func(ctx context.Context, c *testenv.Clients, orgID, target string) error {
		_, err := c.Member.RemoveMember(ctx, connect.NewRequest(&ownsandv1.RemoveMemberRequest{
			OrganizationId: orgID, UserId: target,
		}))
		return err
	}},
}

// membershipQuerier is the part of *pgxpool.Pool and pgx.Tx that the role
// reads need.
type membershipQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

const membershipRoleQuery = "SELECT count(*), COALESCE(max(role), 0) FROM memberships WHERE organization_id = $1 AND user_id = $2"

func membershipRole(t *testing.T, env *testenv.Env, orgID, userID string) (role int, found bool) {
	t.Helper()
	var n int
	if err := env.DB.Pool.QueryRow(t.Context(), membershipRoleQuery, orgID, userID).Scan(&n, &role); err != nil {
		t.Fatal(err)
	}
	return role, n == 1
}

// callerRoleReadStage names the read of readCallerRoleOnHolder in its error.
const callerRoleReadStage = "read the caller role before the RPC commits"

// readCallerRoleOnHolder reads a membership role through the dedicated
// connection of a fixture lock holder, bounded by ctx. The application pool
// can have no free connection while staged RPCs hold all of them, as with
// pool_max_conns=2, so a read on the pool could wait for an RPC that waits
// for the lock the holder still has to keep. The holder transaction has no
// lock on memberships that conflicts with a plain read. The error names the
// stage and wraps the cause, so a caller can fail with it and still reach
// the cleanup of the holder.
func readCallerRoleOnHolder(ctx context.Context, holder membershipQuerier, orgID, userID string) (int, error) {
	var n, role int
	if err := holder.QueryRow(ctx, membershipRoleQuery, orgID, userID).Scan(&n, &role); err != nil {
		return 0, fmt.Errorf("%s: %w", callerRoleReadStage, err)
	}
	if n != 1 {
		return 0, fmt.Errorf("%s: found %d memberships, want 1", callerRoleReadStage, n)
	}
	return role, nil
}

// TestMemberChangeRechecksCallerBeforeWrite makes the caller lose
// ActionManageMembers after the RPC's first (unlocked) authorization and
// before its final write. The RPC must wait for the caller's membership row,
// reject the change with the errors of authorize and leave no record behind.
func TestMemberChangeRechecksCallerBeforeWrite(t *testing.T) {
	t.Parallel()
	for _, rpc := range memberChangeRPCs {
		for _, change := range []struct {
			name       string
			write      string
			rejectCode connect.Code
			message    string
		}{
			{"removal", "DELETE FROM memberships WHERE organization_id = $1 AND user_id = $2", connect.CodeNotFound, "organization not found"},
			{"demotion", "UPDATE memberships SET role = 3 WHERE organization_id = $1 AND user_id = $2", connect.CodePermissionDenied, "the caller's role does not allow this action"},
		} {
			t.Run(rpc.name+"/"+change.name, func(t *testing.T) {
				env := testenv.New(t)
				org := env.NewOrg("alice")
				ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
				defer cancel()
				memberRole, _ := membershipRole(t, env, org.ID, org.Member)
				memberships := orgRecordCounts(t, env, org.ID, "memberships")
				invitations := orgRecordCounts(t, env, org.ID, "invitations")

				// An uncommitted change of the caller's membership: the
				// RPC's first authorization still reads the old role.
				holder := beginFixtureLock(t, env.DB.Pool)
				if _, err := holder.Exec(ctx, "SELECT 1 FROM memberships WHERE organization_id = $1 AND user_id = $2 FOR UPDATE", org.ID, org.Admin); err != nil {
					t.Fatal(err)
				}
				if _, err := holder.Exec(ctx, change.write, org.ID, org.Admin); err != nil {
					t.Fatal(err)
				}

				admin := env.User(org.Admin)
				result := startFixtureLockWorker(t, rpc.name, func(ctx context.Context) error {
					return rpc.call(ctx, admin, org.ID, org.Member)
				})
				waitForBlockedFixtureQuery(t, env, "SELECT role FROM memberships%FOR SHARE", holder.Conn().PgConn().PID())
				finishFixtureLock(t, "commit", holder.Commit)
				var rpcErr *connect.Error
				if err := <-result; !errors.As(err, &rpcErr) || rpcErr.Code() != change.rejectCode || rpcErr.Message() != change.message {
					t.Fatalf("%s = %v, want %s: %s", rpc.name, err, change.rejectCode, change.message)
				}

				got, found := membershipRole(t, env, org.ID, org.Member)
				if !found || got != memberRole {
					t.Fatalf("target membership after the rejected %s: found = %v, role = %d, want found with role %d", rpc.name, found, got, memberRole)
				}
				// The only membership change is the holder's own write.
				wantMemberships := memberships
				if change.name == "removal" {
					wantMemberships[0]--
				}
				if after := orgRecordCounts(t, env, org.ID, "memberships"); after != wantMemberships {
					t.Fatalf("membership, audit and control event counts = %v, want %v", after, wantMemberships)
				}
				if after := orgRecordCounts(t, env, org.ID, "invitations"); after != invitations {
					t.Fatalf("invitation, audit and control event counts changed from %v to %v", invitations, after)
				}
			})
		}
	}
}

// TestMemberChangeHoldsCallerLockThroughCommit pauses each RPC at its audit
// insert, after every row lock. A demotion of the caller by the owner must
// wait for the RPC to commit instead of committing in between, and the RPC
// commits with the role that it authorized.
func TestMemberChangeHoldsCallerLockThroughCommit(t *testing.T) {
	t.Parallel()
	for _, rpc := range memberChangeRPCs {
		t.Run(rpc.name, func(t *testing.T) {
			env := testenv.New(t)
			org := env.NewOrg("alice")
			ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
			defer cancel()

			pause := beginFixtureLock(t, env.DB.Pool)
			if _, err := pause.Exec(ctx, "LOCK TABLE audit_events IN SHARE MODE"); err != nil {
				t.Fatal(err)
			}
			admin := env.User(org.Admin)
			changed := startFixtureLockWorker(t, rpc.name, func(ctx context.Context) error {
				return rpc.call(ctx, admin, org.ID, org.Member)
			})
			rpcPID := waitForBlockedFixtureQuery(t, env, "INSERT INTO audit_events%", pause.Conn().PgConn().PID())

			demoted := startFixtureLockWorker(t, "demote the caller", func(ctx context.Context) error {
				_, err := org.OwnerClient.Member.UpdateMemberRole(ctx, connect.NewRequest(&ownsandv1.UpdateMemberRoleRequest{
					OrganizationId: org.ID, UserId: org.Admin, Role: ownsandv1.Role_ROLE_MEMBER,
				}))
				return err
			})
			waitForBlockedFixtureQuery(t, env, "SELECT membership_id::text, role FROM memberships%FOR UPDATE", rpcPID)
			// The holder keeps the audit lock until the read completes. The
			// read uses the holder connection because both pooled
			// connections can be held by the staged RPCs.
			readCtx, cancelRead := context.WithTimeout(t.Context(), fixtureLockTimeout)
			role, err := readCallerRoleOnHolder(readCtx, pause, org.ID, org.Admin)
			cancelRead()
			if err != nil {
				t.Fatal(err)
			}
			if role != int(ownsandv1.Role_ROLE_ADMIN) {
				t.Fatalf("caller role before the RPC commits = %d, want ROLE_ADMIN", role)
			}

			finishFixtureLock(t, "commit", pause.Commit)
			if err := <-changed; err != nil {
				t.Fatalf("%s: %v", rpc.name, err)
			}
			if err := <-demoted; err != nil {
				t.Fatalf("demote the caller: %v", err)
			}
			if role, _ := membershipRole(t, env, org.ID, org.Admin); role != int(ownsandv1.Role_ROLE_MEMBER) {
				t.Fatalf("caller role after both commit = %d, want ROLE_MEMBER", role)
			}
		})
	}
}

// TestMemberCallerRoleReadStageFailure interrupts the pre-commit read of
// TestMemberChangeHoldsCallerLockThroughCommit. The read waits for a lock on
// memberships that another session holds until its deadline. The failure
// must name the stage and wrap the deadline, and the cleanup of both
// sessions must stay bounded and free the lock.
func TestMemberCallerRoleReadStageFailure(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")

	blocker := beginFixtureLock(t, env.DB.Pool)
	lockCtx, cancelLock := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancelLock()
	if _, err := blocker.Exec(lockCtx, "LOCK TABLE memberships IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	// The reader owns its connection, because a read that stops at a
	// deadline leaves a connection that the transaction cleanup of
	// beginFixtureLock cannot roll back.
	reader, err := pgx.ConnectConfig(lockCtx, env.DB.Pool.Config().ConnConfig)
	if err != nil {
		t.Fatal("connect the interrupted reader")
	}
	t.Cleanup(func() { closeFixtureLockConn(t, reader) })
	readerPID := reader.PgConn().PID()
	tx, err := reader.Begin(lockCtx)
	if err != nil {
		t.Fatal("begin the interrupted reader transaction")
	}

	readCtx, cancelRead := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancelRead()
	start := time.Now()
	_, err = readCallerRoleOnHolder(readCtx, tx, org.ID, org.Admin)
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("interrupted read took %v, want about 300ms", elapsed)
	}
	if err == nil || !errors.Is(err, context.DeadlineExceeded) || !strings.HasPrefix(err.Error(), callerRoleReadStage+": ") {
		t.Fatalf("interrupted read returned %v, want a %q error that wraps the deadline", err, callerRoleReadStage)
	}

	// Bounded cleanup: the interrupted session leaves PostgreSQL and the
	// blocker releases its lock, which lets an application read finish.
	finishFixtureLock(t, "roll back", blocker.Rollback)
	testenv.Eventually(t, "the interrupted reader to disconnect", func() bool {
		var count int
		if err := env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM pg_catalog.pg_stat_activity WHERE pid = $1", int32(readerPID)).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count == 0
	})
	appCtx, cancelApp := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancelApp()
	if role, err := readCallerRoleOnHolder(appCtx, env.DB.Pool, org.ID, org.Admin); err != nil || role != int(ownsandv1.Role_ROLE_ADMIN) {
		t.Fatalf("read after cleanup = %d, %v, want ROLE_ADMIN", role, err)
	}
}

// TestMemberChangeMutualAdmins runs two admins who change each other's
// membership at the same time, in both directions. Both lock the same two
// rows, so the lock order must not depend on which admin is the caller:
// a deadlock would fail one RPC with an internal error.
func TestMemberChangeMutualAdmins(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	other := "alice-admin-2"
	env.Join(org.ID, org.OwnerClient, other, ownsandv1.Role_ROLE_ADMIN)
	first, second := env.User(org.Admin), env.User(other)

	const rounds = 15
	for i := 0; i < rounds; i++ {
		start := make(chan struct{})
		run := func(c *testenv.Clients, target string) <-chan error {
			done := make(chan error, 1)
			go func() {
				<-start
				done <- memberChangeRPCs[0].call(t.Context(), c, org.ID, target)
			}()
			return done
		}
		a, b := run(first, other), run(second, org.Admin)
		close(start)
		for _, done := range []<-chan error{a, b} {
			if err := <-done; err != nil {
				t.Fatalf("round %d: mutual UpdateMemberRole = %v, want success", i, err)
			}
		}
	}
}
