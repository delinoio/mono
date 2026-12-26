// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

type watchFlushObserver struct {
	http.ResponseWriter
	beforeFlush func()
}

func (w watchFlushObserver) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w watchFlushObserver) Flush() {
	w.beforeFlush()
	w.ResponseWriter.(http.Flusher).Flush()
}

func TestWatchQueueStalledResponse(t *testing.T) {
	t.Parallel()
	const procedure = sandrunv1connect.WorkServiceWatchQueueProcedure
	snapshotComplete := &sandrunv1.WatchQueueResponse{
		Event: &sandrunv1.WatchQueueResponse_SnapshotComplete{SnapshotComplete: &sandrunv1.WatchQueueSnapshotComplete{}},
	}
	snapshotWindow := 5 + proto.Size(snapshotComplete)
	for _, tc := range []struct {
		name      string
		window    int
		keepalive time.Duration
	}{
		{"snapshot", 1, time.Second},
		{"delta", snapshotWindow, time.Second},
		{"keepalive", snapshotWindow, 50 * time.Millisecond},
		{"final status", snapshotWindow, time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			timing := work.WatchQueueTiming{
				Lifetime: 600 * time.Millisecond, WriteGrace: 250 * time.Millisecond,
				Poll: 20 * time.Millisecond, Keepalive: tc.keepalive,
			}
			env := testenv.New(t, testenv.WithLayerOptions(layers.Options{
				OwnSand: ownsandfake.New(), WatchQueueTiming: timing,
			}, &layers.Layers{}))
			org := env.NewOrg("alice")
			if tc.name == "snapshot" {
				seedQueueWatchRow(t, env, org.ID, false)
			}
			type responseTiming struct {
				elapsed time.Duration
				flushes []time.Duration
			}
			finished := make(chan responseTiming, 1)
			handler := env.App.Handler()
			client, baseURL := startStreamH2C(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				start := time.Now()
				var flushes []time.Duration
				handler.ServeHTTP(watchFlushObserver{w, func() {
					flushes = append(flushes, time.Since(start))
				}}, r)
				finished <- responseTiming{time.Since(start), flushes}
			}), tc.window)
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			msg, err := proto.Marshal(&sandrunv1.WatchQueueRequest{OrganizationId: org.ID})
			if err != nil {
				t.Fatal(err)
			}
			body := binary.BigEndian.AppendUint32([]byte{0}, uint32(len(msg)))
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+procedure, bytes.NewReader(append(body, msg...)))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/connect+proto")
			req.Header.Set("Authorization", "Bearer "+testenv.UserTokenPrefix+org.Member)
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK || resp.ProtoMajor != 2 {
				t.Fatalf("response = %s %s, want HTTP/2 200", resp.Proto, resp.Status)
			}
			if tc.name == "delta" {
				seedQueueWatchRow(t, env, org.ID, false)
			}
			// Leave the body unread so the peer exhausts the stream window.
			select {
			case result := <-finished:
				deadline := timing.Lifetime + timing.WriteGrace
				if result.elapsed < deadline || result.elapsed > deadline+time.Second {
					t.Fatalf("stalled handler returned after %s, want write deadline near %s", result.elapsed, deadline)
				}
				// The snapshot case blocks the first flush. The remaining
				// cases fill the window with snapshot_complete first.
				flush := 1
				if tc.name == "snapshot" {
					flush = 0
				}
				if flush >= len(result.flushes) || (result.flushes[flush] >= timing.Lifetime) != (tc.name == "final status") {
					t.Fatalf("unexpected %s flush times: %v", tc.name, result.flushes)
				}
				t.Logf("HTTP/2 handler released the stalled %s after %s (flush began at %s)", tc.name, result.elapsed, result.flushes[flush])
			case <-ctx.Done():
				t.Fatal("stalled HTTP/2 handler did not return by the write deadline")
			}
			if _, err := io.Copy(io.Discard, resp.Body); err == nil || ctx.Err() != nil {
				t.Fatalf("body read = %v with context %v, want a transport error from the server deadline", err, ctx.Err())
			}
		})
	}
}

// TestWatchQueueSlotHeldUntilFinalStatus checks that the admission slot stays
// held while Connect writes the final status after WatchQueue returned, and is
// released once that response ends.
func TestWatchQueueSlotHeldUntilFinalStatus(t *testing.T) {
	t.Parallel()
	const procedure = sandrunv1connect.WorkServiceWatchQueueProcedure
	snapshotComplete := &sandrunv1.WatchQueueResponse{
		Event: &sandrunv1.WatchQueueResponse_SnapshotComplete{SnapshotComplete: &sandrunv1.WatchQueueSnapshotComplete{}},
	}
	timing := work.WatchQueueTiming{
		Lifetime: 600 * time.Millisecond, WriteGrace: 1500 * time.Millisecond,
		Poll: 20 * time.Millisecond, Keepalive: time.Second, StreamsPerUser: 1,
	}
	env := testenv.New(t, testenv.WithLayerOptions(layers.Options{
		OwnSand: ownsandfake.New(), WatchQueueTiming: timing,
	}, &layers.Layers{}))
	org := env.NewOrg("alice")
	finalFlush := make(chan struct{})
	var finalFlushOnce sync.Once
	finished := make(chan time.Duration, 1)
	handler := env.App.Handler()
	// Only the stalled raw request goes through this wrapper; the replacement
	// watches use the environment client.
	client, baseURL := startStreamH2C(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		handler.ServeHTTP(watchFlushObserver{w, func() {
			if time.Since(start) >= timing.Lifetime {
				finalFlushOnce.Do(func() { close(finalFlush) })
			}
		}}, r)
		finished <- time.Since(start)
	}), 5+proto.Size(snapshotComplete))
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	msg, err := proto.Marshal(&sandrunv1.WatchQueueRequest{OrganizationId: org.ID})
	if err != nil {
		t.Fatal(err)
	}
	body := binary.BigEndian.AppendUint32([]byte{0}, uint32(len(msg)))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+procedure, bytes.NewReader(append(body, msg...)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/connect+proto")
	req.Header.Set("Authorization", "Bearer "+testenv.UserTokenPrefix+org.Member)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	// Leave the body unread so the final status write stalls on the window.
	select {
	case <-finalFlush:
	case <-ctx.Done():
		t.Fatal("final status flush did not start")
	}
	requireWatchQueueRejected(t, startQueueWatch(t, ctx, env, org), connect.CodeResourceExhausted)
	t.Log("A replacement watch was rejected while the final status was still being written.")
	select {
	case elapsed := <-finished:
		if deadline := timing.Lifetime + timing.WriteGrace; elapsed < deadline {
			t.Fatalf("stalled response finished after %s, want the write deadline near %s", elapsed, deadline)
		}
	case <-ctx.Done():
		t.Fatal("stalled response did not finish by the write deadline")
	}
	waitForQueueWatchSlot(t, ctx, env, org)
	t.Log("A replacement watch was admitted after the earlier response ended.")
}

func TestWatchQueueStreamLimitDefault(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.WithLayers(ownsandfake.New(), &layers.Layers{}))
	org := env.NewOrg("alice")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for range 16 {
		watch := startQueueWatch(t, ctx, env, org)
		requireEmptyQueueSnapshot(t, watch)
	}
	requireWatchQueueRejected(t, startQueueWatch(t, ctx, env, org), connect.CodeResourceExhausted)
	t.Log("The 17th watch returned resource_exhausted without sending an event.")
}

