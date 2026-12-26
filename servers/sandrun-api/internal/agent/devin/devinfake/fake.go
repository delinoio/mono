// SPDX-License-Identifier: FSL-1.1-ALv2

// Package devinfake is an in-memory fake of the Devin Fleet API for
// sandrun-api tests, served by httptest: one outpost, its queue entries, the
// paged list, the SSE watch (`MODIFIED` and `DELETED` events), claims as a
// compare-and-swap, releases and operator messages. It models only what the
// Devin documentation states; a test drives the rest (session status,
// stream ends, watch failures).
package devinfake

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// eventSeqSeparator splits the queue position from the event sequence number
// in the cursor that the last list page returns.
const eventSeqSeparator = "@"

// Fake is the fake Fleet API.
type Fake struct {
	Server      *httptest.Server
	Token       string
	OutpostID   string
	OutpostName string

	mu      sync.Mutex
	closing bool
	// done is closed once by close so that a handler waiting in sleep, which
	// has not registered a stream yet, still ends. doneOnce makes repeated
	// cleanup safe. The fake creates done lazily, so a Fake literal built
	// without New works too. The fake's mu guards done.
	done           chan struct{}
	doneOnce       sync.Once
	entries        map[string]*entry
	order          []string
	streams        map[int]*stream
	nextWatchReady <-chan struct{}
	// beforeGateWait, when set by a test of this package, runs in a watch
	// handler after the stream is registered and before it waits at its gate,
	// so the test can order a gate release and a stream end ahead of the wait.
	beforeGateWait func()
	nextID         int
	// seq counts announced events; eventLog keeps them so that a watch opened
	// with a list cursor replays the events announced after that list.
	seq             int
	eventLog        []loggedEvent
	listTimes       []time.Time
	htmlWatches     int
	watchDelay      time.Duration
	failedWatches   []time.Time
	failLookup      bool
	lookupGates     map[string]*LookupGate
	messageGates    map[string]*MessageGate
	failRelease     bool
	redirectRelease bool
	messageStatus   int
	dropMsgReply    bool
	holdMsgReply    chan struct{}
	messageAttempts map[string]int
	queuePages      map[string]map[string]any
	claimAttempts   []string
	watchCursors    []string
	claims          map[string]int
	// extraTokens holds the API tokens that AddToken accepted besides Token.
	// claimTokens records, per session, the token of each accepted claim call,
	// and watchTokens the token of each accepted watch request, so a test can
	// tell which integration's credential made a call. The fake creates both
	// maps lazily, so a Fake literal built without New works too.
	extraTokens     map[string]struct{}
	claimTokens     map[string][]string
	watchTokens     []string
	releaseAttempts map[string]int
	// firstReleaseMessages records how many operator messages a session had when
	// its first release call arrived, before any failure answer.
	firstReleaseMessages map[string]int
	releases             map[string]int
	messages             map[string][]string
}

// loggedEvent is one announced watch event with its place in the fake's
// monotonic event sequence.
type loggedEvent struct {
	seq int
	msg string
}

// stream is one open watch. Its events wait in queue, which has no size limit
// so that a watch held at a gate still receives every announced event in
// order once the gate opens (a bounded queue would drop the overflow while the
// watch stays open). wake signals the handler that queue or closed changed.
// stop is closed when the fake ends the watch, so a handler that waits at a
// gate can return. The fake's mu guards queue and closed.
type stream struct {
	queue  []string
	closed bool
	wake   chan struct{}
	stop   chan struct{}
}

// pushLocked adds a live event to the stream's queue and wakes its handler.
func (st *stream) pushLocked(msg string) {
	st.queue = append(st.queue, msg)
	st.signal()
}

// signal wakes the handler without blocking; one pending wake-up is enough
// because the handler drains the whole queue on each pass.
func (st *stream) signal() {
	select {
	case st.wake <- struct{}{}:
	default:
	}
}

type entry struct {
	position      int
	SessionID     string
	CreatedAt     int64
	Kind          string
	Phase         string
	AcceptorID    string
	SessionStatus string
	LookupBody    *string
}

