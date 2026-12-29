// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/ledger"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/jackc/pgx/v5"
)

const batchOutput = `{"custom_id":"1","response":{"status_code":200,"body":{"usage":{"prompt_tokens":1}}}}` + "\n"

// batchVendor is a fake OpenAI Batch API.
type batchVendor struct {
	mu       sync.Mutex
	calls    []string
	files    int
	batches  int
	statuses map[string]string // upstream batch ID to the fields of its status
	headers  map[string]string // added to every response
}

func (v *batchVendor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	v.mu.Lock()
	defer v.mu.Unlock()
	v.calls = append(v.calls, r.Method+" "+r.URL.Path+" "+string(body))
	w.Header().Set("Content-Type", "application/json")
	for name, value := range v.headers {
		w.Header().Set(name, value)
	}
	batch := func(id string) string {
		fields := v.statuses[id]
		if fields == "" {
			fields = `"status":"in_progress"`
		}
		return `{"id":"` + id + `","object":"batch",` + fields + `}`
	}
	switch {
	case r.URL.Path == "/v1/files":
		v.files++
		_, _ = io.WriteString(w, `{"id":"file-up`+strconv.Itoa(v.files)+`","object":"file","purpose":"batch"}`)
	case r.URL.Path == "/v1/batches" && r.Method == http.MethodPost:
		v.batches++
		_, _ = io.WriteString(w, `{"id":"batch_up`+strconv.Itoa(v.batches)+`","object":"batch","status":"validating"}`)
	case r.URL.Path == "/v1/batches":
		var items []string
		for n := 1; n <= v.batches; n++ {
			items = append(items, batch("batch_up"+strconv.Itoa(n)))
		}
		_, _ = io.WriteString(w, `{"object":"list","data":[`+strings.Join(items, ",")+`]}`)
	case strings.HasSuffix(r.URL.Path, "/content"):
		w.Header().Set("Content-Type", "application/jsonl")
		_, _ = io.WriteString(w, batchOutput)
	default:
		_, _ = io.WriteString(w, batch(strings.TrimPrefix(r.URL.Path, "/v1/batches/")))
	}
}

func (v *batchVendor) set(id, fields string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.statuses[id] = fields
}

func (v *batchVendor) count(prefix string) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(slices.DeleteFunc(slices.Clone(v.calls), func(c string) bool { return !strings.HasPrefix(c, prefix) }))
}

type batchFixture struct {
	t      *testing.T
	g      *gateway
	vendor *batchVendor
	ws     string
	key    keys.Issued
}

// newBatchFixture routes the default alias to granted-model. The key also has
// other-model, which only another alias prices, and unpriced-model.
func newBatchFixture(t *testing.T) *batchFixture {
	t.Helper()
	g, person, _ := operationTestDB(t)
	g.idempotencyTTL = 24 * time.Hour
	vendor := &batchVendor{statuses: map[string]string{}}
	up := httptest.NewServer(vendor)
	t.Cleanup(up.Close)
	f := &batchFixture{t: t, g: g, vendor: vendor, ws: person.Workspace}
	const operations = `["/v1/files","/v1/files/{id}/content","/v1/batches","/v1/batches/{id}"]`
	if err := g.db.Update(t.Context(), func(s *state) error {
		now := time.Now()
		for _, input := range []struct{ action, raw string }{
			{"provider.set", `{"Name":"loop","BaseURL":"` + up.URL + `","Operations":` + operations + `}`},
			{"alias.set", `{"Name":"default","Routes":[{"Provider":"loop","Model":"granted-model","Context":100000,"InputUSD":"0.000001","OutputUSD":"0.000002"}]}`},
			{"alias.set", `{"Name":"other","Routes":[{"Provider":"loop","Model":"other-model","Context":100000,"InputUSD":"0.000003","OutputUSD":"0.000004"}]}`},
			{"alias.set", `{"Name":"unpriced","Routes":[{"Provider":"loop","Model":"unpriced-model","Context":100000}]}`},
		} {
			if _, err := g.configure(s, person.Actor, person.Workspace, input.action, []byte(input.raw), now); err != nil {
				t.Errorf("%s: %v", input.action, err)
				return err
			}
		}
		s.space(person.Workspace).Config.DefaultAlias = "default"
		issued, err := s.Keys.Execute(person.Actor, person.Workspace, "key.issue", json.RawMessage(`{"Models":["granted-model","other-model","unpriced-model"]}`), now)
		if err != nil {
			return err
		}
		f.key = issued.(keys.Issued)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *batchFixture) send(method, path, contentType string, body []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, bytes.NewReader(body))
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	r.Header.Set("Authorization", "Bearer "+f.key.Token)
	w := httptest.NewRecorder()
	f.g.handler(http.NotFoundHandler()).ServeHTTP(w, r)
	return w
}

func batchLines(models ...string) string {
	var out strings.Builder
	for i, model := range models {
		out.WriteString(`{"custom_id":"` + strconv.Itoa(i) + `","method":"POST","url":"/v1/chat/completions","body":{"model":"` + model + `","messages":[{"role":"user","content":"private-prompt"}],"max_tokens":100}}` + "\n")
	}
	return out.String()
}

func (f *batchFixture) upload(lines string, extra ...string) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	file, err := form.CreateFormFile("file", "input.jsonl")
	if err != nil {
		f.t.Fatal(err)
	}
	_, _ = io.WriteString(file, lines)
	// The purpose can follow the file.
	_ = form.WriteField("purpose", "batch")
	for _, name := range extra {
		_ = form.WriteField(name, "granted-model")
	}
	_ = form.Close()
	return f.send("POST", "/v1/files", form.FormDataContentType(), buf.Bytes())
}