func TestWatchQueueStreamLimitAcrossOrganizations(t *testing.T) {
	t.Parallel()
	timing := work.WatchQueueTiming{StreamsPerUser: 2}
	env := testenv.New(t, testenv.WithLayerOptions(layers.Options{
		OwnSand: ownsandfake.New(), WatchQueueTiming: timing,
	}, &layers.Layers{}))
	first := env.NewOrg("alice")
	second := env.NewOrg("bob")
	other := env.NewOrg("carol")
	env.Join(second.ID, second.Owner, first.Member, sandrunv1.Role_ROLE_MEMBER)
	second.Member = first.Member
	// Every watch of the shared user goes through the probe, which reports
	// when the server has released the user's slots.
	probe := newWatchQueueResponseProbe(t, env)
	userWork := probe.work(first.Member)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	oneCtx, cancelOne := context.WithCancel(ctx)
	defer cancelOne()
	twoCtx, cancelTwo := context.WithCancel(ctx)
	defer cancelTwo()
	one := startQueueWatchWith(t, oneCtx, userWork, first)
	requireEmptyQueueSnapshot(t, one)
	two := startQueueWatchWith(t, twoCtx, userWork, second)
	requireEmptyQueueSnapshot(t, two)
	for i := range 5 {
		org := [2]testenv.Org{first, second}[i%2]
		requireWatchQueueRejected(t, startQueueWatchWith(t, ctx, userWork, org), connect.CodeResourceExhausted)
	}
	other.Member = first.Member
	requireWatchQueueRejected(t, startQueueWatchWith(t, ctx, userWork, other), connect.CodeNotFound)
	admin := first
	admin.Member = first.Admin
	requireEmptyQueueSnapshot(t, startQueueWatch(t, ctx, env, admin))
	t.Log("A watch in each organization used the same user's two slots. Another user received a snapshot, and a non-member received not_found.")

	requireWatchQueueLimitWarnings(t, env, first.Member, first.ID, 1, 1)
	env.Clock.Advance(10 * time.Second)
	requireWatchQueueRejected(t, startQueueWatchWith(t, ctx, userWork, second), connect.CodeResourceExhausted)
	requireWatchQueueLimitWarnings(t, env, first.Member, second.ID, 2, 5)
	cancelOne()
	_ = one.Close()
	replacement := waitForQueueWatchSlotWith(t, ctx, userWork, first)
	t.Log("A replacement watch received a snapshot after client cancellation.")

	// Empty the user's active streams while the warning interval is open.
	// Wait until the server released both slots, so the user's stream count
	// reaches zero and the server must carry the warning interval across it.
	_ = replacement.Close()
	cancelTwo()
	_ = two.Close()
	probe.waitIdle(t, ctx, first.Member)
	t.Log("The server finished every watch response of the user, so both slots were released.")
	waitForQueueWatchSlotWith(t, ctx, userWork, first)
	waitForQueueWatchSlotWith(t, ctx, userWork, second)
	requireWatchQueueRejected(t, startQueueWatchWith(t, ctx, userWork, second), connect.CodeResourceExhausted)
	requireWatchQueueLimitWarnings(t, env, first.Member, second.ID, 2, 5)
	t.Log("Warnings remained limited to one per user per 10 seconds, including after closing and reopening all streams.")
}

func requireWatchQueueRejected(t *testing.T, watch *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse], code connect.Code) {
	t.Helper()
	defer watch.Close()
	if watch.Receive() {
		t.Fatalf("rejected watch sent an event: %v", watch.Msg())
	}
	err := watch.Err()
	if connect.CodeOf(err) != code {
		t.Fatalf("watch error = %v, want %v", err, code)
	}
	if code == connect.CodeResourceExhausted {
		var rpcErr *connect.Error
		if !errors.As(err, &rpcErr) || rpcErr.Message() != "too many open queue watches for this user" {
			t.Fatalf("unexpected stream limit error: %v", err)
		}
	}
}

func requireEmptyQueueSnapshot(t *testing.T, watch *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse]) {
	t.Helper()
	t.Cleanup(func() { _ = watch.Close() })
	if event := nextQueueWatchEvent(t, watch); event.GetSnapshotComplete() == nil {
		t.Fatalf("expected snapshot_complete, got %v", event)
	}
}

func waitForQueueWatchSlot(t *testing.T, ctx context.Context, env *testenv.Env, org testenv.Org) *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse] {
	t.Helper()
	return waitForQueueWatchSlotWith(t, ctx, env.User(org.Member).Work, org)
}

