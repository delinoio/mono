// SPDX-License-Identifier: FSL-1.1-ALv2

package transcripts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type tailQueryKey struct{}

type tailQueryRows []int64

func (*tailQueryRows) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if strings.Contains(q.SQL, "transcript_tail") {
		return context.WithValue(ctx, tailQueryKey{}, true)
	}
	return ctx
}

func (r *tailQueryRows) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryEndData) {
	if ctx.Value(tailQueryKey{}) == true && q.CommandTag.Select() {
		*r = append(*r, q.CommandTag.RowsAffected())
	}
}

func TestFlushReadsOneChunk(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := dbtest.New(t)
	_, id := dbtest.Session(t, d)
	for i, size := range []int{FlushBytes/2 - 1, FlushBytes/2 - 1, 64} {
		prefix := fmt.Sprintf(`{"sequence":"%d","inputAccepted":{"inputId":"`, i+1)
		const suffix = `"}}`
		line := prefix + strings.Repeat("x", size-len(prefix)-len(suffix)) + suffix
		_, err := d.Pool.Exec(ctx, "INSERT INTO transcript_tail VALUES ($1,$2,$3,$4)", id, i+1, []byte(line), len(line))
		if err != nil {
			t.Fatal(err)
		}
	}
	var rows tailQueryRows
	config := d.Pool.Config()
	config.ConnConfig.Tracer = &rows
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	u := ChunkUploader{DB: &db.DB{Pool: pool}, Store: &memoryStore{objects: map[string][]byte{}}}

	if more, err := u.Flush(ctx, id); err != nil || !more {
		t.Fatalf("first flush got more=%t, err=%v", more, err)
	}
	if more, err := u.Flush(ctx, id); err != nil || more {
		t.Fatalf("second flush got more=%t, err=%v", more, err)
	}
	// Each of the first two events contributes one newline to the byte cap.
	if want := []int64{2, 1}; !slices.Equal(rows, want) {
		t.Fatalf("tail rows sent by Postgres per flush = %v, want %v", rows, want)
	}
}

type memoryStore struct {
	objects    map[string][]byte
	duringPut  func(context.Context)
	failDelete bool
	// lose ends a request without its reply. The request stays pending until
	// commitLate, like an upload that R2 applies after the client gave up.
	lose    bool
	pending map[string][]byte
	puts    int
}

func (s *memoryStore) commitLate() {
	for key, data := range s.pending {
		s.objects[key] = data
		delete(s.pending, key)
	}
}

func (s *memoryStore) PutObject(ctx context.Context, key string, data []byte) error {
	if s.duringPut != nil {
		s.duringPut(ctx)
	}
	s.puts++
	if s.lose {
		if s.pending == nil {
			s.pending = map[string][]byte{}
		}
		s.pending[key] = bytes.Clone(data)
		return context.DeadlineExceeded
	}
	s.objects[key] = bytes.Clone(data)
	return nil
}
func (s *memoryStore) GetObject(_ context.Context, key string) ([]byte, error) {
	return bytes.Clone(s.objects[key]), nil
}
func (s *memoryStore) DeleteObject(_ context.Context, key string) error {
	if s.failDelete {
		return errors.New("offline")
	}
	delete(s.objects, key)
	return nil
}