func (e *entry) object(outpost string) map[string]any {
	return map[string]any{
		"metadata": map[string]any{"session_id": e.SessionID, "outpost_id": outpost, "created_at": e.CreatedAt, "updated_at": time.Now().Unix()},
		"spec":     map[string]any{"kind": e.Kind, "platform": "linux"},
		"status":   map[string]any{"phase": e.Phase, "acceptor_id": e.AcceptorID, "session_status": e.SessionStatus},
	}
}

// New starts a fake with one outpost and one API token.
func New(t testing.TB, token, outpostName string) *Fake {
	f := &Fake{Token: token, OutpostID: "outpost_env-0001", OutpostName: outpostName, entries: map[string]*entry{}, streams: map[int]*stream{},
		claims: map[string]int{}, releaseAttempts: map[string]int{}, firstReleaseMessages: map[string]int{}, releases: map[string]int{}, messages: map[string][]string{}, messageAttempts: map[string]int{}}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.close)
	return f
}

func (f *Fake) close() {
	f.mu.Lock()
	f.closing = true
	f.endStreamsLocked()
	gates := f.lookupGates
	done := f.doneLocked()
	f.mu.Unlock()
	// Delayed scripted responses wait outside the stream list, so they end
	// on this fake-wide signal, not on a stream's stop channel.
	f.doneOnce.Do(func() { close(done) })
	// A lookup held at a gate would keep Server.Close waiting.
	for _, g := range gates {
		g.Release()
	}
	f.Server.Close()
}