func waitForQueueWatchSlotWith(t *testing.T, ctx context.Context, work sandrunv1connect.WorkServiceClient, org testenv.Org) *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse] {
	t.Helper()
	for {
		watch := startQueueWatchWith(t, ctx, work, org)
		if watch.Receive() {
			t.Cleanup(func() { _ = watch.Close() })
			if watch.Msg().GetSnapshotComplete() == nil {
				t.Fatalf("expected snapshot_complete, got %v", watch.Msg())
			}
			return watch
		}
		err := watch.Err()
		_ = watch.Close()
		if connect.CodeOf(err) != connect.CodeResourceExhausted || ctx.Err() != nil {
			t.Fatalf("wait for a queue watch slot: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// watchQueueResponseProbe is an HTTP front end of the control plane that
// tells when the server has finished every WatchQueue response of a
// credential. The work handler releases the admission slot of a stream before
// the outermost HTTP handler returns, so a credential with no response in
// flight holds no slot. Closing a client stream does not give that signal: the
// server learns about the close later, and a replacement watch can be admitted
// while another old stream still holds its slot.
type watchQueueResponseProbe struct {
	server *httptest.Server

	mu       sync.Mutex
	inFlight map[string]int
}

func newWatchQueueResponseProbe(t *testing.T, env *testenv.Env) *watchQueueResponseProbe {
	t.Helper()
	p := &watchQueueResponseProbe{inFlight: map[string]int{}}
	handler := env.App.Handler()
	p.server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != sandrunv1connect.WorkServiceWatchQueueProcedure {
			handler.ServeHTTP(w, r)
			return
		}
		credential := r.Header.Get("Authorization")
		p.mu.Lock()
		p.inFlight[credential]++
		p.mu.Unlock()
		defer func() {
			p.mu.Lock()
			p.inFlight[credential]--
			p.mu.Unlock()
		}()
		handler.ServeHTTP(w, r)
	}))
	p.server.EnableHTTP2 = true
	p.server.StartTLS()
	t.Cleanup(p.server.Close)
	return p
}

// work returns a WorkService client of user that reaches the control plane
// through the probe.
func (p *watchQueueResponseProbe) work(user string) sandrunv1connect.WorkServiceClient {
	return sandrunv1connect.NewWorkServiceClient(&http.Client{Transport: watchQueueBearerTransport{
		token: testenv.UserTokenPrefix + user, next: p.server.Client().Transport,
	}}, p.server.URL)
}

// waitIdle blocks until the server has finished every WatchQueue response of
// user, so none of the user's slots is held.
func (p *watchQueueResponseProbe) waitIdle(t *testing.T, ctx context.Context, user string) {
	t.Helper()
	credential := "Bearer " + testenv.UserTokenPrefix + user
	for {
		p.mu.Lock()
		active := p.inFlight[credential]
		p.mu.Unlock()
		if active == 0 {
			return
		}
		if ctx.Err() != nil {
			t.Fatalf("%d queue watch responses of %s were still in flight: %v", active, user, ctx.Err())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

type watchQueueBearerTransport struct {
	token string
	next  http.RoundTripper
}

func (b watchQueueBearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.next.RoundTrip(r)
}

func requireWatchQueueLimitWarnings(t *testing.T, env *testenv.Env, userID, organizationID string, count, rejected int) {
	t.Helper()
	type warning struct {
		Message        string `json:"msg"`
		Level          string `json:"level"`
		UserID         string `json:"user_id"`
		OrganizationID string `json:"organization_id"`
		Limit          int    `json:"limit"`
		Rejected       int    `json:"rejected"`
	}
	var warnings []warning
	for line := range strings.Lines(env.Logs.String()) {
		var record warning
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		if record.Message == "watch_queue_stream_limit_reached" {
			warnings = append(warnings, record)
		}
	}
	if len(warnings) != count {
		t.Fatalf("got %d stream limit warnings, want %d", len(warnings), count)
	}
	last := warnings[count-1]
	if last.Level != "WARN" || last.UserID != userID || last.OrganizationID != organizationID || last.Limit != 2 || last.Rejected != rejected {
		t.Fatalf("unexpected stream limit warning: %+v", last)
	}
}

// TestWatchQueueRotationAndReconnect checks that a watch rotates with OK after
// it sent keepalives, and that a reconnect starts with a fresh snapshot.
//
// The first stream sends a keepalive, then the test inserts a row and expects
// its change from the same stream. The lifetime leaves several seconds after
// the first keepalive for that insert, the next poll and the send. The
// lifetime runs from the handler's entry, so a slow database round trip or a
// late scheduled poll can still use up that time. The change is required only
// when the insert returned with enough lifetime left for a poll and a send.
// After a later insert, rotation is correct behavior, and the test requires
// only its OK end.
func TestWatchQueueRotationAndReconnect(t *testing.T) {
	t.Parallel()
	const (
		lifetime = 3 * time.Second
		// deltaBudget is the lifetime that must remain after the insert returns
		// for the change to be required: the poll interval plus time for the
		// poll's database read and the send, with a wide margin for a loaded
		// runner.
		deltaBudget = 500 * time.Millisecond
	)
	timing := work.WatchQueueTiming{
		StreamsPerUser: 1,
		Lifetime:       lifetime, WriteGrace: 250 * time.Millisecond,
		Poll: 20 * time.Millisecond, Keepalive: 600 * time.Millisecond,
	}
	env := testenv.New(t, testenv.WithLayerOptions(layers.Options{
		OwnSand: ownsandfake.New(), WatchQueueTiming: timing,
	}, &layers.Layers{}))
	org := env.NewOrg("alice")
	requestID := seedQueueWatchRow(t, env, org.ID, false)
	runnerID := seedQueueWatchRow(t, env, org.ID, true)
	// The context covers two streams that each run to their rotation, with a
	// wide margin for a loaded runner.
	ctx, cancel := context.WithTimeout(t.Context(), 6*lifetime+10*time.Second)
	defer cancel()

	readSnapshot := func(ids ...string) *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse] {
		t.Helper()
		watch := startQueueWatch(t, ctx, env, org)
		t.Cleanup(func() { _ = watch.Close() })
		for _, id := range ids {
			expectQueueWatchState(t, nextQueueSnapshotEvent(t, watch), id, watchRequestOpen, watchRunnerOpen)
		}
		if event := nextQueueSnapshotEvent(t, watch); event.GetSnapshotComplete() == nil {
			t.Fatalf("expected snapshot_complete, got %v", event)
		}
		return watch
	}
	// readToRotation reads until the stream ends. earlier is the number of
	// keepalives that the caller already read from the same stream.
	readToRotation := func(watch *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse], earlier int) {
		t.Helper()
		keepalives := earlier
		for watch.Receive() {
			if watch.Msg().GetKeepalive() == nil {
				t.Fatalf("expected keepalive, got %v", watch.Msg())
			}
			keepalives++
		}
		if err := watch.Err(); err != nil || keepalives == 0 {
			t.Fatalf("rotation = %v after %d keepalives, want OK after at least one keepalive", err, keepalives)
		}
		t.Logf("Connect received %d keepalives and rotated with OK", keepalives)
	}

	// The server measures the lifetime from the handler's entry, which is
	// after this instant, so the rotation is not earlier than startedAt plus
	// the lifetime.
	startedAt := time.Now()
	watch := readSnapshot(requestID, runnerID)
	requireWatchQueueRejected(t, startQueueWatch(t, ctx, env, org), connect.CodeResourceExhausted)
	keepalives := 0
	if event := nextQueueWatchEvent(t, watch); event.GetKeepalive() == nil {
		t.Fatalf("expected a keepalive before the delta, got %v", event)
	}
	keepalives++
	deltaID := seedQueueWatchRow(t, env, org.ID, false)
	remaining := lifetime - time.Since(startedAt)
	// Read to the end of the stream. The delta restarts the idle timer, so
	// more keepalives can come before or after it, and the stream can still
	// rotate before the delta when the insert was late.
	delivered := false
	for watch.Receive() {
		event := watch.Msg()
		if event.GetKeepalive() != nil {
			keepalives++
			continue
		}
		if delivered {
			t.Fatalf("expected the end of the stream after the delta, got %v", event)
		}
		expectQueueWatchState(t, event, deltaID, watchRequestOpen, watchRunnerOpen)
		delivered = true
	}
	if err := watch.Err(); err != nil {
		t.Fatalf("rotation = %v, want OK", err)
	}
	switch {
	case delivered:
		t.Logf("Connect received the delta and %d keepalives, and rotated with OK", keepalives)
	case remaining > deltaBudget:
		t.Fatalf("stream rotated with OK without the delta, although the insert returned with at least %v of the %v lifetime left", remaining, lifetime)
	default:
		t.Logf("insert returned with %v of the lifetime left, so the stream rotated before the delta, as allowed", remaining)
	}
	// The reconnect stream has its own snapshot and needs its own keepalive.
	// Its snapshot must hold the delta row whether or not the first stream
	// delivered it.
	readToRotation(readSnapshot(requestID, runnerID, deltaID), 0)
}

func TestWatchQueueEndsWithMembership(t *testing.T) {
	t.Parallel()
	const poll = 250 * time.Millisecond
	for _, tc := range []struct {
		name    string
		self    bool
		rejoin  bool
		initial bool
	}{
		{name: "admin removes member"},
		{name: "member leaves", self: true},
		{name: "member leaves and rejoins", self: true, rejoin: true},
		{name: "membership ends before initial read", initial: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			timing := work.WatchQueueTiming{Lifetime: 10 * time.Second, Poll: poll, StreamsPerUser: 1}
			opts := []testenv.Option{testenv.WithLayerOptions(layers.Options{
				OwnSand: ownsandfake.New(), WatchQueueTiming: timing,
			}, &layers.Layers{})}

			blocked, resume := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			defer release()
			if tc.initial || tc.rejoin {
				// Gate the initial transaction, or the first poll after the
				// initial transaction. No batch can take a snapshot at the gate.
				var reads atomic.Int32
				tracer := guestReadTracer(func(ctx context.Context, q pgx.TraceQueryStartData) {
					if q.SQL != "begin isolation level repeatable read read only" {
						return
					}
					read := reads.Add(1)
					if (read == 1 && tc.initial) || (read == 2 && tc.rejoin) {
						close(blocked)
						select {
						case <-resume:
						case <-ctx.Done():
						}
					}
				})
				opts = append(opts, func(o *app.Options) {
					cfg := o.DB.Pool.Config()
					cfg.ConnConfig.Tracer = tracer
					// The gate holds the watch's connection while RemoveMember runs on
					// this pool. A pool capped at one connection by the test database
					// URL could not run it, so this fixture pool keeps a second one.
					cfg.MaxConns = max(cfg.MaxConns, 2)
					pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(pool.Close)
					o.DB = &db.DB{Pool: pool}
				})
			}

			env := testenv.New(t, opts...)
			env.StopBackground()
			org := env.NewOrg("alice")
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var membershipID string
			if err := env.DB.Pool.QueryRow(ctx, "SELECT membership_id FROM memberships WHERE organization_id = $1 AND user_id = $2",
				org.ID, org.Member).Scan(&membershipID); err != nil {
				t.Fatal(err)
			}
			var watch *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse]
			type watchResult struct {
				stream *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse]
				err    error
			}
			opened := make(chan watchResult, 1)
			if tc.initial {
				go func() {
					req := connect.NewRequest(&sandrunv1.WatchQueueRequest{OrganizationId: org.ID})
					stream, err := env.User(org.Member).Work.WatchQueue(ctx, req)
					opened <- watchResult{stream, err}
				}()
			} else {
				watch = startQueueWatch(t, ctx, env, org)
				defer watch.Close()
				if event := nextQueueWatchEvent(t, watch); event.GetSnapshotComplete() == nil {
					t.Fatalf("expected snapshot_complete, got %v", event)
				}
			}
			if tc.initial || tc.rejoin {
				select {
				case <-blocked:
				case <-ctx.Done():
					t.Fatal("watch did not reach its read transaction")
				}
			}

			remover := org.Admin
			if tc.self {
				remover = org.Member
			}
			if _, err := env.User(remover).Member.RemoveMember(ctx, connect.NewRequest(&sandrunv1.RemoveMemberRequest{
				OrganizationId: org.ID, UserId: org.Member,
			})); err != nil {
				t.Fatal(err)
			}
			if tc.rejoin {
				env.JoinContext(ctx, org.ID, org.Owner, org.Member, sandrunv1.Role_ROLE_MEMBER)
			}
			requestID := seedQueueWatchRow(t, env, org.ID, false)
			runnerID := seedQueueWatchRow(t, env, org.ID, true)
			// The bound below is for the watch alone. Start the clock after
			// the test's own writes (the rejoin and the two seeded rows):
			// each is a database round trip that can stall on a loaded
			// runner, and a gated poll cannot observe the membership end
			// before release anyway.
			releasedAt := time.Now()
			release()
			if tc.initial {
				result := <-opened
				if result.err != nil {
					t.Fatal(result.err)
				}
				watch = result.stream
				defer watch.Close()
			}
			if watch.Receive() {
				t.Fatalf("unexpected event after membership ended: %v", watch.Msg())
			}
			elapsed := time.Since(releasedAt)
			err := watch.Err()
			if connect.CodeOf(err) != connect.CodeNotFound || !connect.IsWireError(err) ||
				err.Error() != "not_found: organization not found" || elapsed > 2*poll {
				t.Fatalf("final status = %v after %s, want on-wire organization not_found within %s", err, elapsed, 2*poll)
			}
			const logMessage = `"msg":"watch_queue_membership_ended"`
			logs := env.Logs.String()
			if strings.Count(logs, logMessage) != 1 {
				t.Fatal("expected exactly one membership end log")
			}
			for line := range strings.Lines(logs) {
				if strings.Contains(line, logMessage) && (!strings.Contains(line, `"level":"INFO"`) ||
					!strings.Contains(line, `"organization_id":"`+org.ID+`"`) ||
					!strings.Contains(line, `"membership_id":"`+membershipID+`"`)) {
					t.Fatal("membership end log has incorrect level or identifiers")
				}
			}
			t.Logf("received organization not_found after %s with no queue events and one membership end log", elapsed)
			if tc.rejoin {
				watch := startQueueWatch(t, ctx, env, org)
				defer watch.Close()
				for _, id := range []string{requestID, runnerID} {
					expectQueueWatchState(t, nextQueueWatchEvent(t, watch), id, watchRequestOpen, watchRunnerOpen)
				}
				if event := nextQueueWatchEvent(t, watch); event.GetSnapshotComplete() == nil {
					t.Fatalf("expected snapshot_complete after rejoin, got %v", event)
				}
				t.Log("the replacement stream received both rows and snapshot_complete")
			}
		})
	}
}