func (f *batchFixture) id(w *httptest.ResponseRecorder) string {
	f.t.Helper()
	var out struct{ ID string }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.ID == "" {
		f.t.Fatalf("response %d %s %s", w.Code, w.Header().Get("X-Delino-Gateway-Code"), w.Body)
	}
	return out.ID
}

func (f *batchFixture) create(file string, extra ...string) *httptest.ResponseRecorder {
	return f.send("POST", "/v1/batches", "application/json", []byte(`{"input_file_id":"`+file+`","endpoint":"/v1/chat/completions","completion_window":"24h"`+strings.Join(extra, "")+`}`))
}

func (f *batchFixture) view(check func(*state)) {
	f.t.Helper()
	if err := f.g.db.View(f.t.Context(), func(s *state) error { check(s); return nil }); err != nil {
		f.t.Fatal(err)
	}
}

func (f *batchFixture) records() (out []metering.Record) {
	f.view(func(s *state) {
		for _, r := range s.Usage.Records[f.ws] {
			out = append(out, r)
		}
	})
	return out
}

// balance returns the reserved and used micro-USD of the workspace.
func (f *batchFixture) balance() (reserved, used int64) {
	f.view(func(s *state) {
		a := s.Ledger.Accounts[f.ws+"/workspace/"+f.ws]
		reserved, used = a.Reserved, a.Used
	})
	return reserved, used
}

func TestBatchUploadReferences(t *testing.T) {
	t.Parallel()
	f := newBatchFixture(t)
	valid := batchLines("granted-model")
	reference := `{"url":"/v1/responses","body":{"model":"granted-model","input":[{"type":"input_file","file_id":"sample"}]}}`
	w := f.upload(valid + "\n" + reference + "\n")
	var response struct {
		Error struct{ Code, Message string }
	}
	if w.Code != http.StatusBadRequest || json.Unmarshal(w.Body.Bytes(), &response) != nil ||
		response.Error.Code != "invalid_request" || response.Error.Message != "batch input line 3: provider_reference" {
		t.Fatalf("batch upload: %d %s", w.Code, w.Body)
	}
	if f.vendor.count("") != 0 {
		t.Fatal("the provider received a request for the refused file")
	}
	f.view(func(s *state) {
		if len(s.Resources.Records) != 0 {
			t.Error("the refused upload stored a resource")
		}
	})

	accepted := `{"url":"/v1/responses", "body":{"model":"granted-model", "input":"hello", "metadata":{"file_id":"sample"}}}` + "\r\n"
	f.id(f.upload(accepted))
	f.vendor.mu.Lock()
	defer f.vendor.mu.Unlock()
	if len(f.vendor.calls) != 1 || !strings.Contains(f.vendor.calls[0], "\r\n\r\n"+accepted+"\r\n--") {
		t.Fatal("the provider did not receive the original file")
	}
}

