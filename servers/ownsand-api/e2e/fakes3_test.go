// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeBucket is the bucket of the fake S3 store.
const fakeBucket = "ownsand-e2e"

// fakeS3 is a path-style S3 endpoint in memory: presigned PUT and GET of
// objects, ListObjectsV2 and DELETE. It checks that each request is signed
// (a presigned query or an Authorization header) but does not verify the
// signature; the control plane's signer has its own unit tests.
type fakeS3 struct {
	url string
	mu  sync.Mutex
	// objects maps keys (without the bucket) to their content.
	objects map[string][]byte
	// objectGets records every object GET, including requests for missing keys.
	objectGets []string
	// gate, while set, holds every PUT before it stores the object, so a
	// test can interrupt an export mid-transfer. putHeld receives the key
	// of each held PUT.
	gate    chan struct{}
	putHeld chan string
}

// holdPuts makes every PUT wait until releasePuts or until the client
// gives up (a killed agent); a held PUT stores nothing in that case.
func (f *fakeS3) holdPuts() {
	f.mu.Lock()
	f.gate = make(chan struct{})
	f.putHeld = make(chan string, 64)
	f.mu.Unlock()
}

// releasePuts lets the held PUTs and later PUTs store their objects.
func (f *fakeS3) releasePuts() {
	f.mu.Lock()
	if f.gate != nil {
		close(f.gate)
		f.gate = nil
	}
	f.mu.Unlock()
}

// waitPutHeld returns the key of a held PUT before it stores the object.
func (f *fakeS3) waitPutHeld(t *testing.T) string {
	t.Helper()
	f.mu.Lock()
	held := f.putHeld
	f.mu.Unlock()
	select {
	case key := <-held:
		return key
	case <-time.After(60 * time.Second):
		t.Fatal("no part upload reached the object store")
		return ""
	}
}

func newFakeS3(t *testing.T) *fakeS3 {
	f := &fakeS3{objects: map[string][]byte{}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	f.url = srv.URL
	return f
}

// newFakeS3Client returns an HTTP client with its own transport.
//
// A client without a transport shares http.DefaultTransport, and every
// httptest.Server.Close in a parallel test calls CloseIdleConnections on that
// shared transport. That call can close a connection that a request on
// another test's fake S3 client has just taken from the idle pool, so the
// request fails with "http: CloseIdleConnections called". A private transport
// keeps the connections of one test out of reach of the other tests.
func newFakeS3Client(t *testing.T) *http.Client {
	t.Helper()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: 10 * time.Second}
}

// sizes returns the size of every object whose key starts with prefix.
func (f *fakeS3) sizes(prefix string) map[string]int {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]int{}
	for k, v := range f.objects {
		if strings.HasPrefix(k, prefix) {
			out[k] = len(v)
		}
	}
	return out
}

func (f *fakeS3) keys(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for k := range f.objects {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func (f *fakeS3) getPosition() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.objectGets)
}

func (f *fakeS3) getsSince(position int) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.objectGets[position:])
}

func (f *fakeS3) serve(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("X-Amz-Signature") == "" && !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
		http.Error(w, "unsigned request", http.StatusForbidden)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/")
	bucket, key, _ := strings.Cut(path, "/")
	if bucket != fakeBucket {
		http.Error(w, "no such bucket", http.StatusNotFound)
		return
	}
	switch {
	case r.Method == http.MethodPut && key != "":
		f.mu.Lock()
		gate, held := f.gate, f.putHeld
		f.mu.Unlock()

		// Read the body so HTTP/1 can detect a disconnect while the PUT waits.
		data, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ctx := r.Context()
		if gate != nil {
			select {
			case held <- key:
			case <-gate:
			case <-ctx.Done():
				return
			}
			select {
			case <-gate:
			case <-ctx.Done():
				return
			}
		}
		f.mu.Lock()
		if ctx.Err() != nil {
			f.mu.Unlock()
			return
		}
		f.objects[key] = data
		f.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodGet && key != "":
		f.mu.Lock()
		f.objectGets = append(f.objectGets, key)
		data, ok := f.objects[key]
		f.mu.Unlock()
		if !ok {
			http.Error(w, "no such key", http.StatusNotFound)
			return
		}
		_, _ = w.Write(data)
	case r.Method == http.MethodGet && q.Get("list-type") == "2":
		type content struct {
			Key  string `xml:"Key"`
			Size int    `xml:"Size"`
		}
		var res struct {
			XMLName     xml.Name  `xml:"ListBucketResult"`
			Contents    []content `xml:"Contents"`
			IsTruncated bool      `xml:"IsTruncated"`
		}
		sizes := f.sizes(q.Get("prefix"))
		for _, k := range slices.Sorted(maps.Keys(sizes)) {
			res.Contents = append(res.Contents, content{Key: k, Size: sizes[k]})
		}
		w.Header().Set("Content-Type", "application/xml")
		_ = xml.NewEncoder(w).Encode(res)
	case r.Method == http.MethodDelete && key != "":
		f.mu.Lock()
		delete(f.objects, key)
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "unsupported", http.StatusMethodNotAllowed)
	}
}

