// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBackgroundResponseRecovery(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{
		"interrupted read", "lost read", "idempotency", "zero media", "omitted media", "lost create", "over budget",
		"interrupted stream", "completed stream", "lost after stream report", "provisional stream usage", "stream report omits media", "usage on create",
		"lost after retrieval report", "lost after cancellation report", "reports during active stream",
		"interim create report", "interim retrieval report", "interim cancellation report", "ambiguous retrieval report", "inconsistent retrieval event status",
		"terminal omits output", "terminal omits input", "terminal total differs", "terminal explicit zero", "terminal reported charge",
		"overlapping incomplete report", "terminal omits reasoning", "conflicting cache writes", "conflicting cache writes with charge",
		"conflicting cache lifetimes", "equivalent included cache writes",
		"handleless partial stream", "handleless complete stream", "handleless explicit cost stream", "ordinary handleless stream",
		"handleless nested stream", "handleless empty ID stream", "handleless ambiguous cache lifetime stream", "ambiguous cache lifetime retrieval",
		"handleless JSON without ID", "handleless JSON with empty ID", "tiered cache retrieval omits writes",
	} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			g, owner, token := operationTestDB(t)
			g.requestTTL, g.usageTTL = time.Hour, time.Hour
			if scenario == "idempotency" {
				g.idempotencyTTL = time.Nanosecond
			}
			var creates atomic.Int32
			var finalReport atomic.Bool
			const queued = `{"id":"resp_job","status":"queued","usage":null}`
			const completed = `{"id":"resp_job","status":"completed","usage":{"input_tokens":7,"output_tokens":11}}`
			const interim = `{"id":"resp_job","status":"in_progress","usage":{"input_tokens":7,"output_tokens":0}}`
			const missingOutput = `{"id":"resp_job","status":"completed","usage":{"input_tokens":7,"total_tokens":18}}`
			const cacheAggregate = `"usage":{"input_tokens":1,"output_tokens":11,"cache_creation_input_tokens":6,"total_tokens":18}`
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v1/responses":
					creates.Add(1)
					switch scenario {
					case "handleless partial stream", "ordinary handleless stream":
						w.Header().Set("Content-Type", "text/event-stream")
						io.WriteString(w, `data: {"type":"response.completed","usage":{"input_tokens":7,"total_tokens":18}}`+"\n\n")
					case "handleless complete stream":
						w.Header().Set("Content-Type", "text/event-stream")
						io.WriteString(w, `data: {"type":"response.completed","usage":{"input_tokens":7,"output_tokens":11,"total_tokens":18}}`+"\n\n")
						io.WriteString(w, "data: [DONE]\n\n")
					case "handleless nested stream":
						w.Header().Set("Content-Type", "text/event-stream")
						io.WriteString(w, `data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":7,"output_tokens":11}}}`+"\n\n")
					case "handleless empty ID stream":
						w.Header().Set("Content-Type", "text/event-stream")
						io.WriteString(w, `data: {"type":"response.completed","response":{"id":"","status":"completed","usage":{"input_tokens":1,"output_tokens":11,"cache_creation_input_tokens":6,"cost":"0.000037"}}}`+"\n\n")
					case "handleless ambiguous cache lifetime stream":
						w.Header().Set("Content-Type", "text/event-stream")
						io.WriteString(w, `data: {"type":"response.completed",`+cacheAggregate+`}`+"\n\n")
					case "handleless explicit cost stream":
						w.Header().Set("Content-Type", "text/event-stream")
						io.WriteString(w, `data: {"type":"response.completed","usage":{"input_tokens":7,"cost":"0.000037"}}`+"\n\n")
					case "handleless JSON without ID":
						io.WriteString(w, `{"status":"completed","usage":{"cost":"0.000037"}}`)
					case "handleless JSON with empty ID":
						io.WriteString(w, `{"id":"","status":"completed","usage":{"cost":"0.000037"}}`)
					case "interrupted stream", "completed stream", "lost after stream report", "provisional stream usage", "stream report omits media", "reports during active stream", "overlapping incomplete report":
						w.Header().Set("Content-Type", "text/event-stream")
						io.WriteString(w, `data: {"type":"response.created","response":`+queued+`}`+"\n\n")
						switch scenario {
						case "completed stream", "stream report omits media":
							io.WriteString(w, `data: {"type":"response.completed","response":`+completed+`}`+"\n\n")
						case "lost after stream report":
							io.WriteString(w, "data: {\"type\":\"response.completed\",\r\ndata: \"response\":"+completed+"}\r\n\r\n")
						case "provisional stream usage":
							io.WriteString(w, `data: {"type":"response.in_progress","response":{"id":"resp_job","status":"in_progress","usage":{"input_tokens":7,"output_tokens":0}}}`+"\n\n")
							io.WriteString(w, `data: {"type":"response.completed","response":{"id":"resp_job","status":"completed"}}`+"\n\n")
						}
					case "usage on create":
						io.WriteString(w, completed)
					case "interim create report":
						io.WriteString(w, interim)
					case "terminal omits output":
						io.WriteString(w, missingOutput)
					default:
						io.WriteString(w, queued)
					}
				case "/v1/responses/resp_job":
					if scenario == "tiered cache retrieval omits writes" {
						if finalReport.Load() {
							io.WriteString(w, `{"id":"resp_job","status":"completed","usage":{"input_tokens":1,"output_tokens":14,"cache_creation_input_tokens":6,"cache_creation":{"ephemeral_1h_input_tokens":6},"total_tokens":21}}`)
						} else {
							io.WriteString(w, `{"id":"resp_job","status":"completed","usage":{"input_tokens":7,"output_tokens":14,"total_tokens":21}}`)
						}
						return
					}
					if scenario == "ambiguous cache lifetime retrieval" {
						if finalReport.Load() {
							io.WriteString(w, `{"id":"resp_job","status":"completed","usage":{"input_tokens":1,"output_tokens":11,"cache_creation_input_tokens":6,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":6},"total_tokens":18}}`)
						} else {
							io.WriteString(w, `{"id":"resp_job","status":"completed",`+cacheAggregate+`}`)
						}
						return
					}
					if scenario == "lost read" {
						if err := g.db.Update(t.Context(), func(s *state) error { return g.sweep(s, time.Now().Add(5*time.Minute)) }); err != nil {
							t.Error(err)
						}
					}
					if scenario == "interrupted read" || scenario == "lost read" {
						w.Header().Set("Content-Length", "512")
						io.WriteString(w, `{"id":"resp_job"`)
						return
					}
					if scenario == "interim retrieval report" && !finalReport.Load() {
						io.WriteString(w, interim)
						return
					}
					if scenario == "ambiguous retrieval report" {
						io.WriteString(w, `{"id":"resp_job","usage":{"input_tokens":7,"output_tokens":0}}`)
						return
					}
					if !finalReport.Load() {
						switch scenario {
						case "inconsistent retrieval event status":
							w.Header().Set("Content-Type", "text/event-stream")
							io.WriteString(w, "event: response.completed\ndata: "+`{"type":"response.completed","response":`+interim+"}\n\n")
							return
						case "terminal omits input":
							io.WriteString(w, `{"id":"resp_job","status":"completed","usage":{"output_tokens":11,"total_tokens":18}}`)
							return
						case "terminal total differs":
							io.WriteString(w, `{"id":"resp_job","status":"completed","usage":{"input_tokens":7,"output_tokens":11,"total_tokens":7}}`)
							return
						case "terminal explicit zero":
							io.WriteString(w, `{"id":"resp_job","status":"completed","usage":{"input_tokens":7,"output_tokens":0,"total_tokens":7}}`)
							return
						case "terminal reported charge":
							io.WriteString(w, `{"id":"resp_job","status":"completed","message":{"role":"assistant"},"usage":{"input_tokens":7,"output_tokens":null,"total_tokens":18,"cost":"0.000029"}}`)
							return
						case "overlapping incomplete report":
							io.WriteString(w, missingOutput)
							return
						case "conflicting cache writes":
							io.WriteString(w, `{"id":"resp_job","status":"completed","usage":{"input_tokens":7,"output_tokens":11,"input_tokens_details":{"cache_write_tokens":0,"cache_creation_input_tokens":6},"total_tokens":18}}`)
							return
						case "conflicting cache writes with charge":
							io.WriteString(w, `{"id":"resp_job","status":"completed","usage":{"input_tokens":7,"output_tokens":11,"input_tokens_details":{"cache_write_tokens":0,"cache_creation_input_tokens":6},"total_tokens":18,"cost":"0.000047"}}`)
							return
						case "conflicting cache lifetimes":
							io.WriteString(w, `{"id":"resp_job","status":"completed","usage":{"input_tokens":1,"output_tokens":11,"cache_creation_input_tokens":6,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0},"total_tokens":18}}`)
							return
						}
					}
					if scenario == "conflicting cache writes" || scenario == "conflicting cache writes with charge" {
						io.WriteString(w, `{"id":"resp_job","status":"completed","usage":{"input_tokens":7,"output_tokens":11,"input_tokens_details":{"cache_write_tokens":6,"cache_creation_input_tokens":6},"total_tokens":18}}`)
						return
					}
					if scenario == "conflicting cache lifetimes" {
						io.WriteString(w, `{"id":"resp_job","status":"completed","usage":{"input_tokens":1,"output_tokens":11,"cache_creation_input_tokens":6,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":6},"total_tokens":18}}`)
						return
					}
					if scenario == "equivalent included cache writes" {
						io.WriteString(w, `{"id":"resp_job","status":"completed","usage":{"input_tokens":7,"prompt_tokens":7,"output_tokens":11,"cache_creation_input_tokens":6,"input_tokens_details":{"cache_write_tokens":6}}}`)
						return
					}
					if scenario == "terminal omits reasoning" && finalReport.Load() {
						io.WriteString(w, `{"id":"resp_job","status":"completed","usage":{"input_tokens":7,"output_tokens":11,"output_tokens_details":{"reasoning_tokens":2},"total_tokens":18}}`)
						return
					}
					io.WriteString(w, completed)
				case "/v1/responses/resp_job/cancel":
					switch scenario {
					case "lost after cancellation report", "overlapping incomplete report":
						io.WriteString(w, `{"id":"resp_job","status":"cancelled","usage":{"input_tokens":7,"output_tokens":11}}`)
					case "reports during active stream":
						io.WriteString(w, `{"id":"resp_job","status":"cancelled","usage":{"input_tokens":7,"output_tokens":99}}`)
					case "interim cancellation report":
						io.WriteString(w, interim)
					case "omitted media":
						io.WriteString(w, `{"id":"resp_job","status":"cancelled","usage":{"input_tokens":0,"output_tokens":0}}`)
					default:
						io.WriteString(w, `{"id":"resp_job","status":"cancelled","usage":{"input_tokens":0,"output_tokens":0,"images":0}}`)
					}
				case "/v1/chat/completions":
					io.WriteString(w, `{"usage":{"prompt_tokens":1000,"completion_tokens":1000}}`)
				default:
					t.Errorf("unexpected upstream path %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			t.Cleanup(upstream.Close)
			update := func(fn func(*state) error) {
				t.Helper()
				if err := g.db.Update(t.Context(), fn); err != nil {
					t.Fatal(err)
				}
			}
			alias := func(s *state, price string) error {
				var detail string
				switch scenario {
				case "terminal omits reasoning":
					detail = `,"ReasoningUSD":"0.000003"`
				case "conflicting cache writes", "conflicting cache writes with charge", "equivalent included cache writes":
					detail = `,"CacheWriteUSD":"0.000004"`
				case "conflicting cache lifetimes", "handleless empty ID stream", "handleless ambiguous cache lifetime stream", "ambiguous cache lifetime retrieval":
					detail = `,"CacheWriteUSD":"0.000001"`
				case "tiered cache retrieval omits writes":
					detail = `,"CacheWriteUSD":"0","Tiers":[{"AboveInput":3,"InputUSD":"0.000002"}]`
				}
				_, err := g.configure(s, owner.Actor, owner.Workspace, "alias.set", []byte(fmt.Sprintf(`{"Name":"default","Routes":[{"Provider":"loop","Model":"fixture","Context":100000,"Features":["streaming","images"],"InputUSD":%q,"OutputUSD":"0.000002","ImageUSD":"0.000100"%s}]}`, price, detail)), time.Now())
				return err
			}
			update(func(s *state) error {
				_, err := g.configure(s, owner.Actor, owner.Workspace, "provider.set", []byte(fmt.Sprintf(`{"Name":"loop","BaseURL":%q,"Operations":["/v1/responses","/v1/responses/{id}","/v1/responses/{id}/cancel","/v1/chat/completions"]}`, upstream.URL)), time.Now())
				if err != nil {
					return err
				}
				cfg := &s.space(owner.Workspace).Config
				cfg.DefaultAlias = "default"
				if scenario == "over budget" {
					cfg.Policy.Limits.Budget = 2000
				}
				return alias(s, "0.000001")
			})
			h := g.handler(http.NotFoundHandler())
			send := func(w http.ResponseWriter, method, path, body, key string) {
				r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
				r.Header.Set("Authorization", "Bearer "+token)
				r.Header.Set("Content-Type", "application/json")
				if key != "" {
					r.Header.Set("Idempotency-Key", key)
				}
				h.ServeHTTP(w, r)
			}
			call := func(method, path, body, key string, status int) *httptest.ResponseRecorder {
				t.Helper()
				w := httptest.NewRecorder()
				send(w, method, path, body, key)
				if w.Code != status {
					t.Fatalf("%s %s = %d %s, want %d", method, path, w.Code, w.Body, status)
				}
				return w
			}
			responsePath := func(w *httptest.ResponseRecorder) string {
				t.Helper()
				var body struct {
					ID       string
					Response struct{ ID string }
				}
				raw := w.Body.String()
				if frame, event := strings.CutPrefix(raw, "data: "); event {
					raw, _, _ = strings.Cut(frame, "\n\n")
				}
				if json.Unmarshal([]byte(raw), &body) != nil || body.ID+body.Response.ID == "" {
					t.Fatalf("missing proxy ID: %s", w.Body)
				}
				return "/v1/responses/" + body.ID + body.Response.ID
			}
			createBody := `{"background":true,"input":"job"}`
			if scenario == "zero media" || scenario == "omitted media" {
				createBody = `{"background":true,"input":[{"role":"user","content":[{"type":"input_image","image_url":"https://example.test/image.png"}]}]}`
			} else if scenario == "stream report omits media" {
				createBody = `{"background":true,"stream":true,"input":[{"role":"user","content":[{"type":"input_image","image_url":"https://example.test/image.png"}]}]}`
			} else if strings.Contains(scenario, "stream") || scenario == "overlapping incomplete report" {
				createBody = `{"background":true,"stream":true,"input":"job"}`
			}
			if scenario == "ordinary handleless stream" {
				createBody = `{"stream":true,"input":"job"}`
			}
			const longCacheInput = `"input":[{"role":"user","content":[{"type":"input_text","text":"job","cache_control":{"type":"ephemeral","ttl":"1h"}}]}]`
			switch scenario {
			case "handleless ambiguous cache lifetime stream", "handleless empty ID stream":
				createBody = `{"background":true,"stream":true,` + longCacheInput + `}`
			case "ambiguous cache lifetime retrieval", "tiered cache retrieval omits writes":
				createBody = `{"background":true,` + longCacheInput + `}`
			}
			create := httptest.NewRecorder()
			writer := http.ResponseWriter(create)
			if scenario == "handleless nested stream" || scenario == "handleless JSON without ID" {
				writer = &onResponseFlush{ResponseRecorder: create, after: func() {
					update(func(s *state) error { return g.sweep(s, time.Now().Add(5*time.Minute)) })
				}}
			}
			if scenario == "lost create" || scenario == "usage on create" {
				writer = &onResponseFlush{ResponseRecorder: create, after: func() {
					if scenario == "usage on create" {
						update(func(s *state) error { return alias(s, "0.000003") })
					}
					call(http.MethodGet, responsePath(create), "", "", http.StatusOK)
					if scenario == "lost create" {
						update(func(s *state) error { return g.sweep(s, time.Now().Add(5*time.Minute)) })
					}
				}}
			}
			if scenario == "lost after stream report" {
				writer = &onResponseFlush{ResponseRecorder: create, after: func() {
					if !strings.Contains(create.Body.String(), `"response.completed"`) {
						return
					}
					id := create.Header().Get("X-Request-ID")
					call(http.MethodPost, "/v1/responses", createBody, "create-once", http.StatusAccepted)
					update(func(s *state) error {
						hold := s.Ledger.Active[id]
						account := s.Ledger.Accounts[owner.Workspace+"/workspace/"+owner.Workspace]
						if hold.Uncertain || account.Running != 1 || s.Requests[id].Status != "running" || len(s.Usage.Records[owner.Workspace]) != 0 || creates.Load() != 1 {
							t.Errorf("stream released its reservation or concurrency before it ended: %+v", account)
						}
						// Recover on a replica with only the durable state, before the
						// original handler can settle the terminal event from memory.
						return g.sweep(s, time.Now().Add(5*time.Minute))
					})
				}}
			}
			if scenario == "reports during active stream" || scenario == "overlapping incomplete report" {
				writer = &onResponseFlush{ResponseRecorder: create, after: func() {
					read := httptest.NewRecorder()
					readWriter := &onResponseFlush{ResponseRecorder: read, after: func() {
						update(func(s *state) error {
							now := time.Now()
							s.Requests[read.Header().Get("X-Request-ID")].Deadline = now.Add(-time.Second)
							return g.sweep(s, now)
						})
					}}
					path := responsePath(create)
					send(readWriter, http.MethodGet, path, "", "")
					call(http.MethodPost, path+"/cancel", "{}", "", http.StatusOK)
					update(func(s *state) error {
						id := create.Header().Get("X-Request-ID")
						_, pending, ok := s.pendingResponse(id)
						account := s.Ledger.Accounts[owner.Workspace+"/workspace/"+owner.Workspace]
						if !ok || pending.Estimated || pending.Usage.Output != 11 || account.Running != 1 || s.Ledger.Active[id].Uncertain || len(s.Usage.Records[owner.Workspace]) != 0 {
							t.Errorf("the active create did not retain its first report and slot: %+v, %+v", pending, account)
						}
						return nil
					})
				}}
			}
			send(writer, http.MethodPost, "/v1/responses", createBody, "create-once")
			id := create.Header().Get("X-Request-ID")
			var path string
			if !strings.Contains(scenario, "handleless") {
				path = responsePath(create)
			} else {
				terminal := `"response.completed"`
				if strings.HasPrefix(scenario, "handleless JSON") {
					terminal = `"status":"completed"`
				}
				if create.Code != http.StatusOK || !strings.Contains(create.Body.String(), terminal) {
					t.Fatalf("unexpected handleless response %d: %s", create.Code, create.Body)
				}
			}
			reconcile := func(s *state, requestID string) error {
				_, err := g.reconcile(s, owner.Workspace, json.RawMessage(fmt.Sprintf(`{"ID":%q,"ChargeUSD":"0.000029","Input":7,"Output":11}`, requestID)), time.Now())
				return err
			}
			want := int64(29)
			wantRecords := 1
			switch scenario {
			case "handleless partial stream", "handleless ambiguous cache lifetime stream":
				call(http.MethodPost, "/v1/responses", createBody, "create-once", http.StatusConflict)
				update(func(s *state) error {
					account := s.Ledger.Accounts[owner.Workspace+"/workspace/"+owner.Workspace]
					if account.Running != 0 || !s.Ledger.Active[id].Uncertain || !s.Requests[id].Unsettled || len(s.Usage.Records[owner.Workspace]) != 0 || creates.Load() != 1 {
						t.Errorf("expected a single recoverable hold and no execution slot: %+v", account)
						return nil
					}
					return reconcile(s, id)
				})
				update(func(s *state) error {
					if err := reconcile(s, id); !errors.Is(err, errDenied) {
						t.Errorf("second reconciliation: %v", err)
					}
					return nil
				})
			case "handleless explicit cost stream", "handleless empty ID stream", "handleless JSON without ID", "handleless JSON with empty ID":
				want = 37
			case "ambiguous cache lifetime retrieval", "tiered cache retrieval omits writes":
				want = 35
				if scenario == "tiered cache retrieval omits writes" {
					want = 54
				}
				call(http.MethodGet, path, "", "", http.StatusOK)
				update(func(s *state) error {
					if !s.Requests[id].Unsettled || len(s.Usage.Records[owner.Workspace]) != 0 {
						t.Error("a cache report without a lifetime settled the create")
					}
					return alias(s, "0.000003")
				})
				finalReport.Store(true)
				call(http.MethodGet, path, "", "", http.StatusOK)
				call(http.MethodGet, path, "", "", http.StatusOK)
			case "ordinary handleless stream":
				want = 7
			case "interrupted read", "lost read":
				update(func(s *state) error { return reconcile(s, id) })
				status := http.StatusBadGateway
				if scenario == "lost read" {
					status = http.StatusServiceUnavailable
				}
				read := call(http.MethodGet, path, "", "", status)
				update(func(s *state) error {
					if err := reconcile(s, read.Header().Get("X-Request-ID")); !errors.Is(err, errDenied) {
						t.Errorf("interrupted read accepted independent reconciliation: %v", err)
					}
					return nil
				})
			case "idempotency":
				call(http.MethodPost, "/v1/responses", createBody, "create-once", http.StatusConflict)
				if creates.Load() != 1 {
					t.Fatalf("pending create was dispatched %d times", creates.Load())
				}
				call(http.MethodGet, path, "", "", http.StatusOK)
				call(http.MethodPost, "/v1/responses", createBody, "create-once", http.StatusOK)
				if creates.Load() != 2 {
					t.Fatal("reuse after the settled claim expired did not dispatch a new create")
				}
			case "zero media":
				want = 0
				call(http.MethodPost, path+"/cancel", "{}", "", http.StatusOK)
			case "omitted media":
				call(http.MethodPost, path+"/cancel", "{}", "", http.StatusOK)
				update(func(s *state) error {
					if tr := s.Requests[id]; !tr.Unsettled || len(s.Usage.Records[owner.Workspace]) != 0 {
						t.Errorf("cancellation did not report image usage, but create was settled: %+v", tr)
						return nil
					}
					return reconcile(s, id)
				})
			case "over budget":
				wantRecords = 2
				call(http.MethodPost, "/v1/chat/completions", `{"model":"default","messages":[{"role":"user","content":"ask"}]}`, "", http.StatusOK)
				call(http.MethodPost, "/v1/responses", createBody, "", http.StatusPaymentRequired)
				call(http.MethodGet, path, "", "", http.StatusOK)
			case "interrupted stream":
				update(func(s *state) error { return reconcile(s, id) })
				call(http.MethodGet, path, "", "", http.StatusOK)
			case "completed stream":
				call(http.MethodGet, path, "", "", http.StatusOK)
			case "lost after stream report":
				update(func(s *state) error {
					if s.Usage.Records[owner.Workspace][id].MicroUSD != want || s.Requests[id].Unsettled {
						t.Error("deadline recovery did not settle the delivered terminal report")
					}
					return g.sweep(s, time.Now().Add(6*time.Minute))
				})
				call(http.MethodGet, path, "", "", http.StatusOK)
			case "provisional stream usage", "stream report omits media":
				update(func(s *state) error {
					if !s.Requests[id].Unsettled || len(s.Usage.Records[owner.Workspace]) != 0 {
						t.Error("the stream report settled an incomplete charge")
						return nil
					}
					return reconcile(s, id)
				})
			case "lost after retrieval report", "lost after cancellation report":
				method := http.MethodGet
				if scenario == "lost after cancellation report" {
					method, path = http.MethodPost, path+"/cancel"
				}
				read := httptest.NewRecorder()
				send(&onResponseFlush{ResponseRecorder: read, after: func() {
					update(func(s *state) error { return g.sweep(s, time.Now().Add(5*time.Minute)) })
				}}, method, path, "", "")
				if read.Code != http.StatusOK {
					t.Fatalf("report status %d: %s", read.Code, read.Body)
				}
			case "terminal omits output", "terminal omits input", "terminal total differs", "terminal omits reasoning", "conflicting cache writes", "conflicting cache lifetimes", "inconsistent retrieval event status":
				if scenario != "terminal omits output" {
					call(http.MethodGet, path, "", "", http.StatusOK)
				}
				update(func(s *state) error {
					if !s.Requests[id].Unsettled || len(s.Usage.Records[owner.Workspace]) != 0 {
						t.Error("an incomplete report settled the create")
					}
					return nil
				})
				switch scenario {
				case "terminal omits reasoning":
					want = 31
				case "conflicting cache writes":
					want = 47
				case "conflicting cache lifetimes":
					want = 35
				}
				finalReport.Store(true)
				call(http.MethodGet, path, "", "", http.StatusOK)
			case "terminal explicit zero", "terminal reported charge", "conflicting cache writes with charge", "equivalent included cache writes":
				switch scenario {
				case "terminal explicit zero":
					want = 7
				case "conflicting cache writes with charge", "equivalent included cache writes":
					want = 47
				}
				call(http.MethodGet, path, "", "", http.StatusOK)
				finalReport.Store(true)
				call(http.MethodGet, path, "", "", http.StatusOK)
			case "interim create report", "interim retrieval report", "interim cancellation report", "ambiguous retrieval report":
				switch scenario {
				case "interim retrieval report", "ambiguous retrieval report":
					call(http.MethodGet, path, "", "", http.StatusOK)
				case "interim cancellation report":
					call(http.MethodPost, path+"/cancel", "{}", "", http.StatusOK)
				}
				update(func(s *state) error {
					if !s.Requests[id].Unsettled || len(s.Usage.Records[owner.Workspace]) != 0 {
						t.Error("a nonfinal report settled the create")
						return nil
					}
					if scenario == "ambiguous retrieval report" {
						return reconcile(s, id)
					}
					return nil
				})
				if scenario != "ambiguous retrieval report" {
					finalReport.Store(true)
					call(http.MethodGet, path, "", "", http.StatusOK)
				}
			}
			if err := g.db.View(t.Context(), func(s *state) error {
				records := s.Usage.Records[owner.Workspace]
				if s.Requests[id].Unsettled || len(records) != wantRecords || records[id].ID != id || records[id].MicroUSD != want || records[id].Estimated {
					t.Errorf("create is not settled once for %d micro-USD: trace=%+v, usage=%+v", want, s.Requests[id], records)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
