// SPDX-License-Identifier: FSL-1.1-ALv2

package memory

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/lino-api/internal/db"
)

func TestPrepare(t *testing.T) {
	t.Parallel()
	for _, in := range []Input{
		{Text: "missing key"},
		{RequestID: "empty", Text: " "},
		{RequestID: "empty", MIME: "text/plain"},
		{RequestID: "over", Content: make([]byte, MaxContentBytes+1)},
		{RequestID: "script", URL: "javascript:alert(1)"},
		{RequestID: "password", URL: "https://name:password@example.com"},
		{RequestID: "path", Name: `..\secret`},
		{RequestID: "path", Name: "../secret"},
		{RequestID: "invalid", Name: "note", MIME: "text/plain\n"},
		{RequestID: "missing", Text: "\x00"},
		{RequestID: "encoding", Text: "\xff"},
		{RequestID: "long", Text: strings.Repeat("x", maxTextBytes+1)},
	} {
		if _, err := in.prepare(); !errors.Is(err, ErrInvalid) {
			t.Errorf("invalid %q returned %v", in.RequestID, err)
		}
	}
	in := Input{RequestID: "multi", Text: strings.Repeat("글", maxTitleBytes), Content: []byte(strings.Repeat("글", maxExcerptBytes)), MIME: "text/plain", Name: "notes"}
	excerpt, err := in.prepare()
	if err != nil || !utf8.ValidString(excerpt) || len(excerpt) != maxExcerptBytes-1 || in.Title != "notes" {
		t.Fatalf("text excerpt size=%d, title=%q, err=%v", len(excerpt), in.Title, err)
	}
	in = Input{RequestID: "file", Name: "camera.png", Content: []byte{0, 0xff, 0x11}, MIME: "text/plain"}
	if excerpt, err = in.prepare(); err != nil || excerpt != "" {
		t.Fatalf("binary in prompt: %q %v", excerpt, err)
	}
	in = Input{RequestID: "limit", Content: make([]byte, MaxContentBytes)}
	if _, err = in.prepare(); err != nil {
		t.Fatal(err)
	}
}

func TestDecodeLink(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ link, want string }{
		{"", ""},
		{"a+b%20c%2B%2f?q=%EC%98%A4", "a b c+/?q=오"},
		{"오+%EC%98%A4", "오 오"},
		{"t=50%&u=%4&v=%zz&w=%+1&x=%%41", "t=50%&u=%4&v=%zz&w=% 1&x=%A"},
		{"t=50%", "t=50%"},
		{"%E9&n=%00&m=%EC%98", " &n= &m= "},
	} {
		if got := decodeLink(tc.link); got != tc.want || len(got) > len(tc.link) {
			t.Errorf("decodeLink(%q) = %q, want %q", tc.link, got, tc.want)
		}
	}
}

func TestClues(t *testing.T) {
	t.Parallel()
	for input, want := range map[string][]string{
		"  ": nil, "%_": {"%_"},
		"Rust로 만든 데이터베이스 Rust":         {"rust", "로", "만든", "데이터베이스"},
		"Travel, TRAVEL train station": {"travel", "train", "station"},
	} {
		if got := clues(input); !slices.Equal(got, want) {
			t.Errorf("clues(%q)=%v, want %v", input, got, want)
		}
	}
}

func newStore(t *testing.T) *Store {
	t.Helper()
	return New(testPool(t))
}

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	fixture := dbfixture.Fixture{EnvVar: "LINO_TEST_DATABASE_URL", NamePrefix: "lino_memory_"}
	pool, err := pgxpool.New(t.Context(), fixture.NewEmptyURL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := db.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	return pool
}

func mustSave(t *testing.T, s *Store, owner string, in Input) Evidence {
	t.Helper()
	m, err := s.Save(t.Context(), owner, in)
	if err != nil {
		t.Fatal(err)
	}
	if !uuidv7.Valid(m.ID) || m.Generated || m.CreatedAt.IsZero() {
		t.Fatalf("invalid new entry: %+v", m)
	}
	return m
}

