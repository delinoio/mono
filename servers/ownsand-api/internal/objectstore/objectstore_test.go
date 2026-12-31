// SPDX-License-Identifier: FSL-1.1-ALv2

package objectstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestPresignAWSVector checks the signer against the presigned URL example
// of the AWS Signature Version 4 documentation ("Authenticating Requests:
// Using Query Parameters").
func TestPresignAWSVector(t *testing.T) {
	t.Parallel()
	r := &R2{
		Endpoint:        "https://examplebucket.s3.amazonaws.com",
		AccessKeyID:     "AKIAIOSFODNN7EXAMPLE",
		SecretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		Region:          "us-east-1",
	}
	signed, exp, err := r.presign(http.MethodGet, "test.txt", 24*time.Hour, time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(signed)
	if got := u.Query().Get("X-Amz-Signature"); got != "aeeed9bbccd4d02ee5c0109b86d86835f995330da4c265957d157751f604d404" {
		t.Fatalf("signature = %s", got)
	}
	if !exp.Equal(time.Date(2013, 5, 25, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("expiry = %v", exp)
	}
	if _, _, err := r.presign(http.MethodGet, "x", 8*24*time.Hour, time.Now()); err == nil {
		t.Fatal("a lifetime over 7 days was accepted")
	}
}

// TestPresignExpiryMatchesSignedValues checks that the returned expiry equals
// the X-Amz-Date plus X-Amz-Expires encoded in the URL when the signing clock
// has a fractional second.
func TestPresignExpiryMatchesSignedValues(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 2, 12, 0, 0, 900_000_000, time.UTC)
	r := &R2{
		Endpoint:        "https://acct.r2.cloudflarestorage.com",
		Bucket:          "snapshots",
		AccessKeyID:     "k",
		SecretAccessKey: "s",
		Now:             func() time.Time { return now },
	}
	for _, tc := range []struct {
		name string
		sign func(key string, ttl time.Duration) (string, time.Time, error)
	}{
		{"put", r.PresignPut},
		{"get", r.PresignGet},
	} {
		t.Run(tc.name, func(t *testing.T) {
			signed, exp, err := tc.sign("organizations/o/snapshots/s/parts/1", 15*time.Minute+500*time.Millisecond)
			if err != nil {
				t.Fatal(err)
			}
			u, err := url.Parse(signed)
			if err != nil {
				t.Fatal(err)
			}
			q := u.Query()
			date, err := time.Parse(amzDateFormat, q.Get("X-Amz-Date"))
			if err != nil {
				t.Fatal(err)
			}
			seconds, err := strconv.ParseInt(q.Get("X-Amz-Expires"), 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			want := date.Add(time.Duration(seconds) * time.Second)
			if !exp.Equal(want) {
				t.Fatalf("expiry = %v, signed date plus expires = %v", exp, want)
			}
			if want := time.Date(2026, 1, 2, 12, 15, 0, 0, time.UTC); !exp.Equal(want) {
				t.Fatalf("expiry = %v, want %v", exp, want)
			}
		})
	}
}

func TestPresignLifetimeBounds(t *testing.T) {
	t.Parallel()

	const invalidLifetime = "objectstore: invalid signed URL lifetime"
	signedAt := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	r := &R2{
		Endpoint:        "https://acct.r2.cloudflarestorage.com",
		Bucket:          "snapshots",
		AccessKeyID:     "k",
		SecretAccessKey: "s",
		Now:             func() time.Time { return signedAt.Add(900 * time.Millisecond) },
	}
	for _, method := range []struct {
		name string
		sign func(key string, ttl time.Duration) (string, time.Time, error)
	}{
		{"put", r.PresignPut},
		{"get", r.PresignGet},
	} {
		t.Run(method.name, func(t *testing.T) {
			for _, ttl := range []time.Duration{
				-time.Second,
				-time.Nanosecond,
				0,
				time.Nanosecond,
				500 * time.Millisecond,
				time.Second - time.Nanosecond,
				7*24*time.Hour + time.Nanosecond,
				8 * 24 * time.Hour,
			} {
				t.Run(ttl.String(), func(t *testing.T) {
					signed, expiry, err := method.sign("k", ttl)
					if err == nil || err.Error() != invalidLifetime || signed != "" || !expiry.IsZero() {
						t.Fatalf("presign = (%q, %v, %v), want empty URL, zero expiry, and error %q", signed, expiry, err, invalidLifetime)
					}
				})
			}
			for _, tc := range []struct {
				ttl         time.Duration
				wantSeconds int64
			}{
				{time.Second, 1},
				{time.Second + 999*time.Millisecond, 1},
				{7 * 24 * time.Hour, 604800},
			} {
				t.Run(tc.ttl.String(), func(t *testing.T) {
					signed, expiry, err := method.sign("k", tc.ttl)
					if err != nil {
						t.Fatal(err)
					}
					u, err := url.Parse(signed)
					if err != nil {
						t.Fatal(err)
					}
					q := u.Query()
					if got := q.Get("X-Amz-Date"); got != "20260102T120000Z" {
						t.Errorf("X-Amz-Date = %q, want 20260102T120000Z", got)
					}
					if got, want := q.Get("X-Amz-Expires"), strconv.FormatInt(tc.wantSeconds, 10); got != want {
						t.Errorf("X-Amz-Expires = %q, want %q", got, want)
					}
					if want := signedAt.Add(time.Duration(tc.wantSeconds) * time.Second); !expiry.Equal(want) {
						t.Errorf("expiry = %v, want %v", expiry, want)
					}
				})
			}
		})
	}
}

func TestPathStyleKey(t *testing.T) {
	t.Parallel()
	r := &R2{Endpoint: "https://acct.r2.cloudflarestorage.com", Bucket: "snapshots", AccessKeyID: "k", SecretAccessKey: "s", Now: func() time.Time { return time.Unix(0, 0) }}
	signed, _, err := r.PresignPut("organizations/o/snapshots/s/parts/1", 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(signed, "https://acct.r2.cloudflarestorage.com/snapshots/organizations/o/snapshots/s/parts/1?") ||
		!strings.Contains(signed, "X-Amz-Expires=900") {
		t.Fatalf("url = %s", signed)
	}
}

func TestDeletePrefix(t *testing.T) {
	t.Parallel()
	const prefix = "organizations/o/"
	var mu sync.Mutex
	objects := map[string]bool{}
	keys := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		key := fmt.Sprintf("organizations/o/snapshots/s/parts/%d", i+1)
		keys = append(keys, key)
		objects[key] = true
	}
	objects["organizations/other/x"] = true
	// The fake serves three fixed pages keyed by the continuation token of the
	// request. An empty token selects the first page; every other token must be
	// exactly the one the previous page returned.
	type page struct {
		key  string
		next string
	}
	pages := map[string]page{
		"":       {key: keys[0], next: "page-2"},
		"page-2": {key: keys[1], next: "page-3"},
		"page-3": {key: keys[2]},
	}
	var tokens []string
	var fixtureErrors []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !strings.HasPrefix(req.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=k/") || req.Header.Get("x-amz-date") == "" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch req.Method {
		case http.MethodGet:
			query := req.URL.Query()
			token := query.Get("continuation-token")
			tokens = append(tokens, token)
			// Fail fast instead of looping forever when the client never
			// advances through the pages.
			if len(tokens) > len(pages) {
				fixtureErrors = append(fixtureErrors, "too many list requests")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if got := query.Get("prefix"); got != prefix {
				fixtureErrors = append(fixtureErrors, fmt.Sprintf("prefix = %q", got))
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			p, ok := pages[token]
			if !ok {
				fixtureErrors = append(fixtureErrors, fmt.Sprintf("unexpected continuation token %q", token))
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var b strings.Builder
			b.WriteString("<ListBucketResult>")
			fmt.Fprintf(&b, "<Contents><Key>%s</Key><Size>1</Size></Contents>", p.key)
			if p.next != "" {
				fmt.Fprintf(&b, "<IsTruncated>true</IsTruncated><NextContinuationToken>%s</NextContinuationToken>", p.next)
			} else {
				b.WriteString("<IsTruncated>false</IsTruncated>")
			}
			b.WriteString("</ListBucketResult>")
			_, _ = w.Write([]byte(b.String()))
		case http.MethodDelete:
			delete(objects, strings.TrimPrefix(req.URL.Path, "/bucket/"))
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()
	r := &R2{Endpoint: srv.URL, Bucket: "bucket", AccessKeyID: "k", SecretAccessKey: "s"}
	if deleted, err := r.DeletePrefix(context.Background(), prefix); err != nil || deleted != len(keys) {
		t.Fatalf("DeletePrefix = (%d, %v), want (%d, nil)", deleted, err, len(keys))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(fixtureErrors) != 0 {
		t.Fatalf("fixture errors = %v", fixtureErrors)
	}
	if want := []string{"", "page-2", "page-3"}; !slices.Equal(tokens, want) {
		t.Fatalf("continuation tokens = %q, want %q", tokens, want)
	}
	if len(objects) != 1 || !objects["organizations/other/x"] {
		t.Fatalf("remaining = %v", objects)
	}
}

type deleteFixtureTransport func(*http.Request) (*http.Response, error)

func (f deleteFixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestDeletePrefixReportsProgressOnDeadline(t *testing.T) {
	t.Parallel()
	const listing = `<ListBucketResult>` +
		`<Contents><Key>p/1</Key><Size>1</Size></Contents>` +
		`<Contents><Key>p/2</Key><Size>1</Size></Contents>` +
		`<Contents><Key>p/3</Key><Size>1</Size></Contents></ListBucketResult>`
	transport := deleteFixtureTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(listing))}, nil
		}
		switch req.URL.Path {
		case "/bucket/p/1":
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		case "/bucket/p/2":
			return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody}, nil
		default:
			return nil, context.DeadlineExceeded
		}
	})
	r := &R2{Endpoint: "https://r2.example", Bucket: "bucket", AccessKeyID: "k", SecretAccessKey: "s",
		Client: &http.Client{Transport: transport}}
	if deleted, err := r.DeletePrefix(t.Context(), "p/"); deleted != 2 || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("DeletePrefix = (%d, %v), want 2 confirmed deletions and a deadline error", deleted, err)
	}
}

func TestDeletePrefixMakesProgressWhenListingExceedsSweepBudget(t *testing.T) {
	t.Parallel()
	const firstPage = `<ListBucketResult><Contents><Key>p/1</Key><Size>1</Size></Contents>` +
		`<IsTruncated>true</IsTruncated><NextContinuationToken>next</NextContinuationToken></ListBucketResult>`
	const remainingPage = `<ListBucketResult><Contents><Key>p/2</Key><Size>1</Size></Contents></ListBucketResult>`
	var deletes []string
	transport := deleteFixtureTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodDelete {
			deletes = append(deletes, req.URL.Path)
			return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
		}
		if req.URL.Query().Get("continuation-token") == "next" {
			<-req.Context().Done()
			return nil, req.Context().Err()
		}
		page := firstPage
		if len(deletes) != 0 {
			page = remainingPage
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(page))}, nil
	})
	r := &R2{Endpoint: "https://r2.example", Bucket: "bucket", AccessKeyID: "k", SecretAccessKey: "s",
		Client: &http.Client{Transport: transport}}

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	deleted, err := r.DeletePrefix(ctx, "p/")
	cancel()
	if deleted != 1 || !errors.Is(err, ErrSweepBudget) {
		t.Errorf("first sweep = (%d, %v), want 1 confirmed deletion and a budget error", deleted, err)
	}
	ctx, cancel = context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if deleted, err := r.DeletePrefix(ctx, "p/"); deleted != 1 || err != nil {
		t.Errorf("second sweep = (%d, %v), want (1, nil)", deleted, err)
	}
	if want := []string{"/bucket/p/1", "/bucket/p/2"}; !slices.Equal(deletes, want) {
		t.Errorf("DELETE requests = %q, want %q", deletes, want)
	}
}

