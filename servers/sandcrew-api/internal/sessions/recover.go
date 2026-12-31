// SPDX-License-Identifier: FSL-1.1-ALv2

package sessions

import (
	"context"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"

	"github.com/delinoio/mono/internal/backoff"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/membership"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/metrics"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
)

func (s *Service) resolved(ctx context.Context, i *intent, result metrics.CreationResult, dev string) {
	attrs := []any{"organization_id", i.OrganizationID, "user_id", i.UserID, "session_id", i.SessionID, "phase", string(i.Phase),
		"result", [...]string{"ADOPTED", "NOT_CREATED", "CLEANED_UP", "MEMBER_LEFT"}[result]}
	if dev != "" {
		attrs = append(attrs, "dev_session_id", dev)
	}
	s.Log.InfoContext(ctx, "session_creation_resolved", attrs...)
	s.Metrics.CreationRecovery(ctx, result)
}

// resolve finishes an interrupted creation. The caller holds the advisory lock
// of the intent. It returns the adopted session, or nil when no intent is left.
func (s *Service) resolve(ctx context.Context, id string) (*Session, error) {
	i, err := s.loadIntent(ctx, "session_id=$1", id)
	if err != nil || i == nil {
		return nil, err
	}
	ctx = sandrun.WithOrigin(ctx, i.Request.OriginClientID)
	if i.Phase == phaseCleanup {
		if s.cleanup(ctx, i) != nil {
			return nil, errCreating
		}
		return nil, nil
	}
	if i.Request.kind() == attach {
		// GetSandbox has no side effects. A retry can validate the attachment anew.
		return nil, s.dropIntent(ctx, i, metrics.NotCreated)
	}
	if !i.Attempted {
		// SandCrew never called CreateDevSession, so nothing is left to find.
		tag, err := s.DB.Pool.Exec(ctx, "DELETE FROM session_creation_intents WHERE session_id=$1 AND phase='PENDING' AND attempted_at IS NULL", id)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 1 {
			s.resolved(ctx, i, metrics.NotCreated, "")
			return nil, nil
		}
		return s.resolve(ctx, id)
	}
	if !i.Settled {
		return nil, errCreating
	}
	if i.Retired {
		return nil, s.cleanupRetired(ctx, i)
	}
	if i.Request.MembershipID == "" {
		return nil, membership.ErrNotMember
	}
	if _, err := s.Directory.Require(ctx, i.UserID, i.OrganizationID, i.Request.OriginClientID, i.Request.MembershipID, membership.Member); err != nil {
		return nil, err
	}
	dev, err := s.findDev(ctx, i)
	if err != nil {
		if sandrun.Code(err) == connect.CodeNotFound {
			return nil, s.dropIntent(ctx, i, metrics.MemberLeft)
		}
		return nil, errCreating
	}
	if dev == nil {
		return nil, s.dropIntent(ctx, i, metrics.NotCreated)
	}
	session, err := s.commit(ctx, i, dev)
	if err == nil {
		s.resolved(ctx, i, metrics.Adopted, dev.DevSessionId)
	}
	return session, err
}

// cleanupRetired settles an intent of an ended membership. An ended membership
// does not show that SandRun deleted the dev session that a lost reply may
// have created, so the intent stays until the exact dev session is found and
// deleted or SandRun shows that none exists. It checks no membership and never
// adopts the dev session. A failure keeps the row, and the recovery job retries.
func (s *Service) cleanupRetired(ctx context.Context, i *intent) error {
	dev, err := s.findDev(ctx, i)
	if err != nil {
		if sandrun.Code(err) == connect.CodeNotFound {
			// SandRun no longer knows the user or the organization, and ended the dev
			// sessions of the user with the membership.
			return s.dropIntent(ctx, i, metrics.MemberLeft)
		}
		s.Log.WarnContext(ctx, "retired_session_creation_unresolved", "session_id", i.SessionID, "organization_id", i.OrganizationID, "user_id", i.UserID)
		return errCreating
	}
	if dev == nil {
		return s.dropIntent(ctx, i, metrics.NotCreated)
	}
	if err := s.deleteDev(ctx, i.Request.kind(), i.UserID, i.OrganizationID, dev.DevSessionId); err != nil {
		s.Log.WarnContext(ctx, "retired_session_creation_unresolved", "session_id", i.SessionID, "organization_id", i.OrganizationID, "user_id", i.UserID, "dev_session_id", dev.DevSessionId)
		return errCreating
	}
	return s.dropIntent(ctx, i, metrics.CleanedUp)
}

