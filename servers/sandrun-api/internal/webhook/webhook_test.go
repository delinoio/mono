// SPDX-License-Identifier: FSL-1.1-ALv2

package webhook_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandrun-api/internal/webhook"
)

// documentedBodyLimit is the 1 MiB webhook body limit that the sandrun-api
// foundation contract documents. The tests pin it as a literal so that a change
// of webhook.MaxBodyBytes fails them instead of moving the fixtures with it.
const documentedBodyLimit = 1048576

func TestReadBody(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		size int
		err  error
	}{{0, nil}, {documentedBodyLimit, nil}, {documentedBodyLimit + 1, webhook.ErrTooLarge}} {
		r := httptest.NewRequest(http.MethodPost, "/webhooks/x", bytes.NewReader(make([]byte, tc.size)))
		body, err := webhook.ReadBody(httptest.NewRecorder(), r)
		if !errors.Is(err, tc.err) || (err == nil && len(body) != tc.size) {
			t.Errorf("size %d: %d bytes, %v", tc.size, len(body), err)
		}
	}
}

// TestReadBodyClosesWrappedConnection checks that an oversized body still
// closes the connection behind a wrapper of the response writer.
func TestReadBodyClosesWrappedConnection(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := webhook.ReadBody(wrappedWriter{w}, r); !errors.Is(err, webhook.ErrTooLarge) {
			t.Errorf("ReadBody: %v", err)
		}
		w.WriteHeader(http.StatusRequestEntityTooLarge)
	}))
	defer srv.Close()
	resp, err := http.Post(srv.URL, "application/json", bytes.NewReader(make([]byte, documentedBodyLimit+1)))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if !resp.Close {
		t.Error("the connection stays open after an oversized body")
	}
}

type wrappedWriter struct{ http.ResponseWriter }

func (w wrappedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func TestRecordAndRetention(t *testing.T) {
	t.Parallel()
	d := dbtest.New(t)
	ctx := context.Background()
	now := time.Now().UTC()
	for _, tc := range []struct {
		sender webhook.Sender
		id     string
		want   bool
	}{
		{webhook.SenderGitHub, "d1", true},
		{webhook.SenderGitHub, "d1", false},
	} {
		got, err := webhook.Record(ctx, d.Pool, tc.sender, tc.id, now.Add(-8*24*time.Hour))
		if err != nil || got != tc.want {
			t.Fatalf("record %v %s = %v, %v", tc.sender, tc.id, got, err)
		}
	}
	if _, err := webhook.Record(ctx, d.Pool, webhook.SenderGitHub, "d2", now); err != nil {
		t.Fatal(err)
	}
	n, err := webhook.RetentionJob(d).Run(ctx, now)
	if err != nil || n != 1 {
		t.Fatalf("retention deleted %d, %v", n, err)
	}
	// Check each lookup error before the presence, so a failed lookup is not
	// read as an absent delivery.
	recent, err := webhook.Seen(ctx, d.Pool, webhook.SenderGitHub, "d2")
	if err != nil {
		t.Fatalf("look up the recent delivery: %v", err)
	}
	if !recent {
		t.Fatal("a recent delivery was deleted")
	}
	expired, err := webhook.Seen(ctx, d.Pool, webhook.SenderGitHub, "d1")
	if err != nil {
		t.Fatalf("look up the expired delivery: %v", err)
	}
	if expired {
		t.Fatal("an old delivery was kept")
	}
	if webhook.SenderGitHub.Label() != "github" {
		t.Fatal("labels")
	}
}

// TestSeenReportsLookupError is the control for TestRecordAndRetention: a
// lookup that fails must return an error and not an absent delivery. Without
// it, the absence assertion of the retention test could pass on a failed
// lookup.
func TestSeenReportsLookupError(t *testing.T) {
	t.Parallel()
	d := dbtest.New(t)
	ctx := context.Background()
	if _, err := webhook.Record(ctx, d.Pool, webhook.SenderGitHub, "present", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	// The delivery is recorded, so the lookup works with a live context.
	if seen, err := webhook.Seen(ctx, d.Pool, webhook.SenderGitHub, "present"); err != nil || !seen {
		t.Fatalf("seen = %v, %v; want true, nil", seen, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	seen, err := webhook.Seen(canceled, d.Pool, webhook.SenderGitHub, "present")
	if err == nil {
		t.Fatalf("a lookup with a canceled context returned seen = %v and no error", seen)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("lookup error = %v, want context.Canceled", err)
	}
	if seen {
		t.Fatal("a failed lookup reported a present delivery")
	}
}

// TestRetentionUsesElapsedHoursInSessionTimeZone runs the job on a session in
// America/New_York at the two daylight-saving transitions inside the
// retention window. The cutoff must be Retention elapsed hours before the run
// time, not seven calendar days in the session time zone.
func TestRetentionUsesElapsedHoursInSessionTimeZone(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		now  time.Time
	}{
		{"spring forward", time.Date(2026, 3, 10, 16, 0, 0, 0, time.UTC)},
		{"fall back", time.Date(2026, 11, 3, 17, 0, 0, 0, time.UTC)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url := dbtest.NewURL(t)
			sep := "?"
			if strings.Contains(url, "?") {
				sep = "&"
			}
			ctx := context.Background()
			d, err := db.Open(ctx, url+sep+"timezone=America/New_York")
			if err != nil {
				t.Fatalf("open test database: %v", err)
			}
			t.Cleanup(d.Close)
			var zone string
			if err := d.Pool.QueryRow(ctx, "SHOW TIME ZONE").Scan(&zone); err != nil || zone != "America/New_York" {
				t.Fatalf("session time zone = %q, %v", zone, err)
			}

			cutoff := tc.now.Add(-webhook.Retention)
			rows := []struct {
				id   string
				at   time.Time
				kept bool
			}{
				{"before", cutoff.Add(-time.Second), false},
				{"equal", cutoff, true},
				{"after", cutoff.Add(time.Second), true},
				{"old", tc.now.Add(-8 * 24 * time.Hour), false},
				{"fresh", tc.now, true},
			}
			for _, r := range rows {
				if _, err := webhook.Record(ctx, d.Pool, webhook.SenderGitHub, r.id, r.at); err != nil {
					t.Fatal(err)
				}
			}
			n, err := webhook.RetentionJob(d).Run(ctx, tc.now)
			if err != nil || n != 2 {
				t.Fatalf("retention deleted %d, %v", n, err)
			}
			for _, r := range rows {
				seen, err := webhook.Seen(ctx, d.Pool, webhook.SenderGitHub, r.id)
				if err != nil || seen != r.kept {
					t.Errorf("%s: %s", r.id, fmt.Sprintf("seen = %v, want %v, err %v", seen, r.kept, err))
				}
			}
		})
	}
}