// TestDeletePrefixDoesNotFollowRedirects serves a redirect for DeleteObject
// without deleting the object and answers the redirect target with success.
// Only a direct response to the signed DELETE may count as a deletion:
// net/http turns a DELETE into a GET after a 301, 302 or 303.
func TestDeletePrefixDoesNotFollowRedirects(t *testing.T) {
	t.Parallel()
	for _, status := range []int{
		http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect,
	} {
		for _, injected := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d injected client %v", status, injected), func(t *testing.T) {
				var mu sync.Mutex
				var requests []string
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					mu.Lock()
					defer mu.Unlock()
					requests = append(requests, req.Method+" "+req.URL.Path)
					switch {
					case req.URL.Path == "/moved":
						w.WriteHeader(http.StatusOK)
					case req.Method == http.MethodDelete:
						http.Redirect(w, req, "/moved", status)
					default:
						_, _ = w.Write([]byte("<ListBucketResult><Contents><Key>p/1</Key><Size>1</Size></Contents></ListBucketResult>"))
					}
				}))
				defer srv.Close()
				r := &R2{Endpoint: srv.URL, Bucket: "bucket", AccessKeyID: "k", SecretAccessKey: "s"}
				if injected {
					r.Client = srv.Client()
				}
				deleted, err := r.DeletePrefix(t.Context(), "p/")
				if want := fmt.Sprintf("objectstore: delete status %d", status); deleted != 0 || err == nil || err.Error() != want {
					t.Fatalf("DeletePrefix = (%d, %v), want (0, %q)", deleted, err, want)
				}
				mu.Lock()
				defer mu.Unlock()
				if want := []string{"GET /bucket", "DELETE /bucket/p/1"}; !slices.Equal(requests, want) {
					t.Fatalf("requests = %q, want %q", requests, want)
				}
				if injected && r.Client.CheckRedirect != nil {
					t.Fatal("DeletePrefix changed the redirect policy of the supplied client")
				}
			})
		}
	}
}

