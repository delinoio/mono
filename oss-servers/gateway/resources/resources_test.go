// SPDX-License-Identifier: Apache-2.0

package resources

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

var now = time.Unix(1800000000, 0)
var alice = Grant{Workspace: "a", Key: "k", BaseURL: "https://proxy.test", Expires: now.Add(time.Hour)}
var bob = Grant{Workspace: "b", Key: "k"}

func TestPrepareAllocationsDoNotDependOnBodySize(t *testing.T) { //nolint:paralleltest // AllocsPerRun requires serial execution.
	var s State
	allocs := func(ids int) float64 {
		body := []byte(`{"model":"m","input":[` + strings.Repeat("1,", ids) + `1]}`)
		parsed := ParseRequest(http.MethodPost, "/v1/embeddings", "", body)
		return testing.AllocsPerRun(10, func() {
			if _, err := s.Prepare(alice, parsed, now); err != nil {
				t.Fatal(err)
			}
		})
	}
	if small, large := allocs(1), allocs(16_384); large > small {
		t.Fatalf("Prepare allocations grow with token IDs: small %.0f, large %.0f", small, large)
	}
}

func TestPreparedBodyRechecksReferences(t *testing.T) {
	t.Parallel()
	s := State{Records: map[string]Record{
		"file_local": {Kind: File, Workspace: alice.Workspace, Key: alice.Key, Account: "a", Upstream: "file_first"},
		"resp_local": {Kind: Response, Workspace: alice.Workspace, Key: alice.Key, Account: "a", Upstream: "resp_first"},
	}}
	parsed := ParseRequest(http.MethodPost, "/v1/responses", "", []byte(`{"previous_response_id":"resp_local","input":[{"file_id":"file_local","file_ids":["file_local"]}]}`))
	first, err := s.Prepare(alice, parsed, now)
	if err != nil || first.Account != "a" {
		t.Fatalf("first admission account %q: %v", first.Account, err)
	}
	body, err := first.UpstreamBody()
	if err != nil || string(body) != `{"input":[{"file_id":"file_first","file_ids":["file_first"]}],"previous_response_id":"resp_first"}` {
		t.Fatalf("first body %s: %v", body, err)
	}
	if _, err := s.Prepare(bob, parsed, now); err != ErrUnavailable {
		t.Fatalf("foreign admission: %v", err)
	}
	file := s.Records["file_local"]
	file.Upstream = "file_second"
	s.Records["file_local"] = file
	next, err := s.Prepare(alice, parsed, now)
	if err != nil || next.Account != first.Account {
		t.Fatalf("next admission account %q: %v", next.Account, err)
	}
	body, err = next.UpstreamBody()
	if err != nil || string(body) != `{"input":[{"file_id":"file_second","file_ids":["file_second"]}],"previous_response_id":"resp_first"}` {
		t.Fatalf("next body %s: %v", body, err)
	}
}

func TestPreparedBodyPreservesReferenceErrorOrder(t *testing.T) {
	t.Parallel()
	parsed := ParseRequest(http.MethodPost, "/v1/embeddings", "", []byte(`{"file_ids":["file_local",42]}`))
	var s State
	if _, err := s.Prepare(alice, parsed, now); err != ErrUnavailable {
		t.Fatalf("unavailable reference before malformed entry: %v", err)
	}
	s.Records = map[string]Record{
		"file_local": {Kind: File, Workspace: alice.Workspace, Key: alice.Key, Account: "a", Upstream: "file_raw"},
	}
	if _, err := s.Prepare(alice, parsed, now); err != ErrInvalid {
		t.Fatalf("authorized reference before malformed entry: %v", err)
	}
}

func prepareRequest(s *State, g Grant, method, path, query string, body []byte, at time.Time) (Request, error) {
	q, err := s.Prepare(g, ParseRequest(method, path, query, body), at)
	if err == nil {
		q.Body, err = q.UpstreamBody()
	}
	return q, err
}

