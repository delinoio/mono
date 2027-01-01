// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
)

type grantProjection struct {
	revision, name, owner, member string
	role                          pb.Role
}

func (p grantProjection) matches(g productaccess.Grant) bool {
	return p.member == g.MembershipID && p.role == sharedRole(g) && p.name == g.Name
}

// A concurrent projection can create the organization, apply the same rename
// or update another member. Refresh the grant before writing in those cases.
// A changed owner or caller membership can invalidate the original request.
func (p grantProjection) canRetry(before grantProjection, live productaccess.Grant) bool {
	if p.revision == "" || p.member != before.member || p.role != before.role {
		return false
	}
	if before.revision == "" {
		return p.name == live.Name && (!live.Owner || p.owner == "")
	}
	return p.owner == before.owner && (p.name == before.name || p.name == live.Name)
}

func readGrantProjection(ctx context.Context, q db.Querier, org, user string) (grantProjection, error) {
	var p grantProjection
	err := q.QueryRow(ctx, `SELECT o.xmin::text, o.name, COALESCE(owner.membership_id::text,''),
		COALESCE(caller.membership_id::text,''), COALESCE(caller.role,0)
		FROM organizations o
		LEFT JOIN memberships owner ON owner.organization_id=o.organization_id AND owner.role=$3
		LEFT JOIN memberships caller ON caller.organization_id=o.organization_id AND caller.user_id=$2
		WHERE o.organization_id=$1`, org, user, pb.Role_ROLE_OWNER).Scan(&p.revision, &p.name, &p.owner, &p.member, &p.role)
	if errors.Is(err, pgx.ErrNoRows) {
		return grantProjection{}, nil
	}
	return p, err
}

var errRetryGrantProjection = errors.New("concurrent organization projection")

// syncGrant maintains local foreign keys and initializes billing. A stored
// role never authorizes a request. Only changes take the organization lock.
func (s *Service) syncGrant(ctx context.Context, user string, g productaccess.Grant) (bool, error) {
	org := g.OrganizationID
	const maxProjectionAttempts = 4
	for range maxProjectionAttempts {
		before, err := readGrantProjection(ctx, s.DB.Pool, org, user)
		if err != nil || before.matches(g) {
			return false, err
		}
		live, err := s.liveGrant(ctx, user, org)
		if err != nil {
			return false, err
		}
		if g.MembershipID != live.MembershipID || sharedRole(g) != sharedRole(live) {
			return false, errUnavailable("organization access changed")
		}
		created, err := s.applyGrantProjection(ctx, user, before, live)
		if !errors.Is(err, errRetryGrantProjection) {
			return created, err
		}
	}
	return false, errUnavailable("organization access changed")
}