type listPage struct {
	body   string
	status int
}

// listServer serves the ListObjectsV2 pages that pages maps by continuation
// token ("" is the first page) and records every request token.
func listServer(t *testing.T, prefix string, pages map[string]listPage) (*R2, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var tokens []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		query := req.URL.Query()
		token := query.Get("continuation-token")
		tokens = append(tokens, token)
		if req.Method == http.MethodDelete {
			t.Errorf("unexpected DELETE request for %q", req.URL.Path)
		}
		page, ok := pages[token]
		if req.Method != http.MethodGet || query.Get("list-type") != "2" || query.Get("prefix") != prefix || !ok || len(tokens) > len(pages) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if page.status != 0 {
			w.WriteHeader(page.status)
		}
		_, _ = w.Write([]byte(page.body))
	}))
	t.Cleanup(srv.Close)
	return &R2{Endpoint: srv.URL, Bucket: "bucket", AccessKeyID: "k", SecretAccessKey: "s"}, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(tokens)
	}
}

// TestListPrefixFollowsContinuationTokens lists three pages and checks that
// every key and its size is returned in order.
func TestListPrefixFollowsContinuationTokens(t *testing.T) {
	t.Parallel()
	const prefix = "organizations/o/snapshots/s/attempts/a/"
	r, tokens := listServer(t, prefix, map[string]listPage{
		"": {body: `<ListBucketResult><Contents><Key>` + prefix + `1</Key><Size>5242880</Size></Contents>` +
			`<IsTruncated>true</IsTruncated><NextContinuationToken>page-2</NextContinuationToken></ListBucketResult>`},
		"page-2": {body: `<ListBucketResult><Contents><Key>` + prefix + `2</Key><Size>17</Size></Contents>` +
			`<IsTruncated>true</IsTruncated><NextContinuationToken>page-3</NextContinuationToken></ListBucketResult>`},
		"page-3": {body: `<ListBucketResult><Contents><Key>` + prefix + `3</Key><Size>0</Size></Contents></ListBucketResult>`},
	})
	got, err := r.ListPrefix(context.Background(), prefix)
	if err != nil {
		t.Fatal(err)
	}
	want := []Object{{Key: prefix + "1", Size: 5 << 20}, {Key: prefix + "2", Size: 17}, {Key: prefix + "3", Size: 0}}
	if !slices.Equal(got, want) {
		t.Fatalf("objects = %v, want %v", got, want)
	}
	if got := tokens(); !slices.Equal(got, []string{"", "page-2", "page-3"}) {
		t.Fatalf("continuation tokens = %q", got)
	}
}

