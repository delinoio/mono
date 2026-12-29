// SPDX-License-Identifier: FSL-1.1-ALv2

package memory

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/lino-api/internal/db"
)

// Keep the original bytes out of all list and prompt queries. The two edge
// directions share one row, including when one endpoint is deleted.
const fields = `m.memory_id::text,m.title,m.original,m.user_note,m.inference,m.source_url,
	m.file_name,m.mime_type,m.excerpt,m.extracted_text,octet_length(m.content),m.generated,m.created_at,m.updated_at,
	ARRAY(SELECT CASE WHEN l.first_id=m.memory_id THEN l.second_id ELSE l.first_id END::text
		FROM lino_memory_links l WHERE l.owner_id=m.owner_id
		AND (l.first_id=m.memory_id OR l.second_id=m.memory_id) ORDER BY 1)`

const selectOne = "SELECT " + fields + " FROM lino_memories m WHERE m.owner_id=$1 AND m.memory_id=$2"

func (m *Evidence) scan(row pgx.Row, extra ...any) error {
	dest := []any{&m.ID, &m.Title, &m.Original, &m.UserNote, &m.Inference, &m.SourceURL,
		&m.Name, &m.MIME, &m.Excerpt, &m.ExtractedText, &m.Size, &m.Generated, &m.CreatedAt, &m.UpdatedAt, &m.RelatedIDs}
	err := row.Scan(append(dest, extra...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// ContentSize checks ownership and returns the size without fetching any
// original bytes. The original is immutable for the life of the memory ID.
func (s *Store) ContentSize(ctx context.Context, owner, id string) (int64, error) {
	if !validOwner(owner) || !uuidv7.Valid(id) {
		return 0, ErrInvalid
	}
	var size int64
	err := s.db.QueryRow(ctx, "SELECT octet_length(content) FROM lino_memories WHERE owner_id=$1 AND memory_id=$2", owner, id).Scan(&size)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	return size, db.WrapError(err)
}

func (s *Store) Get(ctx context.Context, owner, id string) (Evidence, []byte, error) {
	if !validOwner(owner) || !uuidv7.Valid(id) {
		return Evidence{}, nil, ErrInvalid
	}
	var item Evidence
	var content []byte
	err := item.scan(s.db.QueryRow(ctx, "SELECT "+fields+`,m.content FROM lino_memories m
		WHERE m.owner_id=$1 AND m.memory_id=$2`, owner, id), &content)
	if err != nil {
		return Evidence{}, nil, memoryScanError(err)
	}
	return item, content, nil
}

func validIDs(ids []string, exclude string) bool {
	if len(ids) > maxLinks {
		return false
	}
	seen := map[string]bool{strings.ToLower(exclude): true}
	for _, id := range ids {
		id = strings.ToLower(id)
		if seen[id] || !uuidv7.Valid(id) {
			return false
		}
		seen[id] = true
	}
	return true
}

const countOwned = "SELECT count(*) FROM lino_memories WHERE owner_id=$1 AND memory_id=ANY($2::text[]::uuid[])"

func (s *Store) Exists(ctx context.Context, owner string, ids []string) (bool, error) {
	if !validOwner(owner) || !validIDs(ids, "") {
		return false, ErrInvalid
	}
	if len(ids) == 0 {
		return true, nil
	}
	var count int
	err := s.db.QueryRow(ctx, countOwned, owner, ids).Scan(&count)
	return count == len(ids), db.WrapError(err)
}

func (s *Store) ContextByIDs(ctx context.Context, owner string, ids []string) ([]Evidence, error) {
	if !validOwner(owner) || !validIDs(ids, "") {
		return nil, ErrInvalid
	}
	if len(ids) == 0 {
		return nil, nil
	}
	items, err := s.query(ctx, "SELECT "+fields+`,'' FROM lino_memories m
		JOIN unnest($2::text[]::uuid[]) WITH ORDINALITY AS wanted(id,n) ON wanted.id=m.memory_id
		WHERE m.owner_id=$1 ORDER BY wanted.n`, owner, ids)
	if err == nil && len(items) != len(ids) {
		return nil, ErrNotFound
	}
	return items, err
}

func (s *Store) query(ctx context.Context, sql string, args ...any) ([]Evidence, error) {
	rows, err := s.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, db.WrapError(err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Evidence, error) {
		var m Evidence
		err := m.scan(row, &m.Match)
		return m, err
	})
	return items, memoryScanError(err)
}

func memoryScanError(err error) error {
	if errors.Is(err, ErrNotFound) {
		return err
	}
	return db.WrapError(err)
}

// clues splits mixed-script words so a Latin project name followed by a
// Korean particle still matches the name by itself. Keep a punctuation-only
// clue literal, and count repeated words only once.
func clues(query string) []string {
	var terms []string
	add := func(term string) {
		if term != "" && len(terms) < 16 && !slices.Contains(terms, term) {
			terms = append(terms, term)
		}
	}
	q := strings.ToLower(strings.TrimSpace(query))
	start := -1
	latin := false
	for i, r := range q {
		word := unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r)
		isLatin := unicode.Is(unicode.Latin, r)
		if start >= 0 && (!word || (unicode.IsLetter(r) && isLatin != latin)) {
			add(q[start:i])
			start = -1
		}
		if word && start < 0 {
			start, latin = i, isLatin
		}
	}
	if start >= 0 {
		add(q[start:])
	}
	if len(terms) == 0 {
		add(q)
	}
	return terms
}

// Match substrings literally, including in scripts without spaces. Count
// each clue only once even when the same words occur in several fields.
const search = "SELECT " + fields + `,
	(ARRAY['title','original','user_note','url','name','attachment','inference','extracted_text','url'])[matched.first_field]
	FROM lino_memories m
	CROSS JOIN LATERAL (
		SELECT count(DISTINCT term) AS hits, min(n)::int AS first_field
		FROM unnest(ARRAY[m.title,m.original,m.user_note,m.source_url,m.file_name,m.excerpt,m.inference,m.extracted_text,m.link_text])
			WITH ORDINALITY AS source(value,n)
		CROSS JOIN unnest($2::text[]) AS clues(term)
		WHERE strpos(lower(value), term)>0
	) AS matched
	WHERE m.owner_id=$1 AND matched.hits>0
	ORDER BY matched.hits DESC,m.created_at DESC,m.memory_id DESC LIMIT $3`

func (s *Store) Search(ctx context.Context, owner, query string, limit int) ([]Evidence, error) {
	if !validOwner(owner) || !validText(query, maxTextBytes) {
		return nil, ErrInvalid
	}
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 100)
	terms := clues(query)
	if len(terms) == 0 {
		return s.query(ctx, "SELECT "+fields+`,'' FROM lino_memories m WHERE m.owner_id=$1
			ORDER BY m.created_at DESC,m.memory_id DESC LIMIT $2`, owner, limit)
	}
	return s.query(ctx, search, owner, terms, limit)
}

func (s *Store) Context(ctx context.Context, owner, query string, limit int) ([]Evidence, error) {
	if limit <= 0 {
		limit = 8
	}
	return s.Search(ctx, owner, query, min(limit, maxLinks))
}