func TestWatchQueueJobDetailsReadFailure(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"initial snapshot", "later poll"} {
		t.Run(phase, func(t *testing.T) {
			primary := testenv.New(t)
			eventually(t, "core instance holds lease", primary.App.Lease.Held)
			env := primary.NewReplica(t, testenv.WithLayerOptions(layers.Options{
				OwnSand: ownsandfake.New(),
				WatchQueueTiming: work.WatchQueueTiming{
					Poll: 20 * time.Millisecond, Keepalive: time.Hour,
				},
			}, &layers.Layers{}))
			org := env.NewOrg("alice")
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			httpClient, baseURL := startStreamH2C(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.ProtoMajor != 2 || r.TLS != nil {
					t.Error("expected WatchQueue over h2c")
				}
				env.App.Handler().ServeHTTP(w, r)
			}), 65535)
			client := sandrunv1connect.NewWorkServiceClient(httpClient, baseURL)
			start := func() *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse] {
				t.Helper()
				req := connect.NewRequest(&sandrunv1.WatchQueueRequest{OrganizationId: org.ID})
				req.Header().Set("Authorization", "Bearer "+testenv.UserTokenPrefix+org.Member)
				watch, err := client.WatchQueue(ctx, req)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = watch.Close() })
				return watch
			}

			var watch *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse]
			if phase == "later poll" {
				watch = start()
				if event := nextQueueWatchEvent(t, watch); event.GetSnapshotComplete() == nil {
					t.Fatalf("expected snapshot_complete, got %v", event)
				}
			}
			wantJob := &sandrunv1.GitHubJob{
				GithubInstallationId: 123, GithubJobId: 456, GithubWorkflowRunId: 789,
				RepositoryFullName: "example/project", JobName: "test",
			}
			// Commit the request and the unavailable details table together so
			// even an active watch cannot read the details before the failure.
			// Insert a request without GitHub job details first, so it has the
			// lower change sequence. The watch reads it with the failed batch and
			// needs nothing from github_jobs, so a watch that sends rows before it
			// enriches the batch would send this request.
			tx := beginQueueWatchWriter(t, ctx, env)
			var independentID string
			if err := tx.QueryRow(ctx, `INSERT INTO requests (request_id, organization_id, runner_profile_id, kind, source,
					source_key, state, priority, queue_time, queue_deadline, create_time, update_time)
				VALUES (gen_random_uuid(), $1, gen_random_uuid(), $2, $3, gen_random_uuid()::text,
					$4, $5, now(), now() + interval '1 hour', now(), now())
				RETURNING request_id::text`, org.ID, int16(sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION),
				int16(work.SourceDevSession), int16(watchRequestOpen),
				int16(sandrunv1.Priority_PRIORITY_NORMAL)).Scan(&independentID); err != nil {
				t.Fatal(err)
			}
			var requestID string
			if err := tx.QueryRow(ctx, `WITH queued AS (
				INSERT INTO requests (request_id, organization_id, runner_profile_id, kind, source, source_key,
					state, priority, queue_time, queue_deadline, create_time, update_time)
				VALUES (gen_random_uuid(), $1, gen_random_uuid(), $2, $3, $4::bigint::text,
					$5, $6, now(), now() + interval '1 hour', now(), now())
				RETURNING request_id
			)
			INSERT INTO github_jobs (request_id, organization_id, github_installation_id, github_job_id,
				github_workflow_run_id, repository_full_name, job_name)
			SELECT request_id, $1, $7, $4, $8, $9, $10 FROM queued
			RETURNING request_id::text`, org.ID, int16(sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB),
				int16(work.SourceGitHub), wantJob.GetGithubJobId(), int16(watchRequestOpen),
				int16(sandrunv1.Priority_PRIORITY_NORMAL), wantJob.GetGithubInstallationId(),
				wantJob.GetGithubWorkflowRunId(), wantJob.GetRepositoryFullName(), wantJob.GetJobName()).Scan(&requestID); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(ctx, "ALTER TABLE github_jobs RENAME TO unavailable_github_jobs"); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}

			if watch == nil {
				watch = start()
			}
			if watch.Receive() {
				t.Fatalf("received an event from the failed batch: %v", watch.Msg())
			}
			if err := watch.Err(); connect.CodeOf(err) != connect.CodeInternal {
				t.Fatalf("watch error = %v, want internal", err)
			}
			t.Log("WatchQueue returned internal without sending an event from the failed batch")

			if _, err := env.DB.Pool.Exec(ctx, "ALTER TABLE unavailable_github_jobs RENAME TO github_jobs"); err != nil {
				t.Fatal(err)
			}
			reconnected := start()
			independent := nextQueueWatchEvent(t, reconnected).GetRequest()
			if independent.GetRequestId() != independentID || independent.GetGithubJob() != nil {
				t.Fatalf("reconnected watch returned %v, want the request %s without GitHub job details", independent, independentID)
			}
			req := nextQueueWatchEvent(t, reconnected).GetRequest()
			if req.GetRequestId() != requestID || !proto.Equal(req.GetGithubJob(), wantJob) {
				t.Fatalf("reconnected watch returned %v, want request %s with job %v", req, requestID, wantJob)
			}
			if event := nextQueueWatchEvent(t, reconnected); event.GetSnapshotComplete() == nil {
				t.Fatalf("expected snapshot_complete, got %v", event)
			}
			t.Log("Reconnected WatchQueue delivered both requests, the second with all GitHub job details")
		})
	}
}