type fakeS3ListEntry struct {
	Key  string `xml:"Key"`
	Size string `xml:"Size"`
}

func putFakeS3Object(client *http.Client, f *fakeS3, key, body string) error {
	req, err := http.NewRequest(http.MethodPut, f.url+"/"+fakeBucket+"/"+key+"?X-Amz-Signature=test", strings.NewReader(body))
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("PUT %s: status %s", key, res.Status)
	}
	return nil
}

func listFakeS3Objects(t *testing.T, ctx context.Context, client *http.Client, f *fakeS3, prefix string) []fakeS3ListEntry {
	t.Helper()
	query := url.Values{"list-type": {"2"}, "prefix": {prefix}, "X-Amz-Signature": {"test"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.url+"/"+fakeBucket+"?"+query.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("list %q: status %s", prefix, res.Status)
	}
	if got := res.Header.Get("Content-Type"); got != "application/xml" {
		t.Fatalf("list %q: Content-Type = %q, want application/xml", prefix, got)
	}
	var listing struct {
		XMLName     xml.Name          `xml:"ListBucketResult"`
		Contents    []fakeS3ListEntry `xml:"Contents"`
		IsTruncated string            `xml:"IsTruncated"`
	}
	if err := xml.NewDecoder(res.Body).Decode(&listing); err != nil {
		t.Fatalf("list %q: decode XML: %v", prefix, err)
	}
	if listing.IsTruncated != "false" {
		t.Fatalf("list %q: IsTruncated = %q, want false", prefix, listing.IsTruncated)
	}
	return listing.Contents
}

func TestFakeS3ListObjectsV2(t *testing.T) {
	t.Parallel()
	f := newFakeS3(t)
	client := newFakeS3Client(t)
	for _, object := range []struct{ key, body string }{
		{"parts/2", ""},
		{"parts/1", "abc"},
		{"other/1", "x"},
	} {
		if err := putFakeS3Object(client, f, object.key, object.body); err != nil {
			t.Fatal(err)
		}
	}

	want := []fakeS3ListEntry{{Key: "parts/1", Size: "3"}, {Key: "parts/2", Size: "0"}}
	if got := listFakeS3Objects(t, t.Context(), client, f, "parts/"); !slices.Equal(got, want) {
		t.Fatalf("list parts/: entries = %v, want %v", got, want)
	}
}

func TestFakeS3ListObjectsV2ConcurrentPut(t *testing.T) {
	t.Parallel()
	f := newFakeS3(t)
	defer f.releasePuts()
	client := newFakeS3Client(t)

	for round := range 64 {
		prefix := fmt.Sprintf("parts/%d/", round)
		key := prefix + "1"
		f.holdPuts()
		putDone := make(chan error, 1)
		go func() {
			putDone <- putFakeS3Object(client, f, key, "abc")
		}()
		if got := f.waitPutHeld(t); got != key {
			t.Fatalf("held PUT key = %q, want %q", got, key)
		}
		// Release the pending PUT as the client sends the listing request.
		ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{
			WroteRequest: func(httptrace.WroteRequestInfo) { f.releasePuts() },
		})
		got := listFakeS3Objects(t, ctx, client, f, prefix)
		if err := <-putDone; err != nil {
			t.Fatal(err)
		}

		want := []fakeS3ListEntry{{Key: key, Size: "3"}}
		if len(got) != 0 && !slices.Equal(got, want) {
			t.Fatalf("list %q during PUT: entries = %v, want none or %v", prefix, got, want)
		}
		if got := listFakeS3Objects(t, t.Context(), client, f, prefix); !slices.Equal(got, want) {
			t.Fatalf("list %q after PUT: entries = %v, want %v", prefix, got, want)
		}
	}
}