func prepare(t *testing.T, s *State, g Grant, method, path, body string) Request {
	t.Helper()
	q, err := prepareRequest(s, g, method, path, "", []byte(body), now)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func result(t *testing.T, s *State, g Grant, q Request, account, raw string) map[string]any {
	t.Helper()
	b, _, err := s.Response(g, &q, account, []byte(raw), now)
	if err != nil {
		t.Fatal(err)
	}
	obj, err := decode(b)
	if err != nil {
		t.Fatal(err)
	}
	return obj
}

func create(t *testing.T, s *State, g Grant, k Kind, account, upstream string) string {
	t.Helper()
	q := prepare(t, s, g, "POST", string(k), "{}")
	obj := result(t, s, g, q, account, fmt.Sprintf(`{"id":"%s","status":"pending"}`, upstream))
	id := obj["id"].(string)
	if id == upstream {
		t.Fatal("unscoped ID")
	}
	return id
}

func TestFileIsolation(t *testing.T) {
	t.Parallel()
	var s State
	id := create(t, &s, alice, File, "shared", "file-A")
	foreign := create(t, &s, bob, File, "shared", "file-B")
	page := prepare(t, &s, alice, "GET", "/v1/files", "")
	visible := result(t, &s, alice, page, "shared", `{"data":[{"id":"file-A","filename":"ok"},{"id":"file-B","filename":"private"},{"id":"unknown","filename":"private"}],"first_id":"file-A","last_id":"unknown","count":3,"url":"private","has_more":true}`)
	data, _ := json.Marshal(visible)
	if bytes.Contains(data, []byte("private")) || visible["first_id"] != id || visible["last_id"] != id || len(visible["data"].([]any)) != 1 {
		t.Fatal(visible)
	}
	for _, bad := range []string{foreign, "file-A", "file-B", "unknown"} {
		if _, err := prepareRequest(&s, alice, "GET", "/v1/files/"+bad+"/content", "", nil, now); err != ErrUnavailable {
			t.Fatal(bad, err)
		}
		if _, err := prepareRequest(&s, alice, "GET", "/v1/files", "after="+bad, nil, now); err != ErrUnavailable {
			t.Fatal(bad, err)
		}
	}
	cursor, err := prepareRequest(&s, alice, "GET", "/v1/files", "after="+id+"&limit=1", nil, now)
	if err != nil || cursor.Account != "shared" || cursor.Query != "after=file-A&limit=1" {
		t.Fatal(cursor, err)
	}
	content := prepare(t, &s, alice, "GET", "/v1/files/"+id+"/content", "")
	if content.Path != "/v1/files/file-A/content" || content.Account != "shared" {
		t.Fatal(content)
	}
	b := []byte{0, 255, 0}
	if out, _, err := s.Response(alice, &content, "shared", b, now); err != nil || !bytes.Equal(out, b) {
		t.Fatal(out, err)
	}
	if _, _, err := s.Response(alice, &content, "wrong", b, now); err != ErrUnavailable {
		t.Fatal(err)
	}
	deletion := prepare(t, &s, alice, "DELETE", "/v1/files/"+id, "")
	result(t, &s, alice, deletion, "shared", `{"id":"file-A","deleted":true}`)
	if _, _, err := s.Response(alice, &content, "shared", b, now); err != ErrUnavailable {
		t.Fatal(err)
	}
	if _, err := prepareRequest(&s, alice, "GET", "/v1/files/"+id, "", nil, now); err != ErrUnavailable {
		t.Fatal(err)
	}
}

func TestBatchLinks(t *testing.T) {
	t.Parallel()
	var s State
	file := create(t, &s, alice, File, "a", "raw")
	input := fmt.Sprintf(`{"input_file_id":%q,"metadata":{"file_id":"label"}}`, file)
	if _, err := prepareRequest(&s, bob, "POST", "/v1/batches", "", []byte(input), now); err != ErrUnavailable {
		t.Fatal(err)
	}
	submit := prepare(t, &s, alice, "POST", "/v1/batches", input)
	if submit.Account != "a" || string(submit.Body) != `{"input_file_id":"raw","metadata":{"file_id":"label"}}` {
		t.Fatal(submit)
	}
	row := result(t, &s, alice, submit, "a", `{"id":"batch-1","input_file_id":"raw","output_file_id":null}`)
	id := row["id"].(string)
	if row["input_file_id"] != file {
		t.Fatal(row)
	}
	if _, err := prepareRequest(&s, bob, "POST", "/v1/batches/"+id+"/cancel", "", nil, now); err != ErrUnavailable {
		t.Fatal(err)
	}
	q := prepare(t, &s, alice, "POST", "/v1/batches/"+id+"/cancel", "")
	if q.Path != "/v1/batches/batch-1/cancel" {
		t.Fatal(q)
	}
	row = result(t, &s, alice, q, "a", `{"id":"batch-1","input_file_id":"raw","output_file_id":"out","error_file_id":"errors"}`)
	for _, name := range []string{"output_file_id", "error_file_id"} {
		id := row[name].(string)
		path := "/v1/files/" + id + "/content"
		if _, err := prepareRequest(&s, bob, "GET", path, "", nil, now); err != ErrUnavailable {
			t.Fatal(err)
		}
		if q := prepare(t, &s, alice, "GET", path, ""); q.Account != "a" {
			t.Fatal(q)
		}
	}
}

func TestBatchCompletionDeadline(t *testing.T) {
	t.Parallel()
	var s State
	file := create(t, &s, alice, File, "a", "raw")
	submit := prepare(t, &s, alice, "POST", "/v1/batches", fmt.Sprintf(`{"input_file_id":%q}`, file))
	deadline := now.Add(time.Minute)
	raw := fmt.Sprintf(`{"id":"batch-1","input_file_id":"raw","expires_at":%d}`, deadline.Unix())
	row := result(t, &s, alice, submit, "a", raw)
	if row["expires_at"] != json.Number(fmt.Sprint(deadline.Unix())) {
		t.Fatal(row)
	}
	path := "/v1/batches/" + row["id"].(string)
	after := deadline.Add(time.Second)
	s.Purge(after)
	read, err := prepareRequest(&s, alice, "GET", path, "", nil, after)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Response(alice, &read, "a", []byte(raw), after); err != nil {
		t.Fatal(err)
	}
	for _, stamp := range []string{`"1800000060"`, `1800000060.5`, `9223372036854775808`} {
		raw := fmt.Sprintf(`{"id":"batch-1","expires_at":%s}`, stamp)
		if _, _, err := s.Response(alice, &read, "a", []byte(raw), after); err != ErrInvalid {
			t.Fatal(stamp, err)
		}
	}
	// A later grant without its own deadline cannot extend the stored cap.
	g := alice
	g.Expires = time.Time{}
	if _, err := prepareRequest(&s, g, "GET", path, "", nil, alice.Expires); err != ErrUnavailable {
		t.Fatal(err)
	}
}

func TestResponsesReplayAndCrossAccount(t *testing.T) {
	t.Parallel()
	var s State
	q := prepare(t, &s, alice, "POST", "/v1/responses", `{"stream":true}`)
	frame := "event: response.created\r\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"raw-response\",\"output\":\"private\"}}\r\n\r\n"
	out, _, err := s.Response(alice, &q, "provider", []byte(frame), now)
	if err != nil || bytes.Contains(out, []byte("raw-response")) || !bytes.HasSuffix(out, []byte("\r\n\r\n")) {
		t.Fatal(string(out), err)
	}
	stored, _ := json.Marshal(s)
	if bytes.Contains(stored, []byte("private")) {
		t.Fatal("stored output")
	}
	var restored State
	if err := json.Unmarshal(stored, &restored); err != nil {
		t.Fatal(err)
	}
	again, _, err := restored.Response(alice, &q, "provider", []byte(frame), now)
	if err != nil || !bytes.Equal(out, again) {
		t.Fatal(string(again), err)
	}
	var id string
	for key := range restored.Records {
		id = key
	}
	if !strings.Contains(string(out), id) {
		t.Fatal(id)
	}
	follow := fmt.Sprintf(`{"previous_response_id":%q,"seed":9007199254740993}`, id)
	for _, g := range []Grant{bob, {Workspace: "a", Key: "other"}} {
		if _, err := prepareRequest(&s, g, "POST", "/v1/responses", "", []byte(follow), now); err != ErrUnavailable {
			t.Fatal(err)
		}
	}
	next := prepare(t, &restored, alice, "POST", "/v1/responses", follow)
	if next.Account != "provider" || string(next.Body) != `{"previous_response_id":"raw-response","seed":9007199254740993}` {
		t.Fatal(next)
	}
	other := create(t, &restored, alice, File, "other", "foreign")
	input := fmt.Sprintf(`{"previous_response_id":%q,"input":[{"content":[{"file_id":%q}]}]}`, id, other)
	if _, err := prepareRequest(&restored, alice, "POST", "/v1/responses", "", []byte(input), now); err != ErrUnavailable {
		t.Fatal(err)
	}
}

func TestResponsesMultilineStreamData(t *testing.T) {
	t.Parallel()
	var s State
	q := prepare(t, &s, alice, "POST", "/v1/responses", `{"stream":true}`)
	// SSE joins the data fields of one event with LF, so one JSON payload can
	// span several data lines. Comments and other fields stay in place.
	stream := ": keepalive\r\n\r\n" +
		"event: response.created\r\n" +
		"data: {\"type\":\"response.created\",\r\n" +
		"data: \"response\":{\"id\":\"raw-response\",\r\n" +
		"id: 1\r\n" +
		"data:\"status\":\"in_progress\"}}\r\n\r\n" +
		"event: response.completed\n" +
		"data: {\"type\":\"response.completed\",\n" +
		"data: \"response\":{\"id\":\"raw-response\",\"status\":\"completed\"}}\n\n" +
		"data: [DONE]\n\n"
	out, _, err := s.Response(alice, &q, "provider", []byte(stream), now)
	if err != nil || bytes.Contains(out, []byte("raw-response")) {
		t.Fatal(string(out), err)
	}
	var id string
	for key := range s.Records {
		id = key
	}
	want := ": keepalive\r\n\r\n" +
		"event: response.created\r\n" +
		fmt.Sprintf("data: {\"response\":{\"id\":%q,\"status\":\"in_progress\"},\"type\":\"response.created\"}\r\n", id) +
		"id: 1\r\n\r\n" +
		"event: response.completed\n" +
		fmt.Sprintf("data: {\"response\":{\"id\":%q,\"status\":\"completed\"},\"type\":\"response.completed\"}\n\n", id) +
		"data: [DONE]\n\n"
	if len(s.Records) != 1 || string(out) != want {
		t.Fatalf("%q", out)
	}
}

func TestBackgroundResponseStreamKeepsOneHandle(t *testing.T) {
	t.Parallel()
	const first = "data: {\"type\":\"response.created\",\"response\":{\"id\":\"first\"}}\n\n"
	const second = "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"second\"}}\n\n"
	for _, prefix := range []string{"", first} {
		var s State
		q := prepare(t, &s, alice, "POST", "/v1/responses", `{"background":true,"stream":true}`)
		if prefix == "" {
			if _, _, err := s.Response(alice, &q, "provider", []byte(first), now); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := s.Response(alice, &q, "provider", []byte(prefix+second), now); err != ErrUnavailable || len(s.Records) != 1 {
			t.Errorf("a second handle was accepted in one background create: %v, %d handles", err, len(s.Records))
		}
	}
}

func TestBackgroundResponseTerminalID(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, id string
		handle   bool
		wantErr  error
	}{
		{"absent", "", false, nil},
		{"null", `"id":null,`, false, nil},
		{"empty", `"id":"",`, false, nil},
		{"valid", `"id":"resp_vendor",`, true, nil},
		{"whitespace", `"id":" ",`, false, ErrInvalid},
		{"wrong type", `"id":1,`, false, ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "{" + tc.id + `"status":"completed","usage":{"cost":"0.000037"}}`
			for _, response := range []string{body, "data: {\"type\":\"response.completed\",\"response\":" + body + "}\n\n"} {
				var s State
				q := prepare(t, &s, alice, "POST", "/v1/responses", `{"background":true}`)
				out, _, err := s.Response(alice, &q, "provider", []byte(response), now)
				if err != tc.wantErr || (q.ResponseID() != "") != tc.handle || (len(s.Records) != 0) != tc.handle ||
					err == nil && (len(q.FinalResponseReports()) != 1 || bytes.Contains(out, []byte("resp_vendor"))) {
					t.Errorf("response=%s, handle=%q, records=%d, reports=%d, error=%v", out, q.ResponseID(), len(s.Records), len(q.FinalResponseReports()), err)
				}
			}
		})
	}
}

