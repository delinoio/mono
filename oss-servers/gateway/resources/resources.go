// SPDX-License-Identifier: Apache-2.0

// Package resources mediates provider-owned resources under an external
// transaction. Callers supply current grants on both sides of every attempt.
package resources

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
)

var (
	ErrUnavailable = errors.New("resource unavailable under current grants or route")
	ErrInvalid     = errors.New("invalid resource request or provider result")
	safeID         = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,256}$`)
)

type Kind string

const (
	File     Kind = "/v1/files"
	Batch    Kind = "/v1/batches"
	Video    Kind = "/api/v1/videos"
	Response Kind = "/v1/responses"
)

type VideoStatus string

const (
	Pending    VideoStatus = "pending"
	InProgress VideoStatus = "in_progress"
	Completed  VideoStatus = "completed"
	Failed     VideoStatus = "failed"
	Cancelled  VideoStatus = "cancelled"
	Expired    VideoStatus = "expired"
)

// Grant is supplied by the policy engine, never by the SDK. BaseURL is a
// trusted public origin, never copied from the request's Host header.
type Grant struct {
	Workspace, Key, BaseURL string
	Expires                 time.Time
}

type Record struct {
	Workspace, Key, Account, Upstream string
	Kind                              Kind
	Expires                           time.Time
	Status                            VideoStatus
	CancellationRequested             bool
	Metered                           bool `json:",omitempty"`
	OutputFile, ErrorFile             string
	// Input is set for a file that was uploaded as batch input. A batch can
	// only start from such a file, because it names the model to authorize.
	Input *metering.Batch `json:",omitempty"`
}

type State struct {
	Records map[string]Record
	// Cursors never grant access to the resource at the page boundary.
	Cursors map[string]Record
}

type Request struct {
	Path, Query, Account string
	Body                 []byte
	Managed              bool
	// Input holds the batch input facts of an upload, or of the file from
	// which a batch is created.
	Input          *metering.Batch
	method, id     string
	createdID      string
	deferred       bool
	finalReports   [][]byte
	workspace, key string
	kind           Kind
	refs, cursors  []string
	background     bool
	binary         bool
	subresource    bool
	referenceData  map[string]any
	upstreamIDs    []string
}

func newID(k Kind, now time.Time) string {
	// Video continuation clients validate this format before submitting the job.
	if k == Video {
		return fmt.Sprintf("gen-vid-%d-%s", now.Unix(), rand.Text()[:20])
	}
	var id [16]byte
	rand.Read(id[:])
	binary.BigEndian.PutUint64(id[:8], uint64(now.UnixMilli())<<16|uint64(0x7000|binary.BigEndian.Uint16(id[6:8])&0x0fff))
	id[8] = id[8]&0x3f | 0x80
	prefix := map[Kind]string{File: "file-", Batch: "batch_", Response: "resp_"}[k]
	return fmt.Sprintf("%s%x-%x-%x-%x-%x", prefix, id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

func expired(t, now time.Time) bool { return !t.IsZero() && !now.Before(t) }
func (g Grant) valid(now time.Time) bool {
	return g.Workspace != "" && g.Key != "" && !expired(g.Expires, now)
}
func (r Record) allowed(g Grant, now time.Time) bool {
	return g.valid(now) && r.Workspace == g.Workspace && r.Key == g.Key && !expired(r.Expires, now) && r.Status != Expired
}

func (s *State) Purge(now time.Time) {
	for id, cursor := range s.Cursors {
		if expired(cursor.Expires, now) {
			delete(s.Cursors, id)
		}
	}
	for id, r := range s.Records {
		if expired(r.Expires, now) || r.Status == Expired {
			delete(s.Records, id)
		}
	}
}

type Cancellation struct {
	ID                                string
	Requested, Unsupported, Confirmed bool
	Status                            VideoStatus
}

// CancelVideo records the request separately from the provider's outcome.
// The OpenRouter contract exposes polling but no cancellation operation.
// A request never reverses usage or implies that billing stopped.
func (s *State) CancelVideo(g Grant, id string, now time.Time) (Cancellation, error) {
	r, ok := s.Records[id]
	if !ok || r.Kind != Video || !r.allowed(g, now) {
		return Cancellation{}, ErrUnavailable
	}
	r.CancellationRequested = true
	s.Records[id] = r
	return Cancellation{ID: id, Requested: true, Unsupported: r.Status != Cancelled, Confirmed: r.Status == Cancelled, Status: r.Status}, nil
}

func (s *State) resolve(g Grant, q *Request, k Kind, id string, now time.Time) (string, error) {
	r, ok := s.Records[id]
	if !ok || r.Kind != k || !r.allowed(g, now) || (q.Account != "" && q.Account != r.Account) {
		return "", ErrUnavailable
	}
	q.Account = r.Account
	q.refs = append(q.refs, id)
	return r.Upstream, nil
}

func decode(body []byte) (map[string]any, error) {
	if !json.Valid(body) {
		return nil, ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	var data map[string]any
	if d.Decode(&data) != nil || data == nil {
		return nil, ErrInvalid
	}
	return data, nil
}

func referenceKind(name string) Kind {
	switch name {
	case "previous_response_id", "response_id":
		return Response
	case "file_id", "input_file_id", "output_file_id", "error_file_id":
		return File
	case "previous_job_id":
		return Video
	case "batch_id":
		return Batch
	}
	return ""
}

// inertField reports whether a field holds application-defined JSON in the
// protocol context of its object. Tool call arguments, function results and
// schemas belong to the application, so their property names are never
// provider references. parent is the field name that holds the object; array
// elements inherit the name of the field that holds the array.
func inertField(obj map[string]any, parent, name string) bool {
	switch name {
	case "metadata", "parameters", "schema", "arguments", "input_schema",
		"parametersJsonSchema", "parameters_json_schema",
		"responseSchema", "response_schema", "responseJsonSchema", "response_json_schema":
		return true
	case "input":
		// Anthropic tool call blocks carry the arguments of the call.
		switch obj["type"] {
		case "tool_use", "server_tool_use", "mcp_tool_use":
			return true
		}
	case "args":
		// Gemini functionCall.args.
		return parent == "functionCall" || parent == "function_call"
	case "response":
		// Gemini functionResponse.response is the function result and a
		// function declaration's response is the schema of that result.
		switch parent {
		case "functionResponse", "function_response", "functionDeclarations", "function_declarations":
			return true
		}
	}
	return false
}

// walkRefs visits typed reference fields only. Client metadata, tool
// schemas and tool call arguments are inert data and must survive
// forwarding unchanged.
func walkRefs(v any, visit func(Kind, string) (string, error)) error {
	return walkResponsesRefs(v, nil, visit)
}

// walkResponsesRefs is walkRefs for a provider result of the Responses API.
// The provider names the container that it created. The gateway records no
// container and rejects a request that names one, so a container_id grants
// nothing and stays unchanged. A container file citation also names a file in
// that container, which containerFile rewrites.
func walkResponsesRefs(v any, containerFile func(string) (string, error), visit func(Kind, string) (string, error)) error {
	return walkRefsIn(v, "", containerFile, func(k Kind, id string) (any, error) {
		return visit(k, id)
	})
}

// walkRefsIn treats v as a provider Responses result if containerFile is set.
func walkRefsIn(v any, parent string, containerFile func(string) (string, error), visit func(Kind, string) (any, error)) error {
	switch obj := v.(type) {
	case map[string]any:
		if obj["type"] == "item_reference" {
			// Individual output items have no independent grant. Use the
			// authorized previous_response_id instead.
			return ErrUnavailable
		}
		for name, val := range obj {
			if val == nil || inertField(obj, parent, name) {
				continue
			}
			switch name {
			case "vector_store_ids", "vector_store_id", "conversation_id":
				return ErrUnavailable
			case "container_id":
				if containerFile == nil {
					return ErrUnavailable
				}
				if _, ok := val.(string); !ok {
					return ErrInvalid
				}
				continue
			case "file_id":
				if containerFile != nil && obj["type"] == "container_file_citation" {
					id, ok := val.(string)
					if !ok {
						return ErrInvalid
					}
					repl, err := containerFile(id)
					if err != nil {
						return err
					}
					obj[name] = repl
					continue
				}
			case "file_ids":
				values, ok := val.([]any)
				if !ok {
					return ErrInvalid
				}
				for i, item := range values {
					id, ok := item.(string)
					if !ok {
						return ErrInvalid
					}
					repl, err := visit(File, id)
					if err != nil {
						return err
					}
					values[i] = repl
				}
				continue
			}
			if k := referenceKind(name); k != "" {
				id, ok := val.(string)
				if !ok {
					return ErrInvalid
				}
				repl, err := visit(k, id)
				if err != nil {
					return err
				}
				obj[name] = repl
			} else if err := walkRefsIn(val, name, containerFile, visit); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range obj {
			if err := walkRefsIn(item, parent, containerFile, visit); err != nil {
				return err
			}
		}
	}
	return nil
}

// authorizeResponses rejects client references to provider state that has no
// gateway grant. Provider results can also carry these IDs, so this check
// belongs in request validation.
func authorizeResponses(data map[string]any) error {
	switch conversation := data["conversation"].(type) {
	case string:
		if conversation != "" {
			return ErrUnavailable
		}
	case map[string]any:
		if id, _ := conversation["id"].(string); id != "" {
			return ErrUnavailable
		}
	}
	// Input items such as additional_tools and tool_search_output also
	// declare tools.
	declarations := []any{data["tools"]}
	input, _ := data["input"].([]any)
	for _, raw := range input {
		if item, ok := raw.(map[string]any); ok {
			// An item reference can omit its type or set it to null. An
			// inline message supplies both its role and its content.
			_, hasID := item["id"]
			if hasID && item["type"] == nil && (item["role"] == nil || item["content"] == nil) {
				return ErrUnavailable
			}
			declarations = append(declarations, item["tools"])
		}
	}
	for _, raw := range declarations {
		tools, _ := raw.([]any)
		for _, raw := range tools {
			tool, _ := raw.(map[string]any)
			// An object container, such as {"type":"auto"}, creates a new one.
			if _, named := tool["container"].(string); named && tool["type"] == "code_interpreter" {
				return ErrUnavailable
			}
		}
	}
	return nil
}

// ValidateBatchReferences checks a batch line's request body. Use the request
// rules for every line because its URL does not establish how the provider
// interprets the body. References cannot be authorized or rewritten in a file.
func ValidateBatchReferences(body []byte) error {
	data, err := decode(body)
	if err != nil {
		return err
	}
	if _, stored := data["prompt"].(map[string]any); stored {
		return ErrUnavailable
	}
	if err := authorizeResponses(data); err != nil {
		return err
	}
	return walkRefs(data, func(Kind, string) (string, error) {
		return "", ErrUnavailable
	})
}

type referenceIndex int

type bodyReference struct {
	kind Kind
	id   string
}

// ParsedRequest contains request facts and reference sites. It can be reused
// across admission passes. Its body and decoded data must stay immutable.
type ParsedRequest struct {
	method, path, query string
	kind                Kind
	body                []byte
	data                map[string]any
	inputFile           string
	background          bool
	refs                []bodyReference
	err, walkErr        error
}

func requestKind(path string) Kind {
	if path == "/api/v1/videos/models" || path == "/v1/responses/input_tokens" {
		return ""
	}
	for _, k := range []Kind{File, Batch, Video, Response} {
		if path == string(k) || strings.HasPrefix(path, string(k)+"/") {
			return k
		}
	}
	return ""
}

// ParseRequest collects the request facts without accessing installation
// state. Prepare reports its errors after checking the grant and path.
func ParseRequest(method, path, query string, body []byte) ParsedRequest {
	p := ParsedRequest{method: method, path: path, query: query, kind: requestKind(path), body: body}
	if p.kind == File || !bytes.HasPrefix(bytes.TrimSpace(body), []byte("{")) {
		return p
	}
	data, err := decode(body)
	if err != nil {
		p.err = err
		return p
	}
	if p.kind == Video && data["callback_url"] != nil {
		p.err = ErrInvalid
		return p
	}
	if path == string(Batch) {
		if data["input_file_id"] == nil {
			p.err = ErrInvalid
			return p
		}
		p.inputFile, _ = data["input_file_id"].(string)
	}
	if path == string(Response) || path == "/v1/responses/input_tokens" {
		if p.err = authorizeResponses(data); p.err != nil {
			return p
		}
		p.background, _ = data["background"].(bool)
	}
	p.walkErr = walkRefsIn(data, "", nil, func(k Kind, id string) (any, error) {
		index := referenceIndex(len(p.refs))
		p.refs = append(p.refs, bodyReference{kind: k, id: id})
		return index, nil
	})
	if len(p.refs) > 0 {
		p.data = data
	}
	return p
}

// Prepare authorizes each path, pagination cursor and recorded body reference.
// The returned Account, when present, is a required routing constraint.
func (s *State) Prepare(g Grant, p ParsedRequest, now time.Time) (Request, error) {
	if !g.valid(now) {
		return Request{}, ErrUnavailable
	}
	path, query, method := p.path, p.query, p.method
	q := Request{Path: path, Query: query, Body: p.body, method: method, workspace: g.Workspace, key: g.Key, kind: p.kind}
	if k := q.kind; k != "" {
		q.Managed = true
		if path != string(k) {
			id, sub, _ := strings.Cut(strings.TrimPrefix(path, string(k)+"/"), "/")
			upstream, err := s.resolve(g, &q, k, id, now)
			if err != nil {
				return Request{}, err
			}
			q.id = id
			q.Path = string(k) + "/" + upstream
			if sub != "" {
				switch {
				case sub == "content" && (k == File || k == Video):
					q.binary = true
					if k == Video && s.Records[id].Status != Completed {
						return Request{}, ErrUnavailable
					}
				case sub == "cancel" && (k == Batch || k == Response), sub == "input_items" && k == Response:
				default:
					return Request{}, ErrInvalid
				}
				q.subresource = true
				q.Path += "/" + sub
			}
		} else if method == http.MethodGet && (k == Batch || k == File) {
			vals, err := url.ParseQuery(query)
			if err != nil {
				return Request{}, ErrInvalid
			}
			for _, key := range []string{"before", "after"} {
				if ids, ok := vals[key]; ok {
					if len(ids) != 1 {
						return Request{}, ErrInvalid
					}
					if cursor, found := s.Cursors[ids[0]]; found {
						if !cursor.allowed(g, now) || cursor.Kind != k || q.Account != "" && q.Account != cursor.Account {
							return Request{}, ErrUnavailable
						}
						q.Account = cursor.Account
						q.cursors = append(q.cursors, ids[0])
						vals.Set(key, cursor.Upstream)
						q.Query = vals.Encode()
						continue
					}
					upstream, err := s.resolve(g, &q, k, ids[0], now)
					if err != nil {
						return Request{}, err
					}
					vals.Set(key, upstream)
					q.Query = vals.Encode()
				}
			}
		}
	}
	if p.err != nil {
		return Request{}, p.err
	}
	q.background = p.background
	q.referenceData = p.data
	q.upstreamIDs = make([]string, 0, len(p.refs))
	for _, ref := range p.refs {
		if ref.kind == Video && s.Records[ref.id].Status != Completed {
			return Request{}, ErrUnavailable
		}
		upstream, err := s.resolve(g, &q, ref.kind, ref.id, now)
		if err != nil {
			return Request{}, err
		}
		q.upstreamIDs = append(q.upstreamIDs, upstream)
	}
	// Earlier references can fail authorization before the walk reaches
	// a malformed field, for example in a file_ids array.
	if p.walkErr != nil {
		return Request{}, p.walkErr
	}
	if p.inputFile != "" {
		q.Input = s.Records[p.inputFile].Input
	}
	return q, nil
}

// UpstreamBody applies the resolved identifiers after the transaction.
func (q Request) UpstreamBody() ([]byte, error) {
	if len(q.upstreamIDs) == 0 {
		return q.Body, nil
	}
	data, _ := replaceReferences(q.referenceData, q.upstreamIDs)
	body, err := json.Marshal(data)
	if err != nil {
		return nil, ErrInvalid
	}
	return body, nil
}

// Copy only containers that hold a replacement. Other parts of the decoded
// body can be shared with later attempts because marshaling only reads them.
func replaceReferences(v any, ids []string) (any, bool) {
	switch v := v.(type) {
	case referenceIndex:
		return ids[v], true
	case map[string]any:
		var cloned map[string]any
		for name, child := range v {
			if replacement, changed := replaceReferences(child, ids); changed {
				if cloned == nil {
					cloned = maps.Clone(v)
				}
				cloned[name] = replacement
			}
		}
		if cloned != nil {
			return cloned, true
		}
	case []any:
		var cloned []any
		for i, child := range v {
			if replacement, changed := replaceReferences(child, ids); changed {
				if cloned == nil {
					cloned = slices.Clone(v)
				}
				cloned[i] = replacement
			}
		}
		if cloned != nil {
			return cloned, true
		}
	}
	return v, false
}

// CreatesBatch reports whether q starts a batch.
func (q Request) CreatesBatch() bool {
	return q.kind == Batch && q.id == "" && q.method == http.MethodPost
}

// ReadsBatch reports whether q reports or cancels existing batches.
func (q Request) ReadsBatch() bool { return q.kind == Batch && !q.CreatesBatch() }

// UploadsBatchInput reports whether q uploads a file with the batch purpose.
func (q Request) UploadsBatchInput() bool {
	return q.kind == File && q.id == "" && q.method == http.MethodPost && q.Input != nil
}

// UsageMode tells settlement whether the operation can produce provider usage.
type UsageMode uint8

const (
	UsageNormal UsageMode = iota
	UsageNone
	UsageReportedOnly
)

func (q Request) UsageMode() UsageMode {
	switch {
	case q.binary, q.ReadsBatch(), q.UploadsBatchInput(), q.kind == File && q.method != http.MethodPost:
		return UsageNone
	case q.id != "" && (q.kind == Response || q.kind == Video):
		if q.method == http.MethodDelete || strings.HasSuffix(q.Path, "/input_items") {
			return UsageNone
		}
		return UsageReportedOnly
	default:
		return UsageNormal
	}
}

// ResponseID returns the handle for a Responses operation that can report usage.
func (q Request) ResponseID() string {
	if q.kind != Response || q.UsageMode() == UsageNone {
		return ""
	}
	if q.id != "" {
		return q.id
	}
	return q.createdID
}

// ReportsResponseUsage identifies a retrieval or cancellation that can report
// usage for a stored response.
func (q Request) ReportsResponseUsage() bool {
	return q.kind == Response && q.UsageMode() == UsageReportedOnly
}

// CreatesDeferredResponse reports whether a creation is for background work.
func (q Request) CreatesDeferredResponse() bool {
	return q.deferred || q.background && q.kind == Response && q.id == "" && q.method == http.MethodPost
}

// FinalResponseReports returns the verified terminal response objects from the
// latest Response call for a background create, retrieval or cancellation.
func (q Request) FinalResponseReports() [][]byte { return q.finalReports }

// ClaimUsage assigns billing for a response or video to one request. Call
// within the write transaction that records the usage or binds it to its create.
// A read transaction can test a claim on its disposable snapshot.
func (s *State) ClaimUsage(q Request, account string) bool {
	id := q.createdID
	if q.UsageMode() == UsageReportedOnly {
		id = q.id
	}
	if id == "" {
		return true
	}
	r, ok := s.Records[id]
	if !ok || r.Metered || r.Kind != q.kind || r.Account != account || r.Workspace != q.workspace || r.Key != q.key {
		return false
	}
	r.Metered = true
	s.Records[id] = r
	return true
}

// Revalidate rechecks every grant that Prepare resolved for q, immediately
// before dispatch. Prepare captured upstream identifiers under an earlier
// transaction; a referenced record or pagination cursor may since have
// expired or been removed, and the provider must not receive those
// identifiers. account is the provider account selected for dispatch and
// must satisfy the account constraint that the references imposed.
func (s *State) Revalidate(g Grant, q Request, account string, now time.Time) error {
	if q.Account != "" && q.Account != account {
		return ErrUnavailable
	}
	check := func(r Record, ok bool) error {
		if !ok || !r.allowed(g, now) || r.Account != account {
			return ErrUnavailable
		}
		return nil
	}
	for _, id := range q.refs {
		r, ok := s.Records[id]
		if err := check(r, ok); err != nil {
			return err
		}
	}
	for _, id := range q.cursors {
		r, ok := s.Cursors[id]
		if err := check(r, ok); err != nil {
			return err
		}
	}
	return nil
}

// Unavailable retires a direct mapping after its provider confirms it is
// gone. A failure on a subresource does not establish that its parent is gone.
func (s *State) Unavailable(q Request, account string, status int) {
	if q.id != "" && !q.subresource && q.Account == account &&
		(q.method == http.MethodGet || q.method == http.MethodDelete) &&
		(status == http.StatusNotFound || status == http.StatusGone) {
		delete(s.Records, q.id)
	}
}