// doneLocked returns the fake-wide shutdown channel. The caller holds f.mu.
func (f *Fake) doneLocked() chan struct{} {
	if f.done == nil {
		f.done = make(chan struct{})
	}
	return f.done
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// AddToken makes the fake accept one more API token besides Token, so a test
// can give each integration its own credential and see which one a call used.
func (f *Fake) AddToken(token string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.extraTokens == nil {
		f.extraTokens = map[string]struct{}{}
	}
	f.extraTokens[token] = struct{}{}
}

// authorize returns the bearer token of a request and whether the fake accepts it.
func (f *Fake) authorize(r *http.Request) (string, bool) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return "", false
	}
	if token == f.Token {
		return token, true
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok = f.extraTokens[token]
	return token, ok
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	token, authorized := f.authorize(r)
	if !authorized {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid token"})
		return
	}
	path := r.URL.Path
	q := r.URL.Query()
	switch {
	case r.Method == http.MethodGet && path == "/opbeta/outposts":
		writeJSON(w, http.StatusOK, map[string]any{"items": []any{
			map[string]any{"metadata": map[string]any{"outpost_id": "outpost_env-other"}, "spec": map[string]any{"name": "other", "platform": "linux"}},
			map[string]any{"metadata": map[string]any{"outpost_id": f.OutpostID}, "spec": map[string]any{"name": f.OutpostName, "platform": "linux"}},
		}, "has_next_page": false})
	case r.Method == http.MethodGet && path == "/opbeta/outposts/devins" && q.Get("watch") == "true":
		// Like the list, the watch is scoped to one outpost. A request that omits
		// the outpost or names another one registers no stream, so a client that
		// forgets to send the discovered outpost fails in tests as it would
		// against the Fleet API.
		if q.Get("outpost") != f.OutpostID {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "watch requires the outpost of this fake"})
			return
		}
		f.mu.Lock()
		f.watchTokens = append(f.watchTokens, token)
		f.mu.Unlock()
		f.watch(w, r)
	case r.Method == http.MethodGet && path == "/opbeta/outposts/devins":
		if q.Get("outpost") != f.OutpostID {
			writeJSON(w, http.StatusOK, map[string]any{"items": []any{}, "has_next_page": false, "cursor": "c0"})
			return
		}
		f.mu.Lock()
		f.listTimes = append(f.listTimes, time.Now())
		if f.queuePages != nil {
			page, ok := f.queuePages[q.Get("cursor")]
			f.mu.Unlock()
			if !ok {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unexpected queue cursor"})
				return
			}
			writeJSON(w, http.StatusOK, page)
			return
		}
		// Use positions in the insertion order so claims and deletions do not shift the cursor.
		start := 0
		if c, ok := strings.CutPrefix(q.Get("cursor"), "page-"); ok {
			c, _, _ = strings.Cut(c, eventSeqSeparator)
			if position, err := strconv.Atoi(c); err == nil {
				start = max(position, 0)
			}
		}
		phase := q.Get("phase")
		cursor := start
		total, remaining := 0, 0
		var page []any
		for i, id := range f.order {
			e := f.entries[id]
			// An ID can have older slots if the session was added again.
			if e == nil || e.position != i || (phase != "" && phase != e.Phase) {
				continue
			}
			total++
			if i < start {
				continue
			}
			// Return one item per page so SandRun follows the cursor.
			if remaining == 0 {
				page = []any{e.object(f.OutpostID)}
				cursor = i + 1
			}
			remaining++
		}
		pageCursor := fmt.Sprintf("page-%d", cursor)
		if remaining <= 1 {
			// The last page carries the watch cursor: the end of the queue
			// and the event sequence now, so a watch opened with it replays
			// every event announced after this list.
			pageCursor = fmt.Sprintf("page-%d%s%d", len(f.order), eventSeqSeparator, f.seq)
		}
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"items": page, "has_next_page": remaining > 1, "cursor": pageCursor, "total": total})
	case strings.HasPrefix(path, "/opbeta/outposts/devins/"):
		rest := strings.TrimPrefix(path, "/opbeta/outposts/devins/")
		sid, action, _ := strings.Cut(rest, "/")
		if r.Method == http.MethodGet && action == "" {
			f.holdLookup(r, sid)
		}
		if r.Method == http.MethodPost && action == "operator-message" {
			f.holdMessage(r, sid)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Method == http.MethodPost && action == "release" {
			if f.releaseAttempts[sid] == 0 {
				f.firstReleaseMessages[sid] = len(f.messages[sid])
			}
			f.releaseAttempts[sid]++
		}
		e, ok := f.entries[sid]
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		var body struct {
			AcceptorID string `json:"acceptor_id"`
			Message    string `json:"message"`
		}
		// Claim and release calls tolerate a missing or unreadable body, as the
		// fake always has. Only the operator-message route rejects a body that
		// does not decode, so a client that sends a non-string message fails in
		// tests as it would against a strict API.
		var decodeErr error
		if r.Method == http.MethodPost {
			decodeErr = json.NewDecoder(r.Body).Decode(&body)
		}
		switch {
		case r.Method == http.MethodGet && action == "":
			if f.failLookup {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable"})
				return
			}
			if e.LookupBody != nil {
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, *e.LookupBody)
				return
			}
			writeJSON(w, http.StatusOK, e.object(f.OutpostID))
		case r.Method == http.MethodPost && action == "claim":
			f.claimAttempts = append(f.claimAttempts, sid)
			if body.AcceptorID == "" || (e.Phase == "claimed" && e.AcceptorID != body.AcceptorID) {
				writeJSON(w, http.StatusConflict, map[string]string{"error": "already claimed"})
				return
			}
			e.Phase, e.AcceptorID = "claimed", body.AcceptorID
			f.claims[sid]++
			if f.claimTokens == nil {
				f.claimTokens = map[string][]string{}
			}
			f.claimTokens[sid] = append(f.claimTokens[sid], token)
			f.broadcastLocked("MODIFIED", e)
			obj := e.object(f.OutpostID)
			obj["status"].(map[string]any)["connect_token"] = "connect-token-secret"
			obj["status"].(map[string]any)["claim_deadline"] = time.Now().Add(time.Minute).Unix()
			writeJSON(w, http.StatusOK, obj)
		case r.Method == http.MethodPost && action == "release":
			if f.redirectRelease {
				// A redirect without a Location header cannot be followed.
				w.WriteHeader(http.StatusTemporaryRedirect)
				return
			}
			if f.failRelease {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable"})
				return
			}
			if e.AcceptorID != body.AcceptorID {
				writeJSON(w, http.StatusConflict, map[string]string{"error": "not the acceptor"})
				return
			}
			f.releases[sid]++
			if e.SessionStatus == "terminated" {
				// A terminated session leaves the queue.
				delete(f.entries, sid)
				f.broadcastLocked("DELETED", e)
				w.WriteHeader(http.StatusNoContent)
				return
			}
			// The session returns to the queue at once.
			e.Phase, e.AcceptorID = "pending", ""
			f.broadcastLocked("MODIFIED", e)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && action == "operator-message":
			f.messageAttempts[sid]++
			if decodeErr != nil {
				// A rejected body leaves the message history unchanged.
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid operator-message body"})
				return
			}
			if f.holdMsgReply != nil {
				// The message is delivered and the reply waits until the caller
				// gives up, so the caller cannot learn the result. The handler
				// releases the lock while it waits.
				f.messages[sid] = append(f.messages[sid], body.Message)
				entered := f.holdMsgReply
				f.holdMsgReply = nil
				done := f.doneLocked()
				close(entered)
				f.mu.Unlock()
				select {
				case <-r.Context().Done():
				case <-done:
				}
				f.mu.Lock()
				panic(http.ErrAbortHandler)
			}
			if f.dropMsgReply {
				// The message is delivered and the connection closes without a
				// reply, which the client sees as an error without a status.
				f.messages[sid] = append(f.messages[sid], body.Message)
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
					}
				}
				return
			}
			if f.messageStatus != 0 {
				// A 3xx answer has no Location header, so no client can follow it.
				w.WriteHeader(f.messageStatus)
				return
			}
			f.messages[sid] = append(f.messages[sid], body.Message)
			writeJSON(w, http.StatusOK, map[string]string{})
		default:
			http.NotFound(w, r)
		}
	default:
		http.NotFound(w, r)
	}
}