func TestBackgroundResponseVerifiedTerminalObject(t *testing.T) {
	t.Parallel()
	const completed = `{"id":"resp_vendor","status":"completed","usage":{"output_tokens":7}}`
	const cancelled = `{"id":"resp_vendor","status":"cancelled","usage":{"output_tokens":7}}`
	for _, tc := range []struct {
		name, method, path, body string
		status                   string
		wantErr                  error
	}{
		{name: "unary create", body: completed, status: "completed"},
		{name: "unary retrieval", method: http.MethodGet, body: completed, status: "completed"},
		{name: "unary cancellation", method: http.MethodPost, path: "/cancel", body: cancelled, status: "cancelled"},
		{
			name:   "typed create stream",
			body:   "event: response.completed\ndata: " + `{"type":"response.completed","id":"resp_vendor","status":"completed","response":` + completed + "}\n\n",
			status: "completed",
		},
		{
			name: "retrieval stream", method: http.MethodGet,
			body:   "data: " + `{"type":"response.completed","response":` + completed + "}\n\n",
			status: "completed",
		},
		{
			name: "contradictory event state", method: http.MethodGet,
			body: "data: " + `{"type":"response.completed","response":{"id":"resp_vendor","status":"in_progress"}}` + "\n\n",
		},
		{
			name: "contradictory envelope state", method: http.MethodGet,
			body: "data: " + `{"type":"response.completed","status":"in_progress","response":` + completed + "}\n\n",
		},
		{
			name: "contradictory stream event name", method: http.MethodGet,
			body: "event: response.in_progress\ndata: " + `{"type":"response.completed","response":` + completed + "}\n\n",
		},
		{
			name: "invalid wrapper", method: http.MethodGet,
			body: "data: " + `{"type":"response.completed","response":[]}` + "\n\n",
		},
		{
			name: "different response", method: http.MethodGet,
			body:    `{"id":"resp_other","status":"completed"}`,
			wantErr: ErrUnavailable,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s State
			q := prepare(t, &s, alice, http.MethodPost, "/v1/responses", `{"background":true}`)
			if tc.method != "" {
				created := result(t, &s, alice, q, "provider", `{"id":"resp_vendor","status":"queued"}`)
				q = prepare(t, &s, alice, tc.method, "/v1/responses/"+created["id"].(string)+tc.path, "")
			}
			out, _, err := s.Response(alice, &q, "provider", []byte(tc.body), now)
			if err != tc.wantErr || bytes.Contains(out, []byte("resp_vendor")) {
				t.Fatalf("response=%s, error=%v", out, err)
			}
			reports := q.FinalResponseReports()
			if tc.status == "" {
				if len(reports) != 0 {
					t.Fatalf("unexpected reports: %q", reports)
				}
				return
			}
			if len(reports) != 1 {
				t.Fatalf("want one report, got %q", reports)
			}
			report, err := decode(reports[0])
			if err != nil || report["id"] != q.ResponseID() || report["status"] != tc.status || report["usage"] == nil || report["response"] != nil {
				t.Errorf("unexpected verified report %s: %v", reports[0], err)
			}
		})
	}
}