func TestBatchInputAuthorization(t *testing.T) {
	t.Parallel()
	f := newBatchFixture(t)
	refused := func(w *httptest.ResponseRecorder, status int, code string) {
		t.Helper()
		if w.Code != status || w.Header().Get("X-Delino-Gateway-Code") != code {
			t.Fatalf("response %d %s", w.Code, w.Header().Get("X-Delino-Gateway-Code"))
		}
		if f.vendor.count("POST /v1/batches") != 0 {
			t.Fatal("the provider got a batch")
		}
		if records := f.records(); len(records) != 0 {
			t.Fatal("usage of a refused request", records)
		}
		if reserved, used := f.balance(); reserved != 0 || used != 0 {
			t.Fatal("charge of a refused request", reserved, used)
		}
	}
	refused(f.create(f.id(f.upload(batchLines("ungranted-model")))), 422, "no_eligible_route")
	refused(f.create(f.id(f.upload(batchLines("unpriced-model")))), 503, "price_unknown")
	// AllowUnknownPrice does not permit a batch, whose usage must be priced.
	if err := f.g.db.Update(t.Context(), func(s *state) error {
		s.space(f.ws).Config.AllowUnknownPrice = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	refused(f.create(f.id(f.upload(batchLines("unpriced-model")))), 503, "price_unknown")

	uploads := f.vendor.count("POST /v1/files")
	for _, lines := range []string{
		batchLines("granted-model", "ungranted-model"),
		batchLines("granted-model", "other-model"),
		"",
		"not json\n",
		`{"url":"/v1/chat/completions","body":{"messages":[]}}`,
		`{"url":"/v1/chat/completions","body":{"model":"granted-model","Model":"ungranted-model"}}`,
		`{"url":"/v1/chat/completions","body":{"model":"granted-model","Messages":[{"role":"user","content":"private-prompt"}],"max_tokens":100000}}`,
		`{"url":"/v1/chat/completions","body":{"model":"granted-model","messages":[{"role":"user","content":"private-prompt"}],"MAX_TOKENS":100000}}`,
		`{"url":"/v1/chat/completions","body":{"model":"granted-model","model":"ungranted-model"}}`,
		`{"url":"/v1/chat/completions","body":{"model":"granted-model"},"Body":{"model":"ungranted-model"}}`,
		"{\"url\":\"/v1/chat/completions\",\"body\":{\"model\":\"granted-model\"},\"x\":\r{\"body\":{\"model\":\"ungranted-model\"}}}",
	} {
		refused(f.upload(lines), 400, "invalid_request")
	}
	refused(f.upload(batchLines("granted-model"), "model"), 400, "invalid_request")
	if f.vendor.count("POST /v1/files") != uploads {
		t.Fatal("a refused file reached the provider")
	}
	file := f.id(f.upload(batchLines("granted-model")))
	refused(f.create(file, `,"model":"granted-model"`), 400, "invalid_request")

	// A file from before the gateway read batch input has no facts.
	if err := f.g.db.Update(t.Context(), func(s *state) error {
		record := s.Resources.Records[file]
		record.Input = nil
		s.Resources.Records[file] = record
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	refused(f.create(file), 400, "invalid_request")
	f.view(func(s *state) {
		raw, _ := json.Marshal(s)
		if bytes.Contains(raw, []byte("private-prompt")) {
			t.Error("batch content persisted")
		}
	})
}

// The hold of a batch is not below the estimates of its lines, which include
// the 1-hour cache writes that they ask for.
func TestBatchCacheWriteReservation(t *testing.T) {
	t.Parallel()
	f := newBatchFixture(t)
	body := `{"model":"granted-model","messages":[{"role":"user","content":[{"type":"text","text":"` + strings.Repeat("a", 4000) + `","cache_control":{"type":"ephemeral","ttl":"1h"}}]}],"max_tokens":100}`
	estimate := metering.Estimate([]byte(body), 100, metering.Price{InputUSD: "0.000001", OutputUSD: "0.000002"})
	lines := strings.Repeat(`{"url":"/v1/chat/completions","body":`+body+"}\n", 2)
	f.id(f.create(f.id(f.upload(lines))))
	if held, _ := f.balance(); estimate.CacheWrite1h == 0 || held < 2*estimate.Expected {
		t.Fatal("hold below the lines", held, estimate.Expected)
	}
}

func TestBatchUsage(t *testing.T) {
	t.Parallel()
	const completed = `"status":"completed","model":"snapshot","request_counts":{"total":2,"completed":2,"failed":0},"usage":{"input_tokens":1000,"output_tokens":500,"total_tokens":1500}`
	for _, test := range []struct {
		name, model string
		cost        int64
	}{
		{"default alias model", "granted-model", 2000},
		{"other model", "other-model", 5000},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			f := newBatchFixture(t)
			lines := batchLines(test.model, test.model)
			w := f.create(f.id(f.upload(lines)))
			batch := f.id(w)
			if !strings.HasPrefix(batch, "batch_") || !strings.Contains(w.Body.String(), `"status":"validating"`) {
				t.Fatal(w.Body)
			}
			if f.vendor.count(`POST /v1/batches {"completion_window":"24h","endpoint":"/v1/chat/completions","input_file_id":"file-up1"}`) != 1 {
				t.Fatal(f.vendor.calls)
			}
			held, used := f.balance()
			if held <= 0 || used != 0 || len(f.records()) != 0 {
				t.Fatal("no hold for the batch", held, used)
			}
			request := w.Header().Get("X-Request-ID")
			f.view(func(s *state) {
				if tr := s.Requests[request]; !tr.Unsettled || tr.Status != "completed" || tr.Model != test.model || !s.Ledger.Active[request].Uncertain {
					t.Error("pending batch", tr)
				}
			})
			if f.id(f.send("GET", "/v1/batches/"+batch, "", nil)) != batch || len(f.records()) != 0 {
				t.Fatal("an unfinished batch has no usage")
			}
			f.vendor.set("batch_up1", `"output_file_id":"file-output",`+completed)
			var output string
			for range 2 {
				w = f.send("GET", "/v1/batches/"+batch, "", nil)
				var status struct {
					OutputFile string `json:"output_file_id"`
				}
				if f.id(w) != batch || json.Unmarshal(w.Body.Bytes(), &status) != nil {
					t.Fatal(w.Body)
				}
				output = status.OutputFile
			}
			if w = f.send("GET", "/v1/batches", "", nil); w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
			records := f.records()
			if len(records) != 1 {
				t.Fatal("usage records", records)
			}
			r := records[0]
			if r.ID != request || r.Key != f.key.KeyID || r.Model != test.model || r.Alias != "default" || r.MicroUSD != test.cost || r.Basis != metering.RateCard || r.Usage.Input != 1000 || r.Usage.Output != 500 {
				t.Fatalf("record %+v", r)
			}
			if held, used = f.balance(); held != 0 || used != test.cost {
				t.Fatal("settlement", held, used)
			}
			w = f.send("GET", "/v1/files/"+output+"/content", "", nil)
			if w.Code != 200 || w.Body.String() != batchOutput {
				t.Fatal("output", w.Code, w.Body)
			}
		})
	}
}

func TestBatchUsageAfterCompletionDeadline(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		status string
		counts string
	}{
		{"completed", `{"total":1,"completed":1,"failed":0}`},
		{"expired", `{"total":2,"completed":1,"failed":0}`},
	} {
		t.Run(test.status, func(t *testing.T) {
			t.Parallel()
			f := newBatchFixture(t)
			w := f.create(f.id(f.upload(batchLines("granted-model", "granted-model"))))
			batch := f.id(w)
			request := w.Header().Get("X-Request-ID")
			if held, used := f.balance(); held <= 0 || used != 0 {
				t.Fatal("pending batch", held, used)
			}
			deadline := strconv.FormatInt(time.Now().Add(-time.Minute).Unix(), 10)
			f.vendor.set("batch_up1", `"status":`+strconv.Quote(test.status)+`,"expires_at":`+deadline+
				`,"request_counts":`+test.counts+`,"usage":{"input_tokens":1000,"output_tokens":500}`)
			w = f.send("GET", "/v1/batches/"+batch, "", nil)
			if f.id(w) != batch || !strings.Contains(w.Body.String(), `"status":`+strconv.Quote(test.status)) {
				t.Fatal(w.Body)
			}
			w = f.send("GET", "/v1/batches", "", nil)
			var list struct{ Data []struct{ ID string } }
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Data) != 1 || list.Data[0].ID != batch {
				t.Fatal(w.Code, w.Body)
			}
			records := f.records()
			if len(records) != 1 || records[0].ID != request || records[0].Usage.Input != 1000 || records[0].Usage.Output != 500 {
				t.Fatal("settled usage", records)
			}
			if held, used := f.balance(); held != 0 || used != 2000 {
				t.Fatal("settled batch", held, used)
			}
		})
	}
}

