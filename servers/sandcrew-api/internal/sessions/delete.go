// SPDX-License-Identifier: FSL-1.1-ALv2

package sessions

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/sandcrew-api/internal/events"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
)

// Delete deletes the dev session, then the session with its transcript in one
// transaction, and then the objects of the committed chunks. A trigger queues
// every object key in that transaction, so a failed object deletion only
// leaves work for the sweeper.
func (s *Service) Delete(ctx context.Context, cur *Session) error {
	ctx = sandrun.WithOrigin(ctx, cur.Runtime.OriginClientID)
	if !Terminal(cur.DevState) {
		if err := s.deleteDev(ctx, cur.ExecutorKind, cur.OwnerUserID, cur.OrganizationID, cur.DevSessionID); err != nil {
			return Upstream(err)
		}
	}
	var keys []string
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "SELECT 1 FROM sessions WHERE session_id=$1 FOR UPDATE", cur.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrGone
		}
		rows, err := tx.Query(ctx, "SELECT object_key FROM transcript_chunks WHERE session_id=$1", cur.ID)
		if err != nil {
			return err
		}
		if keys, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM sessions WHERE session_id=$1", cur.ID); err != nil {
			return err
		}
		return events.Send(ctx, tx, events.Change{SessionID: cur.ID, OrganizationID: cur.OrganizationID, Metadata: true, Deleted: true})
	})
	if err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	s.Log.InfoContext(ctx, "session_deleted", append(cur.Attrs(), "chunks", len(keys))...)
	for _, key := range keys {
		err := s.Uploader.Store.DeleteObject(ctx, key)
		if err == nil {
			_, err = s.DB.Pool.Exec(ctx, "DELETE FROM pending_object_deletions WHERE object_key=$1", key)
		}
		if err != nil {
			s.Log.WarnContext(ctx, "transcript_object_delete_failed", "session_id", cur.ID)
		}
	}
	return nil
}

// DeleteAll deletes every session of a user who left the organization. SandRun
// ended the dev sessions of that user, so its not_found counts as done.
func (s *Service) DeleteAll(ctx context.Context, org, user string) (int, error) {
	list, err := s.Query(ctx, "organization_id=$1 AND owner_user_id=$2 ORDER BY session_id", org, user)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, cur := range list {
		if err := s.Delete(ctx, cur); err != nil && !errors.Is(err, ErrGone) {
			return count, err
		}
		count++
	}
	return count, nil
}
