// SPDX-License-Identifier: Apache-2.0

package resources

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

func earliest(a, b time.Time) time.Time {
	if a.IsZero() || (!b.IsZero() && b.Before(a)) {
		return b
	}
	return a
}

// identity names one provider resource. State holds at most one record for
// each identity, because only proxy adds records and it looks the identity up
// first.
type identity struct {
	account  string
	kind     Kind
	upstream string
}

// An index of all records costs about as much to build as ten scans of them.
// One Response call scans for up to this many identities before it builds one,
// so that a small result, such as one stream event, does not pay for it.
const maxRecordScans = 8

// stateRewriter rewrites the provider results of one Response call, which runs
// in one state transaction. Its lookup data is not part of State, so it is never
// stored and cannot become stale in a later transaction.
type stateRewriter struct {
	*State
	// handles holds the record handle of each identity that this call found or
	// granted. It holds every identity when indexed is true.
	handles      map[identity]string
	indexed      bool
	scans        int
	createdID    string
	deferred     bool
	finalReports [][]byte
	changed      bool
}

type responseStatus string

const (
	responseQueued     responseStatus = "queued"
	responseInProgress responseStatus = "in_progress"
	responseCompleted  responseStatus = "completed"
	responseIncomplete responseStatus = "incomplete"
	responseCancelled  responseStatus = "cancelled"
	responseFailed     responseStatus = "failed"
)

func (s *stateRewriter) remember(of identity, id string) {
	if s.handles == nil {
		s.handles = make(map[identity]string)
	}
	s.handles[of] = id
}

func (s *stateRewriter) find(want identity) (string, Record, bool) {
	if id, ok := s.handles[want]; ok {
		// Read the record from State: it can change or be deleted after the
		// first lookup.
		r, ok := s.Records[id]
		return id, r, ok
	}
	if s.indexed {
		return "", Record{}, false
	}
	if s.scans < maxRecordScans {
		s.scans++
		for id, r := range s.Records {
			if r.Account == want.account && r.Kind == want.kind && r.Upstream == want.upstream {
				s.remember(want, id)
				return id, r, true
			}
		}
		return "", Record{}, false
	}
	s.handles = make(map[identity]string, len(s.Records))
	for id, r := range s.Records {
		s.handles[identity{r.Account, r.Kind, r.Upstream}] = id
	}
	s.indexed = true
	return s.find(want)
}

// The provider account alone never authorizes a result, including list items.
// New grants originate only from creation and trusted derived output fields.
func (s *stateRewriter) proxy(g Grant, account string, k Kind, upstream string, create bool, now time.Time) (string, error) {
	if !safeID.MatchString(upstream) {
		return "", ErrInvalid
	}
	want := identity{account, k, upstream}
	if id, r, ok := s.find(want); ok {
		if !r.allowed(g, now) {
			return "", ErrUnavailable
		}
		return id, nil
	}
	if !create {
		return "", ErrUnavailable
	}
	if s.Records == nil {
		s.Records = make(map[string]Record)
	}
	id := newID(k, now)
	s.Records[id] = Record{Workspace: g.Workspace, Key: g.Key, Account: account, Kind: k, Upstream: upstream, Expires: g.Expires}
	s.changed = true
	s.remember(want, id)
	return id, nil
}

// references rewrites the references in a provider result of q to the handles
// of g. It grants nothing.
func (s *stateRewriter) references(g Grant, q Request, account string, data map[string]any, now time.Time) error {
	visit := func(k Kind, upstream string) (string, error) {
		return s.proxy(g, account, k, upstream, false, now)
	}
	if q.kind != Response {
		return walkRefs(data, visit)
	}
	return walkResponsesRefs(data, func(upstream string) (string, error) {
		// A file that the provider wrote in a container has no record. A
		// citation of a file with a record follows the grant of that record.
		if _, _, ok := s.find(identity{account, File, upstream}); !ok {
			return upstream, nil
		}
		return visit(File, upstream)
	}, visit)
}

func videoLinks(data map[string]any, base, id string) error {
	path := strings.TrimRight(base, "/") + string(Video) + "/" + id
	data["polling_url"] = path
	if data["generation_id"] != nil {
		data["generation_id"] = id
	}
	for _, name := range []string{"unsigned_urls", "urls"} {
		if data[name] == nil {
			continue
		}
		links, ok := data[name].([]any)
		if !ok {
			return ErrInvalid
		}
		for i := range links {
			links[i] = fmt.Sprintf("%s/content?index=%d", path, i)
		}
	}
	return nil
}

