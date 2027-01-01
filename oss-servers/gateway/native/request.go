// SPDX-License-Identifier: Apache-2.0

// Package native handles one provider attempt. Authorization, settlement,
// resource ownership and retry decisions belong to the caller.
package native

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
)

type Request struct {
	Method, Path, Query, ContentType, Model, Operation, ResourceID string
	Body                                                           []byte
	Stream, Tools, Structured, Images, Reasoning                   bool
	MaxTokens                                                      int64
	// AudioOutput reports that the request can make the model answer with
	// audio, which no content policy can inspect.
	AudioOutput bool
	// session is the conversation that the body names. Read it with Session.
	session string
	// BatchInput is the work that an uploaded batch input file asks the
	// provider to run. Parse sets it for an upload with the batch purpose.
	BatchInput *metering.Batch
	// Workload is the input of the batch that this request creates. The caller
	// takes it from the authorized input file, because the body names no model.
	Workload *metering.Batch
}

var ErrInvalid = errors.New("invalid or unsupported request")

// Token accepts the conventions used by native clients. Reject ambiguous
// credentials rather than letting different layers select different identities.
// Claude Code sends the output of its apiKeyHelper in both the Authorization
// and the X-Api-Key header, so equal credentials are not ambiguous.
func Token(r *http.Request) string {
	var keys []string
	for _, v := range r.Header.Values("Authorization") {
		scheme, key, ok := strings.Cut(v, " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") {
			return ""
		}
		keys = append(keys, key)
	}
	keys = append(keys, r.Header.Values("X-Api-Key")...)
	keys = append(keys, r.Header.Values("X-Goog-Api-Key")...)
	values, _ := queryValues(r.URL.Path, r.URL.RawQuery)
	keys = append(keys, values["key"]...)
	if r.URL.Path == "/v1/realtime" {
		for _, protocol := range strings.Split(r.Header.Get("Sec-WebSocket-Protocol"), ",") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(protocol), "openai-insecure-api-key."); ok {
				keys = append(keys, v)
			}
		}
	}
	for i := range keys {
		keys[i] = strings.TrimSpace(keys[i])
	}
	if keys = slices.Compact(keys); len(keys) != 1 {
		return ""
	}
	return keys[0]
}

var (
	geminiVersions = []string{"v1", "v1beta"}
	geminiMethods  = []string{"generateContent", "streamGenerateContent", "countTokens", "embedContent", "batchEmbedContents", "predict"}
	gemini         = regexp.MustCompile(`^/(` + strings.Join(geminiVersions, "|") + `)/models/([A-Za-z0-9_-][A-Za-z0-9_.-]*):(` + strings.Join(geminiMethods, "|") + `)$`)
	resource       = regexp.MustCompile(`^(/v1/(?:responses|models|batches|files)|/api/v1/videos)/([A-Za-z0-9_-][A-Za-z0-9_.-]*)(/content|/cancel|/input_items)?$`)
)

var fixedOperations = []string{
	"GET /v1/models", "GET /v1/files", "GET /v1/batches", "GET /api/v1/videos/models",
	"POST /v1/chat/completions", "POST /v1/responses", "POST /v1/responses/input_tokens", "POST /v1/embeddings",
	"POST /v1/messages", "POST /v1/messages/count_tokens", "POST /v1/images/generations", "POST /v1/images/edits",
	"POST /v1/audio/speech", "POST /v1/audio/transcriptions", "POST /v1/files", "POST /v1/batches",
	"POST /api/v1/videos", "POST /v1/rerank", "POST /v1/moderations", "POST /v1/ocr", "POST /v1/search", "GET /v1/realtime",
}
var resourceOperations = []string{
	"GET /v1/models/{id}", "GET /v1/responses/{id}", "GET /v1/responses/{id}/input_items", "DELETE /v1/responses/{id}", "POST /v1/responses/{id}/cancel",
	"GET /v1/files/{id}", "GET /v1/files/{id}/content", "DELETE /v1/files/{id}", "GET /v1/batches/{id}", "POST /v1/batches/{id}/cancel",
	"GET /api/v1/videos/{id}", "GET /api/v1/videos/{id}/content",
}

