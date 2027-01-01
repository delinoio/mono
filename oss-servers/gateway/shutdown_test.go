// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/ledger"
	"github.com/delinoio/mono/oss-servers/gateway/privacy"
	"github.com/jackc/pgx/v5"
)

// drainFixture is a gateway served on a real listener with one controllable
// provider. A provider request announces itself on entered and, unless it is
// streaming, answers after release is closed.
type drainFixture struct {
	g                *gateway
	person           identity.Session
	token, url, addr string
	installation     string
	entered          chan struct{}
	release          chan struct{}
	stop             context.CancelFunc
	done             chan error
}

const drainCompletion = `{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2}}`

func newDrainFixture(t *testing.T, window time.Duration) *drainFixture {
	t.Helper()
	return newDrainFixtureWithStore(t, window, nil)
}

func newDrainFixtureWithStore(t *testing.T, window time.Duration, wrap func(installationStore) installationStore) *drainFixture {
	t.Helper()
	installation := newID()
	g, person, token := operationTestInstallation(t, installation)
	if wrap != nil {
		g.db = wrap(g.db)
	}
	g.idempotencyTTL = 24 * time.Hour
	f := &drainFixture{g: g, installation: installation, person: person, token: token, entered: make(chan struct{}, 4), release: make(chan struct{}), done: make(chan error, 1)}
	up := httptest.NewServer(http.HandlerFunc(f.provider))
	t.Cleanup(up.Close)
	if err := g.db.Update(t.Context(), func(s *state) error {
		for _, input := range []struct{ action, raw string }{
			{"provider.set", `{"Name":"loop","RequiresKey":true,"Operations":["/v1/chat/completions","/v1/realtime"],"BaseURL":"` + up.URL + `"}`},
			{"credential.set", `{"Name":"cred","Provider":"loop","Secret":"provider-test"}`},
			{"alias.set", `{"Name":"coding","Routes":[{"Provider":"loop","Model":"model-actual","Key":"cred","Context":2048,"Features":["streaming"],"InputUSD":"0.000001","OutputUSD":"0.000001"}]}`},
		} {
			if _, err := g.configure(s, person.Actor, person.Workspace, input.action, []byte(input.raw), time.Now()); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f.addr = listener.Addr().String()
	f.url = "http://" + f.addr
	ctx, stop := context.WithCancel(t.Context())
	f.stop = stop
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		// Serve through the entry point of an embedding server, so that these
		// cases cover its drain as well.
		f.done <- (&Managed{g}).Serve(ctx, listener, g.handler(http.NotFoundHandler()), window)
	}()
	// Runs before the database closes, so that no handler outlives it.
	t.Cleanup(func() {
		stop()
		select {
		case <-stopped:
		case <-time.After(30 * time.Second):
			t.Error("gateway did not stop")
		}
	})
	return f
}

func (f *drainFixture) provider(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/v1/realtime" {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		f.entered <- struct{}{}
		_, _, _ = conn.Read(r.Context())
		return
	}
	body, _ := io.ReadAll(r.Body)
	stream := strings.Contains(string(body), `"stream":true`)
	if stream {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"first\"}}]}\n\n")
		w.(http.Flusher).Flush()
	}
	f.entered <- struct{}{}
	select {
	case <-f.release:
	case <-r.Context().Done():
		return
	}
	if stream {
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"last\"}}],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, drainCompletion)
}

type drainResponse struct {
	status         int
	id, code, body string
	err            error
}

func (f *drainFixture) send(ctx context.Context, idempotency string, stream bool) <-chan drainResponse {
	body := `{"model":"coding","messages":[{"role":"user","content":"hi"}]}`
	if stream {
		body = `{"model":"coding","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	}
	done := make(chan drainResponse, 1)
	go func() {
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, f.url+"/v1/chat/completions", strings.NewReader(body))
		if err != nil {
			done <- drainResponse{err: err}
			return
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+f.token)
		r.Header.Set("Idempotency-Key", idempotency)
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			done <- drainResponse{err: err}
			return
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		done <- drainResponse{res.StatusCode, res.Header.Get("X-Request-ID"), res.Header.Get("X-Delino-Gateway-Code"), string(data), err}
	}()
	return done
}

func await[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(20 * time.Second):
		t.Fatal("timed out waiting for " + what)
		panic("unreachable")
	}
}

// signal stops the server and waits until it refuses new connections.
func (f *drainFixture) signal(t *testing.T) {
	t.Helper()
	f.stop()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		conn, err := net.Dial("tcp", f.addr)
		if err != nil {
			return
		}
		conn.Close()
	}
	t.Fatal("gateway still accepts connections")
}

func (f *drainFixture) view(t *testing.T, fn func(*state)) {
	t.Helper()
	if err := f.g.db.View(context.Background(), func(s *state) error { fn(s); return nil }); err != nil {
		t.Fatal(err)
	}
}

func claimStatus(s *state, id string) privacy.Status {
	for _, c := range s.Privacy.Claims {
		if c.ID == id {
			return c.Status
		}
	}
	return ""
}

func (f *drainFixture) assertSettled(t *testing.T, id string) {
	t.Helper()
	f.view(t, func(s *state) {
		v := s.Requests[id]
		if v == nil || v.Status != "completed" || v.Unsettled || v.MicroUSD != 5 {
			t.Errorf("trace: %+v", v)
		}
		if _, held := s.Ledger.Active[id]; held {
			t.Error("hold remains")
		}
		if status := claimStatus(s, id); status != privacy.Unavailable {
			t.Errorf("claim: %q", status)
		}
	})
}

func (f *drainFixture) assertUncertain(t *testing.T, id string) {
	t.Helper()
	f.view(t, func(s *state) {
		v := s.Requests[id]
		if v == nil || v.Status != "uncertain" || !v.Unsettled {
			t.Errorf("trace: %+v", v)
		}
		if hold, held := s.Ledger.Active[id]; !held || !hold.Uncertain {
			t.Errorf("hold: %v %+v", held, hold)
		}
		if status := claimStatus(s, id); status != privacy.Uncertain {
			t.Errorf("claim: %q", status)
		}
	})
}

func TestShutdownFinishesRequestsInFlight(t *testing.T) {
	t.Parallel()
	for name, stream := range map[string]bool{"body": false, "stream": true} {
		t.Run(name, func(t *testing.T) {
			f := newDrainFixture(t, 20*time.Second)
			response := f.send(t.Context(), "first", stream)
			await(t, f.entered, "provider request")
			f.signal(t)
			select {
			case err := <-f.done:
				t.Fatal("server stopped with a request in flight", err)
			case <-time.After(200 * time.Millisecond):
			}
			close(f.release)
			res := await(t, response, "response")
			if res.err != nil || res.status != 200 {
				t.Fatalf("response: %+v", res)
			}
			if stream && (!strings.Contains(res.body, "first") || !strings.Contains(res.body, "last") || !strings.HasSuffix(res.body, "data: [DONE]\n\n")) {
				t.Fatalf("stream: %q", res.body)
			}
			if !stream && res.body != drainCompletion {
				t.Fatalf("body: %q", res.body)
			}
			if err := await(t, f.done, "server"); err != nil {
				t.Fatal(err)
			}
			f.assertSettled(t, res.id)
		})
	}
}

func TestShutdownWindowLeavesRequestsUncertain(t *testing.T) {
	t.Parallel()
	f := newDrainFixture(t, 300*time.Millisecond)
	response := f.send(t.Context(), "slow", false)
	await(t, f.entered, "provider request")
	f.signal(t)
	if err := await(t, f.done, "server"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	res := await(t, response, "response")
	if res.err != nil || res.status != 499 || res.code != "cancelled" {
		t.Fatalf("response: %+v", res)
	}
	// The outcome is stored before serve returns, which closes the database.
	f.assertUncertain(t, res.id)
	if err := f.g.db.Update(t.Context(), func(s *state) error {
		_, err := f.g.reconcile(s, f.person.Workspace, []byte(`{"ID":"`+res.id+`","ChargeUSD":"0.000005"}`), time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.view(t, func(s *state) {
		if _, held := s.Ledger.Active[res.id]; held || s.Requests[res.id].Status != "reconciled" {
			t.Error("reconciliation failed")
		}
	})
}

func TestShutdownDrainsShadowMirrors(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name       string
		deadline   bool
		disconnect bool
	}{
		{name: "settles during drain"},
		{name: "retains hold at deadline", deadline: true},
		{name: "survives client disconnect", disconnect: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			window := 20 * time.Second
			if scenario.deadline {
				window = 300 * time.Millisecond
			}
			f := newDrainFixture(t, window)
			entered, release := make(chan struct{}, 1), make(chan struct{})
			testContext := t.Context()
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				entered <- struct{}{}
				select {
				case <-release:
					io.WriteString(w, drainCompletion)
				case <-r.Context().Done():
				case <-testContext.Done():
				}
			}))
			t.Cleanup(up.Close)
			if err := f.g.db.Update(t.Context(), func(s *state) error {
				for _, input := range []struct{ action, raw string }{
					{"provider.set", `{"Name":"mirror","Operations":["/v1/chat/completions"],"BaseURL":"` + up.URL + `"}`},
					{"alias.set", `{"Name":"candidate","Routes":[{"Provider":"mirror","Model":"model-shadow","Context":2048,"InputUSD":"0.000001","OutputUSD":"0.000001"}]}`},
				} {
					if _, err := f.g.configure(s, f.person.Actor, f.person.Workspace, input.action, []byte(input.raw), time.Now()); err != nil {
						return err
					}
				}
				cfg := &s.space(f.person.Workspace).Config
				cfg.ShadowAlias, cfg.ShadowPercent = "candidate", 100
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			ctx, disconnect := context.WithCancel(t.Context())
			defer disconnect()
			response := f.send(ctx, "primary", false)
			await(t, entered, "shadow provider request")
			await(t, f.entered, "primary provider request")
			var primaryID, mirrorID string
			f.view(t, func(s *state) {
				for id, tr := range s.Requests {
					if tr.Shadow {
						mirrorID = id
					} else {
						primaryID = id
					}
				}
			})
			if primaryID == "" || mirrorID == "" {
				t.Fatal("missing primary or shadow trace")
			}

			if scenario.disconnect {
				disconnect()
				if res := await(t, response, "disconnected client"); !errors.Is(res.err, context.Canceled) {
					t.Fatalf("response: %+v", res)
				}
				awaitStatus := func(id, want string) {
					t.Helper()
					for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
						var status string
						f.view(t, func(s *state) { status = s.Requests[id].Status })
						if status == want {
							return
						}
						if status != "running" || time.Now().After(end) {
							t.Fatalf("trace %s after disconnect: got %q, want %q", id, status, want)
						}
					}
				}
				awaitStatus(primaryID, "uncertain")
				close(release)
				awaitStatus(mirrorID, "completed")
			} else {
				close(f.release)
				if res := await(t, response, "primary response"); res.err != nil || res.status != http.StatusOK {
					t.Fatalf("response: %+v", res)
				}
			}

			f.signal(t)
			if scenario.deadline {
				if err := await(t, f.done, "server"); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("shutdown with a blocked shadow: %v", err)
				}
				f.view(t, func(s *state) {
					if tr := s.Requests[mirrorID]; tr.Status != "uncertain" || !tr.Unsettled {
						t.Errorf("shadow trace at shutdown: %+v", tr)
					}
					if hold, held := s.Ledger.Active[mirrorID]; !held || !hold.Uncertain {
						t.Errorf("shadow hold: %v %+v", held, hold)
					}
				})
				return
			}
			if !scenario.disconnect {
				select {
				case err := <-f.done:
					t.Fatal("server stopped with a shadow in flight", err)
				case <-time.After(200 * time.Millisecond):
				}
				close(release)
			}
			if err := await(t, f.done, "server"); err != nil {
				t.Fatal(err)
			}
			f.view(t, func(s *state) {
				if tr := s.Requests[mirrorID]; tr.Status != "completed" || tr.Unsettled || tr.MicroUSD != 5 {
					t.Errorf("shadow trace at shutdown: %+v", tr)
				}
				if _, held := s.Ledger.Active[mirrorID]; held {
					t.Error("shadow hold remains")
				}
			})
		})
	}
}

func TestShutdownReleasesQueuedRequests(t *testing.T) {
	t.Parallel()
	f := newDrainFixture(t, 20*time.Second)
	if err := f.g.db.Update(t.Context(), func(s *state) error {
		cfg := &s.space(f.person.Workspace).Config
		cfg.Queue = ledger.QueuePolicy{Enabled: true, Depth: 4, MaxWaitSeconds: 60}
		cfg.Policy.Limits.Concurrency = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	running := f.send(t.Context(), "running", false)
	await(t, f.entered, "provider request")
	queued := f.send(t.Context(), "queued", false)
	queuedID := ""
	for end := time.Now().Add(10 * time.Second); queuedID == "" && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		f.view(t, func(s *state) {
			for id, v := range s.Requests {
				if v.Status == "queued" {
					queuedID = id
				}
			}
		})
	}
	if queuedID == "" {
		t.Fatal("request did not queue")
	}
	f.signal(t)
	res := await(t, queued, "queued response")
	if res.err != nil || res.status != 503 || res.id != queuedID {
		t.Fatalf("queued response: %+v", res)
	}
	close(f.release)
	first := await(t, running, "running response")
	if first.status != 200 {
		t.Fatalf("running response: %+v", first)
	}
	if err := await(t, f.done, "server"); err != nil {
		t.Fatal(err)
	}
	f.assertSettled(t, first.id)
	f.view(t, func(s *state) {
		if s.Requests[queuedID].Status != "cancelled" || len(s.Ledger.Queue) != 0 || len(s.Ledger.Active) != 0 {
			t.Errorf("queued request kept state: %+v", s.Requests[queuedID])
		}
		if status := claimStatus(s, queuedID); status != privacy.Unavailable {
			t.Errorf("claim: %q", status)
		}
	})
}

func TestShutdownReleasesRequestsInAdmission(t *testing.T) {
	t.Parallel()
	f := newDrainFixture(t, 20*time.Second)
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, os.Getenv("DELINO_GATEWAY_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	// Hold the installation row so that admission waits for its transaction.
	// The rows of other installations belong to tests that run at the same time.
	if _, err := tx.Exec(ctx, "SELECT 1 FROM delino_gateway_state WHERE installation=$1 FOR UPDATE", f.installation); err != nil {
		t.Fatal(err)
	}
	response := f.send(ctx, "admitting", false)
	for end, waiting := time.Now().Add(10*time.Second), 0; waiting == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("admission did not start")
		}
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM pg_stat_activity WHERE pg_backend_pid() = ANY(pg_blocking_pids(pid))").Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	f.signal(t)
	res := await(t, response, "response")
	if res.err != nil || res.status != 503 {
		t.Fatalf("response: %+v", res)
	}
	if err := await(t, f.done, "server"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	f.view(t, func(s *state) {
		if len(s.Requests) != 0 || len(s.Ledger.Active) != 0 || len(s.Privacy.Claims) != 0 {
			t.Error("admission was not rolled back")
		}
	})
	select {
	case <-f.entered:
		t.Error("request reached the provider")
	default:
	}
}

func TestShutdownKeepsClientDisconnectCancellation(t *testing.T) {
	t.Parallel()
	f := newDrainFixture(t, 20*time.Second)
	ctx, disconnect := context.WithCancel(t.Context())
	defer disconnect()
	response := f.send(ctx, "leaving", false)
	await(t, f.entered, "provider request")
	disconnect()
	await(t, response, "client")
	id := ""
	for end := time.Now().Add(10 * time.Second); id == "" && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		f.view(t, func(s *state) {
			for key, v := range s.Requests {
				if v.Status == "uncertain" {
					id = key
				}
			}
		})
	}
	if id == "" {
		t.Fatal("disconnect did not cancel the request")
	}
	f.assertUncertain(t, id)
	f.view(t, func(s *state) {
		if s.Requests[id].Attempts[0].Status != 499 {
			t.Errorf("status: %d", s.Requests[id].Attempts[0].Status)
		}
	})
	f.stop()
	if err := await(t, f.done, "server"); err != nil {
		t.Fatal(err)
	}
}

// Shutdown does not track hijacked connections. The server must still record
// their outcome before it returns.
func TestShutdownRecordsOpenRealtimeSessions(t *testing.T) {
	t.Parallel()
	f := newDrainFixture(t, 300*time.Millisecond)
	client, _, err := websocket.Dial(t.Context(), f.url+"/v1/realtime?model=coding", &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + f.token}}, Subprotocols: []string{"realtime"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseNow()
	await(t, f.entered, "provider session")
	f.signal(t)
	if err := await(t, f.done, "server"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	f.view(t, func(s *state) {
		if len(s.Requests) != 1 {
			t.Fatal("expected one session", len(s.Requests))
		}
		for id, v := range s.Requests {
			if v.Status != "uncertain" || !v.Unsettled || !s.Ledger.Active[id].Uncertain {
				t.Errorf("session: %+v", v)
			}
		}
	})
}