func (s *stateRewriter) item(g Grant, q Request, account string, data map[string]any, now time.Time) error {
	upstream, _ := data["id"].(string)
	create := q.id == "" && q.method == http.MethodPost
	if id := cmp.Or(s.createdID, q.createdID); create && q.background && id != "" && s.Records[id].Upstream != upstream {
		// A background create binds one response handle to its reservation.
		return ErrUnavailable
	}
	id, err := s.proxy(g, account, q.kind, upstream, create, now)
	if err != nil {
		return err
	}
	if q.id != "" && id != q.id {
		return ErrUnavailable
	}
	original := s.Records[id]
	r := original
	if create && q.kind == File {
		r.Input = q.Input
	}
	data["id"] = id
	if q.method == http.MethodDelete && data["deleted"] == true {
		delete(s.Records, id)
		s.changed = true
		return nil
	}
	r.Expires = earliest(r.Expires, g.Expires)
	if raw := data["expires_at"]; raw != nil {
		stamp, ok := raw.(json.Number)
		if !ok {
			return ErrInvalid
		}
		seconds, err := strconv.ParseInt(string(stamp), 10, 64)
		if err != nil {
			return ErrInvalid
		}
		// A batch's expires_at is its processing deadline. The batch can
		// still report results and usage after that deadline.
		if q.kind != Batch {
			r.Expires = earliest(r.Expires, time.Unix(seconds, 0))
		}
	}
	if q.kind == Video {
		status, _ := data["status"].(string)
		r.Status = VideoStatus(status)
		switch r.Status {
		case Pending, InProgress, Completed, Failed, Cancelled, Expired:
		default:
			return ErrInvalid
		}
		if err := videoLinks(data, g.BaseURL, id); err != nil {
			return err
		}
	}
	if expired(r.Expires, now) && r.Status != Expired {
		return ErrUnavailable
	}
	if q.kind == Batch {
		// A historical input can disappear independently of the batch.
		// Only creation requires an active input grant.
		if !create && data["input_file_id"] != nil {
			file, _ := data["input_file_id"].(string)
			if _, err := s.proxy(g, account, File, file, false, now); err == ErrUnavailable {
				data["input_file_id"] = nil
			} else if err != nil {
				return err
			}
		}
		// A batch may grant its derived outputs exactly once. A stale poll
		// must not restore a file that was deleted or expired in the meantime.
		for name, output := range map[string]*string{"output_file_id": &r.OutputFile, "error_file_id": &r.ErrorFile} {
			if data[name] == nil {
				continue
			}
			file, _ := data[name].(string)
			if *output != "" {
				old, ok := s.Records[*output]
				if !ok || !old.allowed(g, now) {
					data[name] = nil
					continue
				}
				if file != old.Upstream {
					return ErrUnavailable
				}
			} else {
				*output, err = s.proxy(g, account, File, file, true, now)
				if err != nil {
					return err
				}
			}
		}
	}
	if r != original {
		s.Records[id] = r
		s.changed = true
	}
	if create && (q.kind == Response || q.kind == Video) {
		s.createdID = id
	}
	if create && q.kind == Response {
		status, _ := data["status"].(string)
		s.deferred = responseStatus(status) == responseQueued || responseStatus(status) == responseInProgress || q.background
	}
	return s.references(g, q, account, data, now)
}

func (s *stateRewriter) list(g Grant, q Request, account string, data map[string]any, now time.Time) error {
	rows, ok := data["data"].([]any)
	if !ok {
		return ErrInvalid
	}
	visible := make([]any, 0, len(rows))
	var first, last any
	var boundary string
	for _, row := range rows {
		item, ok := row.(map[string]any)
		if !ok {
			return ErrInvalid
		}
		boundary, _ = item["id"].(string)
		if err := s.item(g, q, account, item, now); err != nil {
			if err == ErrUnavailable {
				continue
			}
			return err
		}
		if first == nil {
			first = item["id"]
		}
		last = item["id"]
		visible = append(visible, item)
	}
	// A fully filtered page can precede visible results. Keep its boundary
	// separate from resource grants and never expose the provider's ID.
	more := data["has_more"] == true
	if more && last == nil {
		if !safeID.MatchString(boundary) {
			return ErrInvalid
		}
		if s.Cursors == nil {
			s.Cursors = make(map[string]Record)
		}
		id := newID(q.kind, now)
		s.Cursors[id] = Record{Workspace: g.Workspace, Key: g.Key, Account: account, Kind: q.kind, Upstream: boundary, Expires: earliest(g.Expires, now.Add(15*time.Minute))}
		s.changed = true
		last = id
	}
	clear(data)
	data["data"] = visible
	data["object"] = "list"
	data["first_id"] = first
	data["last_id"] = last
	data["has_more"] = more
	return nil
}

