// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRunArchiveSettingsAndRequests(t *testing.T) {
	for _, key := range []string{"R2_BUCKET", "R2_ENDPOINT", "R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY"} {
		t.Setenv(key, "")
	}
	if archive, err := runArchive(); archive != nil || err != nil {
		t.Fatal("expected inline storage before configuration")
	}
	t.Setenv("R2_BUCKET", "history")
	if _, err := runArchive(); err == nil {
		t.Fatal("accepted incomplete settings")
	}
	t.Setenv("R2_ACCESS_KEY_ID", "fixture")
	t.Setenv("R2_SECRET_ACCESS_KEY", "secret")
	for _, endpoint := range []string{"http://example.com", "https://example.com/path", "https://user@example.com"} {
		t.Setenv("R2_ENDPOINT", endpoint)
		if _, err := runArchive(); err == nil {
			t.Fatal("accepted invalid endpoint")
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/history/redirect" {
			http.Redirect(w, r, "/history/runs/fixture.json", http.StatusTemporaryRedirect)
			return
		}
		data, err := io.ReadAll(r.Body)
		if err != nil || r.URL.Path != "/history/runs/fixture.json" ||
			!strings.Contains(r.Header.Get("Authorization"), "/auto/s3/aws4_request") ||
			r.Header.Get("X-Amz-Content-Sha256") != fmt.Sprintf("%x", sha256.Sum256(data)) {
			t.Error("invalid signed request")
		}
		switch r.Method {
		case http.MethodPut:
			if string(data) != "data" {
				t.Error("incorrect payload")
			}
		case http.MethodGet:
			_, _ = io.WriteString(w, "data")
		default:
			t.Error("unexpected method")
		}
	}))
	defer srv.Close()
	t.Setenv("R2_ENDPOINT", srv.URL+"/")
	a, err := runArchive()
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Put(t.Context(), "runs/fixture.json", []byte("data")); err != nil {
		t.Fatal(err)
	}
	if data, err := a.Get(t.Context(), "runs/fixture.json", 4); err != nil || string(data) != "data" {
		t.Fatalf("read: %v", err)
	}
	if data, err := a.Get(t.Context(), "runs/fixture.json", 1); err != nil || len(data) != 2 {
		t.Fatalf("missing size bound: %v", err)
	}
	if _, err := a.Get(t.Context(), "redirect", 4); err == nil {
		t.Fatal("followed redirect")
	}
}