func (s *Service) dropIntent(ctx context.Context, i *intent, result metrics.CreationResult) error {
	tag, err := s.DB.Pool.Exec(ctx, "DELETE FROM session_creation_intents WHERE session_id=$1 AND phase='PENDING'", i.SessionID)
	if err == nil && tag.RowsAffected() == 1 {
		s.resolved(ctx, i, result, "")
	}
	return err
}

// findDev looks for the dev session of the intent by its exact label, because
// SandRun has no label filter.
func (s *Service) findDev(ctx context.Context, i *intent) (*sandrunv1.DevSession, error) {
	if i.Request.kind() == direct {
		return s.findSandbox(ctx, i)
	}
	req := &sandrunv1.ListDevSessionsRequest{OrganizationId: i.OrganizationID, PageSize: 200, RunnerProfileId: i.Request.RunnerProfileID, IncludeEnded: true,
		Owner: &sandrunv1.ListDevSessionsRequest_OwnedByCaller{OwnedByCaller: true}}
	for {
		res, err := s.SandRun.ListDevSessions(ctx, i.UserID, req)
		if err != nil {
			return nil, err
		}
		for _, d := range res.DevSessions {
			if d.Label == devLabel(i.SessionID) && d.RunnerProfileId == i.Request.RunnerProfileID {
				return d, nil
			}
		}
		if req.PageToken = res.NextPageToken; req.PageToken == "" {
			return nil, nil
		}
	}
}

// cleanup deletes the dev session of a creation that cannot commit.
func (s *Service) cleanup(ctx context.Context, i *intent) error {
	if err := s.deleteDev(ctx, i.Request.kind(), i.UserID, i.OrganizationID, *i.DevSessionID); err != nil {
		return err
	}
	tag, err := s.DB.Pool.Exec(ctx, "DELETE FROM session_creation_intents WHERE session_id=$1 AND phase='CLEANUP'", i.SessionID)
	if err == nil && tag.RowsAffected() == 1 {
		s.resolved(ctx, i, metrics.CleanedUp, *i.DevSessionID)
	}
	return err
}

// RecoverIntents is one run of the lease holder's recovery job. It skips an
// intent whose call still runs.
func (s *Service) RecoverIntents(ctx context.Context) error {
	rows, err := s.DB.Pool.Query(ctx, `SELECT session_id::text,phase FROM session_creation_intents
 WHERE phase='CLEANUP' OR attempted_at IS NULL OR attempted_at<=clock_timestamp()-make_interval(secs=>$1) ORDER BY created_at`, settleSeconds)
	if err != nil {
		return err
	}
	type due struct {
		ID    string
		Phase phase
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[due])
	if err != nil {
		return err
	}
	var group errgroup.Group
	group.SetLimit(10)
	for _, d := range list {
		group.Go(func() error {
			delay := backoff.Backoff{Min: s.Timing.BackoffMin, Max: s.Timing.BackoffMax}
			// A failed deletion of a dev session is retried within the run, and
			// the next run continues.
			for until := time.Now().Add(s.Timing.BackoffMax / 2); ; {
				_, err := s.DB.WithSessionLock(ctx, d.ID, func(*pgx.Conn) error { _, err := s.resolve(ctx, d.ID); return err })
				if err == nil || ctx.Err() != nil {
					return ctx.Err()
				}
				if d.Phase != phaseCleanup || time.Now().After(until) {
					s.Log.WarnContext(ctx, "session_creation_unresolved", "session_id", d.ID, "phase", string(d.Phase))
					return nil
				}
				if err := backoff.Sleep(ctx, delay.Next()); err != nil {
					return err
				}
			}
		})
	}
	return group.Wait()
}