func (s *stateRewriter) responseItem(g Grant, q Request, account string, data map[string]any, now time.Time, final bool) error {
	if q.kind == Response && final && !matchesResponseID(data["response_id"], data["id"]) {
		return ErrUnavailable
	}
	if id := data["id"]; final && q.CreatesDeferredResponse() && (id == nil || id == "") {
		// The create can report usage without granting a handle.
		return s.references(g, q, account, data, now)
	}
	return s.item(g, q, account, data, now)
}

func terminalResponseStatus(status any) responseStatus {
	switch status {
	case string(responseCompleted):
		return responseCompleted
	case string(responseIncomplete):
		return responseIncomplete
	case string(responseCancelled):
		return responseCancelled
	case string(responseFailed):
		return responseFailed
	}
	return ""
}

func matchesResponseEvent(name, kind string) bool {
	return name == "" || name == "message" || name == kind
}

func matchesResponseStatus(data map[string]any, status responseStatus) bool {
	reported, present := data["status"]
	return !present || reported == string(status)
}

func matchesResponseID(id, expected any) bool {
	if id == nil || id == "" {
		return true
	}
	value, ok := id.(string)
	return ok && expected == value
}

// Response events normally wrap the response object. Some compatible create
// streams put terminal fields directly on the event. In both cases only the
// object checked by responseItem can report usage.
func (s *stateRewriter) responseEvent(g Grant, q Request, account string, data map[string]any, event string, now time.Time) (map[string]any, error) {
	kind, _ := data["type"].(string)
	var status responseStatus
	if name, ok := strings.CutPrefix(kind, "response."); ok {
		status = terminalResponseStatus(name)
	}
	obj, nested := data["response"].(map[string]any)
	if !nested {
		if !q.CreatesDeferredResponse() || data["response"] != nil || status == "" {
			return nil, s.references(g, q, account, data, now)
		}
		obj = data
	}
	final := status != "" && matchesResponseEvent(event, kind) && matchesResponseStatus(obj, status) && matchesResponseStatus(data, status)
	if !nested && !final {
		return nil, s.references(g, q, account, data, now)
	}
	if status != "" && nested {
		for _, field := range []string{"id", "response_id"} {
			if !matchesResponseID(data[field], obj["id"]) {
				return nil, ErrUnavailable
			}
		}
	}
	if err := s.responseItem(g, q, account, obj, now, final); err != nil {
		return nil, err
	}
	if nested {
		if status != "" && data["id"] != nil && data["id"] != "" {
			data["id"] = obj["id"]
		}
		delete(data, "response")
		err := s.references(g, q, account, data, now)
		data["response"] = obj
		if err != nil {
			return nil, err
		}
	}
	if final {
		return obj, nil
	}
	return nil, nil
}

func (s *stateRewriter) rewrite(g Grant, q Request, account string, body []byte, event string, now time.Time) ([]byte, error) {
	data, err := decode(body)
	if err != nil {
		return nil, err
	}
	var report map[string]any
	switch {
	case q.method == http.MethodGet && q.id == "" && (q.kind == File || q.kind == Batch):
		err = s.list(g, q, account, data, now)
	case q.kind == Response && strings.HasSuffix(q.Path, "/input_items"):
		err = s.references(g, q, account, data, now)
	case q.kind == Response && data["type"] != nil:
		report, err = s.responseEvent(g, q, account, data, event, now)
	default:
		status := terminalResponseStatus(data["status"])
		final := status != "" && matchesResponseEvent(event, "response."+string(status))
		err = s.responseItem(g, q, account, data, now, final)
		if final {
			report = data
		}
	}
	if err != nil {
		return nil, err
	}
	if report != nil && (q.ReportsResponseUsage() || q.CreatesDeferredResponse()) {
		if object, hasObject := report["object"]; !hasObject || object == "response" {
			verified, err := json.Marshal(report)
			if err != nil {
				return nil, err
			}
			s.finalReports = append(s.finalReports, verified)
		}
	}
	return json.Marshal(data)
}

// Bound reports whether a response to q depends on resource grants: either
// q targets a managed endpoint, or Prepare resolved a reference in its body,
// such as a file_id in a chat completion. Callers must pass every response
// to such a request through Response.
func (q Request) Bound() bool {
	return q.Managed || len(q.refs) > 0 || len(q.cursors) > 0
}

