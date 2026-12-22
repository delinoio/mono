// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"fmt"
	"maps"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestAdminsRemoveEachOtherConcurrently(t *testing.T) {
	t.Parallel()
	testConcurrentAdminMembershipChanges(t, [2]bool{true, true})
}

func TestAdminsDemoteEachOtherConcurrently(t *testing.T) {
	t.Parallel()
	testConcurrentAdminMembershipChanges(t, [2]bool{})
}

func TestAdminRemoveAndDemoteConcurrently(t *testing.T) {
	t.Parallel()
	testConcurrentAdminMembershipChanges(t, [2]bool{true, false})
}

func testConcurrentAdminMembershipChanges(t *testing.T, removes [2]bool) {
	t.Helper()
	env := testenv.New(t, testenv.WithPoolCapacityAtLeast(t, lockHolderPoolCapacity))
	org := env.NewOrg("owner")
	admins := [2]string{org.Admin, "second-admin"}
	env.Join(org.ID, org.Owner, admins[1], sandrunv1.Role_ROLE_ADMIN)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	holder := holdTx(t, env, "SELECT 1 FROM organizations WHERE organization_id = $1 FOR UPDATE", org.ID)
	run := func(i int) *stagedCall[struct{}] {
		target := admins[1-i]
		if removes[i] {
			return startStagedCall(ctx, fmt.Sprintf("RemoveMember by %s", admins[i]), func(ctx context.Context) (struct{}, error) {
				_, err := env.User(admins[i]).Member.RemoveMember(ctx, connect.NewRequest(&sandrunv1.RemoveMemberRequest{
					OrganizationId: org.ID, UserId: target,
				}))
				return struct{}{}, err
			})
		}
		return startStagedCall(ctx, fmt.Sprintf("UpdateMemberRole by %s", admins[i]), func(ctx context.Context) (struct{}, error) {
			_, err := env.User(admins[i]).Member.UpdateMemberRole(ctx, connect.NewRequest(&sandrunv1.UpdateMemberRoleRequest{
				OrganizationId: org.ID, UserId: target, Role: sandrunv1.Role_ROLE_MEMBER,
			}))
			return struct{}{}, err
		})
	}
	// Both requests must pass their initial authorization before either can write. Each wait
	// also watches the started requests, so a request that returns early is reported with its
	// own result and not as a missing lock observation.
	const orgLock = "SELECT 1 FROM organizations WHERE organization_id = $1 FOR KEY SHARE"
	first := run(0)
	firstPID := waitForLockWaiterOrResult(t, ctx, env, holder, lockWait{blockerPID: holder.pid, queryPrefix: orgLock},
		"first membership request staging", first)
	second := run(1)
	waitForLockWaiterOrResult(t, ctx, env, holder, lockWait{blockerPID: holder.pid, queryPrefix: orgLock, excludeWaiterPID: firstPID},
		"second membership request staging", first, second)
	holder.commit()

	_, firstErr := first.wait()
	_, secondErr := second.wait()
	results := [2]error{firstErr, secondErr}
	if (results[0] == nil) == (results[1] == nil) {
		t.Fatalf("want one successful change, got %v and %v", results[0], results[1])
	}
	winner := 0
	if results[0] != nil {
		winner = 1
	}
	loser := 1 - winner
	wantError := connect.CodePermissionDenied
	wantAction := sandrunv1.AuditAction_AUDIT_ACTION_MEMBER_ROLE_CHANGED
	wantRoles := map[string]sandrunv1.Role{
		org.Owner: sandrunv1.Role_ROLE_OWNER, org.Member: sandrunv1.Role_ROLE_MEMBER,
		admins[winner]: sandrunv1.Role_ROLE_ADMIN,
	}
	if removes[winner] {
		wantError = connect.CodeNotFound
		wantAction = sandrunv1.AuditAction_AUDIT_ACTION_MEMBER_REMOVED
	} else {
		wantRoles[admins[loser]] = sandrunv1.Role_ROLE_MEMBER
	}
	wantCode(t, "losing membership change", results[loser], wantError)

	members, err := env.User(org.Owner).Member.ListMembers(ctx, connect.NewRequest(&sandrunv1.ListMembersRequest{
		OrganizationId: org.ID,
	}))
	if err != nil {
		t.Fatal(err)
	}
	roles := make(map[string]sandrunv1.Role, len(members.Msg.GetMembers()))
	for _, member := range members.Msg.GetMembers() {
		roles[member.GetUserId()] = member.GetRole()
	}
	if !maps.Equal(roles, wantRoles) {
		t.Fatalf("membership roles = %v, want %v", roles, wantRoles)
	}

	rows, err := env.DB.Pool.Query(ctx, `SELECT action, actor_user_id, subject_user_id
		FROM audit_events WHERE organization_id = $1 AND action IN ($2, $3)`, org.ID,
		sandrunv1.AuditAction_AUDIT_ACTION_MEMBER_REMOVED, sandrunv1.AuditAction_AUDIT_ACTION_MEMBER_ROLE_CHANGED)
	if err != nil {
		t.Fatal(err)
	}
	type event struct {
		Action  sandrunv1.AuditAction
		Actor   string
		Subject string
	}
	events, err := pgx.CollectRows(rows, pgx.RowToStructByPos[event])
	if err != nil {
		t.Fatal(err)
	}
	wantEvent := event{Action: wantAction, Actor: admins[winner], Subject: admins[loser]}
	if len(events) != 1 || events[0] != wantEvent {
		t.Fatalf("membership audit events = %v, want [%v]", events, wantEvent)
	}
	t.Logf("winning event %s, losing code %s", wantAction, wantError)
}