func TestWatchQueueRotationDuringRead(t *testing.T) {
	t.Parallel()
	timing := work.WatchQueueTiming{
		Lifetime: time.Second, WriteGrace: 250 * time.Millisecond,
		Poll: 35 * time.Millisecond, Keepalive: time.Hour,
	}
	for _, tc := range []struct {
		name          string
		afterSnapshot bool
		callerTimeout time.Duration
		missingTable  bool
		wantCode      connect.Code
	}{
		{name: "initial snapshot"},
		{name: "later poll", afterSnapshot: true},
		{name: "earlier caller deadline", callerTimeout: 400 * time.Millisecond, wantCode: connect.CodeDeadlineExceeded},
		{name: "earlier database error", missingTable: true, wantCode: connect.CodeInternal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Keep background work off this replica so only the watch reads runners.
			primary := testenv.New(t)
			eventually(t, "core instance holds lease", primary.App.Lease.Held)
			env := primary.NewReplica(t, testenv.WithLayerOptions(layers.Options{
				OwnSand: ownsandfake.New(), WatchQueueTiming: timing,
			}, &layers.Layers{}))
			org := env.NewOrg("alice")
			client := env.User(org.Member)
			client.HTTP.Timeout = 4 * time.Second
			start := func(timeout time.Duration) (*connect.ServerStreamForClient[sandrunv1.WatchQueueResponse], error) {
				req := connect.NewRequest(&sandrunv1.WatchQueueRequest{OrganizationId: org.ID})
				if timeout > 0 {
					// Send the caller's deadline without closing the HTTP request at that
					// instant so we can observe the server's final Connect status.
					req.Header().Set("Connect-Timeout-Ms", strconv.FormatInt(timeout.Milliseconds(), 10))
				}
				return client.Work.WatchQueue(t.Context(), req)
			}
			openWatch := func(watch *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse], err error) *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse] {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = watch.Close() })
				return watch
			}
			readSnapshot := func(watch *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse]) {
				t.Helper()
				if event := nextQueueWatchEvent(t, watch); event.GetSnapshotComplete() == nil {
					t.Fatalf("expected snapshot_complete, got %v", event)
				}
			}

			setupCtx, cancelSetup := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancelSetup()
			var watch *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse]
			if tc.afterSnapshot {
				watch = openWatch(start(0))
				readSnapshot(watch)
			}
			var writer pgx.Tx
			if tc.missingTable {
				if _, err := env.DB.Pool.Exec(setupCtx, "ALTER TABLE runners RENAME TO unavailable_runners"); err != nil {
					t.Fatal(err)
				}
			} else {
				writer = beginQueueWatchWriter(t, setupCtx, env)
				if _, err := writer.Exec(setupCtx, "LOCK TABLE runners IN ACCESS EXCLUSIVE MODE"); err != nil {
					t.Fatal(err)
				}
			}
			type watchResult struct {
				stream *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse]
				err    error
			}
			// Connect the observer before the timed call starts, so the connection
			// setup cannot consume any of the caller's deadline.
			var observer *pgx.Conn
			if writer != nil {
				observer = openWatchQueueObserver(t, setupCtx, env)
			}
			opened := make(chan watchResult, 1)
			if !tc.afterSnapshot {
				// The initial call can wait for response headers while the read is blocked.
				go func() {
					stream, err := start(tc.callerTimeout)
					opened <- watchResult{stream, err}
				}()
			}
			if writer != nil {
				waitForWatchQueueQueryWith(t, observer, writer.Conn().PgConn().PID(), watchQueueReadQueryPart)
			}
			if !tc.afterSnapshot {
				result := <-opened
				watch = openWatch(result.stream, result.err)
			}
			if watch.Receive() {
				t.Fatalf("unexpected event before final status: %v", watch.Msg())
			}
			err := watch.Err()
			if got := testenv.Code(err); got != tc.wantCode || (err != nil && !connect.IsWireError(err)) {
				t.Fatalf("final status = %v, want on-wire code %v", err, tc.wantCode)
			}
			if tc.afterSnapshot {
				if err := writer.Rollback(setupCtx); err != nil {
					t.Fatal(err)
				}
				readSnapshot(openWatch(start(0)))
			}
		})
	}
}

// observedQueueWatch is a WatchQueue stream whose HTTP handler reports what
// the server did: how many writes it flushed and when the handler returned.
// The client side of the stream cannot show either, because the transport
// buffers frames that the client has not read yet, and a client cancellation
// ends the client stream before the handler stops.
type observedQueueWatch struct {
	*connect.ServerStreamForClient[sandrunv1.WatchQueueResponse]
	// flushes counts the flushes that began in the handler, one for each
	// message written to the stream.
	flushes atomic.Int64
	// returned is closed after the WatchQueue handler returned.
	returned chan struct{}
}

// startObservedQueueWatch opens a WatchQueue stream through an HTTP/2 server
// that wraps the handler of env. ctx controls the client side of the stream.
func startObservedQueueWatch(t *testing.T, ctx context.Context, env *testenv.Env, org testenv.Org) *observedQueueWatch {
	t.Helper()
	watch := &observedQueueWatch{returned: make(chan struct{})}
	handler := env.App.Handler()
	client, baseURL := startStreamH2C(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(watch.returned)
		handler.ServeHTTP(watchFlushObserver{w, func() { watch.flushes.Add(1) }}, r)
	}), 0)
	req := connect.NewRequest(&sandrunv1.WatchQueueRequest{OrganizationId: org.ID})
	req.Header().Set("Authorization", "Bearer "+testenv.UserTokenPrefix+org.Member)
	stream, err := sandrunv1connect.NewWorkServiceClient(client, baseURL).WatchQueue(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stream.Close() })
	watch.ServerStreamForClient = stream
	return watch
}

// waitForQueueWatchFlushes waits until the server has flushed at least want
// writes, within a bounded time.
func waitForQueueWatchFlushes(t *testing.T, watch *observedQueueWatch, want int64) {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for watch.flushes.Load() < want {
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatalf("server flushed %d writes within 3s, want %d", watch.flushes.Load(), want)
		}
	}
}

// nextQueueSnapshotEvent returns the next event of the initial snapshot. It
// skips keepalives, which the server can send before snapshot_complete when the
// first read takes longer than the keepalive interval.
func nextQueueSnapshotEvent(t *testing.T, watch *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse]) *sandrunv1.WatchQueueResponse {
	t.Helper()
	event := nextQueueWatchEvent(t, watch)
	for event.GetKeepalive() != nil {
		event = nextQueueWatchEvent(t, watch)
	}
	return event
}

// canceledReadGate holds the reader goroutine of a WatchQueue stream at the end
// of its runners read after the read was canceled. The reader cannot exit until
// the test calls release, so the test can check that the handler waits for it.
// It is a pgx query tracer and applies only to that read.
type canceledReadGate struct {
	// ended is closed when the canceled read reaches the gate.
	ended   chan struct{}
	release func()
	hold    chan struct{}
	once    sync.Once
}

type canceledReadGateKey struct{}

func newCanceledReadGate() *canceledReadGate {
	g := &canceledReadGate{ended: make(chan struct{}), hold: make(chan struct{})}
	g.release = sync.OnceFunc(func() { close(g.hold) })
	return g
}

func (g *canceledReadGate) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "FROM runners WHERE organization_id = $1 AND") {
		return context.WithValue(ctx, canceledReadGateKey{}, true)
	}
	return ctx
}

func (g *canceledReadGate) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if ctx.Value(canceledReadGateKey{}) == nil || data.Err == nil || ctx.Err() == nil {
		return
	}
	g.once.Do(func() { close(g.ended) })
	<-g.hold
}