func TestUploadRecovery(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"success", "crash then retry", "crash then delete", "delete during put", "overlapping attempts"} {
		t.Run(scenario, func(t *testing.T) {
			d := dbtest.New(t)
			ctx := t.Context()
			org, id := dbtest.Session(t, d)
			store := &memoryStore{objects: map[string][]byte{}}
			u := ChunkUploader{DB: d, Store: store}
			exec := func(sql string, args ...any) {
				t.Helper()
				if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
					t.Fatal(err)
				}
			}
			counts := func(tail, uploads, chunks, deletions int) {
				t.Helper()
				for name, want := range map[string]int{"transcript_tail": tail, "transcript_uploads": uploads, "transcript_chunks": chunks, "pending_object_deletions": deletions} {
					var n int
					if err := d.Pool.QueryRow(ctx, "select count(*) from "+name).Scan(&n); err != nil || n != want {
						t.Fatalf("%s got %d want %d (%v)", name, n, want, err)
					}
				}
			}
			for i := 1; i <= 2; i++ {
				line := []byte(fmt.Sprintf(`{"sequence":"%d","inputAccepted":{"inputId":"abc"}}`, i))
				exec("insert into transcript_tail values($1,$2,$3,$4)", id, i, line, len(line))
			}
			flush := func() {
				t.Helper()
				if _, err := u.Flush(ctx, id); err != nil {
					t.Fatal(err)
				}
			}
			remove := func() { exec("delete from sessions where session_id=$1", id) }
			sweep := func() {
				t.Helper()
				if err := u.Sweep(ctx); err != nil {
					t.Fatal(err)
				}
			}
			store.duringPut = func(ctx context.Context) {
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 30*time.Second {
					t.Fatal("missing upload deadline")
				}
				counts(2, 1, 0, 0)
				store.duringPut = nil
				switch scenario {
				case "delete during put":
					remove()
				case "overlapping attempts":
					flush()
				}
			}
			if strings.HasPrefix(scenario, "crash") {
				store.lose = true
				if _, err := u.Flush(ctx, id); err == nil {
					t.Fatal("commit after simulated exit")
				}
				store.commitLate()
				store.lose = false
				counts(2, 1, 0, 0)
				if ids, err := u.Interrupted(ctx); err != nil || len(ids) != 1 || ids[0] != id {
					t.Fatal(ids, err)
				}
				u = ChunkUploader{DB: d, Store: store}
				if scenario == "crash then delete" {
					remove()
				} else {
					flush()
				}
			} else {
				flush()
			}
			if strings.Contains(scenario, "delete") {
				counts(0, 0, 0, 1)
				flush()
			} else {
				queued := 1
				if scenario == "success" {
					queued = 0
				}
				counts(0, 0, 1, queued)
				var key string
				if err := d.Pool.QueryRow(ctx, "select object_key from transcript_chunks").Scan(&key); err != nil {
					t.Fatal(err)
				}
				if !strings.HasPrefix(key, strings.TrimSuffix(ObjectKey(org, id, 1, 2, ""), ".jsonl")) {
					t.Fatal(key)
				}
				data, _ := store.GetObject(ctx, key)
				if events, err := DecodeJSONL(data); err != nil || len(events) != 2 {
					t.Fatal(err)
				}
				remove()
				counts(0, 0, 0, queued+1)
			}
			sweep()
			if scenario == "success" {
				if len(store.objects) != 0 {
					t.Fatal("committed object retained")
				}
				return
			}
			counts(0, 0, 0, 1)
			if len(store.objects) != 1 {
				t.Fatal("in-flight object deleted early")
			}
			var delay float64
			if err := d.Pool.QueryRow(ctx, "select extract(epoch from not_before-now()) from pending_object_deletions").Scan(&delay); err != nil || delay < 50 || delay > 60 {
				t.Fatal(delay, err)
			}
			exec("update pending_object_deletions set not_before=now()")
			store.failDelete = true
			if err := u.Sweep(ctx); err == nil {
				t.Fatal("lost deletion failure")
			}
			counts(0, 0, 0, 1)
			store.failDelete = false
			sweep()
			// Only a confirmed upload ends the tracking of its key.
			retained := 0
			if strings.HasPrefix(scenario, "crash") {
				retained = 1
			}
			counts(0, 0, 0, retained)
			if len(store.objects) != 0 {
				t.Fatal("leaked object")
			}
		})
	}
}

// The outcomes of one upload decide whether a deletion ends the tracking of its
// key: a lost reply does not, a confirmed or never sent upload does.
func TestUploadCertainty(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"late commit", "confirmed", "never sent", "commit failed"} {
		t.Run(scenario, func(t *testing.T) {
			d := dbtest.New(t)
			ctx := t.Context()
			_, id := dbtest.Session(t, d)
			store := &memoryStore{objects: map[string][]byte{}}
			u := &ChunkUploader{DB: d, Store: store}
			exec := func(sql string, args ...any) {
				t.Helper()
				if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
					t.Fatal(err)
				}
			}
			line := []byte(`{"sequence":"1","inputAccepted":{"inputId":"abc"}}`)
			exec("insert into transcript_tail values($1,1,$2,$3)", id, line, len(line))
			// pass moves the recorded times into the past.
			pass := func(age time.Duration) {
				t.Helper()
				exec("update transcript_uploads set attempted_at=attempted_at-make_interval(secs=>$1)", age.Seconds())
				exec("update pending_object_deletions set created_at=created_at-make_interval(secs=>$1),not_before=not_before-make_interval(secs=>$1)", age.Seconds())
			}
			// restart runs one sweep of a new process.
			restart := func() {
				t.Helper()
				u = &ChunkUploader{DB: d, Store: store}
				if err := u.Sweep(ctx); err != nil {
					t.Fatal(err)
				}
			}
			// next returns the rows and the seconds until the next deletion.
			next := func() (rows int, seconds float64) {
				t.Helper()
				if err := d.Pool.QueryRow(ctx, "select count(*),coalesce(max(extract(epoch from not_before-now())),0) from pending_object_deletions").Scan(&rows, &seconds); err != nil {
					t.Fatal(err)
				}
				return rows, seconds
			}
			switch scenario {
			case "late commit":
				store.lose = true
				if _, err := u.Flush(ctx, id); err == nil {
					t.Fatal("lost reply accepted")
				}
			case "confirmed":
				// The session ends during the upload, so no chunk row takes the key.
				store.duringPut = func(context.Context) { exec("delete from sessions where session_id=$1", id) }
				if _, err := u.Flush(ctx, id); err != nil {
					t.Fatal(err)
				}
			case "never sent":
				a, err := u.record(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				expired, cancel := context.WithCancel(ctx)
				cancel()
				if err := u.send(expired, id, a); err == nil || store.puts != 0 {
					t.Fatal("sent", err)
				}
			case "commit failed":
				exec(`create function refuse() returns trigger language plpgsql as $$ begin raise 'refused'; end $$`)
				exec(`create trigger refuse before insert on transcript_chunks for each row execute function refuse()`)
				if _, err := u.Flush(ctx, id); err == nil {
					t.Fatal("commit accepted")
				}
			}
			exec("delete from sessions where session_id=$1", id)
			pass(61 * time.Second)
			restart()
			rows, seconds := next()
			if scenario != "late commit" {
				if rows != 0 || len(store.objects) != 0 {
					t.Fatal("settled key kept", rows, len(store.objects))
				}
				return
			}
			// The deletion at 61 seconds found no object. The upload succeeds
			// after it, and the next deletion still finds the key.
			if rows != 1 || len(store.objects) != 0 || seconds < 50 || seconds > 70 {
				t.Fatal("lost key", rows, seconds)
			}
			store.commitLate()
			if len(store.objects) != 1 {
				t.Fatal("no late object")
			}
			pass(time.Duration(seconds+1) * time.Second)
			restart()
			if rows, _ := next(); rows != 1 || len(store.objects) != 0 {
				t.Fatal("late object kept", rows, len(store.objects))
			}
			// The delay grows with the age of the key and stops at one day.
			for age, want := range map[time.Duration]time.Duration{time.Hour: time.Hour, 30 * 24 * time.Hour: 24 * time.Hour} {
				exec("update pending_object_deletions set created_at=now()-make_interval(secs=>$1),not_before=now()", age.Seconds())
				restart()
				rows, seconds := next()
				if got := time.Duration(seconds * float64(time.Second)); rows != 1 || got > want+time.Second || got < want-time.Minute {
					t.Fatal("delay", age, rows, got)
				}
			}
		})
	}
}

