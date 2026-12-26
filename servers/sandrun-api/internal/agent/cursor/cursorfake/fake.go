// SPDX-License-Identifier: FSL-1.1-ALv2

// Package cursorfake is an in-memory fake of the Cursor self-hosted pool
// API for sandrun-api tests, served by httptest: pending requests of one pool,
// the list with a stream cursor, the SSE stream (`created` events and
// heartbeats), claims, releases, fails and worker status. It models only
// what the Cursor documentation states; a test drives the rest (worker
// connections, stream drops).
package cursorfake

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Request is one pending request of the fake pool.
type Request struct {
	ID          string `json:"id"`
	CreatedAtMs int64  `json:"createdAtMs"`
}

// Page is one scripted pending-list response.
type Page struct {
	Requests      []Request `json:"requests"`
	NextPageToken string    `json:"nextPageToken,omitempty"`
	StreamCursor  string    `json:"streamCursor"`
	// Delay holds the response back after the fake took the page from the
	// script. It is not part of the response.
	Delay time.Duration `json:"-"`
}

// ListCall records the token and arrival time of a pending-list call.
type ListCall struct {
	PageToken string
	At        time.Time
	// Served is when the fake finished writing the response. It stays zero
	// until then. A test that checks a wait after a failed page measures from
	// Served, so the time before the failure does not count toward the wait.
	Served time.Time
}

type blockedClaim struct {
	id       string
	resume   <-chan struct{}
	canceled chan struct{}
}

// loggedEvent is one announced stream event with its place in the fake's
// monotonic event sequence.
type loggedEvent struct {
	seq int
	msg string
}

// streamCursorPrefix starts every stream cursor that the fake itself issues;
// the rest is the event sequence number at list time.
const streamCursorPrefix = "cursor-"

// streamQueue is the unbounded live-event queue of one open stream. The
// fake never drops an announced event when a subscriber reads slowly: the
// queue grows until the stream handler drains it. Every field is guarded by
// Fake.mu, except wake, which only carries a non-blocking signal.
type streamQueue struct {
	msgs []string
	// closed is set when the fake ends the stream; the handler drains msgs
	// first, then returns.
	closed bool
	// wake holds one pending signal that tells the handler to look at msgs
	// and closed again.
	wake chan struct{}
}

func newStreamQueue() *streamQueue {
	return &streamQueue{wake: make(chan struct{}, 1)}
}

// pushLocked appends a frame and wakes the stream handler.
func (q *streamQueue) pushLocked(msg string) {
	q.msgs = append(q.msgs, msg)
	q.signal()
}

// closeLocked marks the stream as ended and wakes the stream handler.
func (q *streamQueue) closeLocked() {
	q.closed = true
	q.signal()
}

func (q *streamQueue) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

type liveClaim struct {
	workerID string
	request  Request
}

// Fake is the fake Cursor API.
type Fake struct {
	Server *httptest.Server
	Key    string
	Pool   string

	mu sync.Mutex
	// pending are the unclaimed requests in the queue, in order.
	pending []Request
	// claims maps a request ID to its live claim.
	claims map[string]liveClaim
	// connected are the worker IDs whose worker is connected.
	connected map[string]bool
	// Failed and Released record the fail messages and releases by request.
	failed          map[string]string
	failAttempts    map[string]int
	releaseAttempts map[string]int
	released        map[string]int
	claimsN         map[string]int
	streams         map[int]*streamQueue
	closing         chan struct{}
	nextID          int
	// seq counts announced events; eventLog keeps them so that a stream
	// opened with a list cursor replays the events announced after that list.
	seq           int
	eventLog      []loggedEvent
	pages         []Page
	listCalls     []ListCall
	claimCalls    []string
	blockedClaim  *blockedClaim
	streamCursors []string
	auth          []string
	// sessionTokens are the session tokens issued for each request, in order.
	sessionTokens map[string][]string
	// failClaimCalls makes release and fail answer 503.
	failClaimCalls bool
	// failTokenCalls makes the session token endpoint answer 503.
	failTokenCalls bool
	// failClaimOnce holds request IDs whose next claim answers 503.
	failClaimOnce map[string]bool
}

// New starts a fake for a pool with one service account key.
func New(t testing.TB, key, pool string) *Fake {
	f := &Fake{Key: key, Pool: pool, claims: map[string]liveClaim{}, connected: map[string]bool{}, failed: map[string]string{},
		failAttempts: map[string]int{}, releaseAttempts: map[string]int{}, released: map[string]int{}, claimsN: map[string]int{}, streams: map[int]*streamQueue{}, closing: make(chan struct{}),
		sessionTokens: map[string][]string{}}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.close)
	return f
}