// TestListPrefixRejectsIncompleteListing checks that a truncated page without
// a continuation token and a failed request return an error instead of a
// partial list.
func TestListPrefixRejectsIncompleteListing(t *testing.T) {
	t.Parallel()
	const prefix = "p/"
	const firstPage = `<ListBucketResult><Contents><Key>p/1</Key><Size>1</Size></Contents><IsTruncated>true</IsTruncated>`
	for _, tc := range []struct {
		name       string
		pages      map[string]listPage
		wantTokens []string
		wantError  string
	}{
		{
			name:       "missing continuation token",
			pages:      map[string]listPage{"": {body: firstPage + "</ListBucketResult>"}},
			wantTokens: []string{""},
			wantError:  "objectstore: truncated list without a continuation token",
		},
		{
			name: "second page returns HTTP 400",
			pages: map[string]listPage{
				"":       {body: firstPage + "<NextContinuationToken>page-2</NextContinuationToken></ListBucketResult>"},
				"page-2": {status: http.StatusBadRequest},
			},
			wantTokens: []string{"", "page-2"},
			wantError:  "objectstore: list status 400",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, tokens := listServer(t, prefix, tc.pages)
			got, err := r.ListPrefix(t.Context(), prefix)
			if len(got) != 0 || err == nil || err.Error() != tc.wantError {
				t.Errorf("ListPrefix = (%v, %v), want zero objects and error %q", got, err, tc.wantError)
			}
			if got := tokens(); !slices.Equal(got, tc.wantTokens) {
				t.Errorf("request tokens = %q, want %q", got, tc.wantTokens)
			}
		})
	}
}

