// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/guard"
	"github.com/jackc/pgx/v5"
)

type streamWriteCounter struct {
	installationStore
	writes int
}

func (s *streamWriteCounter) Update(ctx context.Context, f func(*state) error) error {
	return s.UpdateTx(ctx, func(_ pgx.Tx, data *state) error { return f(data) })
}

func (s *streamWriteCounter) UpdateTx(ctx context.Context, f func(pgx.Tx, *state) error) error {
	// Each successful write transaction on the PostgreSQL store rewrites the state row.
	if err := s.installationStore.UpdateTx(ctx, f); err != nil {
		return err
	}
	s.writes++
	return nil
}

type observedStream struct {
	*httptest.ResponseRecorder
	beforeWrite func([]byte)
}

func (w observedStream) Write(p []byte) (int, error) {
	w.beforeWrite(p)
	return w.ResponseRecorder.Write(p)
}

func TestResponseStreamStateWrites(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"plain", "guarded", "revoked"} {
		t.Run(scenario, func(t *testing.T) {
			g, owner, token := operationTestDB(t)
			db := g.db
			resume := make(chan struct{})
			const upstreamID = "resp_upstream"
			const delta = "data: {\"type\":\"response.output_text.delta\",\"delta\":\"private\"}\n\n"
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct{ Input string }
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				n := 1
				if body.Input == "long" {
					n = 100
				}
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\""+upstreamID+"\",\"status\":\"in_progress\"}}\n\n")
				if scenario == "revoked" {
					w.(http.Flusher).Flush()
					select {
					case <-resume:
					case <-r.Context().Done():
						return
					}
				} else {
					io.WriteString(w, ": keepalive\n\n")
				}
				io.WriteString(w, strings.Repeat(delta, n))
				io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\""+upstreamID+"\",\"status\":\"completed\",\"usage\":{\"input_tokens\":2,\"output_tokens\":3}}}\n\n")
			}))
			t.Cleanup(upstream.Close)
			var keyID string
			err := db.Update(t.Context(), func(s *state) error {
				now := time.Now()
				a, err := s.Keys.Authenticate(token, "", now)
				if err != nil {
					return err
				}
				keyID = a.KeyID
				actions := []struct{ name, input string }{
					{"provider.set", fmt.Sprintf(`{"Name":"loop","BaseURL":%q,"Operations":["/v1/responses"]}`, upstream.URL)},
					{"alias.set", `{"Name":"default","Routes":[{"Provider":"loop","Model":"fixture","Context":100000,"Features":["streaming"],"InputUSD":"0.000001","OutputUSD":"0.000002"}]}`},
				}
				if scenario == "guarded" {
					actions = append(actions, struct{ name, input string }{"policy.set", `{"Guard":{"Rules":[{"ID":"mask","Pattern":"private","Action":"mask"}]}}`})
				}
				for _, action := range actions {
					if _, err := g.configure(s, owner.Actor, owner.Workspace, action.name, []byte(action.input), now); err != nil {
						return fmt.Errorf("%s: %w", action.name, err)
					}
				}
				s.space(owner.Workspace).Config.DefaultAlias = "default"
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			counter := &streamWriteCounter{installationStore: db}
			g.db = counter
			var handle string
			send := func(input string) int {
				t.Helper()
				before := counter.writes
				r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader(fmt.Sprintf(`{"input":%q,"stream":true}`, input)))
				r.Header.Set("Authorization", "Bearer "+token)
				r.Header.Set("Content-Type", "application/json")
				var ids []string
				w := observedStream{httptest.NewRecorder(), func(p []byte) {
					for line := range strings.SplitSeq(string(p), "\n") {
						payload, ok := strings.CutPrefix(line, "data: ")
						if !ok {
							continue
						}
						var event struct {
							Response struct{ ID string }
						}
						if err := json.Unmarshal([]byte(payload), &event); err != nil {
							t.Fatal(err)
						}
						id := event.Response.ID
						if id == "" {
							continue
						}
						ids = append(ids, id)
						if err := db.View(t.Context(), func(s *state) error {
							if id == upstreamID || s.Resources.Records[id].Upstream != upstreamID {
								return fmt.Errorf("handle %q was not stored before release", id)
							}
							return nil
						}); err != nil {
							t.Fatal(err)
						}
						if scenario == "revoked" {
							if err := db.Update(t.Context(), func(s *state) error {
								_, err := s.Keys.Execute(owner.Actor, owner.Workspace, "key.revoke", fmt.Appendf(nil, `{"KeyID":%q}`, keyID), time.Now())
								return err
							}); err != nil {
								t.Fatal(err)
							}
							close(resume)
						}
					}
				}}
				g.infer(w, r)
				if scenario == "revoked" {
					if w.Code != http.StatusOK || len(ids) != 1 || strings.Contains(w.Body.String(), "response.output_text.delta") {
						t.Fatalf("expected only the created handle before revocation, got %d %s", w.Code, w.Body)
					}
					return counter.writes - before
				}
				if w.Code != http.StatusOK || len(ids) != 2 || ids[0] != ids[1] {
					t.Fatalf("expected one handle across both events, got %d %v", w.Code, ids)
				}
				wantDeltas := 1
				if input == "long" {
					wantDeltas = 100
				}
				if got := strings.Count(w.Body.String(), "response.output_text.delta"); got != wantDeltas {
					t.Fatalf("released %d deltas, want %d", got, wantDeltas)
				}
				if handle != "" && handle != ids[0] {
					t.Fatalf("handle changed from %q to %q", handle, ids[0])
				}
				handle = ids[0]
				if scenario == "guarded" {
					if strings.Contains(w.Body.String(), "private") {
						t.Fatal("guard released unmasked text")
					}
					if err := db.View(t.Context(), func(s *state) error {
						request := s.Requests[w.Header().Get("X-Request-ID")]
						if request == nil || !slices.ContainsFunc(request.Events, func(e guard.Event) bool { return e.Rule == "mask" }) {
							return fmt.Errorf("guard event was not stored")
						}
						return nil
					}); err != nil {
						t.Fatal(err)
					}
				}
				return counter.writes - before
			}
			first := send("warmup")
			if scenario != "revoked" {
				short, long := send("short"), send("long")
				if short != long {
					t.Errorf("state row writes with 1 delta: %d; with 100 deltas: %d", short, long)
				}
				// Admission, dispatch and settlement each write once. Handle
				// creation and guard events share a transaction when both occur.
				const wantFirst = 4
				wantRepeat := 3
				if scenario == "guarded" {
					wantRepeat++
				}
				if first != wantFirst || short != wantRepeat {
					t.Errorf("state row writes: first %d, repeat %d; want %d and %d", first, short, wantFirst, wantRepeat)
				}
			}
		})
	}
}