// Response runs before releasing a successful JSON body, binary chunk or
// complete SSE event. It reports whether it changed any record or cursor.
// Commit those changes before forwarding the bytes.
// Pass the same request to settlement so a streamed usage report can use the
// newly granted handle even though the report still has the upstream ID.
// Discard changes to State on error along with the rest of the transaction.
func (s *State) Response(g Grant, q *Request, account string, body []byte, now time.Time) ([]byte, bool, error) {
	if !q.Bound() {
		return body, false, nil
	}
	// A reference can expire or be deleted while inference is in flight.
	// Recheck the grant, account and every resolved reference before
	// releasing any result, including unmanaged passthrough responses.
	if !g.valid(now) || q.workspace != g.Workspace || q.key != g.Key || account == "" || (q.Account != "" && account != q.Account) {
		return nil, false, ErrUnavailable
	}
	for _, id := range q.cursors {
		if c, ok := s.Cursors[id]; !ok || !c.allowed(g, now) || c.Account != account || c.Kind != q.kind {
			return nil, false, ErrUnavailable
		}
	}
	for _, id := range q.refs {
		r, ok := s.Records[id]
		if !ok || !r.allowed(g, now) || r.Account != account {
			return nil, false, ErrUnavailable
		}
	}
	if !q.Managed || q.binary {
		return body, false, nil
	}
	rewriter := &stateRewriter{State: s}
	var rewritten []byte
	var err error
	if q.kind != Response || bytes.HasPrefix(bytes.TrimSpace(body), []byte("{")) {
		rewritten, err = rewriter.rewrite(g, *q, account, body, "", now)
		if err == nil {
			q.deferred = rewriter.deferred
		}
	} else {
		rewritten, err = rewriter.rewriteStream(g, *q, account, body, now)
	}
	q.finalReports = nil
	if err == nil {
		q.finalReports = rewriter.finalReports
	}
	if err == nil && rewriter.createdID != "" {
		q.createdID = rewriter.createdID
		q.deferred = q.deferred || q.background
	}
	return rewritten, rewriter.changed, err
}

// rewriteStream rewrites each complete SSE event in body. One event can split
// its JSON payload across several data fields, which SSE joins with LF. Join
// them before rewriting, as the guard does, and emit the result as one data
// field in place of the first one. Other fields, comments and line endings
// stay unchanged.
func (s *stateRewriter) rewriteStream(g Grant, q Request, account string, body []byte, now time.Time) ([]byte, error) {
	lines := bytes.Split(body, []byte("\n"))
	out := make([][]byte, 0, len(lines))
	start := 0
	for i := 0; i <= len(lines); i++ {
		if i < len(lines) && len(bytes.TrimSuffix(lines[i], []byte("\r"))) > 0 {
			continue
		}
		event, err := s.rewriteEvent(g, q, account, lines[start:i], now)
		if err != nil {
			return nil, err
		}
		out = append(out, event...)
		if i < len(lines) {
			out = append(out, lines[i])
		}
		start = i + 1
	}
	return bytes.Join(out, []byte("\n")), nil
}

// rewriteEvent rewrites the lines of one SSE event without its blank
// delimiter line.
func (s *stateRewriter) rewriteEvent(g Grant, q Request, account string, event [][]byte, now time.Time) ([][]byte, error) {
	var data []int
	var parts [][]byte
	var eventName string
	for i, raw := range event {
		name, value, _ := bytes.Cut(bytes.TrimSuffix(raw, []byte("\r")), []byte(":"))
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(name) {
		case "data":
			data = append(data, i)
			parts = append(parts, value)
		case "event":
			eventName = string(value)
		}
	}
	value := bytes.TrimSpace(bytes.Join(parts, []byte("\n")))
	if len(value) == 0 || bytes.Equal(value, []byte("[DONE]")) {
		return event, nil
	}
	payload, err := s.rewrite(g, q, account, value, eventName, now)
	if err != nil {
		return nil, err
	}
	line := append([]byte("data: "), payload...)
	if bytes.HasSuffix(event[data[0]], []byte("\r")) {
		line = append(line, '\r')
	}
	out := make([][]byte, 0, len(event)-len(data)+1)
	for i, raw := range event {
		switch {
		case i == data[0]:
			out = append(out, line)
		case !slices.Contains(data, i):
			out = append(out, raw)
		}
	}
	return out, nil
}