func TestListPrefixAndDeletePrefixRejectInvalidPages(t *testing.T) {
	t.Parallel()
	const prefix = "p/"
	const wrongRoot = `<Error><Code>InternalError</Code></Error>`
	const pageWithObject = `<ListBucketResult><Contents><Key>p/1</Key><Size>1</Size></Contents>`
	const truncatedPage = pageWithObject + `<IsTruncated>true</IsTruncated>`
	const nextPage = `<NextContinuationToken>more</NextContinuationToken></ListBucketResult>`
	const unexpectedToken = "objectstore: continuation token on a list page without IsTruncated=true"
	const outsidePrefix = "objectstore: listed object key is outside the requested prefix"
	pageWithToken := func(token string) string {
		return truncatedPage + "<NextContinuationToken>" + token + "</NextContinuationToken></ListBucketResult>"
	}
	for _, tc := range []struct {
		name       string
		pages      map[string]listPage
		wantTokens []string
		wantError  string
	}{
		{
			name: "omitted token", pages: map[string]listPage{"": {body: truncatedPage + "</ListBucketResult>"}},
			wantTokens: []string{""}, wantError: "objectstore: truncated list without a continuation token",
		},
		{
			name: "empty token", pages: map[string]listPage{"": {body: pageWithToken("")}},
			wantTokens: []string{""}, wantError: "objectstore: truncated list without a continuation token",
		},
		{
			name:       "token with omitted truncation flag",
			pages:      map[string]listPage{"": {body: pageWithObject + nextPage}},
			wantTokens: []string{""}, wantError: unexpectedToken,
		},
		{
			name:       "token with false truncation flag",
			pages:      map[string]listPage{"": {body: pageWithObject + `<IsTruncated>false</IsTruncated>` + nextPage}},
			wantTokens: []string{""}, wantError: unexpectedToken,
		},
		{
			name: "token with omitted truncation flag on later page",
			pages: map[string]listPage{
				"":     {body: pageWithToken("next")},
				"next": {body: `<ListBucketResult><Contents><Key>p/2</Key><Size>2</Size></Contents>` + nextPage},
			},
			wantTokens: []string{"", "next"}, wantError: unexpectedToken,
		},
		{
			name: "wrong root on first page", pages: map[string]listPage{"": {body: wrongRoot}},
			wantTokens: []string{""}, wantError: "expected element type <ListBucketResult> but have <Error>",
		},
		{
			name: "wrong root on later page", pages: map[string]listPage{"": {body: pageWithToken("next")}, "next": {body: wrongRoot}},
			wantTokens: []string{"", "next"}, wantError: "expected element type <ListBucketResult> but have <Error>",
		},
		{
			name: "missing object size on later page",
			pages: map[string]listPage{
				"":     {body: pageWithToken("next")},
				"next": {body: `<ListBucketResult><Contents><Key>p/2</Key></Contents></ListBucketResult>`},
			},
			wantTokens: []string{"", "next"}, wantError: "objectstore: listed object missing Size",
		},
		{
			name: "missing object key on later page",
			pages: map[string]listPage{
				"":     {body: pageWithToken("next")},
				"next": {body: `<ListBucketResult><Contents><Size>2</Size></Contents></ListBucketResult>`},
			},
			wantTokens: []string{"", "next"}, wantError: "objectstore: listed object has an empty Key",
		},
		{
			name: "empty object key on later page",
			pages: map[string]listPage{
				"":     {body: pageWithToken("next")},
				"next": {body: `<ListBucketResult><Contents><Key></Key><Size>2</Size></Contents></ListBucketResult>`},
			},
			wantTokens: []string{"", "next"}, wantError: "objectstore: listed object has an empty Key",
		},
		{
			name: "negative object size on later page",
			pages: map[string]listPage{
				"":     {body: pageWithToken("next")},
				"next": {body: `<ListBucketResult><Contents><Key>p/2</Key><Size>-1</Size></Contents></ListBucketResult>`},
			},
			wantTokens: []string{"", "next"}, wantError: "objectstore: listed object has a negative Size",
		},
		{
			name:       "key outside the prefix on first page",
			pages:      map[string]listPage{"": {body: `<ListBucketResult><Contents><Key>other/1</Key><Size>1</Size></Contents></ListBucketResult>`}},
			wantTokens: []string{""}, wantError: outsidePrefix,
		},
		{
			name: "key outside the prefix after a valid page",
			pages: map[string]listPage{
				"":     {body: pageWithToken("next")},
				"next": {body: `<ListBucketResult><Contents><Key>p/2</Key><Size>2</Size></Contents><Contents><Key>other/3</Key><Size>3</Size></Contents></ListBucketResult>`},
			},
			wantTokens: []string{"", "next"}, wantError: outsidePrefix,
		},
		{
			name: "immediate repeat", pages: map[string]listPage{"": {body: pageWithToken("page-2")}, "page-2": {body: pageWithToken("page-2")}},
			wantTokens: []string{"", "page-2"}, wantError: "objectstore: repeated list continuation token",
		},
		{
			name: "cycle", pages: map[string]listPage{"": {body: pageWithToken("page-2")}, "page-2": {body: pageWithToken("page-3")}, "page-3": {body: pageWithToken("page-2")}},
			wantTokens: []string{"", "page-2", "page-3"}, wantError: "objectstore: repeated list continuation token",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			t.Run("ListPrefix", func(t *testing.T) {
				r, tokens := listServer(t, prefix, tc.pages)
				got, err := r.ListPrefix(ctx, prefix)
				if got != nil || err == nil || err.Error() != tc.wantError {
					t.Fatalf("ListPrefix = (%v, %v), want nil objects and error %q", got, err, tc.wantError)
				}
				if got := tokens(); !slices.Equal(got, tc.wantTokens) {
					t.Fatalf("request tokens = %q, want %q", got, tc.wantTokens)
				}
			})
			t.Run("DeletePrefix", func(t *testing.T) {
				r, tokens := listServer(t, prefix, tc.pages)
				if deleted, err := r.DeletePrefix(ctx, prefix); deleted != 0 || err == nil || err.Error() != tc.wantError {
					t.Fatalf("DeletePrefix = (%d, %v), want (0, %q)", deleted, err, tc.wantError)
				}
				if got := tokens(); !slices.Equal(got, tc.wantTokens) {
					t.Fatalf("request tokens = %q, want %q", got, tc.wantTokens)
				}
			})
		})
	}
}