func TestR2(t *testing.T) {
	t.Parallel()
	r := &R2Store{Bucket: "bucket", AccessKeyID: "test", SecretAccessKey: "secret"}
	req, _ := http.NewRequest("PUT", "https://example.com/bucket/a%20b%2B", nil)
	r.sign(req, []byte("body"), time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))
	if !strings.HasSuffix(req.Header.Get("Authorization"), "Signature=a30e217dd46d8ce01ce1134ab1c406dbfe0194b1a87ea2acc9a9b90944bd6e04") {
		t.Fatal("signature mismatch")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.RequestURI != "/bucket/a%20b%2B" || !strings.Contains(req.Header.Get("Authorization"), "/auto/s3/aws4_request") {
			t.Error("invalid signed request")
		}
		switch req.Method {
		case "PUT":
			data, _ := io.ReadAll(req.Body)
			if string(data) != "body" || req.Header.Get("X-Amz-Content-Sha256") != digest(data) {
				t.Error("payload hash")
			}
		case "GET":
			_, _ = io.WriteString(w, "body")
		case "DELETE":
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	r.Endpoint = srv.URL
	ctx := t.Context()
	if err := r.PutObject(ctx, "a b+", []byte("body")); err != nil {
		t.Fatal(err)
	}
	if data, err := r.GetObject(ctx, "a b+"); err != nil || string(data) != "body" {
		t.Fatal(err)
	}
	if err := r.DeleteObject(ctx, "a b+"); err != nil {
		t.Fatal(err)
	}
}

func TestCodec(t *testing.T) {
	t.Parallel()
	if ObjectKey("o", "s", 1, 23, "u") != "transcripts/o/s/00000000000000000001-00000000000000000023-u.jsonl" {
		t.Fatal("wrong key")
	}
	data := []byte(`{"sequence":"1","userMessageChunk":{"content":{"text":"hello"}}}
{"sequence":"2","agentMessageChunk":{"content":{"text":"reply"}}}
{"sequence":"3","agentThoughtChunk":{"content":{"text":"private"}}}
{"sequence":"4","toolCall":{"toolCallId":"call","title":"edit","status":1,"rawInput":"private","rawOutput":"private"}}
{"sequence":"5","toolCallUpdate":{"toolCallId":"call","status":3,"content":{"items":[{"diff":{"path":"file","oldText":"old\n","newText":"new\n"}}]}}}
{"sequence":"6","plan":{"entries":[{"content":"next"}]}}
{"sequence":"7","permissionRequest":{"permissionRequestId":"id","toolCallId":"call"}}
{"sequence":"8","permissionResponse":{"permissionRequestId":"id","autoApproved":true}}
`)
	events, err := DecodeJSONL(data)
	if err != nil {
		t.Fatal(err)
	}
	out, err := EncodeJSONL(events)
	if err != nil {
		t.Fatal(err)
	}
	again, err := DecodeJSONL(out)
	if err != nil || len(again) != 8 {
		t.Fatal(err)
	}
	md := Markdown(again)
	if strings.Contains(md, "private") {
		t.Fatal("private field rendered")
	}
	for _, part := range []string{"hello", "reply", "edit (COMPLETED)", "--- a/file\n+++ b/file\n@@ -1,1 +1,1 @@\n-old\n+new", "next", "Permission requested", "auto-approved=true"} {
		if !strings.Contains(md, part) {
			t.Errorf("missing %q in %s", part, md)
		}
	}
	if _, err := DecodeJSONL(data[:len(data)-1]); err == nil {
		t.Fatal("partial line accepted")
	}
}