func TestVideo(t *testing.T) {
	t.Parallel()
	var s State
	id := create(t, &s, alice, Video, "a", "job")
	if !regexp.MustCompile(`^gen-vid-[0-9]+-[a-zA-Z0-9]{20}$`).MatchString(id) {
		t.Fatal(id)
	}
	path := string(Video) + "/" + id
	if _, err := s.CancelVideo(bob, id, now); err != ErrUnavailable {
		t.Fatal(err)
	}
	c, err := s.CancelVideo(alice, id, now)
	if err != nil || !c.Requested || !c.Unsupported || c.Confirmed {
		t.Fatal(c, err)
	}
	if _, err := prepareRequest(&s, alice, "GET", path+"/content", "", nil, now); err != ErrUnavailable {
		t.Fatal(err)
	}
	poll := prepare(t, &s, alice, "GET", path, "")
	status := result(t, &s, alice, poll, "a", `{"id":"job","generation_id":"raw","status":"completed","polling_url":"https://provider.test","urls":["https://provider.test?signed"],"unsigned_urls":["private"],"expires_at":1800000020}`)
	b, _ := json.Marshal(status)
	if strings.Contains(string(b), "provider.test") || strings.Contains(string(b), "private") || status["polling_url"] != alice.BaseURL+path || status["generation_id"] != id || status["urls"].([]any)[0] != alice.BaseURL+path+"/content?index=0" {
		t.Fatal(status)
	}
	content := prepare(t, &s, alice, "GET", path+"/content", "")
	if _, _, err := s.Response(alice, &content, "a", nil, now.Add(20*time.Second)); err != ErrUnavailable {
		t.Fatal(err)
	}
	if _, err := prepareRequest(&s, bob, "GET", path+"/content", "", nil, now); err != ErrUnavailable {
		t.Fatal(err)
	}
	if _, err := prepareRequest(&s, alice, "GET", path, "", nil, now.Add(20*time.Second)); err != ErrUnavailable {
		t.Fatal(err)
	}
	s.Purge(now.Add(21 * time.Second))
	if len(s.Records) > 0 {
		t.Fatal(s)
	}
}

func TestNoExpiryExtension(t *testing.T) {
	t.Parallel()
	var s State
	file := create(t, &s, alice, File, "a", "raw")
	g := alice
	g.Expires = time.Time{}
	read := prepare(t, &s, g, "GET", "/v1/files/"+file, "")
	result(t, &s, g, read, "a", `{"id":"raw","expires_at":1900000000}`)
	if _, err := prepareRequest(&s, g, "GET", "/v1/files/"+file, "", nil, alice.Expires); err != ErrUnavailable {
		t.Fatal(err)
	}
}

func TestMissingSubresourceKeepsParent(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, method, suffix string
		kind                 Kind
	}{
		{"file content", http.MethodGet, "/content", File},
		{"video content", http.MethodGet, "/content", Video},
		{"response input items", http.MethodGet, "/input_items", Response},
		{"response cancel", http.MethodPost, "/cancel", Response},
		{"batch cancel", http.MethodPost, "/cancel", Batch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s State
			const account, upstream = "shared", "upstream-id"
			body := "{}"
			if tc.kind == Batch {
				input := create(t, &s, alice, File, account, "input-file")
				body = fmt.Sprintf(`{"input_file_id":%q}`, input)
			}
			q := prepare(t, &s, alice, http.MethodPost, string(tc.kind), body)
			created := result(t, &s, alice, q, account, `{"id":"upstream-id","status":"completed"}`)
			parent := string(tc.kind) + "/" + created["id"].(string)
			upstreamParent := string(tc.kind) + "/" + upstream
			for _, status := range []int{http.StatusNotFound, http.StatusGone} {
				sub := prepare(t, &s, alice, tc.method, parent+tc.suffix, "")
				s.Unavailable(sub, account, status)
				get := prepare(t, &s, alice, http.MethodGet, parent, "")
				if get.Path != upstreamParent || get.Account != account {
					t.Fatalf("parent after child status %d: path %q, account %q", status, get.Path, get.Account)
				}
			}
			if tc.kind == Response || tc.kind == File {
				deletion := prepare(t, &s, alice, http.MethodDelete, parent, "")
				result(t, &s, alice, deletion, account, `{"id":"upstream-id","deleted":true}`)
				if _, err := prepareRequest(&s, alice, http.MethodGet, parent, "", nil, now); err != ErrUnavailable {
					t.Fatalf("parent lookup after successful DELETE: %v", err)
				}
			}
		})
	}
}

func TestMissingDirectResourceRetiresMapping(t *testing.T) {
	t.Parallel()
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		for _, status := range []int{http.StatusNotFound, http.StatusGone} {
			t.Run(fmt.Sprintf("%s/%d", method, status), func(t *testing.T) {
				var s State
				id := create(t, &s, alice, File, "shared", "upstream")
				path := string(File) + "/" + id
				q := prepare(t, &s, alice, method, path, "")
				s.Unavailable(q, "shared", status)
				if _, err := prepareRequest(&s, alice, http.MethodGet, path, "", nil, now); err != ErrUnavailable {
					t.Fatalf("parent lookup after %s %d: %v", method, status, err)
				}
			})
		}
	}
}

func TestAccountAndGrantChanges(t *testing.T) {
	t.Parallel()
	var s State
	q := prepare(t, &s, alice, "POST", "/v1/files", "multipart body")
	if _, _, err := s.Response(bob, &q, "account", []byte(`{"id":"raw"}`), now); err != ErrUnavailable {
		t.Fatal(err)
	}
	if len(s.Records) != 0 {
		t.Fatal("granted ownership to a different workspace")
	}
	id := create(t, &s, alice, File, "account", "raw")
	req := prepare(t, &s, alice, "GET", "/v1/files/"+id, "")
	s.Unavailable(req, "other", 404)
	s.Unavailable(req, "account", 500)
	if len(s.Records) != 1 {
		t.Fatal("invalidated wrong resource")
	}
	s.Unavailable(req, "account", 410)
	if len(s.Records) != 0 {
		t.Fatal("retained missing resource")
	}
}