func TestBatchEndWithoutUsage(t *testing.T) {
	t.Parallel()
	f := newBatchFixture(t)
	start := func() (request, batch, upstream string) {
		t.Helper()
		w := f.create(f.id(f.upload(batchLines("granted-model"))))
		batch = f.id(w)
		return w.Header().Get("X-Request-ID"), batch, "batch_up" + strconv.Itoa(f.vendor.count("POST /v1/batches"))
	}

	// A batch that ran no request releases its hold.
	_, _, upstream := start()
	f.vendor.set(upstream, `"status":"failed","request_counts":{"total":0,"completed":0,"failed":0}`)
	if w := f.send("GET", "/v1/batches", "", nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if held, used := f.balance(); held != 0 || used != 0 || len(f.records()) != 0 {
		t.Fatal("failed batch", held, used)
	}

	// Otherwise the hold stays until the operator reconciles the request.
	request, batch, upstream := start()
	f.vendor.set(upstream, `"status":"expired","request_counts":{"total":2,"completed":1,"failed":1}`)
	f.id(f.send("GET", "/v1/batches/"+batch, "", nil))
	held, _ := f.balance()
	if held <= 0 || len(f.records()) != 0 {
		t.Fatal("released an unknown charge", held)
	}
	if err := f.g.db.Update(t.Context(), func(s *state) error {
		_, err := f.g.reconcile(s, f.ws, json.RawMessage(`{"ID":"`+request+`","ChargeUSD":"0.000007"}`), time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// A later report does not charge the batch again.
	f.vendor.set(upstream, `"status":"completed","usage":{"input_tokens":1000,"output_tokens":500}`)
	f.id(f.send("GET", "/v1/batches/"+batch, "", nil))
	records := f.records()
	if held, used := f.balance(); held != 0 || used != 7 || len(records) != 1 || records[0].Model != "granted-model" || records[0].MicroUSD != 7 || records[0].Price.InputUSD == "" {
		t.Fatal("reconciled batch", held, used, records)
	}
	f.view(func(s *state) {
		if len(s.Batches) != 0 {
			t.Error("pending batches", s.Batches)
		}
	})
}

// The provider counts batch tokens apart from its rate limit, so an empty token
// counter must not stop a batch. The request counter still does.
func TestBatchProviderQuota(t *testing.T) {
	t.Parallel()
	f := newBatchFixture(t)
	first, second := f.id(f.upload(batchLines("granted-model"))), f.id(f.upload(batchLines("granted-model")))
	// The response of this create reports the counters of the batch route.
	f.vendor.headers = map[string]string{"X-Ratelimit-Remaining-Tokens": "0", "X-Ratelimit-Reset-Tokens": "1h", "X-Ratelimit-Remaining-Requests": "1", "X-Ratelimit-Reset-Requests": "1h"}
	f.id(f.create(first))
	f.vendor.headers = map[string]string{"X-Ratelimit-Remaining-Requests": "0", "X-Ratelimit-Reset-Requests": "1h"}
	f.id(f.create(second))
	if w := f.create(second); w.Code != http.StatusTooManyRequests || f.vendor.count("POST /v1/batches") != 2 {
		t.Fatal("exhausted request quota", w.Code, w.Header().Get("X-Delino-Gateway-Code"), f.vendor.count("POST /v1/batches"))
	}
}

// The file quantities of separately priced media apply only to a batch that ran
// every request.
func TestBatchMediaUsage(t *testing.T) {
	t.Parallel()
	const tokens = `"input_tokens":1000,"output_tokens":500`
	for _, test := range []struct {
		name, fields string
		images, cost int64 // a zero cost keeps the hold
	}{
		{"completed", `"status":"completed","request_counts":{"total":2,"completed":2},"usage":{` + tokens + `}`, 2, 2200},
		{"partial without media", `"status":"expired","request_counts":{"total":2,"completed":1},"usage":{` + tokens + `}`, 0, 0},
		{"completed with a failed request", `"status":"completed","request_counts":{"total":2,"completed":1,"failed":1},"usage":{` + tokens + `}`, 0, 0},
		{"partial with media", `"status":"cancelled","request_counts":{"total":2,"completed":1},"usage":{` + tokens + `,"images":1}`, 1, 2100},
		{"completed with media", `"status":"completed","request_counts":{"total":2,"completed":2},"usage":{` + tokens + `,"images":1}`, 1, 2100},
		{"partial with a charge", `"status":"expired","request_counts":{"total":2,"completed":1},"usage":{` + tokens + `,"cost":0.000007}`, 0, 7},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			f := newBatchFixture(t)
			if err := f.g.db.Update(t.Context(), func(s *state) error {
				s.space(f.ws).Config.Aliases["default"].Routes[0].Price.ImageUSD = "0.0001"
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			const line = `{"url":"/v1/chat/completions","body":{"model":"granted-model","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:,"}}]}],"max_tokens":100}}` + "\n"
			batch := f.id(f.create(f.id(f.upload(line + line))))
			f.vendor.set("batch_up1", test.fields)
			f.id(f.send("GET", "/v1/batches/"+batch, "", nil))
			records := f.records()
			held, used := f.balance()
			if test.cost == 0 {
				if held <= 0 || used != 0 || len(records) != 0 {
					t.Fatal("charged unknown media", held, used, records)
				}
				return
			}
			if held != 0 || used != test.cost || len(records) != 1 || records[0].Usage.Images != test.images {
				t.Fatal("settlement", held, used, records)
			}
		})
	}
}

func TestBatchUnmeasurableWAV(t *testing.T) {
	t.Parallel()
	f := newBatchFixture(t)
	if err := f.g.db.Update(t.Context(), func(s *state) error {
		cfg := &s.space(f.ws).Config
		cfg.AllowUnknownPrice = true
		cfg.Aliases["default"].Routes[0].Price.AudioSecondUSD = "0.01"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	const line = `{"url":"/v1/chat/completions","body":{"model":"granted-model","messages":[{"role":"user","content":[` + unmeasurableWAVInput + `]}],"max_tokens":100}}` + "\n"
	batch := f.id(f.create(f.id(f.upload(line))))
	const report = `"status":"completed","request_counts":{"total":1,"completed":1},"usage":{"input_tokens":1,"output_tokens":2`
	f.vendor.set("batch_up1", report+`}`)
	f.id(f.send("GET", "/v1/batches/"+batch, "", nil))
	if records := f.records(); len(records) != 0 {
		t.Fatal("settled without audio usage", records)
	}
	f.vendor.set("batch_up1", report+`,"audio_ms":2}`)
	f.id(f.send("GET", "/v1/batches/"+batch, "", nil))
	if records := f.records(); len(records) != 1 || records[0].MicroUSD != 25 || records[0].Usage.AudioMS != 2 {
		t.Fatal("want one settlement with reported audio usage", records)
	}
}

func TestBatchLegacyWAV(t *testing.T) {
	t.Parallel()
	f := newBatchFixture(t)
	file := f.id(f.upload(batchLines("granted-model")))
	if err := f.g.db.Update(t.Context(), func(s *state) error {
		s.space(f.ws).Config.Aliases["default"].Routes[0].Price.AudioSecondUSD = "0.01"
		record := s.Resources.Records[file]
		record.Input = &metering.Batch{Model: "granted-model", Requests: 1, AudioMS: 1, MaxOutput: 100}
		s.Resources.Records[file] = record
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if w := f.create(file); w.Code != http.StatusServiceUnavailable || w.Header().Get("X-Delino-Gateway-Code") != "price_unknown" {
		t.Fatalf("want an unknown-price refusal for a legacy WAV, got %d %s", w.Code, w.Body)
	}
	if err := f.g.db.Update(t.Context(), func(s *state) error {
		s.space(f.ws).Config.AllowUnknownPrice = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	batch := f.id(f.create(file))
	// Also exercise a pending reservation saved before the strict WAV check.
	if err := f.g.db.Update(t.Context(), func(s *state) error {
		rec := s.Batches[batch]
		s.Batches[batch] = metering.Record{
			ID: rec.ID, Workspace: rec.Workspace, Key: rec.Key, At: rec.At, Price: rec.Price,
			Usage: metering.Usage{AudioMS: 1}, Estimated: true,
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	const report = `"status":"completed","request_counts":{"total":1,"completed":1},"usage":{"input_tokens":1,"output_tokens":2`
	f.vendor.set("batch_up1", report+`}`)
	f.id(f.send("GET", "/v1/batches/"+batch, "", nil))
	if records := f.records(); len(records) != 0 {
		t.Fatal("settled from legacy audio estimate", records)
	}
	f.vendor.set("batch_up1", report+`,"audio_ms":2}`)
	f.id(f.send("GET", "/v1/batches/"+batch, "", nil))
	if records := f.records(); len(records) != 1 || records[0].MicroUSD != 25 || records[0].Usage.AudioMS != 2 {
		t.Fatal("want one settlement with reported audio usage", records)
	}
}

func TestBatchWAVSettlementControls(t *testing.T) {
	t.Parallel()
	const line = `{"url":"/v1/chat/completions","body":{"model":"granted-model","messages":[{"role":"user","content":[`
	const suffix = `]}],"max_tokens":100}}` + "\n"
	for _, test := range []struct {
		name, rate, report, secondAudio string
		cost                            int64
	}{
		{"explicit charge with null audio", "0.01", `"status":"completed","request_counts":{"total":2,"completed":2},"usage":{"audio_ms":null,"cost":0.000004}`, unmeasurableWAVInput, 4},
		{"partial batch with zero audio rate", "0", `"status":"expired","request_counts":{"total":2,"completed":1},"usage":{"input_tokens":1,"output_tokens":2}`, unmeasurableWAVInput, 5},
		{"completed with measured WAVs", "0.01", `"status":"completed","request_counts":{"total":2,"completed":2},"usage":{"input_tokens":1,"output_tokens":2}`, measurableWAVInput, 25},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newBatchFixture(t)
			if err := f.g.db.Update(t.Context(), func(s *state) error {
				cfg := &s.space(f.ws).Config
				cfg.AllowUnknownPrice = true
				cfg.Aliases["default"].Routes[0].Price.AudioSecondUSD = test.rate
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			file := f.id(f.upload(line + measurableWAVInput + suffix + line + test.secondAudio + suffix))
			batch := f.id(f.create(file))
			f.vendor.set("batch_up1", test.report)
			f.id(f.send("GET", "/v1/batches/"+batch, "", nil))
			if records := f.records(); len(records) != 1 || records[0].MicroUSD != test.cost {
				t.Fatalf("want one settlement for %d micro-USD, got %+v", test.cost, records)
			}
		})
	}
}

func TestBatchUnsettleableReportDoesNotWrite(t *testing.T) {
	t.Parallel()
	name := newID()
	g, owner, _ := operationTestInstallation(t, name)
	ctx := t.Context()
	const batch, request = "batch_unsettleable", "request_unsettleable"
	if err := g.db.Update(ctx, func(s *state) error {
		s.Batches = map[string]metering.Record{batch: {
			ID: request, Workspace: owner.Workspace,
			Usage: metering.Usage{Images: 2},
			Price: metering.Price{InputUSD: "0.000001", OutputUSD: "0.000002", ImageUSD: "0.0001"},
		}}
		s.Ledger.Active = map[string]ledger.Reservation{request: {Workspace: owner.Workspace, Uncertain: true}}
		s.Requests = map[string]*trace{request: {ID: request, Workspace: owner.Workspace, Unsettled: true}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, os.Getenv("DELINO_GATEWAY_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	payload := func() []byte {
		t.Helper()
		var data []byte
		if err := conn.QueryRow(ctx, "SELECT payload FROM delino_gateway_state WHERE installation=$1", name).Scan(&data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	before := payload()
	// The normal HTTP request lifecycle takes separate writes. Exercise the
	// per-batch settlement boundary to observe only its state rewrites.
	const report = `{"id":"` + batch + `","status":"completed","request_counts":{"total":2,"completed":1,"failed":1},"usage":{"input_tokens":1000,"output_tokens":500}}`
	for range 3 {
		g.settleBatches(ctx, owner.Workspace, []byte(report))
		g.settleBatches(ctx, owner.Workspace, []byte(`{"data":[`+report+`]}`))
	}
	// Every state UPDATE generates fresh ciphertext, even for identical state.
	if !bytes.Equal(before, payload()) {
		t.Fatal("settling an incomplete media report rewrote the installation state")
	}
}