func TestRecallAndProvenance(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newStore(t)
	in := Input{RequestID: "earlier", Text: "Kyoto ryokan 220000", URL: "https://example.org/ryokan", Name: "plan.md", Content: []byte("Spring day one. Breakfast at the inn.")}
	first := mustSave(t, s, "owner", in)
	second := mustSave(t, s, "owner", Input{RequestID: "later", Text: "Kyoto bakery", Name: "bakery.png", MIME: "image/png", Content: []byte{0, 1, 0xff}})
	if err := s.Annotate(ctx, "owner", first.ID, "Might have a bath"); err != nil {
		t.Fatal(err)
	}
	hits, err := s.Search(ctx, "owner", "KYOTO ryokan", 10)
	if err != nil || len(hits) != 2 || hits[0].ID != first.ID || hits[1].ID != second.ID || hits[0].Match == "" {
		t.Fatalf("clue ranking: %+v, %v", hits, err)
	}
	hits, err = s.Context(ctx, "owner", "breakfast", 10)
	if err != nil || len(hits) != 1 || hits[0].Match != "attachment" || hits[0].Excerpt != string(in.Content) {
		t.Fatalf("file recall: %+v, %v", hits, err)
	}
	hits, err = s.Search(ctx, "owner", "%", 100)
	if err != nil || len(hits) != 0 {
		t.Fatalf("literal search: %+v, %v", hits, err)
	}
	hits, err = s.ContextByIDs(ctx, "owner", []string{second.ID, first.ID})
	if err != nil || len(hits) != 2 || hits[0].ID != second.ID || hits[0].Excerpt != "" || hits[1].Inference == "" {
		t.Fatalf("selection order and provenance: %+v, %v", hits, err)
	}
	got, err := s.Update(ctx, "owner", first.ID, "Ryokan", "New quote", []string{second.ID})
	if err != nil || got.Original != in.Text || got.UserNote != "New quote" || got.Inference != "" || !got.CreatedAt.Equal(first.CreatedAt) || !slices.Equal(got.RelatedIDs, []string{second.ID}) {
		t.Fatalf("edit: %+v, %v", got, err)
	}
	// A retry after an edit must not overwrite the user's correction.
	if retried := mustSave(t, s, "owner", in); retried.UserNote != got.UserNote || retried.ID != first.ID {
		t.Fatalf("edit lost on retry: %+v", retried)
	}
	in.Content[0] = 'X'
	if _, err := s.Save(ctx, "owner", in); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflicting upload: %v", err)
	}
	other, _, err := s.Get(ctx, "owner", second.ID)
	if err != nil || !slices.Equal(other.RelatedIDs, []string{first.ID}) {
		t.Fatalf("missing reciprocal link: %+v, %v", other, err)
	}
	if _, err := s.Update(ctx, "owner", second.ID, other.Title, other.UserNote, nil); err != nil {
		t.Fatal(err)
	}
	got, data, err := s.Get(ctx, "owner", first.ID)
	if err != nil || len(got.RelatedIDs) != 0 || data[0] != 'S' || got.Size != int64(len(data)) || got.SourceURL != in.URL {
		t.Fatalf("split or original bytes: %+v, %v", got, err)
	}
}