func (f *Fake) watch(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	if f.closing {
		f.mu.Unlock()
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "server closing"})
		return
	}
	if f.htmlWatches > 0 {
		f.htmlWatches--
		delay := f.watchDelay
		f.mu.Unlock()
		f.sleep(r, delay)
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<html>Maintenance</html>")
		f.recordFailedWatch()
		return
	}
	st := &stream{wake: make(chan struct{}, 1), stop: make(chan struct{})}
	cursor := r.URL.Query().Get("cursor")
	f.watchCursors = append(f.watchCursors, cursor)
	id := f.nextID
	f.nextID++
	f.streams[id] = st
	// Take the backlog in the same critical section as the registration, so
	// no event is lost or delivered twice between replay and live streaming.
	backlog := f.replayLocked(cursor)
	ready := f.nextWatchReady
	f.nextWatchReady = nil
	beforeGateWait := f.beforeGateWait
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.streams, id)
		f.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)
	if fl != nil {
		fl.Flush()
	}
	if beforeGateWait != nil {
		beforeGateWait()
	}
	if ready != nil {
		select {
		case <-ready:
		case <-st.stop:
			// A gate that opened before the stream ended still delivers the
			// backlog and the queue. Select picks at random when both channels
			// are ready, so look at the gate again.
			select {
			case <-ready:
			default:
				return
			}
		case <-r.Context().Done():
			return
		}
	}
	for _, msg := range backlog {
		fmt.Fprint(w, msg)
	}
	if fl != nil && len(backlog) > 0 {
		fl.Flush()
	}
	for {
		// Drain every queued event before looking at the end of the stream, so
		// that events announced before EndStreams still reach the client.
		f.mu.Lock()
		msgs, closed := st.queue, st.closed
		st.queue = nil
		f.mu.Unlock()
		for _, msg := range msgs {
			fmt.Fprint(w, msg)
		}
		if fl != nil && len(msgs) > 0 {
			fl.Flush()
		}
		if closed {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-st.wake:
		}
	}
}

// GateNextWatch lets the next watch queue events before sending them.
func (f *Fake) GateNextWatch(ready <-chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextWatchReady = ready
}

