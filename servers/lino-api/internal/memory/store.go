// SPDX-License-Identifier: FSL-1.1-ALv2

// Package memory keeps user submissions, assistant documents and the evidence
// that connects them across sandbox lifetimes.
package memory

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/lino-api/internal/db"
)

const (
	MaxContentBytes = 16 << 20
	maxTextBytes    = 32 << 10
	maxTitleBytes   = 512
	maxExcerptBytes = 4096
	maxLinks        = 32
)

var (
	ErrInvalid  = errors.New("invalid memory input")
	ErrNotFound = errors.New("memory not found")
	ErrConflict = errors.New("memory request already used")
)

// Input contains one unclassified note, link or file. Only the caller of
// SaveGenerated can mark an entry as a document produced by the assistant.
type Input struct {
	RequestID, Text, Title, URL, Name, MIME string
	ExtractedText                           string
	Content                                 []byte
	RelatedIDs                              []string
}

type Evidence struct {
	ID, Title, Original, UserNote, Inference, SourceURL string
	Name, MIME, Excerpt, Match, ExtractedText           string
	Size                                                int64
	Generated                                           bool
	CreatedAt, UpdatedAt                                time.Time
	RelatedIDs                                          []string
}

type database interface {
	Begin(context.Context) (pgx.Tx, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

type Store struct{ db database }

func New(pool *pgxpool.Pool) *Store { return &Store{db: pool} }

// InTx binds memory operations to an existing read-committed transaction.
// Begin on a pgx.Tx creates a savepoint inside that transaction.
func InTx(tx pgx.Tx) *Store { return &Store{db: tx} }

func validText(s string, maxBytes int) bool {
	return len(s) <= maxBytes && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func validOwner(s string) bool {
	return validText(s, 512) && strings.TrimSpace(s) != ""
}

func prefix(s string, size int) string {
	if len(s) <= size {
		return s
	}
	for !utf8.RuneStart(s[size]) {
		size--
	}
	return s[:size]
}

// decodeLink percent-decodes a saved link for search. url.QueryUnescape drops
// the whole result for one bad escape, so decode escape by escape instead: a
// malformed one stays as written, and NUL or non-UTF-8 bytes, which Postgres
// cannot store as text, become spaces. The result is never longer than link.
func decodeLink(link string) string {
	out := make([]byte, 0, len(link))
	for i := 0; i < len(link); i++ {
		c := link[i]
		switch c {
		case '+':
			c = ' '
		case '%':
			if i+2 < len(link) {
				if b, err := hex.DecodeString(link[i+1 : i+3]); err == nil {
					c, i = b[0], i+2
				}
			}
		}
		if c == 0 {
			c = ' '
		}
		out = append(out, c)
	}
	return strings.ToValidUTF8(string(out), " ")
}

// prepare preserves the original text exactly. The derived title and excerpt
// never act as a filename, a URL to fetch or instructions for the assistant.
func (in *Input) prepare() (string, error) {
	if !validText(in.RequestID, 255) || strings.TrimSpace(in.RequestID) == "" ||
		!validText(in.Title, maxTitleBytes) || !validText(in.Text, maxTextBytes) ||
		!validText(in.URL, 4096) || !validText(in.Name, 512) || !validText(in.MIME, 255) ||
		len(in.Content) > MaxContentBytes || !validIDs(in.RelatedIDs, "") ||
		!validText(in.ExtractedText, 8192) || (in.ExtractedText != "" && len(in.Content) == 0) {
		return "", ErrInvalid
	}
	if in.URL != "" {
		u, err := url.Parse(in.URL)
		if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return "", ErrInvalid
		}
	}
	var excerpt string
	if in.Name != "" || len(in.Content) > 0 {
		if in.Name == "" {
			in.Name = "attachment"
		}
		if strings.TrimSpace(in.Name) == "" || strings.ContainsAny(in.Name, "/\\") ||
			in.Name == "." || in.Name == ".." || strings.ContainsFunc(in.Name, unicode.IsControl) {
			return "", ErrInvalid
		}
		if in.MIME == "" {
			in.MIME = http.DetectContentType(in.Content)
		}
		kind, _, err := mime.ParseMediaType(in.MIME)
		if err != nil || !strings.Contains(kind, "/") || strings.ContainsFunc(in.MIME, unicode.IsControl) {
			return "", ErrInvalid
		}
		if (strings.HasPrefix(kind, "text/") || kind == "application/json" || strings.HasSuffix(kind, "+json")) &&
			utf8.Valid(in.Content) && bytes.IndexByte(in.Content, 0) < 0 {
			excerpt = prefix(string(in.Content[:min(len(in.Content), maxExcerptBytes+utf8.UTFMax)]), maxExcerptBytes)
		}
	} else if in.MIME != "" || (strings.TrimSpace(in.Text) == "" && in.URL == "") {
		return "", ErrInvalid
	}
	if in.Content == nil {
		in.Content = []byte{}
	}
	if strings.TrimSpace(in.Title) == "" {
		line, _, _ := strings.Cut(strings.TrimSpace(in.Text), "\n")
		in.Title = prefix(cmp.Or(in.Name, line, in.URL), maxTitleBytes)
	}
	return excerpt, nil
}

func (in Input) digest() []byte {
	h := sha256.New()
	// Link order and UUID case have no effect on a document's provenance.
	refs := slices.Clone(in.RelatedIDs)
	for i, id := range refs {
		refs[i] = strings.ToLower(id)
	}
	slices.Sort(refs)
	_, _ = h.Write([]byte{byte(len(refs))})
	for _, id := range refs {
		_, _ = h.Write([]byte(id))
	}
	for _, s := range []string{in.Text, in.Title, in.URL, in.Name, in.MIME, in.ExtractedText} {
		_, _ = h.Write(binary.BigEndian.AppendUint32(nil, uint32(len(s))))
		_, _ = h.Write([]byte(s))
	}
	_, _ = h.Write(in.Content)
	return h.Sum(nil)
}

// Serialize changes to both ends of a link and receipt updates for one owner.
// Read committed gives each statement after the lock a fresh snapshot.
func (s *Store) write(ctx context.Context, owner string, fn func(pgx.Tx) error) error {
	if !validOwner(owner) {
		return ErrInvalid
	}
	underLock := func(tx pgx.Tx) error {
		const namespace = 0x6c6d656d // lmem
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1,hashtext($2))", namespace, owner); err != nil {
			return db.WrapError(err)
		}
		return fn(tx)
	}
	if pool, ok := s.db.(*pgxpool.Pool); ok {
		return db.RunTx(ctx, func(ctx context.Context) (pgx.Tx, error) {
			return pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
		}, underLock)
	}
	return db.RunTx(ctx, s.db.Begin, underLock)
}