// Operations returns the method and path patterns used by the native classifier.
// Release verification needs separate evidence for each supported operation.
func Operations() []string {
	ops := slices.Concat(fixedOperations, resourceOperations)
	for _, version := range geminiVersions {
		for _, method := range geminiMethods {
			ops = append(ops, "POST /"+version+"/models/{model}:"+method)
		}
	}
	slices.Sort(ops)
	return ops
}

// StartsInference reports whether a supported operation submits model work.
// In particular, a Realtime session starts with GET and cancellation uses POST.
func StartsInference(method, path string) bool {
	q := Request{Method: method, Path: path}
	if !q.classify() {
		return false
	}
	switch q.Operation {
	case "/v1/chat/completions", "/v1/responses", "/v1/embeddings", "/v1/messages",
		"/v1/images/generations", "/v1/images/edits", "/v1/audio/speech", "/v1/audio/transcriptions",
		"/v1/batches", "/api/v1/videos", "/v1/rerank", "/v1/moderations", "/v1/ocr", "/v1/search", "/v1/realtime":
		return true
	}
	if _, method, ok := strings.Cut(q.Operation, ":"); ok {
		switch method {
		case "generateContent", "streamGenerateContent", "embedContent", "batchEmbedContents", "predict":
			return true
		}
	}
	return false
}

// Classify before using an upstream URL. In particular do not turn an unknown
// path into a credentialed request to an arbitrary provider endpoint.
func (q *Request) classify() bool {
	q.Operation = q.Path
	if slices.Contains(fixedOperations, q.Method+" "+q.Path) {
		q.Stream = q.Path == "/v1/realtime"
		return true
	}
	if p := gemini.FindStringSubmatch(q.Path); p != nil {
		q.Operation = "/" + p[1] + "/models/{model}:" + p[3]
		q.Model = p[2]
		q.Stream = p[3] == "streamGenerateContent"
		return q.Method == "POST"
	}
	if p := resource.FindStringSubmatch(q.Path); p != nil {
		if p[2] == "input_tokens" && p[1] == "/v1/responses" || p[2] == "models" && p[1] == "/api/v1/videos" {
			return false
		}
		q.Operation = p[1] + "/{id}" + p[3]
		q.ResourceID = p[2]
		return slices.Contains(resourceOperations, q.Method+" "+q.Operation)
	}
	return false
}

// queryValues parses a native request query with the standard rules, except
// that a Gemini alt or $alt value can contain the raw semicolon of
// json;enum-encoding=int, which Google REST clients send and url.ParseQuery
// refuses. Other paths and parameters keep the standard parse rules.
func queryValues(path, raw string) (url.Values, error) {
	if !gemini.MatchString(path) || !strings.Contains(raw, ";") {
		return url.ParseQuery(raw)
	}
	values := url.Values{}
	var firstErr error
	for _, pair := range strings.Split(raw, "&") {
		if pair == "" {
			continue
		}
		key, value, _ := strings.Cut(pair, "=")
		decodedKey, err := url.QueryUnescape(key)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if strings.Contains(value, ";") && (decodedKey == "alt" || decodedKey == "$alt") {
			decodedValue, err := url.QueryUnescape(value)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			values.Add(decodedKey, decodedValue)
			continue
		}
		parsed, err := url.ParseQuery(pair)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for name, items := range parsed {
			values[name] = append(values[name], items...)
		}
	}
	return values, firstErr
}

// geminiAlt reports whether an alt or $alt value selects a Gemini response
// form that the gateway can meter and filter. Google REST clients also send
// json;enum-encoding=int.
func geminiAlt(value string) bool {
	switch value {
	case "json", "json;enum-encoding=int", "sse":
		return true
	}
	return false
}