// replayLocked returns the logged events announced after the list that
// issued cursor. A cursor without an event sequence (a scripted page cursor
// or a test value) replays nothing, as before.
func (f *Fake) replayLocked(cursor string) []string {
	_, n, ok := strings.Cut(cursor, eventSeqSeparator)
	if !ok {
		return nil
	}
	after, err := strconv.Atoi(n)
	if err != nil {
		return nil
	}
	var msgs []string
	for _, e := range f.eventLog {
		if e.seq > after {
			msgs = append(msgs, e.msg)
		}
	}
	return msgs
}

func (f *Fake) broadcastLocked(typ string, e *entry) {
	f.nextID++
	f.seq++
	b, _ := json.Marshal(map[string]any{"type": typ, "object": e.object(f.OutpostID), "cursor": fmt.Sprintf("ev-%d", f.nextID)})
	msg := fmt.Sprintf("data: %s\n\n", b)
	f.eventLog = append(f.eventLog, loggedEvent{seq: f.seq, msg: msg})
	for _, st := range f.streams {
		st.pushLocked(msg)
	}
}

// AddSession queues a pending session. With announce, open watches get a
// MODIFIED event, and a watch opened later with the cursor of an earlier
// list replays it; without, only a list shows it (a lost event).
func (f *Fake) AddSession(sid string, announce bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e := &entry{position: len(f.order), SessionID: sid, CreatedAt: time.Now().Unix(), Kind: "new", Phase: "pending", SessionStatus: "pending"}
	f.entries[sid] = e
	f.order = append(f.order, sid)
	if announce {
		f.broadcastLocked("MODIFIED", e)
	}
}

// SetCreatedAt changes the creation time of a session's queue entry, which is
// its demand marker, so the entry is a new demand.
func (f *Fake) SetCreatedAt(sid string, createdAt int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries[sid].CreatedAt = createdAt
}

// Announce sends the current state of a session again (a duplicate).
func (f *Fake) Announce(sid string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.broadcastLocked("MODIFIED", f.entries[sid])
}

// SetSessionStatus changes the session status, as a worker that connects
// (running) or a session that ends (terminated) does.
func (f *Fake) SetSessionStatus(sid, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e := f.entries[sid]
	e.SessionStatus = status
	f.broadcastLocked("MODIFIED", e)
}

// SetSessionStatusSilently changes the session status without a watch
// event, as when SandRun misses the event.
func (f *Fake) SetSessionStatusSilently(sid, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries[sid].SessionStatus = status
}

// SetEmptyLookup controls whether a queue-entry lookup returns a bodyless 200.
func (f *Fake) SetEmptyLookup(sid string, empty bool) {
	if empty {
		f.SetLookupBody(sid, new(""))
		return
	}
	f.SetLookupBody(sid, nil)
}

// SetLookupBody replaces the JSON of a successful queue-entry lookup.
// A nil body restores the normal response.
func (f *Fake) SetLookupBody(sid string, body *string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries[sid].LookupBody = body
}

// Forget removes a session without a watch event, so that reading its
// queue entry answers 404.
func (f *Fake) Forget(sid string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.entries, sid)
}

// DeleteSession removes a session and sends a DELETED event. A repeated
// call delivers the deletion again.
func (f *Fake) DeleteSession(sid string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.entries, sid)
	f.broadcastLocked("DELETED", &entry{SessionID: sid})
}

// ClaimElsewhere lets another acceptor take a pending session.
func (f *Fake) ClaimElsewhere(sid string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e := f.entries[sid]
	e.Phase, e.AcceptorID = "claimed", "someone-else"
	f.broadcastLocked("MODIFIED", e)
}

// ExpireClaim makes a claim lapse: the session is pending again, as after
// its claim deadline.
func (f *Fake) ExpireClaim(sid string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e := f.entries[sid]
	e.Phase, e.AcceptorID = "pending", ""
	f.broadcastLocked("MODIFIED", e)
}

// EndStreams ends every open watch, as Devin does after 5 minutes.
func (f *Fake) EndStreams() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.endStreamsLocked()
}

func (f *Fake) endStreamsLocked() {
	for id, st := range f.streams {
		st.closed = true
		st.signal()
		close(st.stop)
		delete(f.streams, id)
	}
}