func (f *Fake) close() {
	f.mu.Lock()
	if !f.isClosing() {
		close(f.closing)
		f.dropStreamsLocked()
	}
	f.mu.Unlock()

	f.Server.Close()
}

func (f *Fake) isClosing() bool {
	select {
	case <-f.closing:
		return true
	default:
		return false
	}
}

func (f *Fake) authorized(r *http.Request) bool {
	h := r.Header.Get("Authorization")
	f.mu.Lock()
	f.auth = append(f.auth, h)
	f.mu.Unlock()
	return h == "Basic "+base64.StdEncoding.EncodeToString([]byte(f.Key+":")) || h == "Bearer "+f.Key
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	if !f.authorized(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid API key"})
		return
	}
	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && path == "/v0/private-workers/pending-requests":
		if r.URL.Query().Get("pool") != f.Pool {
			writeJSON(w, http.StatusOK, map[string]any{"requests": []Request{}, "streamCursor": "c0"})
			return
		}
		f.mu.Lock()
		f.listCalls = append(f.listCalls, ListCall{PageToken: r.URL.Query().Get("pageToken"), At: time.Now()})
		call := len(f.listCalls) - 1
		var page Page
		if len(f.pages) > 0 {
			page, f.pages = f.pages[0], f.pages[1:]
		} else {
			page = Page{Requests: append([]Request{}, f.pending...), StreamCursor: streamCursorPrefix + strconv.Itoa(f.seq)}
		}
		f.mu.Unlock()
		if page.Delay > 0 {
			select {
			case <-time.After(page.Delay):
			case <-f.closing:
			case <-r.Context().Done():
			}
		}
		writeJSON(w, http.StatusOK, page)
		f.mu.Lock()
		f.listCalls[call].Served = time.Now()
		f.mu.Unlock()
	case r.Method == http.MethodGet && path == "/v0/private-workers/pending-requests/stream":
		f.stream(w, r)
	case r.Method == http.MethodPost && path == "/v0/private-workers/claim":
		var body struct {
			ID       string `json:"id"`
			WorkerID string `json:"workerId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ID == "" || body.WorkerID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
			return
		}
		f.mu.Lock()
		f.claimCalls = append(f.claimCalls, body.ID)
		block := f.blockedClaim
		if block != nil && block.id == body.ID {
			f.blockedClaim = nil
			f.mu.Unlock()
			select {
			case <-block.resume:
			case <-f.closing:
			case <-r.Context().Done():
				close(block.canceled)
				return
			}
			f.mu.Lock()
		}
		defer f.mu.Unlock()
		if f.isClosing() {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "server closing"})
			return
		}
		if f.failClaimOnce[body.ID] {
			delete(f.failClaimOnce, body.ID)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable"})
			return
		}
		if _, ok := f.claims[body.ID]; ok {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "already claimed"})
			return
		}
		idx := -1
		for i, p := range f.pending {
			if p.ID == body.ID {
				idx = i
			}
		}
		if idx < 0 {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such request"})
			return
		}
		f.claims[body.ID] = liveClaim{workerID: body.WorkerID, request: f.pending[idx]}
		f.pending = append(f.pending[:idx], f.pending[idx+1:]...)
		f.claimsN[body.ID]++
		f.broadcastLocked("claimed", map[string]string{"id": body.ID})
		writeJSON(w, http.StatusOK, map[string]string{"id": body.ID, "workerId": body.WorkerID})
	case r.Method == http.MethodPost && path == "/v0/private-workers/tokens":
		var body struct {
			ID       string `json:"id"`
			WorkerID string `json:"workerId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ID == "" || body.WorkerID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.failTokenCalls {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable"})
			return
		}
		claim, ok := f.claims[body.ID]
		if !ok || claim.workerID != body.WorkerID {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "no matching claim"})
			return
		}
		token := fmt.Sprintf("cursor-session-token-%s-%d", body.WorkerID, len(f.sessionTokens[body.ID])+1)
		f.sessionTokens[body.ID] = append(f.sessionTokens[body.ID], token)
		writeJSON(w, http.StatusOK, map[string]string{"id": body.ID, "workerId": body.WorkerID, "token": token})
	case r.Method == http.MethodPost && strings.HasPrefix(path, "/v0/private-workers/claims/"):
		rest := strings.TrimPrefix(path, "/v0/private-workers/claims/")
		id, action, _ := strings.Cut(rest, "/")
		f.mu.Lock()
		defer f.mu.Unlock()
		switch action {
		case "fail":
			f.failAttempts[id]++
		case "release":
			f.releaseAttempts[id]++
		}
		if f.failClaimCalls {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable"})
			return
		}
		claim, ok := f.claims[id]
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "no live claim"})
			return
		}
		worker := claim.workerID
		switch action {
		case "release":
			delete(f.claims, id)
			if !f.connected[worker] {
				f.pending = append(f.pending, claim.request)
			}
			f.released[id]++
			writeJSON(w, http.StatusOK, map[string]string{"id": id, "workerId": worker})
		case "fail":
			var body struct {
				Message string `json:"message"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Message == "" || len(body.Message) > 500 {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
				return
			}
			if f.connected[worker] {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Worker connected: the worker serves the turn"})
				return
			}
			delete(f.claims, id)
			f.failed[id] = body.Message
			writeJSON(w, http.StatusOK, map[string]string{"id": id, "workerId": worker})
		default:
			http.NotFound(w, r)
		}
	case r.Method == http.MethodGet && path == "/v0/private-workers":
		ids := strings.Split(r.URL.Query().Get("workerIds"), ",")
		f.mu.Lock()
		var workers []map[string]any
		var missing []string
		for _, id := range ids {
			if f.connected[id] {
				workers = append(workers, map[string]any{"workerId": id, "connectedAtMs": time.Now().UnixMilli(), "isInUse": false})
			} else {
				missing = append(missing, id)
			}
		}
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"workers": workers, "notFoundWorkerIds": missing, "observedAtMs": time.Now().UnixMilli()})
	default:
		http.NotFound(w, r)
	}
}

func (f *Fake) stream(w http.ResponseWriter, r *http.Request) {
	cursor := r.URL.Query().Get("cursor")
	f.mu.Lock()
	f.streamCursors = append(f.streamCursors, cursor)
	f.mu.Unlock()
	if cursor == "" || r.URL.Query().Get("pool") != f.Pool {
		writeJSON(w, http.StatusGone, map[string]string{"code": "cursor_expired"})
		return
	}
	f.mu.Lock()
	if f.isClosing() {
		f.mu.Unlock()
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "server closing"})
		return
	}
	q := newStreamQueue()
	id := f.nextID
	f.nextID++
	f.streams[id] = q
	// Take the backlog in the same critical section as the registration, so
	// no event is lost or delivered twice between replay and live streaming.
	backlog := f.replayLocked(cursor)
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.streams, id)
		f.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)
	fmt.Fprint(w, ": connected\n\n")
	if fl != nil {
		fl.Flush()
	}
	for _, msg := range backlog {
		fmt.Fprint(w, msg)
	}
	if fl != nil && len(backlog) > 0 {
		fl.Flush()
	}
	hb := time.NewTicker(50 * time.Millisecond)
	defer hb.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-q.wake:
			f.mu.Lock()
			msgs, closed := q.msgs, q.closed
			q.msgs = nil
			f.mu.Unlock()
			for _, msg := range msgs {
				fmt.Fprint(w, msg)
			}
			if closed {
				// The queue was drained above, so a dropped stream still
				// delivers every event announced before the drop.
				if fl != nil {
					fl.Flush()
				}
				return
			}
		case <-hb.C:
			fmt.Fprint(w, "event: heartbeat\ndata: {}\n\n")
		}
		if fl != nil {
			fl.Flush()
		}
	}
}

// replayLocked returns the logged events announced after the list that
// issued cursor. A cursor that the fake did not issue (a scripted page cursor)
// replays nothing, as before.
func (f *Fake) replayLocked(cursor string) []string {
	n, ok := strings.CutPrefix(cursor, streamCursorPrefix)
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

func (f *Fake) broadcastLocked(event string, v any) {
	b, _ := json.Marshal(v)
	f.nextID++
	f.seq++
	msg := fmt.Sprintf("event: %s\nid: ev-%d\ndata: %s\n\n", event, f.nextID, b)
	f.eventLog = append(f.eventLog, loggedEvent{seq: f.seq, msg: msg})
	// Queue the event for every open stream without a bound, so that a
	// subscriber that is slow to read still receives the complete sequence.
	// A test that needs a lost event announces it with announce=false.
	for _, q := range f.streams {
		q.pushLocked(msg)
	}
}

// AddRequest queues a pending request. With announce, open streams get a
// `created` event, and a stream opened later with the cursor of an earlier
// list replays it; without, only a list shows it (a dropped event).
func (f *Fake) AddRequest(id string, announce bool) Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := Request{ID: id, CreatedAtMs: time.Now().UnixMilli()}
	f.pending = append(f.pending, r)
	if announce {
		f.broadcastLocked("created", r)
	}
	return r
}

// SendRawToStreams writes a raw event-stream frame to every open stream.
// It lets watcher tests exercise malformed and boundary-sized SSE payloads.
// It returns the number of streams that queued the frame, which is every
// open stream.
func (f *Fake) SendRawToStreams(frame string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, q := range f.streams {
		q.pushLocked(frame)
	}
	return len(f.streams)
}

// HoldClaim blocks the next claim of id until resume closes, the caller
// cancels the HTTP request, or the fake closes. The returned channel closes
// when the handler observes client cancellation.
func (f *Fake) HoldClaim(id string, resume <-chan struct{}) <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	canceled := make(chan struct{})
	f.blockedClaim = &blockedClaim{id: id, resume: resume, canceled: canceled}
	return canceled
}

// FailClaimOnce makes the next claim of id answer 503, a transient error.
func (f *Fake) FailClaimOnce(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failClaimOnce == nil {
		f.failClaimOnce = make(map[string]bool)
	}
	f.failClaimOnce[id] = true
}

// Announce sends a `created` event for a request again (a duplicate).
func (f *Fake) Announce(id string, createdAtMs int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.broadcastLocked("created", Request{ID: id, CreatedAtMs: createdAtMs})
}

// DropStreams ends every open stream, as a network failure does.
func (f *Fake) DropStreams() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dropStreamsLocked()
}

func (f *Fake) dropStreamsLocked() {
	for id, q := range f.streams {
		q.closeLocked()
		delete(f.streams, id)
	}
}

// Streams returns the number of open streams.
func (f *Fake) Streams() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.streams)
}

// Lists returns the number of list calls of the pool.
func (f *Fake) Lists() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.listCalls)
}

// ScriptPages serves the given pages in order before returning to the
// normal pending list. It copies each page's Requests, so a later edit of the
// caller's slices does not change a scripted response. A nil Requests stays
// nil (JSON null) and an empty non-nil Requests stays empty (JSON []).
func (f *Fake) ScriptPages(pages ...Page) {
	cloned := slices.Clone(pages)
	for i := range cloned {
		cloned[i].Requests = slices.Clone(cloned[i].Requests)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pages = cloned
}

// WatchCalls returns pending-list calls, attempted claim IDs and stream
// cursors in the order they arrived at each endpoint.
func (f *Fake) WatchCalls() (lists []ListCall, claims, streams []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.listCalls), slices.Clone(f.claimCalls), slices.Clone(f.streamCursors)
}

// Claim returns the worker ID of the live claim of a request.
func (f *Fake) Claim(id string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	claim, ok := f.claims[id]
	return claim.workerID, ok
}

// ClaimCount returns how often a request was claimed.
func (f *Fake) ClaimCount(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.claimsN[id]
}

// Failed returns the fail message of a request.
func (f *Fake) Failed(id string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, ok := f.failed[id]
	return m, ok
}

// FailAttempts returns how often the fail endpoint was called for a request.
func (f *Fake) FailAttempts(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.failAttempts[id]
}

// ReleaseAttempts returns the number of release calls, including rejected calls.
func (f *Fake) ReleaseAttempts(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.releaseAttempts[id]
}

// Released returns how often the claim of a request was released.
func (f *Fake) Released(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.released[id]
}

// Connect marks a worker as connected, as a started `agent worker` is.
func (f *Fake) Connect(workerID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connected[workerID] = true
}

// Disconnect marks a worker as gone and frees its claim, as Cursor does
// when the worker exits after its idle release timeout.
func (f *Fake) Disconnect(workerID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.connected, workerID)
	for id, claim := range f.claims {
		if claim.workerID == workerID {
			delete(f.claims, id)
		}
	}
}

// FailClaimCalls makes release and fail answer 503 while on is true.
func (f *Fake) FailClaimCalls(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failClaimCalls = on
}

// FailTokenCalls makes the session token endpoint answer 503 while on is true.
func (f *Fake) FailTokenCalls(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failTokenCalls = on
}

// SessionTokens returns the session tokens issued for a request, in order.
func (f *Fake) SessionTokens(id string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sessionTokens[id])
}

// AuthHeaders returns every Authorization header that the fake received.
func (f *Fake) AuthHeaders() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.auth...)
}

// Reassign gives the entry id to another worker, as Cursor does when it
// offers a released entry again and another worker takes it.
func (f *Fake) Reassign(id, workerID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, p := range f.pending {
		if p.ID == id {
			f.claims[id] = liveClaim{workerID: workerID, request: p}
			f.pending = append(f.pending[:i], f.pending[i+1:]...)
			return
		}
	}
}