func Parse(r *http.Request, body []byte) (Request, error) {
	q := Request{Method: r.Method, Path: r.URL.Path, Body: body, ContentType: r.Header.Get("Content-Type")}
	values, err := queryValues(r.URL.Path, r.URL.RawQuery)
	if err != nil || !q.classify() || r.Header.Get("Content-Encoding") != "" {
		return Request{}, ErrInvalid
	}
	values.Del("key")
	for name, v := range values {
		switch name {
		case "alt", "$alt":
			// Gemini can return only JSON or SSE. Its proto and media forms
			// cannot be metered or filtered.
			if gemini.MatchString(q.Path) && !geminiAlt(v[0]) {
				return Request{}, ErrInvalid
			}
		case "model", "prettyPrint", "after", "before", "limit", "order", "purpose", "starting_after", "stream", "include[]", "include", "variant", "index", "output":
		case "beta":
			// Anthropic SDKs mark beta calls of the Messages API with this
			// parameter. Claude Code sends it on every call.
			if !strings.HasPrefix(q.Path, "/v1/messages") {
				return Request{}, ErrInvalid
			}
		default:
			return Request{}, ErrInvalid
		}
		if len(v) > 1 && name != "include[]" && name != "include" {
			return Request{}, ErrInvalid
		}
	}
	q.Query = values.Encode()
	if q.Path == "/v1/realtime" {
		q.Model = values.Get("model")
		if q.Model == "" || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			return Request{}, ErrInvalid
		}
	} else if values.Has("model") {
		return Request{}, ErrInvalid
	}
	if q.Method != "POST" || q.ResourceID != "" && len(body) == 0 {
		if len(body) != 0 {
			return Request{}, ErrInvalid
		}
		if values.Get("stream") == "true" {
			q.Stream = true
		}
		return q, nil
	}
	ct, params, err := mime.ParseMediaType(q.ContentType)
	if q.ContentType == "" {
		ct = "application/json"
		q.ContentType = ct
		err = nil
	}
	if err != nil {
		return Request{}, ErrInvalid
	}
	if ct == "multipart/form-data" {
		switch q.Path {
		case "/v1/files", "/v1/images/edits", "/v1/audio/transcriptions":
		default:
			return Request{}, ErrInvalid
		}
		// Admission decides on what the validated parser read, so the provider
		// must receive exactly that and not the bytes of the client.
		if q.Body, q.ContentType, err = q.multipart(params["boundary"], ""); err != nil {
			var refused BatchInputError
			if errors.As(err, &refused) {
				return Request{}, refused
			}
			return Request{}, ErrInvalid
		}
	} else if ct == "application/json" && q.Path != "/v1/files" && q.Path != "/v1/audio/transcriptions" {
		if err := q.inspect(); err != nil {
			return Request{}, ErrInvalid
		}
	} else {
		return Request{}, ErrInvalid
	}
	if q.Model == "" && q.ResourceID == "" && !q.NeedsDefaultAlias() {
		switch q.Path {
		case "/v1/files", "/v1/batches", "/v1/search", "/v1/moderations", "/v1/images/generations", "/v1/images/edits":
		default:
			return Request{}, ErrInvalid
		}
	}
	return q, nil
}

// NeedsDefaultAlias reports whether q omits the model on an inference path
// that routes through the workspace default alias instead. The model stays
// empty so that Resolve writes the routed model into the upstream body. The
// caller must reject the request when the workspace has no default alias.
func (q Request) NeedsDefaultAlias() bool {
	if q.Model != "" {
		return false
	}
	switch q.Path {
	case "/v1/chat/completions", "/v1/embeddings", "/v1/messages", "/v1/responses", "/v1/audio/speech":
		return true
	}
	return false
}