// TestListPrefixRejectsMalformedValuesAndTrailingContent checks that empty or
// invalid Size and IsTruncated text, an oversized body and trailing content
// fail the whole listing without partial objects or deletes.
func TestListPrefixRejectsMalformedValuesAndTrailingContent(t *testing.T) {
	t.Parallel()
	const prefix = "p/"
	const root = `<ListBucketResult><Contents><Key>p/1</Key><Size>1</Size></Contents>`
	const valid = root + `</ListBucketResult>`
	const nextToken = `<NextContinuationToken>next</NextContinuationToken>`
	firstPage := func(extra string) map[string]listPage {
		return map[string]listPage{"": {body: extra}}
	}
	laterPage := func(body string) map[string]listPage {
		return map[string]listPage{
			"":     {body: root + `<IsTruncated>true</IsTruncated>` + nextToken + `</ListBucketResult>`},
			"next": {body: body},
		}
	}
	pad := func(n int) string { return strings.Repeat(" ", n) }
	for _, tc := range []struct {
		name       string
		pages      map[string]listPage
		wantTokens []string
		wantError  string
	}{
		{"empty Size", firstPage(`<ListBucketResult><Contents><Key>p/1</Key><Size></Size></Contents></ListBucketResult>`), []string{""}, `objectstore: listed object has an invalid Size ""`},
		{"whitespace Size", firstPage(`<ListBucketResult><Contents><Key>p/1</Key><Size>  </Size></Contents></ListBucketResult>`), []string{""}, `objectstore: listed object has an invalid Size "  "`},
		{"non-numeric Size", firstPage(`<ListBucketResult><Contents><Key>p/1</Key><Size>abc</Size></Contents></ListBucketResult>`), []string{""}, `objectstore: listed object has an invalid Size "abc"`},
		{"empty Size on later page", laterPage(`<ListBucketResult><Contents><Key>p/2</Key><Size/></Contents></ListBucketResult>`), []string{"", "next"}, `objectstore: listed object has an invalid Size ""`},
		{"empty IsTruncated", firstPage(root + `<IsTruncated></IsTruncated></ListBucketResult>`), []string{""}, `objectstore: invalid IsTruncated ""`},
		{"invalid IsTruncated", firstPage(root + `<IsTruncated>maybe</IsTruncated></ListBucketResult>`), []string{""}, `objectstore: invalid IsTruncated "maybe"`},
		{"empty IsTruncated on later page", laterPage(root + `<IsTruncated/></ListBucketResult>`), []string{"", "next"}, `objectstore: invalid IsTruncated ""`},
		{"trailing text", firstPage(valid + `garbage`), []string{""}, "objectstore: unexpected content after the list response"},
		{"leading text", firstPage(`garbage` + valid), []string{""}, "objectstore: unexpected content before the list response"},
		{"leading text after declaration", firstPage(`<?xml version="1.0" encoding="UTF-8"?>garbage` + valid), []string{""}, "objectstore: unexpected content before the list response"},
		{"leading text after comment", firstPage(`<!-- c -->garbage` + valid), []string{""}, "objectstore: unexpected content before the list response"},
		{"leading processing instruction", firstPage(`<?foo bar?>` + valid), []string{""}, "objectstore: unexpected content before the list response"},
		{"processing instruction after declaration", firstPage(`<?xml version="1.0" encoding="UTF-8"?><?foo bar?>` + valid), []string{""}, "objectstore: unexpected content before the list response"},
		{"leading text on later page", laterPage(`garbage` + valid), []string{"", "next"}, "objectstore: unexpected content before the list response"},
		{"second root", firstPage(valid + valid), []string{""}, "objectstore: unexpected content after the list response"},
		{"trailing malformed element", firstPage(valid + `<broken`), []string{""}, "XML syntax error on line 1: unexpected EOF"},
		{"trailing content on later page", laterPage(valid + valid), []string{"", "next"}, "objectstore: unexpected content after the list response"},
		{"body over the limit", firstPage(valid + pad(maxListBodyBytes-len(valid)+1)), []string{""}, "objectstore: list response exceeds 16777216 bytes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, tokens := listServer(t, prefix, tc.pages)
			got, err := r.ListPrefix(t.Context(), prefix)
			if got != nil || err == nil || err.Error() != tc.wantError {
				t.Fatalf("ListPrefix = (%v, %v), want nil objects and error %q", got, err, tc.wantError)
			}
			if got := tokens(); !slices.Equal(got, tc.wantTokens) {
				t.Fatalf("request tokens = %q, want %q", got, tc.wantTokens)
			}
			r, _ = listServer(t, prefix, tc.pages)
			if deleted, err := r.DeletePrefix(t.Context(), prefix); deleted != 0 || err == nil || err.Error() != tc.wantError {
				t.Fatalf("DeletePrefix = (%d, %v), want (0, %q)", deleted, err, tc.wantError)
			}
		})
	}
}