func TestFakeS3HeldPutDisconnect(t *testing.T) {
	t.Parallel()
	f := &fakeS3{objects: map[string][]byte{}}
	putExited := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.serve(w, r)
		putExited <- struct{}{}
	}))
	t.Cleanup(srv.Close)
	f.url = srv.URL
	f.holdPuts()
	t.Cleanup(f.releasePuts)

	client := srv.Client()
	client.Timeout = 10 * time.Second
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, f.url+"/"+fakeBucket+"/canceled?X-Amz-Signature=test", strings.NewReader("abc"))
	if err != nil {
		t.Fatal(err)
	}
	canceledPut := make(chan error, 1)
	go func() {
		res, err := client.Do(req)
		if err == nil {
			res.Body.Close()
		}
		canceledPut <- err
	}()
	if got := f.waitPutHeld(t); got != "canceled" {
		t.Fatalf("held PUT key = %q, want canceled", got)
	}
	cancel()
	select {
	case <-putExited:
	case <-time.After(5 * time.Second):
		t.Fatal("canceled HTTP/1 PUT handler did not exit while the gate was held")
	}
	if err := <-canceledPut; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled PUT error = %v, want context canceled", err)
	}

	livePut := make(chan error, 1)
	go func() {
		livePut <- putFakeS3Object(client, f, "live", "xyz")
	}()
	if got := f.waitPutHeld(t); got != "live" {
		t.Fatalf("held PUT key = %q, want live", got)
	}
	if got := f.sizes(""); len(got) != 0 {
		t.Fatalf("stored objects while PUTs were held = %v, want none", got)
	}
	f.releasePuts()
	if err := <-livePut; err != nil {
		t.Fatal(err)
	}
	if got, want := f.sizes(""), map[string]int{"live": 3}; !maps.Equal(got, want) {
		t.Fatalf("stored objects after release = %v, want %v", got, want)
	}
}

func TestFakeS3ImportPartGets(t *testing.T) {
	t.Parallel()
	f := newFakeS3(t)
	client := newFakeS3Client(t)
	retry := []string{"retry/1", "retry/2"}
	abandoned := []string{"abandoned/1", "abandoned/2"}
	for _, key := range retry {
		if err := putFakeS3Object(client, f, key, "same bytes"); err != nil {
			t.Fatal(err)
		}
	}

	getPart := func(key string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.url+"/"+fakeBucket+"/"+key+"?X-Amz-Signature=test", nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: status %s", key, res.Status)
		}
	}

	// The trace starts after this GET and excludes the bucket listing and
	// the late writes from the abandoned attempt.
	getPart(retry[0])
	position := f.getPosition()
	for _, key := range abandoned {
		if err := putFakeS3Object(client, f, key, "same bytes"); err != nil {
			t.Fatal(err)
		}
	}
	listFakeS3Objects(t, t.Context(), client, f, "")
	for _, tc := range []struct {
		name    string
		gets    []string
		wantErr bool
	}{
		{name: "empty", wantErr: true},
		{name: "retry only with repeats", gets: []string{retry[0], retry[1], retry[0]}},
		{name: "abandoned only", gets: abandoned, wantErr: true},
		{name: "mixed", gets: []string{retry[0], retry[1], abandoned[1]}, wantErr: true},
		{name: "missing retry part", gets: []string{retry[0], retry[0]}, wantErr: true},
	} {
		for _, key := range tc.gets {
			getPart(key)
		}
		got := f.getsSince(position)
		if !slices.Equal(got, tc.gets) {
			t.Fatalf("%s: object GET trace = %v, want %v", tc.name, got, tc.gets)
		}
		if err := checkImportPartGets(got, retry); (err != nil) != tc.wantErr {
			t.Errorf("%s: checkImportPartGets returned %v, want error %v", tc.name, err, tc.wantErr)
		}
		position = f.getPosition()
	}
}