// multipart validates a multipart/form-data body and serializes it again from
// the validated values. A client controls the part headers and the framing, and
// a provider with other parsing rules than Go can read a field that the gateway
// never validated, for example from a second Content-Disposition header. The
// result therefore contains only a Content-Disposition with the parsed name and
// file name and at most one Content-Type in each part, and its own content
// type. It keeps part order, repeated fields and the bytes of every value. A
// non-empty model replaces the value of the model part.
func (q *Request) multipart(boundary, model string) ([]byte, string, error) {
	if boundary == "" {
		return nil, "", ErrInvalid
	}
	reader := multipart.NewReader(bytes.NewReader(q.Body), boundary)
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := writer.SetBoundary(boundary); err != nil {
		return nil, "", err
	}
	allowed := map[string]string{
		"/v1/files":                " file purpose expires_after[anchor] expires_after[seconds] ",
		"/v1/audio/transcriptions": " file model language prompt response_format temperature timestamp_granularities[] stream include[] chunking_strategy known_speaker_names[] known_speaker_references[] ",
		"/v1/images/edits":         " image image[] mask " + fieldsByPath["/v1/images/edits"] + " ",
	}[q.Path]
	seenModel, file := false, false
	var purpose string
	var input []byte
	seen := map[string]bool{}
	for {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil || part.FormName() == "" || part.Header.Get("Content-Transfer-Encoding") != "" {
			return nil, "", ErrInvalid
		}
		// Servers disagree about which of repeated headers counts.
		if len(part.Header["Content-Disposition"]) != 1 || len(part.Header["Content-Type"]) > 1 {
			return nil, "", ErrInvalid
		}
		name := part.FormName()
		if strings.ContainsAny(name, " \n\t\r") || !strings.Contains(allowed, " "+name+" ") || seen[name] && !strings.HasSuffix(name, "[]") && name != "image" {
			return nil, "", ErrInvalid
		}
		seen[name] = true
		header, err := rebuiltHeader(part)
		if err != nil {
			return nil, "", err
		}
		out, err := writer.CreatePart(header)
		if err != nil {
			return nil, "", err
		}
		switch name {
		case "model":
			if part.FileName() != "" {
				return nil, "", ErrInvalid
			}
			seenModel = true
			b, err := io.ReadAll(io.LimitReader(part, 1025))
			if err != nil || len(b) > 1024 || len(b) == 0 {
				return nil, "", ErrInvalid
			}
			if model == "" {
				q.Model = string(b)
				b = []byte(q.Model)
			} else {
				b = []byte(model)
			}
			if _, err = out.Write(b); err != nil {
				return nil, "", err
			}
		case "stream":
			b, err := io.ReadAll(io.LimitReader(part, 6))
			if err != nil || string(b) != "true" && string(b) != "false" {
				return nil, "", ErrInvalid
			}
			q.Stream = string(b) == "true"
			if _, err = out.Write(b); err != nil {
				return nil, "", err
			}
		default:
			switch name {
			case "file", "image", "image[]":
				file = true
			}
			if q.Path != "/v1/files" {
				if _, err = io.Copy(out, part); err != nil {
					return nil, "", err
				}
				break
			}
			// The purpose can follow the file, so keep both until the end.
			b, err := io.ReadAll(part)
			if err != nil {
				return nil, "", ErrInvalid
			}
			switch name {
			case "purpose":
				purpose = string(b)
			case "file":
				input = b
			}
			if _, err = out.Write(b); err != nil {
				return nil, "", err
			}
		}
	}
	if !file {
		return nil, "", ErrInvalid
	}
	if purpose == batchPurpose {
		var err error
		if q.BatchInput, err = readBatchInput(input); err != nil {
			return nil, "", err
		}
	}
	q.Images = q.Path == "/v1/images/edits"
	if model != "" && !seenModel && q.Path != "/v1/files" {
		if err := writer.WriteField("model", model); err != nil {
			return nil, "", err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), writer.FormDataContentType(), nil
}

var quoteEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// rebuiltHeader writes the headers of a validated part. The name and the file
// name are the values that Go parsed, also when the client wrote them as an
// extended `name*` or `filename*` parameter.
func rebuiltHeader(part *multipart.Part) (textproto.MIMEHeader, error) {
	_, params, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
	if err != nil {
		return nil, ErrInvalid
	}
	disposition := `form-data; name="` + quoteEscaper.Replace(part.FormName()) + `"`
	if _, ok := params["filename"]; ok {
		name := part.FileName()
		if strings.ContainsAny(name, "\r\n\x00") {
			return nil, ErrInvalid
		}
		disposition += `; filename="` + quoteEscaper.Replace(name) + `"`
	}
	header := textproto.MIMEHeader{"Content-Disposition": {disposition}}
	if ct := part.Header.Get("Content-Type"); ct != "" {
		header.Set("Content-Type", ct)
	}
	return header, nil
}

func (q *Request) inspect() error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(q.Body, &fields) != nil || fields == nil {
		return ErrInvalid
	}
	if raw, ok := fields["model"]; ok {
		// Gemini routes take the model from the path, and a native
		// embedContent envelope repeats it.
		if q.geminiEmbedContent() {
			if !q.namesPathModel(raw) {
				return ErrInvalid
			}
		} else if q.Model != "" || json.Unmarshal(raw, &q.Model) != nil || q.Model == "" {
			return ErrInvalid
		}
	}
	if raw, ok := fields["stream"]; ok {
		switch q.Path {
		case "/v1/chat/completions", "/v1/messages", "/v1/responses", "/v1/images/generations", "/v1/images/edits", "/v1/audio/speech", "/v1/audio/transcriptions":
		default:
			return ErrInvalid
		}
		if string(raw) == "null" || json.Unmarshal(raw, &q.Stream) != nil {
			return ErrInvalid
		}
	}
	if q.validateFields(fields) != nil || uniqueFields(q.Body) != nil {
		return ErrInvalid
	}
	q.session = bodySession(q.Path, fields)
	// A wrapped countTokens request carries the same settings and tools in
	// generateContentRequest, which validateFields has already checked.
	var nested map[string]json.RawMessage
	if raw, ok := fields["generateContentRequest"]; ok && json.Unmarshal(raw, &nested) != nil {
		return ErrInvalid
	}
	q.AudioOutput = present(fields["audio"]) || !silentModalities(fields["modalities"])
	for _, settings := range []map[string]json.RawMessage{fields, nested} {
		for _, name := range []string{"generationConfig", "generation_config"} {
			if raw, ok := settings[name]; ok {
				var conf map[string]json.RawMessage
				if json.Unmarshal(raw, &conf) != nil {
					return ErrInvalid
				}
				// Gemini reads both spellings of its field names.
				q.AudioOutput = q.AudioOutput || present(conf["speechConfig"]) || present(conf["speech_config"]) ||
					!silentModalities(conf["responseModalities"]) || !silentModalities(conf["response_modalities"])
				for _, capName := range []string{"maxOutputTokens", "max_output_tokens"} {
					if cap, ok := conf[capName]; ok {
						if q.MaxTokens != 0 || json.Unmarshal(cap, &q.MaxTokens) != nil || q.MaxTokens <= 0 {
							return ErrInvalid
						}
					}
				}
			}
		}
	}
	// countTokens returns only a count, so it never answers with audio.
	q.AudioOutput = q.AudioOutput && !q.geminiCountTokens()
	if fields["stream_options"] != nil && !q.Stream {
		return ErrInvalid
	}
	if fields["tools"] != nil && fields["functions"] != nil {
		return ErrInvalid
	}
	q.Tools = fields["tools"] != nil || fields["functions"] != nil || fields["tool_choice"] != nil || nested["tools"] != nil
	q.Structured = fields["response_format"] != nil && !strings.HasPrefix(q.Path, "/v1/audio/") && !strings.HasPrefix(q.Path, "/v1/images/")
	q.Reasoning = fields["reasoning"] != nil || fields["reasoning_effort"] != nil || fields["thinking"] != nil
	q.Images = strings.HasPrefix(q.Path, "/v1/images/")
	for _, name := range outputLimitFields {
		if raw, ok := fields[name]; ok {
			if q.MaxTokens != 0 || json.Unmarshal(raw, &q.MaxTokens) != nil || q.MaxTokens <= 0 {
				return ErrInvalid
			}
		}
	}
	var v any
	if json.Unmarshal(q.Body, &v) != nil {
		return ErrInvalid
	}
	return q.features(v)
}