// TestListPrefixAcceptsValidDocumentsAtTheEdges checks the valid documents
// next to the rejected ones: a zero Size, a body of exactly the limit,
// trailing whitespace and comments, and an absent IsTruncated.
func TestListPrefixAcceptsValidDocumentsAtTheEdges(t *testing.T) {
	t.Parallel()
	const prefix = "p/"
	const valid = `<ListBucketResult><Contents><Key>p/1</Key><Size>0</Size></Contents></ListBucketResult>`
	for name, body := range map[string]string{
		"zero size":                valid,
		"trailing whitespace":      valid + " \n\t\r\n",
		"trailing comment":         valid + "\n<!-- done -->\n",
		"leading whitespace":       " \n\t\r\n" + valid,
		"leading declaration":      `<?xml version="1.0" encoding="UTF-8"?>` + "\n" + valid,
		"leading comment":          "<!-- start -->\n" + valid,
		"declaration then comment": `<?xml version="1.0" encoding="UTF-8"?>` + "\n<!-- start -->\n" + valid,
		"body exactly at limit":    valid + strings.Repeat(" ", maxListBodyBytes-len(valid)),
		"whitespace around values": `<ListBucketResult><Contents><Key>p/1</Key><Size> 0 </Size></Contents><IsTruncated> false </IsTruncated></ListBucketResult>`,
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := listServer(t, prefix, map[string]listPage{"": {body: body}})
			want := []Object{{Key: "p/1", Size: 0}}
			if got, err := r.ListPrefix(t.Context(), prefix); err != nil || !slices.Equal(got, want) {
				t.Fatalf("ListPrefix = (%v, %v), want (%v, nil)", got, err, want)
			}
		})
	}
}

func TestListPrefixAcceptsNamespacedEmptyListing(t *testing.T) {
	t.Parallel()
	const prefix = "p/"
	r, _ := listServer(t, prefix, map[string]listPage{
		"": {body: `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><IsTruncated>false</IsTruncated></ListBucketResult>`},
	})
	if got, err := r.ListPrefix(context.Background(), prefix); err != nil || len(got) != 0 {
		t.Fatalf("ListPrefix = (%v, %v), want an empty listing", got, err)
	}
}

func TestListPrefixAcceptsSinglePageWithoutTruncationFlag(t *testing.T) {
	t.Parallel()
	const prefix = "p/"
	r, tokens := listServer(t, prefix, map[string]listPage{
		"": {body: `<ListBucketResult><Contents><Key>p/1</Key><Size>1</Size></Contents></ListBucketResult>`},
	})
	want := []Object{{Key: "p/1", Size: 1}}
	if got, err := r.ListPrefix(t.Context(), prefix); err != nil || !slices.Equal(got, want) {
		t.Fatalf("ListPrefix = (%v, %v), want (%v, nil)", got, err, want)
	}
	if got := tokens(); !slices.Equal(got, []string{""}) {
		t.Fatalf("request tokens = %q, want one request without a token", got)
	}
}

// finalPageRoundTripper serves each listing page from pages in request order.
// Closing the body of the page whose index equals endAt calls onClose, after
// the body was read and before the page is decoded, so a test can end the
// listing context while the page is processed locally.
type finalPageRoundTripper struct {
	mu      sync.Mutex
	pages   []string
	endAt   int
	onClose func()
	methods []string
}

func (rt *finalPageRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.methods = append(rt.methods, req.Method)
	if req.Method != http.MethodGet {
		return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody, Request: req}, nil
	}
	page := 0
	for _, m := range rt.methods {
		if m == http.MethodGet {
			page++
		}
	}
	page--
	if page >= len(rt.pages) {
		return nil, fmt.Errorf("unexpected list request %d", page)
	}
	var onClose func()
	if page == rt.endAt {
		onClose = rt.onClose
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       &closeHookBody{Reader: strings.NewReader(rt.pages[page]), onClose: onClose},
		Request:    req,
	}, nil
}

func (rt *finalPageRoundTripper) count(method string) int {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	n := 0
	for _, m := range rt.methods {
		if m == method {
			n++
		}
	}
	return n
}

type closeHookBody struct {
	*strings.Reader
	onClose func()
}

func (b *closeHookBody) Close() error {
	if b.onClose != nil {
		b.onClose()
	}
	return nil
}