func TestUnsupportedReferences(t *testing.T) {
	t.Parallel()
	var s State
	for _, raw := range []string{
		`{"input":[{"type":"item_reference","id":"item-x"}]}`,
		`{"tools":[{"type":"file_search","vector_store_ids":["vs_x"]}]}`,
		`{"input":[{"content":[{"file_id":"file-x"}]}]}`,
		`{"tools":[{"container":{"file_ids":["file-x"]}}]}`,
	} {
		if _, err := prepareRequest(&s, alice, "POST", "/v1/responses", "", []byte(raw), now); err != ErrUnavailable {
			t.Fatal(err)
		}
	}
}

func TestResponsesInputItemReferences(t *testing.T) {
	t.Parallel()
	var s State
	for _, path := range []string{"/v1/responses", "/v1/responses/input_tokens"} {
		t.Run(path, func(t *testing.T) {
			for _, test := range []struct {
				name string
				body string
				want error
			}{
				{"typed reference", `{"input":[{"type":"item_reference","id":"msg_x"}]}`, ErrUnavailable},
				{"missing type", `{"input":[{"id":"msg_x"}]}`, ErrUnavailable},
				{"null type", `{"input":[{"id":"msg_x","type":null}]}`, ErrUnavailable},
				{"role without content", `{"input":[{"id":"msg_x","role":"user"}]}`, ErrUnavailable},
				{"content without role", `{"input":[{"id":"msg_x","content":"hi"}]}`, ErrUnavailable},
				{"untyped message", `{"input":[{"role":"user","content":"hi"}]}`, nil},
				{"inline message with ID", `{"input":[{"id":"msg_x","role":"user","content":"hi"}]}`, nil},
				{"typed replay", `{"input":[{"type":"message","id":"msg_x","role":"assistant","content":[{"type":"output_text","text":"hi","annotations":[]}]}]}`, nil},
				{"metadata", `{"metadata":{"input":[{"id":"msg_x"}]}}`, nil},
			} {
				t.Run(test.name, func(t *testing.T) {
					q, err := prepareRequest(&s, alice, http.MethodPost, path, "", []byte(test.body), now)
					if err != test.want {
						t.Fatalf("Prepare error = %v, want %v", err, test.want)
					}
					if test.want == nil && string(q.Body) != test.body {
						t.Fatalf("Prepare changed the body to %s", q.Body)
					}
				})
			}
		})
	}
}

// A conversation or container ID grants provider state that the gateway has no
// record of, so a request cannot name one.
func TestUnmappedResponsesConversationAndContainer(t *testing.T) {
	t.Parallel()
	var s State
	for _, path := range []string{"/v1/responses", "/v1/responses/input_tokens"} {
		for _, raw := range []string{
			`{"conversation":"conv_x"}`,
			`{"conversation":{"id":"conv_x"}}`,
			`{"tools":[{"type":"code_interpreter","container":"cntr_x"}]}`,
			`{"input":[{"type":"additional_tools","role":"developer","tools":[{"type":"code_interpreter","container":"cntr_x"}]}]}`,
			`{"input":[{"type":"tool_search_output","tools":[{"type":"code_interpreter","container":"cntr_x"}]}]}`,
			`{"conversation_id":"conv_x"}`,
			`{"tools":[{"type":"shell","environment":{"type":"container_reference","container_id":"cntr_x"}}]}`,
			`{"previous_response_id":"resp_x"}`,
		} {
			if _, err := prepareRequest(&s, alice, "POST", path, "", []byte(raw), now); err != ErrUnavailable {
				t.Fatal(path, raw, err)
			}
		}
		for _, raw := range []string{
			`{"conversation":null,"tools":[{"type":"code_interpreter","container":{"type":"auto"}}]}`,
			`{"input":[{"type":"additional_tools","role":"developer","tools":[{"type":"code_interpreter","container":{"type":"auto"}}]}]}`,
			`{"metadata":{"conversation":"x","container":"y"}}`,
			`{"input":[{"type":"function_call","call_id":"c","name":"f","arguments":"{\"conversation\":\"x\",\"container\":\"y\"}"}]}`,
			`{"tools":[{"type":"function","name":"f","parameters":{"type":"object","properties":{"conversation":{"type":"string"},"container":{"type":"string"}}}}]}`,
		} {
			q, err := prepareRequest(&s, alice, "POST", path, "", []byte(raw), now)
			if err != nil || string(q.Body) != raw {
				t.Fatal(path, raw, string(q.Body), err)
			}
		}
	}
}

// A provider names the container that it created for an automatic container
// request. That ID grants nothing, so the result must reach the client.
func TestResponsesReleasesProviderContainer(t *testing.T) {
	t.Parallel()
	var s State
	const auto = `{"tools":[{"type":"code_interpreter","container":{"type":"auto"}}]}`
	call := `{"type":"code_interpreter_call","id":"ci_1","status":"completed","container_id":"cntr_up","code":"print(1)"}`
	message := func(citation string) string {
		return `{"type":"message","id":"msg_1","content":[{"type":"output_text","text":"x","annotations":[{"type":"container_file_citation",` + citation + `}]}]}`
	}
	items := []string{
		call,
		message(`"container_id":"cntr_up"`),
		message(`"file_id":"cfile_up"`),
		message(`"container_id":"cntr_up","file_id":"cfile_up"`),
	}
	contains := func(out []byte, item string) {
		t.Helper()
		want, err := decode([]byte(item))
		if err != nil {
			t.Fatal(err)
		}
		canonical, _ := json.Marshal(want)
		if !bytes.Contains(out, canonical) {
			t.Fatalf("output item changed: %s", out)
		}
	}
	q := prepare(t, &s, alice, "POST", "/v1/responses", auto)
	for _, item := range items {
		unary := `{"id":"raw-response","object":"response","status":"completed","output":[` + item + `]}`
		out, _, err := s.Response(alice, &q, "provider", []byte(unary), now)
		if err != nil {
			t.Fatal(item, err)
		}
		contains(out, item)
		for _, event := range []string{
			`{"type":"response.output_item.done","output_index":0,"item":` + item + `}`,
			`{"type":"response.completed","response":` + unary + `}`,
		} {
			out, _, err = s.Response(alice, &q, "provider", []byte("data: "+event+"\r\n\r\n"), now)
			if err != nil || !bytes.HasSuffix(out, []byte("\r\n\r\n")) {
				t.Fatal(event, string(out), err)
			}
			contains(out, item)
		}
	}
	// The response and no container or container file get a record.
	if len(s.Records) != 1 {
		t.Fatal(s.Records)
	}
	var id string
	for key := range s.Records {
		id = key
	}
	follow := prepare(t, &s, alice, "GET", "/v1/responses/"+id+"/input_items", "")
	out, _, err := s.Response(alice, &follow, "provider", []byte(`{"object":"list","data":[`+strings.Join(items, ",")+`]}`), now)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		contains(out, item)
	}
	// A client still cannot name a container or a container file, also when it
	// replays a provider output item.
	for _, item := range items {
		if _, err := prepareRequest(&s, alice, "POST", "/v1/responses", "", []byte(`{"input":[`+item+`]}`), now); err != ErrUnavailable {
			t.Fatal(item, err)
		}
	}
}

