// SPDX-License-Identifier: FSL-1.1-ALv2

package transcripts

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/internal/backoff"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
	"github.com/jackc/pgx/v5"
)

type ChunkUploader struct {
	DB        *db.DB
	Store     ObjectStore
	OnFailure func(context.Context)
}
type upload struct {
	id, key     string
	first, last uint64
	data        bytes.Buffer
}

// Interrupted returns the sessions to revisit on lease acquisition, including
// ended sessions whose last flush stopped between recording and committing.
func (u *ChunkUploader) Interrupted(ctx context.Context) ([]string, error) {
	rows, err := u.DB.Pool.Query(ctx, "SELECT DISTINCT session_id::text FROM transcript_uploads")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// Drain retries failed attempts with fresh keys while the lease is held.
func (u *ChunkUploader) Drain(ctx context.Context, session string) error {
	delay := backoff.Backoff{Min: time.Second, Max: time.Minute}
	for ctx.Err() == nil {
		more, err := u.Flush(ctx, session)
		if err != nil {
			slog.WarnContext(ctx, "transcript_flush_failed", "session_id", session)
			if err := backoff.Sleep(ctx, max(time.Second, delay.Next())); err != nil {
				return err
			}
			continue
		}
		if !more {
			return nil
		}
		delay.Reset()
	}
	return ctx.Err()
}

// Flush moves one contiguous prefix. More reports whether another batch
// might be ready. The caller retries failed attempts with a fresh upload ID.
func (u *ChunkUploader) Flush(ctx context.Context, session string) (more bool, err error) {
	defer func() {
		if err != nil && u.OnFailure != nil {
			u.OnFailure(ctx)
		}
	}()
	attempt, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	a, err := u.record(attempt, session)
	if err != nil || a.id == "" {
		return false, err
	}
	if err = attempt.Err(); err != nil {
		return false, err
	}
	if err = u.Store.PutObject(attempt, a.key, a.data.Bytes()); err != nil {
		return false, err
	}
	cancel()
	if err = u.commit(ctx, session, a); err != nil {
		return false, err
	}
	return a.data.Len() >= FlushBytes || a.last-a.first+1 >= FlushEvents, nil
}
func lockSession(ctx context.Context, tx pgx.Tx, id string) (string, error) {
	var org string
	err := tx.QueryRow(ctx, "SELECT organization_id::text FROM sessions WHERE session_id=$1 FOR UPDATE", id).Scan(&org)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return org, err
}
func (u *ChunkUploader) record(ctx context.Context, session string) (upload, error) {
	var a upload
	err := u.DB.InTx(ctx, func(tx pgx.Tx) error {
		org, err := lockSession(ctx, tx, session)
		if err != nil || org == "" {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT sequence,event FROM transcript_tail WHERE session_id=$1 ORDER BY sequence LIMIT $2`, session, FlushEvents)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var seq uint64
			var line []byte
			if err := rows.Scan(&seq, &line); err != nil {
				return err
			}
			if a.first == 0 {
				a.first = seq
			} else if seq != a.last+1 {
				return errEvent
			}
			a.last = seq
			line = bytes.TrimSuffix(line, []byte{'\n'})
			a.data.Write(line)
			a.data.WriteByte('\n')
			if a.data.Len() >= FlushBytes {
				break
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if a.first == 0 {
			return nil
		}
		events, err := DecodeJSONL(a.data.Bytes())
		if err != nil || a.data.Len() > maxChunk || len(events) != int(a.last-a.first+1) || events[0].Sequence != a.first {
			return errEvent
		}
		a.id, err = uuidv7.NewString()
		if err != nil {
			return err
		}
		a.key = ObjectKey(org, session, a.first, a.last, a.id)
		_, err = tx.Exec(ctx, `INSERT INTO transcript_uploads(upload_id,session_id,first_sequence,last_sequence,object_key,size)
 VALUES ($1,$2,$3,$4,$5,$6)`, a.id, session, a.first, a.last, a.key, a.data.Len())
		return err
	})
	return a, err
}
func (u *ChunkUploader) commit(ctx context.Context, session string, a upload) error {
	committed := false
	err := u.DB.InTx(ctx, func(tx pgx.Tx) error {
		org, err := lockSession(ctx, tx, session)
		if err != nil || org == "" {
			return err
		}
		tag, err := tx.Exec(ctx, `WITH own AS (
 DELETE FROM transcript_uploads WHERE upload_id=$1 AND session_id=$2 RETURNING *)
 INSERT INTO transcript_chunks(chunk_id,session_id,first_sequence,last_sequence,object_key,size)
 SELECT upload_id,session_id,first_sequence,last_sequence,object_key,size FROM own`, a.id, session)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if _, err = tx.Exec(ctx, "DELETE FROM transcript_tail WHERE session_id=$1 AND sequence BETWEEN $2 AND $3", session, a.first, a.last); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `WITH superseded AS (
 DELETE FROM transcript_uploads WHERE session_id=$1 AND last_sequence >= $2 AND first_sequence <= $3
 RETURNING object_key,attempted_at)
 INSERT INTO pending_object_deletions(object_key,not_before)
 SELECT object_key,attempted_at+interval '60 seconds' FROM superseded`, session, a.first, a.last)
		committed = err == nil
		return err
	})
	if err == nil && committed {
		slog.InfoContext(ctx, "transcript_flushed", "session_id", session, "first_sequence", a.first, "last_sequence", a.last, "size", a.data.Len())
	}
	return err
}

// Sweep takes a snapshot of due keys, releasing the connection before R2 I/O.
// Failed keys stay queued and move behind unattempted work.
func (u *ChunkUploader) Sweep(ctx context.Context) error {
	rows, err := u.DB.Pool.Query(ctx, `SELECT object_key FROM pending_object_deletions
 WHERE not_before<=now() ORDER BY attempts,not_before LIMIT 500`)
	if err != nil {
		return err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	var failed error
	for _, key := range keys {
		if err := u.Store.DeleteObject(ctx, key); err != nil {
			failed = err
			if _, err = u.DB.Pool.Exec(ctx, "UPDATE pending_object_deletions SET attempts=attempts+1 WHERE object_key=$1", key); err != nil {
				return err
			}
			continue
		}
		if _, err = u.DB.Pool.Exec(ctx, "DELETE FROM pending_object_deletions WHERE object_key=$1", key); err != nil {
			return err
		}
	}
	return failed
}