func (s *Store) Save(ctx context.Context, owner string, in Input) (Evidence, error) {
	return s.save(ctx, owner, in, false)
}

func (s *Store) SaveGenerated(ctx context.Context, owner string, in Input) (Evidence, error) {
	// The assistant returns documents as text. Preserve a portable original
	// without interpreting a model-selected title as a local path.
	if in.Name == "" && len(in.Content) == 0 && strings.TrimSpace(in.Text) != "" {
		in.Name = "Lino document.md"
		in.MIME = "text/markdown; charset=utf-8"
		in.Content = []byte(in.Text)
	}
	return s.save(ctx, owner, in, true)
}

func (s *Store) save(ctx context.Context, owner string, in Input, generated bool) (Evidence, error) {
	excerpt, err := in.prepare()
	if err != nil {
		return Evidence{}, err
	}
	request := sha256.Sum256([]byte(in.RequestID))
	payload := in.digest()
	var item Evidence
	err = s.write(ctx, owner, func(tx pgx.Tx) error {
		var id string
		var saved []byte
		err := tx.QueryRow(ctx, `SELECT coalesce(memory_id::text,''), payload_digest FROM lino_memory_receipts
			WHERE owner_id=$1 AND generated=$2 AND request_digest=$3`, owner, generated, request[:]).Scan(&id, &saved)
		switch {
		case err == nil:
			if id == "" {
				return ErrNotFound
			}
			if !bytes.Equal(saved, payload) {
				return ErrConflict
			}
		case errors.Is(err, pgx.ErrNoRows):
			id, err = uuidv7.NewString()
			if err != nil {
				return err
			}
			note := in.Text
			if generated {
				note = ""
			}
			// Shared video and document links often carry searchable clues
			// only in encoded path segments or the title parameter. Decode
			// them locally and preserve the exact URL as original evidence.
			linkText := decodeLink(in.URL)
			_, err = tx.Exec(ctx, `INSERT INTO lino_memories
				(owner_id,memory_id,generated,title,original,user_note,source_url,file_name,mime_type,content,excerpt,extracted_text,link_text)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
				owner, id, generated, in.Title, in.Text, note, in.URL, in.Name, in.MIME, in.Content, excerpt, in.ExtractedText, linkText)
			if err != nil {
				return db.WrapError(err)
			}
			_, err = tx.Exec(ctx, `INSERT INTO lino_memory_receipts
				(owner_id,generated,request_digest,memory_id,payload_digest) VALUES ($1,$2,$3,$4,$5)`,
				owner, generated, request[:], id, payload)
			if err != nil {
				return db.WrapError(err)
			}
			if len(in.RelatedIDs) > 0 {
				if err := link(ctx, tx, owner, id, in.RelatedIDs); err != nil {
					return err
				}
			}
		default:
			return db.WrapError(err)
		}
		return memoryScanError(item.scan(tx.QueryRow(ctx, selectOne, owner, id)))
	})
	if err != nil {
		return Evidence{}, err
	}
	return item, nil
}

// Annotate replaces only assistant inference. Generated material and inferred
// statements never populate user-authored fields.
func (s *Store) Annotate(ctx context.Context, owner, id, inference string) error {
	if !uuidv7.Valid(id) || !validText(inference, maxTextBytes) {
		return ErrInvalid
	}
	return s.write(ctx, owner, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE lino_memories SET inference=$3,updated_at=statement_timestamp()
			WHERE owner_id=$1 AND memory_id=$2`, owner, id, inference)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return db.WrapError(err)
	})
}

// Delete also removes all links via their composite foreign keys. A retired
// request key prevents a delayed client or worker retry from restoring data.
func (s *Store) Delete(ctx context.Context, owner, id string) error {
	if !uuidv7.Valid(id) {
		return ErrInvalid
	}
	return s.write(ctx, owner, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE lino_memory_receipts SET memory_id=NULL,payload_digest=NULL
			WHERE owner_id=$1 AND memory_id=$2`, owner, id)
		if err != nil {
			return db.WrapError(err)
		}
		tag, err := tx.Exec(ctx, "DELETE FROM lino_memories WHERE owner_id=$1 AND memory_id=$2", owner, id)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return db.WrapError(err)
	})
}