// A citation that names a file with a grant record follows the grant of that
// record, as other file references do.
func TestResponsesContainerCitationKeepsFileGrants(t *testing.T) {
	t.Parallel()
	var s State
	owned := create(t, &s, alice, File, "provider", "owned")
	create(t, &s, bob, File, "provider", "foreign")
	q := prepare(t, &s, alice, "POST", "/v1/responses", `{}`)
	body := func(file string) []byte {
		return []byte(`{"id":"raw-response","output":[{"type":"message","content":[{"annotations":[{"type":"container_file_citation","container_id":"cntr_up","file_id":"` + file + `"}]}]}]}`)
	}
	out, _, err := s.Response(alice, &q, "provider", body("owned"), now)
	if err != nil || !bytes.Contains(out, []byte(owned)) || bytes.Contains(out, []byte(`"owned"`)) {
		t.Fatal(string(out), err)
	}
	if _, _, err := s.Response(alice, &q, "provider", body("foreign"), now); err != ErrUnavailable {
		t.Fatal(err)
	}
	// Only a container citation can name a file without a record.
	other := `{"id":"raw-response","output":[{"type":"message","content":[{"annotations":[{"type":"file_citation","file_id":"unknown"}]}]}]}`
	if _, _, err := s.Response(alice, &q, "provider", []byte(other), now); err != ErrUnavailable {
		t.Fatal(err)
	}
}

func TestStaleBatchDoesNotRegrantDeletedOutput(t *testing.T) {
	t.Parallel()
	var s State
	input := create(t, &s, alice, File, "a", "raw")
	submit := prepare(t, &s, alice, "POST", "/v1/batches", fmt.Sprintf(`{"input_file_id":%q}`, input))
	const status = `{"id":"batch-1","input_file_id":"raw","output_file_id":"out"}`
	first := result(t, &s, alice, submit, "a", status)
	q := prepare(t, &s, alice, "GET", "/v1/batches/"+first["id"].(string), "")
	file := prepare(t, &s, alice, "GET", "/v1/files/"+first["output_file_id"].(string), "")
	s.Unavailable(file, "a", 404)
	next := result(t, &s, alice, q, "a", status)
	if next["output_file_id"] != nil || len(s.Records) != 2 {
		t.Fatal(next)
	}
}

func TestVideoContinuationAndCancellation(t *testing.T) {
	t.Parallel()
	var s State
	id := create(t, &s, alice, Video, "a", "job")
	body := fmt.Sprintf(`{"previous_job_id":%q}`, id)
	if _, err := prepareRequest(&s, alice, "POST", string(Video), "", []byte(body), now); err != ErrUnavailable {
		t.Fatal(err)
	}
	poll := prepare(t, &s, alice, "GET", string(Video)+"/"+id, "")
	result(t, &s, alice, poll, "a", `{"id":"job","status":"completed"}`)
	extend := prepare(t, &s, alice, "POST", string(Video), body)
	if extend.Account != "a" || string(extend.Body) != `{"previous_job_id":"job"}` {
		t.Fatal(extend)
	}
	id2 := create(t, &s, alice, Video, "a", "other")
	poll2 := prepare(t, &s, alice, "GET", string(Video)+"/"+id2, "")
	result(t, &s, alice, poll2, "a", `{"id":"other","status":"cancelled"}`)
	cancel, err := s.CancelVideo(alice, id2, now)
	if err != nil || !cancel.Confirmed || cancel.Unsupported {
		t.Fatal(cancel, err)
	}
}

func TestFilteredPageContinuation(t *testing.T) {
	t.Parallel()
	var s State
	create(t, &s, bob, File, "shared", "private")
	visible := create(t, &s, alice, File, "shared", "mine")
	page := prepare(t, &s, alice, "GET", "/v1/files", "")
	out := result(t, &s, alice, page, "shared", `{"data":[{"id":"private"}],"has_more":true,"last_id":"private"}`)
	cursor := out["last_id"].(string)
	if cursor == "private" || out["has_more"] != true || len(out["data"].([]any)) != 0 {
		t.Fatal(out)
	}
	raw, _ := json.Marshal(s)
	var restored State
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	s = restored
	next, err := prepareRequest(&s, alice, "GET", "/v1/files", "after="+cursor, nil, now)
	if err != nil || next.Account != "shared" || next.Query != "after=private" {
		t.Fatal(next, err)
	}
	if got := result(t, &s, alice, next, "shared", `{"data":[{"id":"mine"}],"has_more":false}`); got["last_id"] != visible || got["has_more"] != false {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		g           Grant
		path, query string
	}{
		{alice, "/v1/files/" + cursor, ""}, {alice, "/v1/batches", "after=" + cursor}, {bob, "/v1/files", "after=" + cursor}, {Grant{Workspace: "a", Key: "other"}, "/v1/files", "after=" + cursor},
	} {
		if _, err := prepareRequest(&s, tc.g, "GET", tc.path, tc.query, nil, now); err != ErrUnavailable {
			t.Fatal(tc, err)
		}
	}
	later := now.Add(15 * time.Minute)
	if _, _, err := s.Response(alice, &next, "shared", []byte(`{"data":[]}`), later); err != ErrUnavailable {
		t.Fatal(err)
	}
	s.Purge(later)
	if len(s.Cursors) != 0 {
		t.Fatal("expired cursor retained")
	}
}

