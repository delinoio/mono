// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBackgroundResponseUsage(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"read", "stream", "cancel", "reconcile", "rollback", "read before create returns"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			g, owner, token := operationTestDB(t)
			var finalWithoutUsage, report atomic.Bool
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				const usage = `"usage":{"input_tokens":7,"output_tokens":11}`
				switch r.URL.Path {
				case "/v1/responses":
					status := "queued"
					if scenario == "stream" {
						status = "in_progress"
					}
					fmt.Fprintf(w, `{"id":"resp_job","status":%q,"usage":null}`, status)
				case "/v1/responses/resp_job/cancel":
					io.WriteString(w, `{"id":"resp_job","status":"cancelled",`+usage+`}`)
				case "/v1/responses/resp_job":
					if !report.Load() {
						status := "in_progress"
						if finalWithoutUsage.Load() {
							status = "completed"
						}
						fmt.Fprintf(w, `{"id":"resp_job","status":%q,"usage":null}`, status)
					} else if r.URL.Query().Get("stream") == "true" {
						w.Header().Set("Content-Type", "text/event-stream")
						io.WriteString(w, `data: {"type":"response.completed","response":{"id":"resp_job","status":"completed",`+usage+`}}`+"\n\n")
					} else {
						io.WriteString(w, `{"id":"resp_job","status":"completed",`+usage+`}`)
					}
				default:
					t.Errorf("unexpected upstream path: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			t.Cleanup(upstream.Close)
			configure := func(inputUSD string) {
				t.Helper()
				if err := g.db.Update(t.Context(), func(s *state) error {
					for _, in := range []struct{ action, body string }{
						{"provider.set", fmt.Sprintf(`{"Name":"loop","BaseURL":%q,"Operations":["/v1/responses","/v1/responses/{id}","/v1/responses/{id}/cancel"]}`, upstream.URL)},
						{"alias.set", fmt.Sprintf(`{"Name":"default","Routes":[{"Provider":"loop","Model":"fixture","Context":100000,"Features":["streaming"],"InputUSD":%q,"OutputUSD":"0.000002"}]}`, inputUSD)},
					} {
						if _, err := g.configure(s, owner.Actor, owner.Workspace, in.action, []byte(in.body), time.Now()); err != nil {
							return fmt.Errorf("%s: %w", in.action, err)
						}
					}
					s.space(owner.Workspace).Config.DefaultAlias = "default"
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			configure("0.000001")
			h := g.handler(http.NotFoundHandler())
			send := func(w http.ResponseWriter, method, path, body string) {
				r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
				r.Header.Set("Authorization", "Bearer "+token)
				r.Header.Set("Content-Type", "application/json")
				h.ServeHTTP(w, r)
			}
			call := func(method, path, body string) *httptest.ResponseRecorder {
				w := httptest.NewRecorder()
				send(w, method, path, body)
				if w.Code != http.StatusOK {
					t.Errorf("%s %s = %d %s", method, path, w.Code, w.Body)
				}
				return w
			}
			responsePath := func(w *httptest.ResponseRecorder) string {
				t.Helper()
				var body struct{ ID string }
				if json.Unmarshal(w.Body.Bytes(), &body) != nil || body.ID == "" || body.ID == "resp_job" {
					t.Fatalf("missing proxy response ID: %s", w.Body)
				}
				return "/v1/responses/" + body.ID
			}
			view := func(check func(*state)) {
				t.Helper()
				if err := g.db.View(t.Context(), func(s *state) error { check(s); return nil }); err != nil {
					t.Fatal(err)
				}
			}
			const createBody = `{"input":"job","background":true}`
			var create *httptest.ResponseRecorder
			var firstRead *httptest.ResponseRecorder
			if scenario == "read before create returns" {
				create = httptest.NewRecorder()
				writer := &onResponseFlush{ResponseRecorder: create}
				writer.after = func() {
					report.Store(true)
					firstRead = call(http.MethodGet, responsePath(create), "")
				}
				send(writer, http.MethodPost, "/v1/responses", createBody)
				if firstRead == nil {
					t.Fatal("create did not deliver a response")
				}
			} else {
				create = call(http.MethodPost, "/v1/responses", createBody)
			}
			id := create.Header().Get("X-Request-ID")
			path := responsePath(create)
			account := owner.Workspace + "/workspace/" + owner.Workspace
			key := ""
			checkHeld := func() {
				t.Helper()
				view(func(s *state) {
					tr, hold, budget := s.Requests[id], s.Ledger.Active[id], s.Ledger.Accounts[account]
					if tr == nil || tr.Status != "completed" || !tr.Unsettled || !hold.Uncertain || budget.Reserved <= 0 || budget.Running != 0 || budget.Used != 0 || len(s.Usage.Records[owner.Workspace]) != 0 {
						t.Fatalf("expected one pending create with no active concurrency or usage, got trace=%+v, budget=%+v", tr, budget)
					}
					key = tr.Key
				})
			}
			var reads []*httptest.ResponseRecorder
			want := int64(29)
			if scenario == "read before create returns" {
				reads = append(reads, firstRead)
				view(func(s *state) { key = s.Requests[id].Key })
			} else {
				checkHeld()
				reads = append(reads, call(http.MethodGet, path, ""))
				finalWithoutUsage.Store(true)
				reads = append(reads, call(http.MethodGet, path, ""))
				checkHeld()
				configure("0.000003")
				switch scenario {
				case "reconcile", "rollback":
					if scenario == "rollback" {
						if err := g.db.Update(t.Context(), func(s *state) error {
							// An older binary preserves the reservation and usage claim when
							// it rewrites the state without the pending response association.
							s.Responses = nil
							return nil
						}); err != nil {
							t.Fatal(err)
						}
						report.Store(true)
						reads = append(reads, call(http.MethodGet, path, ""))
						checkHeld()
					}
					want = 37
					if err := g.db.Update(t.Context(), func(s *state) error {
						_, err := g.reconcile(s, owner.Workspace, json.RawMessage(fmt.Sprintf(`{"ID":%q,"ChargeUSD":"0.000037","Input":7,"Output":11}`, id)), time.Now())
						return err
					}); err != nil {
						t.Fatal(err)
					}
				case "cancel":
					reads = append(reads, call(http.MethodPost, path+"/cancel", "{}"))
				case "stream":
					report.Store(true)
					reads = append(reads, call(http.MethodGet, path+"?stream=true", ""))
					view(func(s *state) {
						if rec := s.Usage.Records[owner.Workspace][id]; rec.MicroUSD != want {
							t.Errorf("streamed retrieval did not settle the create: %+v", rec)
						}
					})
				}
			}
			report.Store(true)
			var polls [2]*httptest.ResponseRecorder
			var group sync.WaitGroup
			for i, suffix := range []string{"?stream=true", ""} {
				group.Go(func() { polls[i] = call(http.MethodGet, path+suffix, "") })
			}
			group.Wait()
			reads = append(reads, polls[:]...)
			view(func(s *state) {
				tr, budget := s.Requests[id], s.Ledger.Accounts[account]
				if _, active := s.Ledger.Active[id]; active || tr.Unsettled || tr.MicroUSD != want || tr.Tokens != 18 || budget.Reserved != 0 || budget.Running != 0 || budget.Used != want {
					t.Errorf("create was not settled once: trace=%+v, budget=%+v", tr, budget)
				}
				records := s.Usage.Records[owner.Workspace]
				rec := records[id]
				if len(records) != 1 || rec.Estimated || rec.Key != key || rec.Model != "fixture" || rec.Price.InputUSD != "0.000001" || rec.MicroUSD != want || rec.Usage.Input != 7 || rec.Usage.Output != 11 {
					t.Errorf("want a single usage record at the create price, got %+v", records)
				}
				for _, w := range reads {
					read := s.Requests[w.Header().Get("X-Request-ID")]
					if read == nil || read.Status != "completed" || read.Unsettled || read.MicroUSD != 0 {
						t.Errorf("read should be settled without charge: %+v", read)
					}
				}
			})
		})
	}
}

type onResponseFlush struct {
	*httptest.ResponseRecorder
	after func()
}

func (w *onResponseFlush) Flush() {
	w.ResponseRecorder.Flush()
	w.after()
}