func (s *Service) applyGrantProjection(ctx context.Context, user string, before grantProjection, live productaccess.Grant) (bool, error) {
	org := live.OrganizationID
	var created, changed bool
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		if before.revision == "" {
			tag, err := tx.Exec(ctx, `INSERT INTO organizations(organization_id,name,create_time) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, org, live.Name, live.Created)
			if err != nil {
				return err
			}
			created = tag.RowsAffected() == 1
		}
		if created {
			if err := billing.InsertStatus(ctx, tx, org, s.now()); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO directory_organizations(organization_id,subject) VALUES($1,$2)`, org, user); err != nil {
				return err
			}
		} else {
			if err := lockOrganization(ctx, tx, org); err != nil {
				if connect.CodeOf(err) == connect.CodeNotFound {
					return errUnavailable("organization access changed")
				}
				return err
			}
			// Read after locking to include changes committed while the lock was pending.
			current, err := readGrantProjection(ctx, tx, org, user)
			if err != nil {
				return err
			}
			if current.matches(live) {
				return nil
			}
			if current != before {
				if current.canRetry(before, live) {
					return errRetryGrantProjection
				}
				return errUnavailable("organization access changed")
			}
			// Advance xmin on every projection write. A concurrent sync can
			// restore the same name and roles through successive updates.
			if _, err := tx.Exec(ctx, `UPDATE organizations SET name=$2 WHERE organization_id=$1`, org, live.Name); err != nil {
				return err
			}
		}
		if err := s.demoteOwner(ctx, tx, org, user, live.MembershipID, live.Owner); err != nil {
			return err
		}
		if err := s.removeFormerMember(ctx, tx, org, user, live.MembershipID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO memberships(organization_id,user_id,membership_id,role,join_time) VALUES($1,$2,$3,$4,now())
			ON CONFLICT(organization_id,user_id) DO UPDATE SET role=excluded.role`, org, user, live.MembershipID, sharedRole(live))
		changed = err == nil
		return err
	})
	if err == nil && changed {
		s.notify()
	}
	return created, err
}

// A new owner or a live check of the former owner can reveal a transfer.
func (s *Service) demoteOwner(ctx context.Context, tx pgx.Tx, org, user, member string, owner bool) error {
	_, err := tx.Exec(ctx, `UPDATE memberships SET role=$3 WHERE organization_id=$1 AND role=$2
		AND (($4 AND membership_id<>$5) OR (NOT $4 AND user_id=$6))`, org, pb.Role_ROLE_OWNER, pb.Role_ROLE_MEMBER, owner, member, user)
	return err
}

func (s *Service) removeFormerMember(ctx context.Context, tx pgx.Tx, org, user, current string) error {
	var old string
	err := tx.QueryRow(ctx, `DELETE FROM memberships WHERE organization_id=$1 AND user_id=$2 AND membership_id::text<>$3 RETURNING membership_id::text`, org, user, current).Scan(&old)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE enrollment_tokens SET revoke_time=now() WHERE organization_id=$1 AND membership_id=$2 AND use_time IS NULL AND revoke_time IS NULL`, org, old); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `UPDATE api_keys SET revoke_time=now() WHERE organization_id=$1 AND personal_membership_id=$2 AND revoke_time IS NULL RETURNING api_key_id::text`, org, old)
	if err != nil {
		return err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, key := range keys {
		if err := events.Write(ctx, tx, events.Event{Kind: events.KindAPIKeyRevoked, OrganizationID: org, APIKeyID: key}); err != nil {
			return err
		}
	}
	return events.Write(ctx, tx, events.Event{Kind: events.KindMembershipEnded, OrganizationID: org, UserID: user})
}