func TestIsolationAndDeletion(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newStore(t)
	in := Input{RequestID: "repeated", Text: "Old quote", Name: "room.jpg", Content: []byte{9, 0, 8}}
	item := mustSave(t, s, "owner", in)
	foreign := mustSave(t, s, "guest", in)
	related := mustSave(t, s, "owner", Input{RequestID: "new", Text: "New quote"})
	if _, _, err := s.Get(ctx, "guest", item.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign get: %v", err)
	}
	if ok, err := s.Exists(ctx, "owner", []string{item.ID, foreign.ID}); err != nil || ok {
		t.Fatalf("foreign exists: %v,%v", ok, err)
	}
	if items, err := s.ContextByIDs(ctx, "owner", []string{item.ID, foreign.ID}); !errors.Is(err, ErrNotFound) || len(items) != 0 {
		t.Fatalf("foreign context: %v,%v", items, err)
	}
	if err := s.Delete(ctx, "guest", item.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign delete: %v", err)
	}
	if err := s.Annotate(ctx, "guest", item.ID, "do not change"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign annotation: %v", err)
	}
	if _, err := s.Update(ctx, "guest", item.ID, "", "bad", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign edit: %v", err)
	}
	if _, err := s.Update(ctx, "owner", item.ID, "Price", "Quoted", []string{related.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(ctx, "owner", item.ID, "", "bad", []string{foreign.ID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign link: %v", err)
	}
	if _, err := s.Update(ctx, "owner", item.ID, "", "bad", []string{item.ID}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("self link: %v", err)
	}
	got, blob, err := s.Get(ctx, "owner", item.ID)
	if err != nil || got.UserNote != "Quoted" || got.Inference != "" || !bytes.Equal(blob, in.Content) || !slices.Equal(got.RelatedIDs, []string{related.ID}) {
		t.Fatalf("failed edit not rolled back: %+v,%v", got, err)
	}
	if err := s.Delete(ctx, "owner", item.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(ctx, "owner", in); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted upload replayed: %v", err)
	}
	if _, _, err := s.Get(ctx, "owner", item.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted original: %v", err)
	}
	hits, err := s.Search(ctx, "owner", "", 10)
	if err != nil || len(hits) != 1 || hits[0].ID != related.ID || len(hits[0].RelatedIDs) != 0 {
		t.Fatalf("delete cascade: %+v,%v", hits, err)
	}
}

func TestConcurrentGeneratedFile(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	pool := testPool(t)
	s := New(pool)
	in := Input{RequestID: "task:one", Text: "Summary", Name: "report.txt", Content: []byte("Sourced findings")}
	original := mustSave(t, s, "owner", in)
	var wg sync.WaitGroup
	ids := make([]string, 8)
	for i := range ids {
		wg.Go(func() {
			item, err := s.SaveGenerated(ctx, "owner", in)
			if err != nil || !item.Generated || item.UserNote != "" || item.Original != in.Text || item.ID == original.ID {
				t.Errorf("generated save: %+v,%v", item, err)
			}
			ids[i] = item.ID
		})
	}
	wg.Wait()
	if len(slices.Compact(ids)) != 1 {
		t.Fatal("duplicate generated document")
	}
	restarted := New(pool)
	doc, content, err := restarted.Get(ctx, "owner", ids[0])
	if err != nil || !doc.Generated || !bytes.Equal(content, in.Content) {
		t.Fatalf("reopened document: %+v,%v", doc, err)
	}
}

func TestReciprocalLinkLimit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newStore(t)
	main := mustSave(t, s, "owner", Input{RequestID: "main", Text: "main"})
	var ids []string
	for i := range maxLinks {
		other := mustSave(t, s, "owner", Input{RequestID: fmt.Sprint(i), Text: "child"})
		ids = append(ids, other.ID)
	}
	if _, err := s.Update(ctx, "owner", main.ID, "", "", ids); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{ids[0], ids[1]} {
		if _, err := s.Update(ctx, "owner", id, "", "relinked", []string{main.ID}); err != nil {
			t.Fatal(err)
		}
	}
	extra := mustSave(t, s, "owner", Input{RequestID: "extra", Text: "overflow"})
	if _, err := s.Update(ctx, "owner", extra.ID, "", "", []string{main.ID}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("reverse limit: %v", err)
	}
}

func TestGeneratedSourcesAndUnlinkRetry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newStore(t)
	a := mustSave(t, s, "owner", Input{RequestID: "a", Text: "Kyoto ryokan"})
	b := mustSave(t, s, "owner", Input{RequestID: "b", Text: "Osaka cafe"})
	c := mustSave(t, s, "another", Input{RequestID: "c", Text: "Private itinerary"})
	in := Input{RequestID: "turn", Title: "Travel itinerary", Text: "# Spring\nTrain", RelatedIDs: []string{a.ID, c.ID}}
	if _, err := s.SaveGenerated(ctx, "owner", in); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign citation: %v", err)
	}
	in.RelatedIDs = []string{a.ID, b.ID}
	m, err := s.SaveGenerated(ctx, "owner", in)
	if err != nil || len(m.RelatedIDs) != 2 || !m.Generated || !strings.HasSuffix(m.Name, ".md") {
		t.Fatalf("save with sources: %+v, %v", m, err)
	}
	if _, err := s.Update(ctx, "owner", m.ID, m.Title, "Do not use the cafe", []string{a.ID}); err != nil {
		t.Fatal(err)
	}
	in.RelatedIDs = []string{b.ID, strings.ToUpper(a.ID)}
	retry, err := s.SaveGenerated(ctx, "owner", in)
	if err != nil || retry.ID != m.ID || !slices.Equal(retry.RelatedIDs, []string{a.ID}) {
		t.Fatalf("retry restored stale links: %+v, %v", retry, err)
	}
	_, data, err := s.Get(ctx, "owner", m.ID)
	if err != nil || string(data) != in.Text {
		t.Fatalf("download %q: %v", data, err)
	}
	in.RelatedIDs = nil
	if _, err := s.SaveGenerated(ctx, "owner", in); !errors.Is(err, ErrConflict) {
		t.Fatalf("retry without citations: %v", err)
	}
}