// newBlockedReadEnv returns a replica that polls with timing and an
// organization on it. The primary keeps the background work, so only the watch
// reads runners on the replica.
func newBlockedReadEnv(t *testing.T, timing work.WatchQueueTiming, opts ...testenv.Option) (*testenv.Env, testenv.Org) {
	t.Helper()
	primary := testenv.New(t)
	eventually(t, "core instance holds lease", primary.App.Lease.Held)
	opts = append([]testenv.Option{testenv.WithLayerOptions(layers.Options{
		OwnSand: ownsandfake.New(), WatchQueueTiming: timing,
	}, &layers.Layers{})}, opts...)
	env := primary.NewReplica(t, opts...)
	return env, env.NewOrg("alice")
}

// TestWatchQueueKeepaliveDuringBlockedRead checks that the stream sends
// keepalives on its own timer while a poll is blocked on a database lock. It
// observes the sends on the server, because the client cannot tell when a frame
// was sent: the transport buffers frames until the client reads them.
func TestWatchQueueKeepaliveDuringBlockedRead(t *testing.T) {
	t.Parallel()
	timing := work.WatchQueueTiming{
		Lifetime: 10 * time.Second, WriteGrace: 250 * time.Millisecond,
		Poll: 20 * time.Millisecond, Keepalive: 100 * time.Millisecond,
	}
	env, org := newBlockedReadEnv(t, timing)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	watch := startObservedQueueWatch(t, ctx, env, org)
	if event := nextQueueSnapshotEvent(t, watch.ServerStreamForClient); event.GetSnapshotComplete() == nil {
		t.Fatalf("expected snapshot_complete, got %v", event)
	}

	// Prebuffer control: let the server send three keepalives while the client
	// reads nothing. The transport buffers them, and the client reads them
	// later. They were sent before the read blocked, so they must not count.
	prebuffered := watch.flushes.Load() + 3
	waitForQueueWatchFlushes(t, watch, prebuffered)

	// Block the next post-snapshot poll on the runners table.
	writer := beginQueueWatchWriter(t, ctx, env)
	if _, err := writer.Exec(ctx, "LOCK TABLE runners IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	writerPID := writer.Conn().PgConn().PID()
	waitForWatchQueueRead(t, env, writerPID)
	// The read stays blocked while the test holds the lock, so every write
	// after this point is a keepalive that the stream sent on its own timer.
	// A sender that waits for the read sends none until the lock is released.
	blocked := watch.flushes.Load()
	waitForQueueWatchFlushes(t, watch, blocked+3)
	// The read was blocked for the whole observation.
	waitForWatchQueueRead(t, env, writerPID)
	t.Logf("The server sent %d keepalives while the poll was blocked on a table lock.", watch.flushes.Load()-blocked)

	// The client reads the prebuffered frames and the frames sent during the
	// block. No event can come from the blocked read.
	for i := range 6 {
		if event := nextQueueWatchEvent(t, watch.ServerStreamForClient); event.GetKeepalive() == nil {
			t.Fatalf("event %d during the blocked read = %v, want keepalive", i, event)
		}
	}

	// Release the read: updates continue in order after the blocked poll returns.
	if err := writer.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	first := seedQueueWatchRow(t, env, org.ID, false)
	event := nextQueueWatchEvent(t, watch.ServerStreamForClient)
	for event.GetKeepalive() != nil {
		event = nextQueueWatchEvent(t, watch.ServerStreamForClient)
	}
	expectQueueWatchState(t, event, first, watchRequestOpen, watchRunnerOpen)
	second := seedQueueWatchRow(t, env, org.ID, true)
	event = nextQueueWatchEvent(t, watch.ServerStreamForClient)
	for event.GetKeepalive() != nil {
		event = nextQueueWatchEvent(t, watch.ServerStreamForClient)
	}
	expectQueueWatchState(t, event, second, watchRequestOpen, watchRunnerOpen)
}

// TestWatchQueueCancelStopsBlockedRead cancels the client while a post-snapshot
// read is in flight, and checks on the server that the handler stops the reader
// and waits for it before it returns. A canceled client stream does not show
// this: the client stops receiving before the handler finishes.
func TestWatchQueueCancelStopsBlockedRead(t *testing.T) {
	t.Parallel()
	timing := work.WatchQueueTiming{
		Lifetime: 10 * time.Second, WriteGrace: 250 * time.Millisecond,
		Poll: 20 * time.Millisecond, Keepalive: 100 * time.Millisecond,
	}
	gate := newCanceledReadGate()
	env, org := newBlockedReadEnv(t, timing, func(o *app.Options) {
		cfg := o.DB.Pool.Config()
		cfg.ConnConfig.Tracer = gate
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	})
	// Never leave the reader held when the test ends early. A deferred call
	// runs before the cleanup that closes the pool, which waits for the reader.
	defer gate.release()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	watchCtx, cancelWatch := context.WithCancel(ctx)
	defer cancelWatch()
	watch := startObservedQueueWatch(t, watchCtx, env, org)
	if event := nextQueueSnapshotEvent(t, watch.ServerStreamForClient); event.GetSnapshotComplete() == nil {
		t.Fatalf("expected snapshot_complete, got %v", event)
	}

	// Gate the next post-snapshot poll on the runners table and observe that
	// the read is in flight on the server.
	writer := beginQueueWatchWriter(t, ctx, env)
	if _, err := writer.Exec(ctx, "LOCK TABLE runners IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	waitForWatchQueueRead(t, env, writer.Conn().PgConn().PID())
	select {
	case <-watch.returned:
		t.Fatal("the handler returned before the client canceled")
	default:
	}

	// Cancel the client. The handler cancels the read, which then ends at the
	// gate. The handler must wait for the reader, so it must not return yet.
	cancelWatch()
	select {
	case <-gate.ended:
	case <-time.After(3 * time.Second):
		t.Fatal("the server did not cancel the blocked read within 3s of the client cancellation")
	}
	select {
	case <-watch.returned:
		t.Fatal("the handler returned while its reader was still running")
	case <-time.After(250 * time.Millisecond):
	}
	t.Log("The canceled read ended, and the handler still waited for its reader.")

	// Let the reader exit. The handler must then return within a bounded time.
	gate.release()
	select {
	case <-watch.returned:
	case <-time.After(3 * time.Second):
		t.Fatal("the handler did not return within 3s after its reader exited")
	}
	t.Log("The handler returned after the reader exited.")
}

// TestWatchQueueKeepaliveDuringInitialSnapshot gates the first queue read of an
// admitted watch on a table lock. The stream must send keepalives on its own
// timer while the read waits, then deliver the snapshot rows, exactly one
// snapshot_complete and a later delta, in that order.
func TestWatchQueueKeepaliveDuringInitialSnapshot(t *testing.T) {
	t.Parallel()
	timing := work.WatchQueueTiming{
		Lifetime: 10 * time.Second, WriteGrace: 250 * time.Millisecond,
		Poll: 20 * time.Millisecond, Keepalive: 100 * time.Millisecond,
	}
	// Keep background work off this replica so only the watch reads runners.
	primary := testenv.New(t)
	eventually(t, "core instance holds lease", primary.App.Lease.Held)
	env := primary.NewReplica(t, testenv.WithLayerOptions(layers.Options{
		OwnSand: ownsandfake.New(), WatchQueueTiming: timing,
	}, &layers.Layers{}))
	org := env.NewOrg("alice")
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	requestID := seedQueueWatchRow(t, env, org.ID, false)
	runnerID := seedQueueWatchRow(t, env, org.ID, true)

	// Gate the initial read on the runners table before the watch starts.
	writer := beginQueueWatchWriter(t, ctx, env)
	if _, err := writer.Exec(ctx, "LOCK TABLE runners IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	watch := startQueueWatch(t, ctx, env, org)
	t.Cleanup(func() { _ = watch.Close() })
	waitForWatchQueueRead(t, env, writer.Conn().PgConn().PID())
	// The first read stays blocked, so every event below is a keepalive that the
	// stream sent on its own timer, before any snapshot data.
	for i := range 3 {
		if event := nextQueueWatchEvent(t, watch); event.GetKeepalive() == nil {
			t.Fatalf("event %d during the blocked initial read = %v, want keepalive", i, event)
		}
	}
	t.Log("Three keepalives arrived while the initial snapshot read was blocked on a table lock.")

	if err := writer.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var rows []string
	snapshotCompletes := 0
	for snapshotCompletes == 0 {
		event := nextQueueWatchEvent(t, watch)
		switch {
		case event.GetKeepalive() != nil:
		case event.GetRequest() != nil:
			rows = append(rows, event.GetRequest().GetRequestId())
		case event.GetRunner() != nil:
			rows = append(rows, event.GetRunner().GetRunnerId())
		case event.GetSnapshotComplete() != nil:
			snapshotCompletes++
		}
	}
	slices.Sort(rows)
	want := []string{requestID, runnerID}
	slices.Sort(want)
	if !slices.Equal(rows, want) {
		t.Fatalf("snapshot rows = %v, want %v", rows, want)
	}
	delta := seedQueueWatchRow(t, env, org.ID, false)
	event := nextQueueWatchEvent(t, watch)
	for event.GetKeepalive() != nil {
		event = nextQueueWatchEvent(t, watch)
	}
	expectQueueWatchState(t, event, delta, watchRequestOpen, watchRunnerOpen)
	t.Log("Snapshot rows, one snapshot_complete and a later delta arrived in order after the read was released.")
}

// TestWatchQueueCancelDuringInitialSnapshot cancels an admitted watch while
// its first read is gated. The stream must end without snapshot_complete and
// release its reader and admission slot.
func TestWatchQueueCancelDuringInitialSnapshot(t *testing.T) {
	t.Parallel()
	timing := work.WatchQueueTiming{
		Lifetime: 10 * time.Second, WriteGrace: 250 * time.Millisecond,
		Poll: 20 * time.Millisecond, Keepalive: 100 * time.Millisecond, StreamsPerUser: 1,
	}
	primary := testenv.New(t)
	eventually(t, "core instance holds lease", primary.App.Lease.Held)
	env := primary.NewReplica(t, testenv.WithLayerOptions(layers.Options{
		OwnSand: ownsandfake.New(), WatchQueueTiming: timing,
	}, &layers.Layers{}))
	org := env.NewOrg("alice")
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	writer := beginQueueWatchWriter(t, ctx, env)
	if _, err := writer.Exec(ctx, "LOCK TABLE runners IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	watchCtx, cancelWatch := context.WithCancel(ctx)
	defer cancelWatch()
	watch := startQueueWatch(t, watchCtx, env, org)
	t.Cleanup(func() { _ = watch.Close() })
	waitForWatchQueueRead(t, env, writer.Conn().PgConn().PID())
	if event := nextQueueWatchEvent(t, watch); event.GetKeepalive() == nil {
		t.Fatalf("first event = %v, want keepalive", event)
	}
	cancelWatch()
	for watch.Receive() {
		if watch.Msg().GetSnapshotComplete() != nil {
			t.Fatalf("received snapshot_complete after the watch was canceled")
		}
	}
	if err := watch.Err(); connect.CodeOf(err) != connect.CodeCanceled {
		t.Fatalf("watch error = %v, want canceled", err)
	}
	// The handler must stop its gated reader and release its slot, so the same
	// user (limit 1) can open a new watch once the lock is gone.
	if err := writer.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var reopened *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse]
	for {
		reopened = startQueueWatch(t, ctx, env, org)
		if reopened.Receive() {
			break
		}
		err := reopened.Err()
		_ = reopened.Close()
		if connect.CodeOf(err) != connect.CodeResourceExhausted || ctx.Err() != nil {
			t.Fatalf("reopen a queue watch: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	t.Log("A canceled watch ended without snapshot_complete and released its slot.")
}

func TestWatchQueueRotationDuringMembershipLookup(t *testing.T) {
	t.Parallel()
	timing := work.WatchQueueTiming{
		Lifetime: 500 * time.Millisecond, WriteGrace: 250 * time.Millisecond,
		Poll: 35 * time.Millisecond, Keepalive: time.Hour,
	}
	for _, tc := range []struct {
		name          string
		callerTimeout time.Duration
		wantCode      connect.Code
	}{
		{name: "rotation deadline"},
		{name: "earlier caller deadline", callerTimeout: 200 * time.Millisecond, wantCode: connect.CodeDeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Keep background work off this replica so only the watch reads memberships.
			primary := testenv.New(t)
			eventually(t, "core instance holds lease", primary.App.Lease.Held)
			env := primary.NewReplica(t, testenv.WithLayerOptions(layers.Options{
				OwnSand: ownsandfake.New(), WatchQueueTiming: timing,
			}, &layers.Layers{}))
			org := env.NewOrg("alice")
			client := env.User(org.Member)
			client.HTTP.Timeout = 4 * time.Second
			setupCtx, cancelSetup := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancelSetup()
			writer := beginQueueWatchWriter(t, setupCtx, env)
			if _, err := writer.Exec(setupCtx, "LOCK TABLE memberships IN ACCESS EXCLUSIVE MODE"); err != nil {
				t.Fatal(err)
			}
			// beginQueueWatchWriter owns the bounded rollback and close of the writer.
			// Connect the observer before the timed call starts, so the connection
			// setup cannot consume any of the caller's deadline.
			observer := openWatchQueueObserver(t, setupCtx, env)
			type watchResult struct {
				stream *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse]
				err    error
			}
			opened := make(chan watchResult, 1)
			go func() {
				req := connect.NewRequest(&sandrunv1.WatchQueueRequest{OrganizationId: org.ID})
				if tc.callerTimeout > 0 {
					req.Header().Set("Connect-Timeout-Ms", strconv.FormatInt(tc.callerTimeout.Milliseconds(), 10))
				}
				stream, err := client.Work.WatchQueue(t.Context(), req)
				opened <- watchResult{stream, err}
			}()
			waitForWatchQueueQueryWith(t, observer, writer.Conn().PgConn().PID(), "FROM memberships WHERE organization_id = $1")
			result := <-opened
			if result.err != nil {
				t.Fatal(result.err)
			}
			watch := result.stream
			t.Cleanup(func() { _ = watch.Close() })
			if watch.Receive() {
				t.Fatalf("unexpected event before final status: %v", watch.Msg())
			}
			err := watch.Err()
			if got := testenv.Code(err); got != tc.wantCode || (err != nil && !connect.IsWireError(err)) {
				t.Fatalf("final status = %v, want on-wire code %v", err, tc.wantCode)
			}
		})
	}
}

// watchQueueReadQueryPart identifies the WatchQueue runners read.
const watchQueueReadQueryPart = "FROM runners WHERE organization_id = $1 AND"

func waitForWatchQueueRead(t *testing.T, env *testenv.Env, writerPID uint32) {
	t.Helper()
	waitForWatchQueueQuery(t, env, writerPID, watchQueueReadQueryPart)
}

// openWatchQueueObserver connects a session that observes locks, even when the
// watch occupies the only connection in the application pool. Open it under a
// setup context before a timed call starts, so the connection setup does not
// use the caller's deadline. The session closes when the test ends.
func openWatchQueueObserver(t *testing.T, ctx context.Context, env *testenv.Env) *pgx.Conn {
	t.Helper()
	observer, err := pgx.ConnectConfig(ctx, env.DB.Pool.Config().ConnConfig)
	if err != nil {
		t.Fatalf("connect queue watch observer: %v", err)
	}
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = observer.Close(closeCtx)
	})
	return observer
}

// waitForWatchQueueQuery waits until a statement that contains queryPart is
// blocked on a lock held by writerPID. It connects its own observer.
func waitForWatchQueueQuery(t *testing.T, env *testenv.Env, writerPID uint32, queryPart string) {
	t.Helper()
	setupCtx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	waitForWatchQueueQueryWith(t, openWatchQueueObserver(t, setupCtx, env), writerPID, queryPart)
}

// waitForWatchQueueQueryWith waits until a statement that contains queryPart is
// blocked on a lock held by writerPID, using an already connected observer.
func waitForWatchQueueQueryWith(t *testing.T, observer *pgx.Conn, writerPID uint32, queryPart string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		var blocked bool
		err := observer.QueryRow(ctx, `SELECT EXISTS (
			SELECT FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'
			  AND strpos(query, $2) > 0
			  AND $1 = ANY(pg_blocking_pids(pid)))`, writerPID, queryPart).Scan(&blocked)
		if err != nil {
			t.Fatalf("observe blocked WatchQueue read: %v", err)
		}
		if blocked {
			t.Logf("WatchQueue was blocked on a lock held by PID %d", writerPID)
			return
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatalf("WatchQueue did not block on %q", queryPart)
		}
	}
}

// TestWatchQueueRotationStopsBatch gates one data write of a multi-row batch
// until after the rotation deadline. The write in progress finishes inside the
// write grace period, and the handler starts no further application event: the
// client receives that one event, then an OK status without the rest of the
// batch or snapshot_complete.
func TestWatchQueueRotationStopsBatch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// initial seeds the rows before the watch opens, so the gated write
		// belongs to the initial batch. Otherwise the rows arrive after
		// snapshot_complete in one incremental batch.
		initial bool
		// gateFlush is the 1-based Flush that carries the first row event; the
		// incremental case first flushes snapshot_complete.
		gateFlush int
	}{
		{name: "initial batch", initial: true, gateFlush: 1},
		{name: "incremental batch", gateFlush: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			timing := work.WatchQueueTiming{
				Lifetime: 600 * time.Millisecond, WriteGrace: 2 * time.Second,
				Poll: 20 * time.Millisecond, Keepalive: time.Hour,
			}
			env := testenv.New(t, testenv.WithLayerOptions(layers.Options{
				OwnSand: ownsandfake.New(), WatchQueueTiming: timing,
			}, &layers.Layers{}))
			org := env.NewOrg("alice")
			const rows = 3
			// seedBatchTx commits all rows in one transaction, so a poll that
			// runs after snapshot_complete sees none of them or all of them.
			// Autocommit inserts would let a poll snapshot catch fewer rows
			// than the test intends and make the rotation assertions vacuous.
			seedBatchTx := func() {
				tx, err := env.DB.Pool.Begin(t.Context())
				if err != nil {
					t.Fatalf("begin seed transaction: %v", err)
				}
				defer func() { _ = tx.Rollback(t.Context()) }()
				for range rows {
					seedQueueWatchRowOn(t, tx, org.ID, false)
				}
				if err := tx.Commit(t.Context()); err != nil {
					t.Fatalf("commit seed transaction: %v", err)
				}
			}
			if tc.initial {
				for range rows {
					seedQueueWatchRow(t, env, org.ID, false)
				}
			}

			var (
				mu       sync.Mutex
				start    time.Time
				flushes  int
				released time.Time
				finished = make(chan struct{})
			)
			handler := env.App.Handler()
			// Connect flushes after every Send, so the Nth Flush is the Nth
			// event. Hold the gated flush until the rotation deadline passed.
			httpClient, baseURL := startStreamH2C(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(finished)
				mu.Lock()
				start = time.Now()
				mu.Unlock()
				handler.ServeHTTP(watchFlushObserver{w, func() {
					mu.Lock()
					flushes++
					n := flushes
					mu.Unlock()
					if n == tc.gateFlush {
						time.Sleep(time.Until(start.Add(timing.Lifetime + 100*time.Millisecond)))
						mu.Lock()
						released = time.Now()
						mu.Unlock()
					}
				}}, r)
			}), 1<<20)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			client := sandrunv1connect.NewWorkServiceClient(httpClient, baseURL)
			req := connect.NewRequest(&sandrunv1.WatchQueueRequest{OrganizationId: org.ID})
			req.Header().Set("Authorization", "Bearer "+testenv.UserTokenPrefix+org.Member)
			watch, err := client.WatchQueue(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			defer watch.Close()
			var events []*sandrunv1.WatchQueueResponse
			if !tc.initial {
				// Seed after snapshot_complete so the rows form one incremental batch.
				if !watch.Receive() || watch.Msg().GetSnapshotComplete() == nil {
					t.Fatalf("expected snapshot_complete, got %v, %v", watch.Msg(), watch.Err())
				}
				seedBatchTx()
			}
			for watch.Receive() {
				events = append(events, watch.Msg())
			}
			if err := watch.Err(); err != nil {
				t.Fatalf("watch ended with %v, want OK", err)
			}
			select {
			case <-finished:
			case <-ctx.Done():
				t.Fatal("handler did not return")
			}
			mu.Lock()
			defer mu.Unlock()
			t.Logf("flushes=%d events=%d", flushes, len(events))
			if released.IsZero() || released.Sub(start) >= timing.Lifetime+timing.WriteGrace {
				t.Fatalf("gated write released at %s, want within the write grace period", released.Sub(start))
			}
			if len(events) != 1 || events[0].GetRequest() == nil {
				t.Fatalf("client received %v, want exactly the gated row event", events)
			}
			// One flush per event plus the final status.
			if want := tc.gateFlush + 1; flushes != want {
				t.Fatalf("handler flushed %d times, want %d: no data write after the rotation deadline", flushes, want)
			}
		})
	}
}

