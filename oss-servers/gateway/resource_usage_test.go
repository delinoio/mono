// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestStoredResourceUsage(t *testing.T) {
	t.Parallel()
	g, owner, token := operationTestDB(t)
	var videoComplete atomic.Bool
	const fileData = `{"usage":{"cost":"9"}}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/responses", "/v1/responses/sync", "/v1/responses/sync/cancel", "/v1/responses/streamed", "/v1/responses/late":
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				return
			}
			if strings.Contains(string(raw), `"input":"late"`) {
				io.WriteString(w, `{"id":"late","status":"completed"}`)
				return
			}
			id := "sync"
			if r.URL.Path == "/v1/responses/late" {
				id = "late"
			}
			if strings.Contains(string(raw), `"stream":true`) || r.URL.Path == "/v1/responses/streamed" {
				id = "streamed"
			}
			out := fmt.Sprintf(`{"id":%q,"status":"completed","usage":{"input_tokens":2,"output_tokens":3}}`, id)
			if strings.Contains(string(raw), `"stream":true`) || r.URL.Query().Get("stream") == "true" {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":%s}\n\n", out)
				return
			}
			io.WriteString(w, out)
		case "/api/v1/videos", "/api/v1/videos/video":
			if videoComplete.Load() {
				io.WriteString(w, `{"id":"video","status":"completed","usage":{"cost":"0.000037"}}`)
			} else {
				io.WriteString(w, `{"id":"video","status":"pending"}`)
			}
		case "/v1/files":
			io.WriteString(w, `{"id":"file-up","object":"file","usage":{"cost":"0"}}`)
		case "/v1/files/file-up":
			io.WriteString(w, `{"id":"file-up","object":"file","usage":{"cost":"9"}}`)
		case "/v1/files/file-up/content", "/api/v1/videos/video/content":
			// File downloads can contain JSON even though their bodies are
			// opaque to the gateway.
			io.WriteString(w, fileData)
		default:
			t.Errorf("unexpected upstream path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(upstream.Close)
	if err := g.db.Update(t.Context(), func(s *state) error {
		for _, in := range []struct{ action, body string }{
			{"provider.set", fmt.Sprintf(`{"Name":"loop","BaseURL":%q,"Operations":["/v1/responses","/v1/responses/{id}","/v1/responses/{id}/cancel","/api/v1/videos","/api/v1/videos/{id}","/api/v1/videos/{id}/content","/v1/files","/v1/files/{id}","/v1/files/{id}/content"]}`, upstream.URL)},
			{"alias.set", `{"Name":"default","Routes":[{"Provider":"loop","Model":"fixture","Context":100000,"Features":["streaming"],"InputUSD":"0.000001","OutputUSD":"0.000002","VideoSecondUSD":"0.001"}]}`},
		} {
			if _, err := g.configure(s, owner.Actor, owner.Workspace, in.action, []byte(in.body), time.Now()); err != nil {
				return fmt.Errorf("%s: %w", in.action, err)
			}
		}
		cfg := &s.space(owner.Workspace).Config
		cfg.DefaultAlias = "default"
		// Multipart uploads have no JSON estimate. The fixture reports a zero charge.
		cfg.AllowUnknownPrice = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h := g.handler(http.NotFoundHandler())
	send := func(method, path, contentType, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("%s %s = %d %s", method, path, w.Code, w.Body)
		}
		return w
	}
	get := func(path string) *httptest.ResponseRecorder {
		return send(http.MethodGet, path, "", "")
	}
	const response = "/v1/responses"
	const video = "/api/v1/videos"
	const file = "/v1/files"
	post := func(path, body string) *httptest.ResponseRecorder {
		return send(http.MethodPost, path, "application/json", body)
	}
	idOf := func(body []byte) string {
		t.Helper()
		var out struct {
			ID       string
			Response struct{ ID string }
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		id := out.ID + out.Response.ID
		if id == "" {
			t.Fatalf("missing resource ID in %s", body)
		}
		return id
	}
	// Every excluded operation has a settled, zero-cost trace but no usage.
	const noUsage = -1
	check := func(w *httptest.ResponseRecorder, charge int64) {
		t.Helper()
		id := w.Header().Get("X-Request-ID")
		if err := g.db.View(t.Context(), func(s *state) error {
			trace := s.Requests[id]
			record, found := s.Usage.Records[owner.Workspace][id]
			if trace == nil || trace.Status != "completed" || trace.Unsettled || trace.MicroUSD != max(0, charge) ||
				found != (charge >= 0) || found && record.MicroUSD != charge {
				t.Errorf("request %s: trace=%+v, usage=%+v (exists: %v), expected charge %d", id, trace, record, found, charge)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	created := post(response, `{"input":"sync"}`)
	syncPath := response + "/" + idOf(created.Body.Bytes())
	check(created, 8)
	check(get(syncPath), noUsage)
	check(post(syncPath+"/cancel", "{}"), noUsage)

	streamed := post(response, `{"input":"streamed","stream":true}`)
	frame := strings.TrimSpace(strings.TrimPrefix(streamed.Body.String(), "data: "))
	streamPath := response + "/" + idOf([]byte(frame))
	check(streamed, 8)
	check(get(streamPath+"?stream=true"), noUsage)
	check(get(streamPath), noUsage)

	// A provider can return the first usage on a later retrieval.
	late := post(response, `{"input":"late"}`)
	latePath := response + "/" + idOf(late.Body.Bytes())
	check(get(latePath+"?stream=true"), 8)
	check(get(latePath), noUsage)

	videoCreated := post(video, `{"model":"default","prompt":"clip"}`)
	job := video + "/" + idOf(videoCreated.Body.Bytes())
	check(get(job), noUsage)
	videoComplete.Store(true)
	var polls [4]*httptest.ResponseRecorder
	var wg sync.WaitGroup
	for i := range polls {
		wg.Go(func() { polls[i] = get(job) })
	}
	wg.Wait()
	if err := g.db.View(t.Context(), func(s *state) error {
		var metered int
		for _, w := range polls {
			id := w.Header().Get("X-Request-ID")
			if rec, found := s.Usage.Records[owner.Workspace][id]; found {
				if rec.MicroUSD != 37 {
					t.Errorf("video poll charge = %d", rec.MicroUSD)
				}
				metered++
			}
		}
		if metered != 1 {
			t.Errorf("recorded %d poll reports, want one", metered)
		}
		if _, active := s.Ledger.Active[videoCreated.Header().Get("X-Request-ID")]; active {
			t.Error("video creation remains active")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	check(get(job), noUsage)
	check(get(job+"/content"), noUsage)

	var upload strings.Builder
	form := multipart.NewWriter(&upload)
	part, err := form.CreateFormFile("file", "data.json")
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(part, fileData)
	form.WriteField("purpose", "assistants")
	form.Close()
	fileCreated := send(http.MethodPost, file, form.FormDataContentType(), upload.String())
	filePath := file + "/" + idOf(fileCreated.Body.Bytes())
	check(get(filePath), noUsage)
	content := get(filePath + "/content")
	check(content, noUsage)
	if content.Body.String() != fileData {
		t.Fatal("download changed")
	}
	if err := g.db.View(t.Context(), func(s *state) error {
		var sum int64
		for _, record := range s.Usage.Records[owner.Workspace] {
			sum += record.MicroUSD
		}
		budget := s.Ledger.Accounts[owner.Workspace+"/workspace/"+owner.Workspace]
		if budget.Used != sum || budget.Reserved != 0 {
			t.Errorf("workspace used %d and reserved %d, want %d and 0", budget.Used, budget.Reserved, sum)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
