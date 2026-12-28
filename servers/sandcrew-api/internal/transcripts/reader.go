// SPDX-License-Identifier: FSL-1.1-ALv2

package transcripts

import (
	"context"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protojson"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
)

// PageBytes bounds the encoded events of one page, because one event can have
// 4 MiB. A page always holds at least one event.
const PageBytes = 8 << 20

// Reader reads a transcript from the R2 chunks and then from the tail.
type Reader struct {
	DB    *db.DB
	Store ObjectStore
}

type chunkRef struct {
	First, Last uint64
	Key         string
	Size        int64
}
type tailRow struct {
	Sequence uint64
	Event    []byte
}

// Read returns at most limit events after the sequence, and whether more are
// stored. A committed flush moves events between the two places in one
// transaction, so both are read from one snapshot.
func (r *Reader) Read(ctx context.Context, session string, after uint64, limit int) (events []*pb.TranscriptEvent, more bool, err error) {
	var chunks []chunkRef
	var tail []tailRow
	var lastStored uint64
	err = pgx.BeginTxFunc(ctx, r.DB.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		// The byte and event limits alone do not tell whether an event is left
		// after the page, so read where the transcript ends.
		if err := tx.QueryRow(ctx, `SELECT coalesce(greatest(
 (SELECT last_sequence FROM transcript_chunks WHERE session_id=$1 ORDER BY first_sequence DESC LIMIT 1),
 (SELECT max(sequence) FROM transcript_tail WHERE session_id=$1)),0)`, session).Scan(&lastStored); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT first_sequence,last_sequence,object_key,size FROM transcript_chunks
 WHERE session_id=$1 AND last_sequence>$2 ORDER BY first_sequence LIMIT $3`, session, after, limit+1)
		if err != nil {
			return err
		}
		if chunks, err = pgx.CollectRows(rows, pgx.RowToStructByPos[chunkRef]); err != nil || len(chunks) > 0 && chunks[len(chunks)-1].Last > after+uint64(limit) {
			return err
		}
		// The window sum keeps rows that the page cannot hold in the database.
		rows, err = tx.Query(ctx, `SELECT sequence,event FROM (SELECT sequence,event,sum(size) OVER (ORDER BY sequence)-size AS before
 FROM (SELECT * FROM transcript_tail WHERE session_id=$1 AND sequence>$2 ORDER BY sequence LIMIT $3) t) p WHERE before<$4 ORDER BY sequence`, session, after, limit+1, PageBytes)
		if err != nil {
			return err
		}
		tail, err = pgx.CollectRows(rows, pgx.RowToStructByPos[tailRow])
		return err
	})
	if err != nil {
		return nil, false, err
	}
	next, size := after+1, int64(0)
	for _, c := range chunks {
		if size >= PageBytes || len(events) >= limit {
			return events, true, nil
		}
		data, err := r.Store.GetObject(ctx, c.Key)
		if err != nil {
			return nil, false, err
		}
		decoded, err := DecodeJSONL(data)
		if err != nil || len(decoded) == 0 || decoded[0].Sequence != c.First || decoded[len(decoded)-1].Sequence != c.Last || c.First > next {
			return nil, false, errEvent
		}
		size += c.Size
		decoded = decoded[next-c.First:]
		if room := limit - len(events); len(decoded) > room {
			return append(events, decoded[:room]...), true, nil
		}
		events = append(events, decoded...)
		next = c.Last + 1
	}
	for _, row := range tail {
		if row.Sequence != next {
			return nil, false, errEvent
		}
		if size >= PageBytes || len(events) >= limit {
			return events, true, nil
		}
		e := new(pb.TranscriptEvent)
		if protojson.Unmarshal(row.Event, e) != nil {
			return nil, false, errEvent
		}
		size += int64(len(row.Event))
		events = append(events, e)
		next++
	}
	return events, next <= lastStored, nil
}