func present(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null"
}

// silentModalities reports whether an output modality list asks for text and
// images only. Gemini also accepts the enum numbers 1 (TEXT) and 2 (IMAGE). Any
// other value can produce audio, so the content policy of a caller applies.
func silentModalities(raw json.RawMessage) bool {
	if !present(raw) {
		return true
	}
	var list []any
	if json.Unmarshal(raw, &list) != nil {
		return false
	}
	for _, value := range list {
		switch v := value.(type) {
		case string:
			if !strings.EqualFold(v, "text") && !strings.EqualFold(v, "image") {
				return false
			}
		case float64:
			if v != 1 && v != 2 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (q *Request) features(v any) error {
	switch x := v.(type) {
	case []any:
		for _, child := range x {
			if err := q.features(child); err != nil {
				return err
			}
		}
	case map[string]any:
		for name, child := range x {
			switch name {
			case "type":
				switch child {
				case "image", "image_url", "input_image", "image_file":
					q.Images = true
				case "tool_use", "tool_result", "function_call", "function_call_output":
					q.Tools = true
				}
			case "image_url", "imageUrl":
				q.Images = true
			case "mimeType", "mime_type":
				if s, ok := child.(string); ok && strings.HasPrefix(s, "image/") {
					q.Images = true
				}
			case "responseSchema", "response_schema", "responseJsonSchema", "responseMimeType", "output_format":
				q.Structured = true
			case "format":
				if f, ok := child.(map[string]any); ok && f["type"] != "text" {
					q.Structured = true
				}
			case "thinkingConfig", "thinking_config":
				q.Reasoning = true
			case "properties", "parameters", "input_schema", "schema":
				continue
			}
			if err := q.features(child); err != nil {
				return err
			}
		}
	}
	return nil
}

// Resolve replaces only the native model selector. Use RawMessage so that
// large integers and provider-specific nested fields keep their precision.
func (q Request) Resolve(model string) (Request, error) {
	if model == "" || q.Model == model {
		return q, nil
	}
	switch {
	case q.Path == "/v1/realtime":
		v, err := url.ParseQuery(q.Query)
		if err != nil {
			return q, ErrInvalid
		}
		v.Set("model", model)
		q.Query = v.Encode()
	case gemini.MatchString(q.Path):
		q.Path = strings.Replace(q.Path, "/models/"+q.Model+":", "/models/"+model+":", 1)
		if !gemini.MatchString(q.Path) {
			return q, ErrInvalid
		}
		body, err := q.resolveGeminiModel(model)
		if err != nil {
			return q, ErrInvalid
		}
		q.Body = body
	case q.Method != "POST" || q.ResourceID != "" || q.Path == "/v1/files" || q.Path == "/v1/batches":
		return q, nil
	case strings.HasPrefix(strings.ToLower(q.ContentType), "multipart/"):
		_, params, err := mime.ParseMediaType(q.ContentType)
		if err != nil {
			return q, ErrInvalid
		}
		q.Body, q.ContentType, err = q.multipart(params["boundary"], model)
		if err != nil {
			return q, ErrInvalid
		}
	default:
		var fields map[string]json.RawMessage
		if json.Unmarshal(q.Body, &fields) != nil || fields == nil {
			return q, ErrInvalid
		}
		fields["model"], _ = json.Marshal(model)
		q.Body, _ = json.Marshal(fields)
	}
	q.Model = model
	return q, nil
}
