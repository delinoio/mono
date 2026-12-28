// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
)

type RunArchive interface {
	Put(context.Context, string, []byte) error
	Get(context.Context, string, int) ([]byte, error)
}

func archiveKey(id string, digest []byte) string {
	return fmt.Sprintf("runs/%s/%x.json", id, digest)
}

func (s *Service) ArchiveRuns(ctx context.Context) {
	for ctx.Err() == nil {
		err := s.archiveNext(ctx)
		if err == nil {
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
			slog.WarnContext(ctx, "sandflow_archive_failed")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func (s *Service) archiveNext(ctx context.Context) error {
	// Commit the retry time before contacting R2. A crash leaves the original
	// bytes readable and a later attempt writes the same object.
	var id string
	var summary, state []byte
	var retry time.Time
	err := s.DB.Pool.QueryRow(ctx, `UPDATE runs SET archive_after=now()+interval '1 minute'
 WHERE run_id=(SELECT run_id FROM runs JOIN workflows USING(workflow_id)
 WHERE due_at IS NULL AND lease_id IS NULL AND archive_after<=now()
 AND (membership_id IS NOT NULL)=$1 ORDER BY archive_after,run_id LIMIT 1 FOR UPDATE OF runs SKIP LOCKED)
 RETURNING run_id::text,summary,state,archive_after`, s.Access != nil).Scan(&id, &summary, &state, &retry)
	if err != nil {
		return err
	}
	var run v1.Run
	if err := proto.Unmarshal(summary, &run); err != nil || run.RunId != id {
		return errors.New("invalid run summary")
	}
	switch run.Status {
	case v1.Status_STATUS_SUCCEEDED, v1.Status_STATUS_CANCELLED:
	case v1.Status_STATUS_PAUSED, v1.Status_STATUS_WAITING:
		_, err := s.DB.Pool.Exec(ctx, "UPDATE runs SET archive_after=NULL WHERE run_id=$1 AND archive_after=$2 AND summary=$3", id, retry, summary)
		return err
	default:
		return errors.New("unexpected run status")
	}

	sum := sha256.Sum256(state)
	key := archiveKey(id, sum[:])
	if err := s.Archive.Put(ctx, key, state); err != nil {
		slog.WarnContext(ctx, "sandflow_archive_upload_failed", "run_id", id)
		return err
	}
	// Confirm that this API can read the exact bytes before discarding the
	// database copy, including when the bucket has write-only credentials.
	stored, err := s.Archive.Get(ctx, key, len(state))
	if err != nil || !bytes.Equal(stored, state) {
		slog.WarnContext(ctx, "sandflow_archive_verification_failed", "run_id", id)
		return errors.New("archive verification failed")
	}
	var org *string
	if s.Access != nil {
		if !validID(run.OrganizationId) {
			return errors.New("invalid archive organization")
		}
		org = &run.OrganizationId
	}
	// Terminal runs are immutable. Fence late uploads against a newer claim.
	result, err := s.DB.Pool.Exec(ctx, `UPDATE runs SET state=NULL, archive_sha256=$3, archive_size=$4, archive_after=NULL, archive_organization_id=$6
 WHERE run_id=$1 AND archive_after=$2 AND due_at IS NULL AND lease_id IS NULL AND summary=$5`, id, retry, sum[:], len(state), summary, org)
	if err == nil && result.RowsAffected() == 1 {
		slog.InfoContext(ctx, "sandflow_run_archived", "run_id", id, "bytes", len(state))
	}
	return err
}