func TestDesktopEvidenceAndTransaction(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	pool := testPool(t)
	s := New(pool)
	in := Input{RequestID: "photo", Name: "capture.png", MIME: "image/png", Content: []byte{0, 2, 4}, ExtractedText: "Kyoto 32000"}
	photo := mustSave(t, s, "owner", in)
	if photo.UserNote != "" || photo.Original != "" || photo.Inference != "" || photo.ExtractedText != in.ExtractedText {
		t.Fatalf("OCR provenance: %+v", photo)
	}
	items, err := s.Context(ctx, "owner", "kyoto", 1)
	if err != nil || len(items) != 1 || items[0].ID != photo.ID || items[0].Match != "extracted_text" {
		t.Fatalf("OCR recall: %+v,%v", items, err)
	}
	video := mustSave(t, s, "owner", Input{RequestID: "video", URL: "https://example.org/watch?v=1&title=%EC%98%A4%EC%82%AC%EC%B9%B4"})
	items, err = s.Search(ctx, "owner", "오사카", 1)
	if err != nil || len(items) != 1 || items[0].ID != video.ID || items[0].Match != "url" {
		t.Fatalf("decoded link recall: %+v,%v", items, err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	inside := InTx(tx)
	if err := inside.Delete(ctx, "owner", photo.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := inside.Exists(ctx, "owner", []string{photo.ID}); err != nil || ok {
		t.Fatalf("txn visibility %t,%v", ok, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Exists(ctx, "owner", []string{photo.ID}); err != nil || !ok {
		t.Fatalf("owner rollback %t,%v", ok, err)
	}
}

func TestUndecodableLinkRecall(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	const link = "https://example.org/watch?v=1&title=%EC%98%A4%EC%82%AC%EC%B9%B4"
	// Each owner holds one memory, so a result can only come from its own link.
	for name, suffix := range map[string]string{
		"malformed escape": "&t=50%",
		"invalid UTF-8":    "&enc=%E9",
		"NUL":              "&enc=%00",
	} {
		saved := mustSave(t, s, name, Input{RequestID: name, URL: link + suffix})
		if saved.SourceURL != link+suffix {
			t.Fatalf("%s: source URL changed: %q", name, saved.SourceURL)
		}
		items, err := s.Search(t.Context(), name, "오사카", 2)
		if err != nil || len(items) != 1 || items[0].ID != saved.ID || items[0].Match != "url" || items[0].SourceURL != link+suffix {
			t.Fatalf("%s: decoded link recall: %+v,%v", name, items, err)
		}
	}
}