const (
	finalPageBody = `<ListBucketResult><Contents><Key>p/part</Key><Size>1</Size></Contents>` +
		`<IsTruncated>false</IsTruncated></ListBucketResult>`
	firstPageBody = `<ListBucketResult><Contents><Key>p/first</Key><Size>2</Size></Contents>` +
		`<IsTruncated>true</IsTruncated><NextContinuationToken>page-2</NextContinuationToken></ListBucketResult>`
)

func finalPageStore(rt *finalPageRoundTripper) *R2 {
	return &R2{
		Endpoint:        "https://acct.r2.cloudflarestorage.com",
		Bucket:          "snapshots",
		AccessKeyID:     "k",
		SecretAccessKey: "s",
		Client:          &http.Client{Transport: rt},
	}
}

// TestListPrefixHonorsContextEndedDuringFinalPage checks that a cancellation
// or a deadline that ends while the final page is processed fails the
// listing, discards the entries of earlier pages and stops DeletePrefix
// before it deletes anything. An active context is the control.
func TestListPrefixHonorsContextEndedDuringFinalPage(t *testing.T) {
	t.Parallel()
	// endContext ends the listing context from the body close of the final
	// page and reports the context error that ListPrefix must wrap.
	type endContext func(t *testing.T) (ctx context.Context, end func(), want error)
	cancelCase := func(t *testing.T) (context.Context, func(), error) {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		return ctx, cancel, context.Canceled
	}
	deadlineCase := func(t *testing.T) (context.Context, func(), error) {
		// The parent stays active; only the child deadline ends.
		parent, cancelParent := context.WithCancel(context.Background())
		t.Cleanup(cancelParent)
		ctx, cancel := context.WithTimeout(parent, 50*time.Millisecond)
		t.Cleanup(cancel)
		return ctx, func() {
			<-ctx.Done()
			if parent.Err() != nil {
				t.Error("the parent context ended before the listing deadline")
			}
		}, context.DeadlineExceeded
	}
	activeCase := func(t *testing.T) (context.Context, func(), error) {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		return ctx, func() {}, nil
	}
	for _, tc := range []struct {
		name  string
		pages []string
		ctx   endContext
		want  []Object
	}{
		{name: "canceled single page", pages: []string{finalPageBody}, ctx: cancelCase},
		{name: "deadline single page with a live parent", pages: []string{finalPageBody}, ctx: deadlineCase},
		{name: "canceled final of two pages", pages: []string{firstPageBody, finalPageBody}, ctx: cancelCase},
		{name: "deadline final of two pages", pages: []string{firstPageBody, finalPageBody}, ctx: deadlineCase},
		{
			name: "active context returns every page", pages: []string{firstPageBody, finalPageBody}, ctx: activeCase,
			want: []Object{{Key: "p/first", Size: 2}, {Key: "p/part", Size: 1}},
		},
	} {
		t.Run("ListPrefix "+tc.name, func(t *testing.T) {
			ctx, end, wantErr := tc.ctx(t)
			rt := &finalPageRoundTripper{pages: tc.pages, endAt: len(tc.pages) - 1, onClose: end}
			got, err := finalPageStore(rt).ListPrefix(ctx, "p/")
			if wantErr == nil {
				if err != nil || !slices.Equal(got, tc.want) {
					t.Fatalf("ListPrefix = (%v, %v), want (%v, nil)", got, err, tc.want)
				}
				return
			}
			if !errors.Is(err, wantErr) {
				t.Fatalf("ListPrefix error = %v, want errors.Is %v", err, wantErr)
			}
			if got != nil {
				t.Fatalf("ListPrefix objects = %v, want nil", got)
			}
			if n := rt.count(http.MethodGet); n != len(tc.pages) {
				t.Fatalf("list requests = %d, want %d", n, len(tc.pages))
			}
		})
	}
	for _, tc := range []struct {
		name string
		ctx  endContext
	}{
		{name: "canceled", ctx: cancelCase},
		{name: "deadline with a live parent", ctx: deadlineCase},
		{name: "active", ctx: activeCase},
	} {
		t.Run("DeletePrefix "+tc.name, func(t *testing.T) {
			ctx, end, wantErr := tc.ctx(t)
			rt := &finalPageRoundTripper{pages: []string{finalPageBody}, onClose: end}
			deleted, err := finalPageStore(rt).DeletePrefix(ctx, "p/")
			deletes := rt.count(http.MethodDelete)
			if wantErr == nil {
				if deleted != 1 || err != nil || deletes != 1 {
					t.Fatalf("DeletePrefix = (%d, %v) with %d DELETE requests, want (1, nil) with 1 request", deleted, err, deletes)
				}
				return
			}
			if deleted != 0 || !errors.Is(err, wantErr) {
				t.Fatalf("DeletePrefix = (%d, %v), want 0 and errors.Is %v", deleted, err, wantErr)
			}
			if deletes != 0 {
				t.Fatalf("DELETE requests = %d, want 0", deletes)
			}
		})
	}
}
