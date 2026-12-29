// SPDX-License-Identifier: FSL-1.1-ALv2

package memory

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/lino-api/internal/db"
)

// Update atomically replaces the title, user note and all incident links.
// A stale or foreign target must leave the previous state intact.
func (s *Store) Update(ctx context.Context, owner, id, title, text string, relatedIDs []string) (Evidence, error) {
	if !uuidv7.Valid(id) || !validText(title, maxTitleBytes) || !validText(text, maxTextBytes) || !validIDs(relatedIDs, id) {
		return Evidence{}, ErrInvalid
	}
	var item Evidence
	err := s.write(ctx, owner, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE lino_memories SET title=$3,user_note=$4,
			inference=CASE WHEN user_note=$4 THEN inference ELSE '' END,
			updated_at=statement_timestamp() WHERE owner_id=$1 AND memory_id=$2`, owner, id, title, text)
		if err != nil {
			return db.WrapError(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		_, err = tx.Exec(ctx, `DELETE FROM lino_memory_links WHERE owner_id=$1 AND (first_id=$2 OR second_id=$2)`, owner, id)
		if err != nil {
			return db.WrapError(err)
		}
		if len(relatedIDs) != 0 {
			if err := link(ctx, tx, owner, id, relatedIDs); err != nil {
				return err
			}
		}
		return memoryScanError(item.scan(tx.QueryRow(ctx, selectOne, owner, id)))
	})
	if err != nil {
		return Evidence{}, err
	}
	return item, nil
}

func link(ctx context.Context, tx pgx.Tx, owner, id string, relatedIDs []string) error {
	var count int
	if err := tx.QueryRow(ctx, countOwned, owner, relatedIDs).Scan(&count); err != nil {
		return db.WrapError(err)
	}
	if count != len(relatedIDs) {
		return ErrNotFound
	}
	// After removal of the previous edges, even a neighbor at the limit
	// has room for an existing link. Reject the whole edit if any new
	// endpoint would exceed the same bound.
	tag, err := tx.Exec(ctx, `INSERT INTO lino_memory_links (owner_id,first_id,second_id)
		SELECT $1,least($2::uuid,other),greatest($2::uuid,other)
		FROM unnest($3::text[]::uuid[]) AS target(other)
		WHERE (SELECT count(*) FROM lino_memory_links l WHERE l.owner_id=$1
			AND (l.first_id=other OR l.second_id=other)) < $4`, owner, id, relatedIDs, maxLinks)
	if err != nil {
		return db.WrapError(err)
	}
	if tag.RowsAffected() != int64(len(relatedIDs)) {
		return ErrInvalid
	}
	return nil
}