func TestBatchSurvivesInputDeletion(t *testing.T) {
	t.Parallel()
	var s State
	input := create(t, &s, alice, File, "a", "raw")
	submit := prepare(t, &s, alice, "POST", "/v1/batches", fmt.Sprintf(`{"input_file_id":%q}`, input))
	const status = `{"id":"batch-1","input_file_id":"raw","output_file_id":"out"}`
	batch := result(t, &s, alice, submit, "a", status)
	s.Unavailable(prepare(t, &s, alice, "GET", "/v1/files/"+input, ""), "a", 404)
	poll := prepare(t, &s, alice, "GET", "/v1/batches/"+batch["id"].(string), "")
	page := prepare(t, &s, alice, "GET", "/v1/batches", "")
	list := result(t, &s, alice, page, "a", `{"data":[`+status+`]}`)
	for _, row := range []map[string]any{result(t, &s, alice, poll, "a", status), list["data"].([]any)[0].(map[string]any)} {
		if row["input_file_id"] != nil || row["output_file_id"] != batch["output_file_id"] || len(s.Records) != 2 {
			t.Fatal(row)
		}
	}
}

func TestToolArgumentsStayInert(t *testing.T) {
	t.Parallel()
	var s State
	for _, tc := range []struct{ path, body string }{
		{"/v1/messages", `{"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"lookup","input":{"file_id":"document-label","batch_id":7}}]}]}`},
		{"/v1/messages", `{"messages":[{"role":"assistant","content":[{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"response_id":"label"}},{"type":"mcp_tool_use","id":"mcptoolu_1","name":"get","server_name":"docs","input":{"file_ids":["label"]}}]}]}`},
		{"/v1beta/models/gemini:generateContent", `{"contents":[{"role":"model","parts":[{"functionCall":{"name":"lookup","args":{"file_id":"document-label","vector_store_id":"vs"}}}]},{"role":"user","parts":[{"functionResponse":{"name":"lookup","response":{"file_id":"document-label","type":"item_reference"}}}]}]}`},
		{"/v1beta/models/gemini:generateContent", `{"contents":[{"role":"model","parts":[{"function_call":{"name":"lookup","args":{"file_id":"label"}}},{"function_response":{"name":"lookup","response":{"previous_job_id":"label"}}}]}]}`},
		{"/v1beta/models/gemini:generateContent", `{"tools":[{"functionDeclarations":[{"name":"lookup","parametersJsonSchema":{"type":"object","properties":{"file_id":{"type":"string"}}},"response":{"type":"object","properties":{"batch_id":{"type":"string"}}}}]}],"generationConfig":{"responseSchema":{"type":"object","properties":{"file_id":{"type":"string"}}}}}`},
		{"/v1beta/models/gemini:generateContent", `{"tools":[{"function_declarations":[{"name":"lookup","parameters_json_schema":{"properties":{"file_id":{"type":"string"}}},"response_json_schema":{"properties":{"file_id":{"type":"string"}}}}]}],"generation_config":{"response_schema":{"properties":{"file_id":{"type":"string"}}},"response_json_schema":{"properties":{"file_id":{"type":"string"}}}}}`},
	} {
		q, err := prepareRequest(&s, alice, "POST", tc.path, "", []byte(tc.body), now)
		if err != nil || string(q.Body) != tc.body || q.Account != "" {
			t.Fatal(tc.body, string(q.Body), err)
		}
	}
	// Provider references next to a tool call are still authorized.
	file := create(t, &s, alice, File, "a", "raw")
	body := fmt.Sprintf(`{"messages":[{"role":"user","content":[{"type":"document","source":{"type":"file","file_id":%q}},{"type":"tool_use","id":"toolu_1","name":"lookup","input":{"file_id":"document-label"}}]}]}`, file)
	q := prepare(t, &s, alice, "POST", "/v1/messages", body)
	if q.Account != "a" || string(q.Body) != `{"messages":[{"content":[{"source":{"file_id":"raw","type":"file"},"type":"document"},{"id":"toolu_1","input":{"file_id":"document-label"},"name":"lookup","type":"tool_use"}],"role":"user"}]}` {
		t.Fatal(string(q.Body))
	}
	foreign := create(t, &s, bob, File, "a", "other")
	body = fmt.Sprintf(`{"contents":[{"parts":[{"functionCall":{"name":"f","args":{}}},{"file_id":%q}]}]}`, foreign)
	if _, err := prepareRequest(&s, alice, "POST", "/v1beta/models/gemini:generateContent", "", []byte(body), now); err != ErrUnavailable {
		t.Fatal(err)
	}
}