// sleep waits for d, or until the request ends or the fake closes.
func (f *Fake) sleep(r *http.Request, d time.Duration) {
	if d <= 0 {
		return
	}
	f.mu.Lock()
	done := f.doneLocked()
	f.mu.Unlock()
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-r.Context().Done():
	case <-done:
	}
}

// recordFailedWatch notes that a scripted failure response was written.
func (f *Fake) recordFailedWatch() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failedWatches = append(f.failedWatches, time.Now())
}

// DelayFailedWatches holds every scripted watch failure (HTML) back by
// d before the fake writes it. It lets a test show that the time spent on the
// failed call does not count toward the wait before the next attempt.
func (f *Fake) DelayFailedWatches(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.watchDelay = d
}

// FailedWatchTimes returns when the fake finished writing each scripted watch
// failure, in order. A test measures the wait before the next attempt from
// these times, not from the start of the list call that preceded the watch.
func (f *Fake) FailedWatchTimes() []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.failedWatches)
}

// ServeHTMLWatches returns a maintenance page for the next n watch calls.
func (f *Fake) ServeHTMLWatches(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.htmlWatches = n
}

// LookupGate holds the lookups of one queue entry until the test releases it.
type LookupGate struct {
	entered     chan struct{}
	canceled    chan struct{}
	release     chan struct{}
	enterOnce   sync.Once
	cancelOnce  sync.Once
	releaseOnce sync.Once
}

// Entered is closed when the first lookup of the entry reaches the gate.
func (g *LookupGate) Entered() <-chan struct{} { return g.entered }

// Canceled is closed when the client gave up a lookup that the gate held.
func (g *LookupGate) Canceled() <-chan struct{} { return g.canceled }

// Release lets the held and later lookups through. It is idempotent.
func (g *LookupGate) Release() { g.releaseOnce.Do(func() { close(g.release) }) }

// GateLookups holds every following lookup (GET) of the queue entry until the
// returned gate is released or the client cancels the request. Other entries
// and other calls are not affected.
func (f *Fake) GateLookups(sid string) *LookupGate {
	g := &LookupGate{entered: make(chan struct{}), canceled: make(chan struct{}), release: make(chan struct{})}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lookupGates == nil {
		f.lookupGates = map[string]*LookupGate{}
	}
	f.lookupGates[sid] = g
	return g
}

// MessageGate holds the operator-message calls of one session.
type MessageGate struct {
	arrived     chan struct{}
	release     chan struct{}
	releaseOnce sync.Once
}

// Arrived receives once for each operator-message call that reaches the gate.
func (g *MessageGate) Arrived() <-chan struct{} { return g.arrived }

// Release lets the held and later calls through. It is idempotent.
func (g *MessageGate) Release() { g.releaseOnce.Do(func() { close(g.release) }) }

// GateMessages holds every following operator-message call of the session
// until the returned gate is released or the client cancels the request.
func (f *Fake) GateMessages(sid string) *MessageGate {
	g := &MessageGate{arrived: make(chan struct{}, 8), release: make(chan struct{})}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.messageGates == nil {
		f.messageGates = map[string]*MessageGate{}
	}
	f.messageGates[sid] = g
	return g
}

// holdMessage blocks an operator-message call of sid at its gate, before the
// fake's lock.
func (f *Fake) holdMessage(r *http.Request, sid string) {
	f.mu.Lock()
	g := f.messageGates[sid]
	f.mu.Unlock()
	if g == nil {
		return
	}
	g.arrived <- struct{}{}
	select {
	case <-g.release:
	case <-r.Context().Done():
	}
}

// holdLookup blocks a lookup of sid at its gate, before the fake's lock, so
// that the other calls of the fake keep working.
func (f *Fake) holdLookup(r *http.Request, sid string) {
	f.mu.Lock()
	g := f.lookupGates[sid]
	f.mu.Unlock()
	if g == nil {
		return
	}
	g.enterOnce.Do(func() { close(g.entered) })
	select {
	case <-g.release:
	case <-r.Context().Done():
		g.cancelOnce.Do(func() { close(g.canceled) })
	}
}