// TestWatchQueueRotationCutoffWithPendingTimer moves the send clock to the
// rotation cutoff while the context timer is still pending: the lifetime is an
// hour of wall-clock time. No batch row, snapshot_complete or keepalive may
// start after that.
func TestWatchQueueRotationCutoffWithPendingTimer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		rows int
		// gateFlush is the 1-based Flush that moves the clock to the cutoff.
		gateFlush int
		keepalive time.Duration
	}{
		{name: "rest of a batch", rows: 3, gateFlush: 1, keepalive: time.Hour},
		{name: "snapshot_complete", rows: 1, gateFlush: 1, keepalive: time.Hour},
		{name: "keepalive", gateFlush: 1, keepalive: 100 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var offset atomic.Int64
			timing := work.WatchQueueTiming{
				Lifetime: time.Hour, Poll: 20 * time.Millisecond, Keepalive: tc.keepalive,
				Now: func() time.Time { return time.Now().Add(time.Duration(offset.Load())) },
			}
			env := testenv.New(t, testenv.WithLayerOptions(layers.Options{
				OwnSand: ownsandfake.New(), WatchQueueTiming: timing,
			}, &layers.Layers{}))
			org := env.NewOrg("alice")
			for range tc.rows {
				seedQueueWatchRow(t, env, org.ID, false)
			}
			var flushes atomic.Int64
			handler := env.App.Handler()
			client, baseURL := startStreamH2C(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				handler.ServeHTTP(watchFlushObserver{w, func() {
					if flushes.Add(1) == int64(tc.gateFlush) {
						offset.Store(int64(timing.Lifetime))
					}
				}}, r)
			}), 1<<20)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			req := connect.NewRequest(&sandrunv1.WatchQueueRequest{OrganizationId: org.ID})
			req.Header().Set("Authorization", "Bearer "+testenv.UserTokenPrefix+org.Member)
			watch, err := sandrunv1connect.NewWorkServiceClient(client, baseURL).WatchQueue(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			defer watch.Close()
			var events []*sandrunv1.WatchQueueResponse
			for watch.Receive() {
				events = append(events, watch.Msg())
			}
			if err := watch.Err(); err != nil {
				t.Fatalf("watch ended with %v, want OK", err)
			}
			if len(events) != tc.gateFlush {
				t.Fatalf("client received %v, want %d event before the cutoff", events, tc.gateFlush)
			}
		})
	}
}