func TestRevalidateBeforeDispatch(t *testing.T) {
	t.Parallel()
	var s State
	file := create(t, &s, alice, File, "a", "raw")
	page := prepare(t, &s, alice, "GET", "/v1/files", "")
	cursor := result(t, &s, alice, page, "a", `{"data":[{"id":"hidden"}],"has_more":true,"last_id":"hidden"}`)["last_id"].(string)
	path := prepare(t, &s, alice, "GET", "/v1/files/"+file, "")
	ref := prepare(t, &s, alice, "POST", "/v1/chat/completions", fmt.Sprintf(`{"messages":[{"role":"user","content":[{"type":"file","file":{"file_id":%q}}]}]}`, file))
	next, err := prepareRequest(&s, alice, "GET", "/v1/files", "after="+cursor, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []Request{path, ref, next} {
		if err := s.Revalidate(alice, q, "a", now); err != nil {
			t.Fatal(q.Path, err)
		}
		for _, tc := range []struct {
			g       Grant
			account string
			at      time.Time
		}{{alice, "b", now}, {bob, "a", now}, {alice, "a", alice.Expires}} {
			if err := s.Revalidate(tc.g, q, tc.account, tc.at); err != ErrUnavailable {
				t.Fatal(q.Path, tc, err)
			}
		}
	}
	if err := s.Revalidate(alice, prepare(t, &s, alice, "POST", "/v1/chat/completions", `{"model":"m"}`), "any", now); err != nil {
		t.Fatal("request without references rejected", err)
	}
	short := s.Records[file]
	short.Expires = now.Add(time.Second)
	s.Records[file] = short
	for _, q := range []Request{path, ref} {
		if err := s.Revalidate(alice, q, "a", short.Expires); err != ErrUnavailable {
			t.Fatal("expired record accepted", err)
		}
	}
	delete(s.Records, file)
	delete(s.Cursors, cursor)
	for _, q := range []Request{path, ref, next} {
		if err := s.Revalidate(alice, q, "a", now); err != ErrUnavailable {
			t.Fatal("removed grant accepted", q.Path, err)
		}
	}
}

func TestUnmanagedResponseRechecksReferences(t *testing.T) {
	t.Parallel()
	var s State
	id := create(t, &s, alice, File, "shared", "file-A")
	chat := prepare(t, &s, alice, "POST", "/v1/chat/completions", `{"messages":[{"role":"user","content":[{"type":"file","file":{"file_id":"`+id+`"}}]}]}`)
	if chat.Managed || !chat.Bound() || chat.Account != "shared" || !strings.Contains(string(chat.Body), "file-A") {
		t.Fatal(chat)
	}
	body := []byte(`{"id":"chatcmpl-1","choices":[]}`)
	if out, _, err := s.Response(alice, &chat, "shared", body, now); err != nil || !bytes.Equal(out, body) {
		t.Fatal(string(out), err)
	}
	if _, _, err := s.Response(alice, &chat, "other", body, now); err != ErrUnavailable {
		t.Fatal(err)
	}
	if _, _, err := s.Response(bob, &chat, "shared", body, now); err != ErrUnavailable {
		t.Fatal(err)
	}
	if _, _, err := s.Response(alice, &chat, "shared", body, now.Add(2*time.Hour)); err != ErrUnavailable {
		t.Fatal(err)
	}
	// The file mapping disappears while inference is in flight.
	delete(s.Records, id)
	if _, _, err := s.Response(alice, &chat, "shared", body, now); err != ErrUnavailable {
		t.Fatal(err)
	}
	plain := prepare(t, &s, alice, "POST", "/v1/chat/completions", `{"messages":[]}`)
	if plain.Bound() {
		t.Fatal(plain)
	}
	if out, _, err := s.Response(alice, &plain, "shared", body, now); err != nil || !bytes.Equal(out, body) {
		t.Fatal(string(out), err)
	}
}

// A response with many references must resolve each one to the same handle as a
// direct lookup, before and after it indexes the records.
func TestRepeatedReferencesShareOneHandle(t *testing.T) {
	t.Parallel()
	var s State
	input := create(t, &s, alice, File, "a", "raw")
	// Provider IDs identify a resource only within one account and kind.
	otherAccount := create(t, &s, alice, File, "b", "late")
	otherKind := create(t, &s, alice, Response, "a", "late")
	create(t, &s, bob, File, "a", "foreign")
	batches := make([]string, 3*maxRecordScans)
	rows := make([]string, len(batches))
	outputs := map[int]string{0: "early", 1: "early", len(batches) - 3: "foreign", len(batches) - 2: "late", len(batches) - 1: "late"}
	for i := range batches {
		upstream := fmt.Sprintf("batch-%d", i)
		submit := prepare(t, &s, alice, "POST", "/v1/batches", fmt.Sprintf(`{"input_file_id":%q}`, input))
		batches[i] = result(t, &s, alice, submit, "a", fmt.Sprintf(`{"id":%q,"input_file_id":"raw"}`, upstream))["id"].(string)
		rows[i] = fmt.Sprintf(`{"id":%q,"input_file_id":"raw"}`, upstream)
		if output := outputs[i]; output != "" {
			rows[i] = fmt.Sprintf(`{"id":%q,"input_file_id":"raw","output_file_id":%q}`, upstream, output)
		}
	}
	before := len(s.Records)
	// The first row of each output grants the file. The second row, in the same
	// response, must find that new grant.
	list := prepare(t, &s, alice, "GET", "/v1/batches", "")
	data := result(t, &s, alice, list, "a", `{"data":[`+strings.Join(rows, ",")+`]}`)["data"].([]any)
	// The row that names another workspace's file stays hidden.
	if len(data) != len(rows)-1 || len(s.Records) != before+2 {
		t.Fatal(data, len(s.Records))
	}
	got := make(map[string]any)
	for _, row := range data {
		item := row.(map[string]any)
		if item["input_file_id"] != input {
			t.Fatal(item)
		}
		got[item["id"].(string)] = item["output_file_id"]
	}
	for _, pair := range [][2]int{{0, 1}, {len(batches) - 2, len(batches) - 1}} {
		output, _ := got[batches[pair[0]]].(string)
		if _, ok := s.Records[output]; !ok || output == otherAccount || output == otherKind || got[batches[pair[1]]] != output {
			t.Fatal(pair, got)
		}
	}
}

// BenchmarkResponse rewrites provider results in a state that holds many
// records that the results do not name.
func BenchmarkResponse(b *testing.B) {
	const unrelated, references = 10_000, 100
	var s State
	s.Records = make(map[string]Record)
	for i := range unrelated {
		s.Records[newID(File, now)] = Record{Workspace: "other", Key: "other", Account: "a", Kind: File, Upstream: fmt.Sprintf("unrelated-%d", i), Expires: alice.Expires}
	}
	grant := func(k Kind, upstream string) {
		if _, err := (&stateRewriter{State: &s}).proxy(alice, "a", k, upstream, true, now); err != nil {
			b.Fatal(err)
		}
	}
	grant(Response, "previous")
	grant(Response, "current")
	grant(File, "input")
	var rows []string
	for i := range references {
		batch := fmt.Sprintf("batch-%d", i)
		grant(Batch, batch)
		rows = append(rows, fmt.Sprintf(`{"id":%q,"input_file_id":"input"}`, batch))
	}
	list, err := prepareRequest(&s, alice, "GET", "/v1/batches", "", nil, now)
	if err != nil {
		b.Fatal(err)
	}
	post, err := prepareRequest(&s, alice, "POST", "/v1/responses", "", []byte(`{"stream":true}`), now)
	if err != nil {
		b.Fatal(err)
	}
	const event = "data: {\"type\":\"response.in_progress\",\"response\":{\"id\":\"current\",\"previous_response_id\":\"previous\"}}\n\n"
	for _, tc := range []struct {
		name string
		q    Request
		body string
	}{
		{"one-reference", post, `{"id":"current"}`},
		{"ordinary", post, `{"id":"current","previous_response_id":"previous","output":[{"content":[{"file_id":"input"}]}]}`},
		{"batch-list", list, `{"data":[` + strings.Join(rows, ",") + `]}`},
		{"stream-event", post, event},
		{"stream-chunk", post, strings.Repeat(event, references)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			body := []byte(tc.body)
			b.ReportAllocs()
			for b.Loop() {
				if _, _, err := s.Response(alice, &tc.q, "a", body, now); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