// FailLookups sets whether an existing queue entry lookup fails with 503.
func (f *Fake) FailLookups(fail bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failLookup = fail
}

// FailReleases sets whether release calls fail with 503.
func (f *Fake) FailReleases(fail bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failRelease = fail
}

// FailMessages makes operator-message calls answer with the HTTP status, and
// zero restores the success answer. A failed call delivers no message.
func (f *Fake) FailMessages(status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messageStatus = status
}

// DropMessageReplies makes operator-message calls deliver their message and
// close the connection without a reply, an uncertain result for the caller.
func (f *Fake) DropMessageReplies(drop bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dropMsgReply = drop
}

// HoldMessageReply makes the next operator-message call deliver its message
// and withhold the reply until the caller gives up. The returned channel
// closes once the message is delivered.
func (f *Fake) HoldMessageReply() <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.holdMsgReply = make(chan struct{})
	return f.holdMsgReply
}

// MessageAttempts returns the number of operator-message calls of a session,
// including the failed ones.
func (f *Fake) MessageAttempts(sid string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.messageAttempts[sid]
}

// RedirectReleases sets whether release calls answer 307 without a Location
// header, a redirect that no client can resolve.
func (f *Fake) RedirectReleases(redirect bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.redirectRelease = redirect
}

// Streams returns the number of open watches.
func (f *Fake) Streams() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.streams)
}

// Lists returns the number of list calls.
func (f *Fake) Lists() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.listTimes)
}

// ListTimes returns the start times of calls for the outpost queue.
func (f *Fake) ListTimes() []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.listTimes)
}

// QueuePage describes a scripted list response for a request cursor.
type QueuePage struct {
	SessionIDs  []string
	Cursor      string
	HasNextPage bool
}

// SetQueuePages serves fixed pages, including after a claim changes the live
// queue. Each key is the cursor that SandRun sends to request that page.
func (f *Fake) SetQueuePages(t testing.TB, pages map[string]QueuePage) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queuePages = make(map[string]map[string]any, len(pages))
	for cursor, page := range pages {
		items := make([]any, 0, len(page.SessionIDs))
		for _, sid := range page.SessionIDs {
			e := f.entries[sid]
			if e == nil {
				t.Fatalf("queue page names unknown session %q", sid)
			}
			items = append(items, e.object(f.OutpostID))
		}
		f.queuePages[cursor] = map[string]any{"items": items, "cursor": page.Cursor, "has_next_page": page.HasNextPage}
	}
}

// ClaimAttempts returns the session IDs of claim requests in order.
func (f *Fake) ClaimAttempts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.claimAttempts...)
}

// WatchCursors returns the request cursors of successfully opened watches.
func (f *Fake) WatchCursors() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.watchCursors...)
}

// State returns the phase and acceptor ID of a session.
func (f *Fake) State(sid string) (phase, acceptorID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e := f.entries[sid]
	if e == nil {
		return "deleted", ""
	}
	return e.Phase, e.AcceptorID
}

// Claims returns how often a session was claimed.
func (f *Fake) Claims(sid string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.claims[sid]
}

// ClaimTokens returns the API token of each accepted claim call of a session,
// in call order.
func (f *Fake) ClaimTokens(sid string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.claimTokens[sid])
}

// WatchTokens returns the API token of each accepted watch request, in call order.
func (f *Fake) WatchTokens() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.watchTokens)
}

// ReleaseAttempts returns the number of release calls, including rejected calls.
func (f *Fake) ReleaseAttempts(sid string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.releaseAttempts[sid]
}

// FirstReleaseMessageCount returns how many operator messages the session had
// when its first release call arrived, and false when no release call arrived.
func (f *Fake) FirstReleaseMessageCount(sid string) (int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := f.firstReleaseMessages[sid]
	return n, ok
}

// Releases returns how often a session's claim was released.
func (f *Fake) Releases(sid string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.releases[sid]
}

// Messages returns the operator messages of a session.
func (f *Fake) Messages(sid string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.messages[sid]...)
}