func (s *Service) reconcileMember(ctx context.Context) error {
	var org, user, member string
	var role pb.Role
	err := s.DB.Pool.QueryRow(ctx, `UPDATE memberships SET check_after=now()+interval '1 minute' WHERE membership_id=(
		SELECT membership_id FROM memberships WHERE check_after<=now() ORDER BY check_after LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING organization_id::text,user_id,membership_id::text,role`).Scan(&org, &user, &member, &role)
	if err != nil {
		return err
	}
	state, err := s.Directory.Membership(ctx, user, org)
	if err != nil {
		return err
	}
	if state.OrganizationDeleted {
		return s.deleteShared(ctx, org)
	}
	if state.ID == member {
		if role != pb.Role_ROLE_OWNER {
			return nil
		}
		g, err := s.Directory.Check(ctx, user, org)
		if err != nil && !errors.Is(err, productaccess.ErrDenied) {
			return err
		}
		if err == nil && g.Owner {
			return nil
		}
	}
	err = s.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := lockOrganization(ctx, tx, org); err != nil {
			return err
		}
		var same bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM memberships WHERE organization_id=$1 AND user_id=$2 AND membership_id=$3 AND role=$4)`, org, user, member, role).Scan(&same); err != nil || !same {
			return err
		}
		if err := s.demoteOwner(ctx, tx, org, user, member, false); err != nil {
			return err
		}
		return s.removeFormerMember(ctx, tx, org, user, state.ID)
	})
	if err == nil {
		s.notify()
	}
	return err
}

func (s *Service) deleteShared(ctx context.Context, org string) error {
	_, err := (OrganizationHandler{Service: s}).deleteOrganization(ctx, org, true)
	return err
}

func (s *Service) reconcileEmpty(ctx context.Context) error {
	var org, user string
	err := s.DB.Pool.QueryRow(ctx, `UPDATE directory_organizations SET check_after=now()+interval '1 minute' WHERE organization_id=(
		SELECT organization_id FROM directory_organizations d WHERE check_after<=now()
		AND NOT EXISTS(SELECT 1 FROM memberships WHERE organization_id=d.organization_id)
		ORDER BY check_after LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING organization_id::text,subject`).Scan(&org, &user)
	if err != nil {
		return err
	}
	state, err := s.Directory.Membership(ctx, user, org)
	if err == nil && state.OrganizationDeleted {
		return s.deleteShared(ctx, org)
	}
	return err
}

func (s *Service) activate(ctx context.Context) error {
	var org, member string
	var retryAt time.Time
	err := s.DB.Pool.QueryRow(ctx, `UPDATE ownsand_activations SET retry_at=now()+interval '30 seconds'
		WHERE (organization_id,membership_id)=(
			SELECT organization_id,membership_id FROM ownsand_activations
			WHERE retry_at<=now() ORDER BY retry_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING organization_id::text,membership_id::text,retry_at`).Scan(&org, &member, &retryAt)
	if err != nil {
		return err
	}
	if err = s.Directory.Activate(ctx, org, member); errors.Is(err, productaccess.ErrDenied) {
		// Another enrollment for this membership resets retry_at while the RPC is in flight.
		_, err = s.DB.Pool.Exec(ctx, `DELETE FROM ownsand_activations
			WHERE organization_id=$1 AND membership_id=$2 AND retry_at=$3`, org, member, retryAt)
		return err
	} else if err != nil {
		return err
	}
	// Accounts records one activation per organization, regardless of who enrolled.
	_, err = s.DB.Pool.Exec(ctx, `UPDATE ownsand_activations SET retry_at=NULL WHERE organization_id=$1`, org)
	return err
}

func (s *Service) DirectoryWorker(ctx context.Context) {
	for ctx.Err() == nil {
		idle := true
		for _, step := range []func(context.Context) error{s.activate, s.reconcileMember, s.reconcileEmpty, s.reconcileSandboxAccess} {
			if !s.Lease.Held() {
				break
			}
			attempt, cancel := context.WithTimeout(ctx, 15*time.Second)
			err := step(attempt)
			cancel()
			if err == nil {
				idle = false
			} else if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
				s.Logger.WarnContext(ctx, "ownsand_directory_sync_failed", slog.Any("error", err))
			}
		}
		if idle {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}
}

// A delegated caller cannot delete after the acting user loses access. OwnSand
// retains the original membership independently of the caller and its session.
func (s *Service) reconcileSandboxAccess(ctx context.Context) error {
	var id, org, user, member string
	var deleting bool
	err := s.DB.Pool.QueryRow(ctx, `UPDATE sandboxes SET access_check_after=now()+interval '1 minute'
		WHERE sandbox_id=(SELECT sandbox_id FROM sandboxes
			WHERE lifetime_membership_id IS NOT NULL AND end_time IS NULL AND access_check_after<=now()
			ORDER BY access_check_after LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING sandbox_id::text,organization_id::text,created_by_id,lifetime_membership_id::text,delete_pending`).Scan(&id, &org, &user, &member, &deleting)
	if err != nil {
		return err
	}
	// Retry a committed delete even after an agent error or access restoration.
	if !deleting {
		g, err := s.liveGrant(ctx, user, org)
		if err != nil && connect.CodeOf(err) != connect.CodeNotFound {
			return err
		}
		if err == nil && g.MembershipID == member {
			return nil
		}
	}
	err = s.DB.InTx(ctx, func(tx pgx.Tx) error {
		sb, err := loadSandbox(ctx, tx, org, id, true)
		if err != nil || isTerminal(sb.AgentState) {
			return err
		}
		return s.requestSandboxDelete(ctx, tx, sb, auth.SystemPrincipal)
	})
	if err == nil {
		s.notify()
	}
	return err
}
