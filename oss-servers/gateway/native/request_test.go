// SPDX-License-Identifier: Apache-2.0

package native

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
)

func parsed(t *testing.T, path, body string) (*http.Request, Request) {
	t.Helper()
	r := httptest.NewRequest("POST", path, nil)
	q, err := Parse(r, []byte(body))
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return r, q
}

func TestOperations(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"/v1/chat/completions", "/v1/responses", "/v1/responses/input_tokens", "/v1/embeddings", "/v1/messages", "/v1/messages/count_tokens", "/v1/images/generations", "/v1/images/edits", "/v1/audio/speech", "/api/v1/videos", "/v1/rerank", "/v1/moderations", "/v1/ocr", "/v1/search"} {
		_, q := parsed(t, path, `{"model":"code"}`)
		if q.Model != "code" || q.Operation != path {
			t.Errorf("wrong selector for %s", path)
		}
	}
	_, _ = parsed(t, "/v1/batches", `{"input_file_id":"file-1","endpoint":"/v1/chat/completions","completion_window":"24h"}`)
	for _, op := range []string{"GET /v1/models", "GET /v1/models/model", "GET /v1/files", "GET /v1/files/file-1", "GET /v1/files/file-1/content", "DELETE /v1/files/file-1", "GET /v1/batches", "GET /v1/batches/batch-1", "POST /v1/batches/batch-1/cancel", "GET /v1/responses/resp-1", "GET /v1/responses/resp-1/input_items", "DELETE /v1/responses/resp-1", "POST /v1/responses/resp-1/cancel", "GET /api/v1/videos/models", "GET /api/v1/videos/vid-1", "GET /api/v1/videos/vid-1/content"} {
		method, path, _ := strings.Cut(op, " ")
		if _, err := Parse(httptest.NewRequest(method, path, nil), nil); err != nil {
			t.Error(op, err)
		}
	}
}

func TestSelectors(t *testing.T) {
	t.Parallel()
	_, q := parsed(t, "/v1/chat/completions", `{"model":"code","messages":[{"content":[{"type":"image_url"}]}],"tools":[],"response_format":{"type":"json_object"},"stream":true,"max_tokens":20,"seed":9007199254740993,"reasoning_effort":"high"}`)
	if !q.Stream || !q.Images || !q.Tools || !q.Structured || !q.Reasoning || q.MaxTokens != 20 {
		t.Fatal(q)
	}
	actual, err := q.Resolve("model-b")
	if err != nil || !strings.Contains(string(actual.Body), `"seed":9007199254740993`) || !strings.Contains(string(actual.Body), `"model":"model-b"`) {
		t.Fatal(err, string(actual.Body))
	}
	r, q := parsed(t, "/v1beta/models/code:streamGenerateContent?alt=sse&key=client", `{"contents":[],"generationConfig":{"maxOutputTokens":42,"responseMimeType":"application/json"}}`)
	if q.Model != "code" || q.Query != "alt=sse" || q.MaxTokens != 42 || !q.Stream || !q.Structured || Token(r) != "client" {
		t.Fatal(q)
	}
	r.Header.Set("X-Api-Key", "other")
	if Token(r) != "" {
		t.Fatal("ambiguous credentials")
	}
	actual, err = q.Resolve("model-b")
	if err != nil || actual.Path != "/v1beta/models/model-b:streamGenerateContent" {
		t.Fatal(actual, err)
	}
	if _, err = q.Resolve("../../elsewhere"); err == nil {
		t.Fatal("path escape")
	}
}

func TestInvalidRequests(t *testing.T) {
	t.Parallel()
	for _, body := range []string{`{"model":"alias","model":"different"}`, `{"model":"alias","tools":[{"name":"a","name":"b"}]}`, `{"model":"code","unsupported":true}`, `{"model":"code","stream_options":{}}`, `{"model":"code","max_tokens":1,"max_completion_tokens":2}`, `{"model":"code","api_key":"other"}`, `{"model":"code","provider":"other"}`, `{"model":"code","max_tokens":0}`, `null`, `{"model":""}`, `{"model":null}`} {
		if _, err := Parse(httptest.NewRequest("POST", "/v1/chat/completions", nil), []byte(body)); err == nil {
			t.Error(body)
		}
	}
	for _, path := range []string{"/v1/files/../secret", "/v1/models?api_key=client", "/v1/files/id/cancel", "/v1/batches/id/content", "/v1/files/id?model=evil", "/v1/realtime?model=code"} {
		if _, err := Parse(httptest.NewRequest("GET", path, nil), nil); err == nil {
			t.Error(path)
		}
	}
}

// Calls on these paths can omit the model. The gateway routes them through the
// workspace default alias, and Resolve adds the routed model to the body.
func TestModellessRequests(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"/v1/chat/completions", "/v1/responses", "/v1/embeddings", "/v1/messages", "/v1/audio/speech"} {
		_, q := parsed(t, path, `{}`)
		if q.Model != "" || !q.NeedsDefaultAlias() {
			t.Fatal(path, q)
		}
		actual, err := q.Resolve("model-b")
		if err != nil || actual.Model != "model-b" || string(actual.Body) != `{"model":"model-b"}` {
			t.Fatal(path, err, string(actual.Body))
		}
	}
	for _, path := range []string{"/v1/responses/input_tokens", "/v1/messages/count_tokens", "/v1/rerank", "/v1/ocr", "/api/v1/videos"} {
		if _, err := Parse(httptest.NewRequest("POST", path, nil), []byte(`{}`)); err == nil {
			t.Error(path)
		}
	}
	for _, path := range []string{"/v1/moderations", "/v1/search", "/v1/images/generations"} {
		if _, q := parsed(t, path, `{}`); q.NeedsDefaultAlias() {
			t.Error(path)
		}
	}
}

func TestMultipart(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"/v1/images/edits", "/v1/files", "/v1/audio/transcriptions"} {
		var body bytes.Buffer
		m := multipart.NewWriter(&body)
		if path != "/v1/files" {
			_ = m.WriteField("model", "code")
		}
		name := "file"
		if path == "/v1/images/edits" {
			name = "image[]"
		}
		f, err := m.CreateFormFile(name, "asset")
		if err != nil {
			t.Fatal(err)
		}
		data := []byte{0, 1, 2, 10, 255}
		_, _ = f.Write(data)
		_ = m.Close()
		r := httptest.NewRequest("POST", path, nil)
		r.Header.Set("Content-Type", m.FormDataContentType())
		q, err := Parse(r, body.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		dst, err := q.Resolve("model-b")
		if err != nil {
			t.Fatal(err)
		}
		mr := multipart.NewReader(bytes.NewReader(dst.Body), m.Boundary())
		if path != "/v1/files" {
			p, err := mr.NextPart()
			if err != nil {
				t.Fatal(err)
			}
			v, _ := io.ReadAll(p)
			if string(v) != "model-b" {
				t.Fatal(string(v))
			}
		}
		p, err := mr.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		v, _ := io.ReadAll(p)
		if !bytes.Equal(data, v) || p.FileName() != "asset" {
			t.Fatal(v)
		}
	}
}

func TestGeminiBatchEmbed(t *testing.T) {
	t.Parallel()
	path := "/v1beta/models/code:batchEmbedContents"
	body := `{"requests":[{"model":"models/code","content":{"parts":[{"text":"a"}]},"taskType":"RETRIEVAL_DOCUMENT","title":"t","outputDimensionality":9007199254740993},{"content":{"parts":[{"text":"b"}]},"task_type":"RETRIEVAL_QUERY","output_dimensionality":8}]}`
	_, q := parsed(t, path, body)
	if q.Model != "code" || q.Operation != "/v1beta/models/{model}:batchEmbedContents" {
		t.Fatal(q)
	}
	actual, err := q.Resolve("model-b")
	if err != nil || actual.Path != "/v1beta/models/model-b:batchEmbedContents" {
		t.Fatal(actual, err)
	}
	got := string(actual.Body)
	if strings.Contains(got, `"models/code"`) || strings.Count(got, `"model":"models/model-b"`) != 1 || !strings.Contains(got, `9007199254740993`) {
		t.Fatal(got)
	}
	for _, invalid := range []string{
		`{"requests":[]}`,
		`{"requests":{}}`,
		`{"requests":[null]}`,
		`{"requests":[{"model":"models/other","content":{}}]}`,
		`{"requests":[{"model":"code","content":{}}]}`,
		`{"requests":[{"model":1,"content":{}}]}`,
		`{"requests":[{"content":{},"provider":"other"}]}`,
		`{"requests":[{"content":{}}],"contents":[]}`,
		`{"requests":[{"content":{}}],"model":"models/code"}`,
	} {
		if _, err := Parse(httptest.NewRequest("POST", path, nil), []byte(invalid)); err == nil {
			t.Error(invalid)
		}
	}
	if _, err := Parse(httptest.NewRequest("POST", "/v1beta/models/code:embedContent", nil), []byte(`{"requests":[{"content":{}}]}`)); err == nil {
		t.Error("requests outside batchEmbedContents")
	}
}

func TestGeminiEmbedContentModel(t *testing.T) {
	t.Parallel()
	for _, version := range []string{"v1", "v1beta"} {
		path := "/" + version + "/models/code:embedContent"
		_, q := parsed(t, path, `{"model":"models/code","content":{"parts":[{"text":"hi"}]},"taskType":"RETRIEVAL_DOCUMENT","title":"t","outputDimensionality":9007199254740993}`)
		if q.Model != "code" {
			t.Fatal(q.Model)
		}
		actual, err := q.Resolve("model-b")
		if err != nil || actual.Path != "/"+version+"/models/model-b:embedContent" {
			t.Fatal(actual, err)
		}
		got := string(actual.Body)
		if strings.Contains(got, `models/code`) || !strings.Contains(got, `"model":"models/model-b"`) || !strings.Contains(got, `9007199254740993`) {
			t.Fatal(got)
		}
		// A body without the field stays byte-for-byte unchanged.
		body := `{"content":{"parts":[{"text":"hi"}]}}`
		_, q = parsed(t, path, body)
		if actual, err = q.Resolve("model-b"); err != nil || string(actual.Body) != body {
			t.Fatal(string(actual.Body), err)
		}
		for _, invalid := range []string{
			`{"model":"models/other","content":{}}`,
			`{"model":"code","content":{}}`,
			`{"model":1,"content":{}}`,
			`{"model":null,"content":{}}`,
			`{"model":"","content":{}}`,
			`{"model":"models/code","model":"models/code","content":{}}`,
			`{"content":{},"generateContentRequest":{"model":"models/code"}}`,
		} {
			if _, err := Parse(httptest.NewRequest("POST", path, nil), []byte(invalid)); err == nil {
				t.Error(invalid)
			}
		}
	}
	for _, method := range []string{"generateContent", "streamGenerateContent", "countTokens", "predict"} {
		if _, err := Parse(httptest.NewRequest("POST", "/v1beta/models/code:"+method, nil), []byte(`{"model":"models/code"}`)); err == nil {
			t.Error("body model accepted on", method)
		}
	}
}

func TestGeminiCountTokensGenerateContentRequest(t *testing.T) {
	t.Parallel()
	nested := `"model":"models/code","contents":[{"role":"user","parts":[{"text":"hi"}]}],"systemInstruction":{"parts":[{"text":"s"}]},"tools":[{"functionDeclarations":[{"name":"f"}]}],"generationConfig":{"maxOutputTokens":9,"responseMimeType":"application/json","seed":9007199254740993}`
	body := `{"generateContentRequest":{` + nested + `}}`
	for _, version := range []string{"v1", "v1beta"} {
		path := "/" + version + "/models/code:countTokens"
		_, q := parsed(t, path, body)
		if q.Model != "code" || !q.Tools || !q.Structured || q.MaxTokens != 9 || string(q.Body) != body {
			t.Fatal(q)
		}
		actual, err := q.Resolve("model-b")
		if err != nil || actual.Path != "/"+version+"/models/model-b:countTokens" {
			t.Fatal(actual, err)
		}
		got := string(actual.Body)
		if strings.Contains(got, `models/code`) || strings.Count(got, `"model":"models/model-b"`) != 1 || !strings.Contains(got, `9007199254740993`) {
			t.Fatal(got)
		}
		parsed(t, path, `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
		for _, invalid := range []string{
			`{"generateContentRequest":null}`,
			`{"generateContentRequest":[]}`,
			`{"generateContentRequest":{"contents":[]}}`,
			`{"generateContentRequest":{"model":"models/other","contents":[]}}`,
			`{"generateContentRequest":{"model":"code","contents":[]}}`,
			`{"generateContentRequest":{"model":1,"contents":[]}}`,
			`{"generateContentRequest":{"model":"","contents":[]}}`,
			`{"contents":[],"generateContentRequest":{"model":"models/code","contents":[]}}`,
			`{"generateContentRequest":{"model":"models/code","provider":"other"}}`,
			`{"generateContentRequest":{"model":"models/code","api_key":"x"}}`,
			`{"generateContentRequest":{"model":"models/code","content":{}}}`,
			`{"generateContentRequest":{"model":"models/code","generateContentRequest":{}}}`,
			`{"generateContentRequest":{"model":"models/code","generationConfig":1}}`,
			`{"generateContentRequest":{"model":"models/code","contents":[],"contents":[]}}`,
			`{"generationConfig":{"maxOutputTokens":1},"generateContentRequest":{"model":"models/code","generationConfig":{"maxOutputTokens":1}}}`,
			`{"model":"models/code","generateContentRequest":{"model":"models/code"}}`,
		} {
			if _, err := Parse(httptest.NewRequest("POST", path, nil), []byte(invalid)); err == nil {
				t.Error(invalid)
			}
		}
	}
	for _, method := range []string{"generateContent", "streamGenerateContent", "embedContent", "batchEmbedContents", "predict"} {
		if _, err := Parse(httptest.NewRequest("POST", "/v1beta/models/code:"+method, nil), []byte(body)); err == nil {
			t.Error("generateContentRequest accepted on", method)
		}
	}
}

func TestOperationEvidenceMatchesClassifier(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for _, op := range Operations() {
		method, path, ok := strings.Cut(op, " ")
		if !ok || seen[op] {
			t.Fatalf("invalid or duplicate operation %q", op)
		}
		seen[op] = true
		q := Request{Method: method, Path: strings.NewReplacer("{id}", "sample", "{model}", "example").Replace(path)}
		if !q.classify() || q.Operation != path {
			t.Errorf("unreachable operation %q", op)
		}
		if strings.Contains(path, "{") {
			literal := Request{Method: method, Path: path}
			if literal.classify() {
				t.Errorf("accepted template as a literal path %q", path)
			}
		}
	}
	if len(seen) != 46 {
		t.Fatalf("review changed API coverage: %d", len(seen))
	}
}

func TestAudioOutputSelectors(t *testing.T) {
	t.Parallel()
	const chat, gemini = "/v1/chat/completions", "/v1beta/models/voice:generateContent"
	const count = "/v1beta/models/voice:countTokens"
	for _, test := range []struct {
		path, fields string
		audio        bool
	}{
		{chat, `"modalities":["text","audio"],"audio":{"voice":"alloy","format":"wav"}`, true},
		{chat, `"modalities":["AUDIO"]`, true},
		{chat, `"modalities":"audio"`, true},
		{chat, `"audio":{"voice":"alloy"}`, true},
		{chat, `"modalities":["text"],"audio":null`, false},
		{chat, `"modalities":null`, false},
		{chat, `"modalities":["image","text"]`, false},
		{"/v1/responses", `"modalities":["text","audio"]`, true},
		{gemini, `"generationConfig":{"responseModalities":["AUDIO"]}`, true},
		{gemini, `"generationConfig":{"responseModalities":[3]}`, true},
		{gemini, `"generationConfig":{"responseModalities":["MODALITY_UNSPECIFIED"]}`, true},
		{gemini, `"generation_config":{"response_modalities":["audio"]}`, true},
		{gemini, `"generationConfig":{"speechConfig":{}}`, true},
		{gemini, `"generation_config":{"speech_config":{}}`, true},
		{gemini, `"generationConfig":{"responseModalities":["TEXT",2]}`, false},
		{gemini, `"generationConfig":{"temperature":1}`, false},
		{count, `"generationConfig":{"responseModalities":["AUDIO"]}`, false},
		{count, `"generateContentRequest":{"model":"models/voice","generationConfig":{"speechConfig":{}}}`, false},
	} {
		body := `{` + test.fields + `}`
		if !strings.HasPrefix(test.path, "/v1beta/") {
			body = `{"model":"voice",` + test.fields + `}`
		}
		q, err := Parse(httptest.NewRequest("POST", test.path, nil), []byte(body))
		if err != nil {
			t.Fatal(test.fields, err)
		}
		if q.AudioOutput != test.audio {
			t.Errorf("%s %s: audio output %t", test.path, test.fields, q.AudioOutput)
		}
	}
}

// Gemini streams arrive as SSE or as one JSON array. Only these response forms
// are readable by the meter and the response filter.
func TestGeminiAltQuery(t *testing.T) {
	t.Parallel()
	const body = `{"contents":[]}`
	for _, query := range []string{
		"",
		"alt=json",
		"alt=sse",
		"alt=json;enum-encoding=int",
		"alt=json%3Benum-encoding%3Dint",
		"$alt=json",
		"$alt=sse",
		"$alt=json;enum-encoding=int",
		"$alt=json%3Benum-encoding%3Dint",
		"$alt=json;enum-encoding=int&key=client",
		"alt=json;enum-encoding=int&key=client",
	} {
		path := "/v1beta/models/code:streamGenerateContent"
		if query != "" {
			path += "?" + query
		}
		r := httptest.NewRequest("POST", path, nil)
		q, err := Parse(r, []byte(body))
		if err != nil {
			t.Errorf("%s: %v", path, err)
			continue
		}
		if !q.Stream || !strings.HasSuffix(q.Operation, ":streamGenerateContent") {
			t.Errorf("%s: selector %+v", path, q)
		}
		if strings.Contains(query, "key=client") && Token(r) != "client" {
			t.Errorf("%s: token = %q", path, Token(r))
		}
	}
	for _, query := range []string{
		"alt=proto",
		"alt=media",
		"alt=xml",
		"alt=json;enum-encoding=legacy",
		"$alt=proto",
		"$alt=media",
	} {
		for _, path := range []string{"/v1/models/code:generateContent", "/v1beta/models/code:streamGenerateContent"} {
			if _, err := Parse(httptest.NewRequest("POST", path+"?"+query, nil), []byte(body)); err != ErrInvalid {
				t.Errorf("%s?%s: err = %v, want invalid", path, query, err)
			}
		}
	}
	if _, err := Parse(httptest.NewRequest("POST", "/v1/chat/completions?alt=proto", nil), []byte(`{"model":"code","messages":[]}`)); err != nil {
		t.Errorf("non-Gemini alt refused: %v", err)
	}
	for _, query := range []string{
		"alt=json;enum-encoding=int",
		"beta=true;extra=1",
		"key=client;extra",
		"$alt=json;enum-encoding=int&key=client;extra",
		"$alt=json;enum-encoding=int&model=a;b",
	} {
		path := "/v1/chat/completions"
		if strings.HasPrefix(query, "beta") {
			path = "/v1/messages"
		}
		if strings.Contains(query, "$alt") {
			path = "/v1beta/models/code:streamGenerateContent"
		}
		if _, err := Parse(httptest.NewRequest("POST", path+"?"+query, nil), []byte(`{"model":"code","messages":[]}`)); err != ErrInvalid {
			t.Errorf("%s?%s: err = %v, want invalid", path, query, err)
		}
	}
	r := httptest.NewRequest("POST", "/v1beta/models/code:streamGenerateContent?$alt=json;enum-encoding=int&key=client;extra", nil)
	if got := Token(r); got != "" {
		t.Errorf("raw semicolon in key: token = %q, want empty", got)
	}
	r.Header.Set("Authorization", "Bearer client")
	if got := Token(r); got != "client" {
		t.Errorf("header credential with malformed key query: token = %q, want client", got)
	}
	if _, err := Parse(r, []byte(body)); err != ErrInvalid {
		t.Errorf("raw semicolon in key: err = %v, want invalid", err)
	}
}

type rawPart struct {
	header map[string][]string
	value  string
}

// rawParts reads the parts of a body with their complete headers.
func rawParts(t *testing.T, body []byte, contentType string) []rawPart {
	t.Helper()
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		t.Fatal(err)
	}
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	var parts []rawPart
	for {
		p, err := reader.NextRawPart()
		if err == io.EOF {
			return parts
		}
		if err != nil {
			t.Fatal(err)
		}
		v, _ := io.ReadAll(p)
		parts = append(parts, rawPart{header: p.Header, value: string(v)})
	}
}

func multipartRequest(t *testing.T, path, contentType, body string) (Request, error) {
	t.Helper()
	r := httptest.NewRequest("POST", path, nil)
	r.Header.Set("Content-Type", contentType)
	return Parse(r, []byte(strings.ReplaceAll(body, "\n", "\r\n")))
}

// goReadsExtendedFormName reports whether the multipart reader of this Go
// version decodes an extended `name*` parameter. Go 1.26.1 does; Go 1.26.12
// reads only `name` and ignores `name*`.
func goReadsExtendedFormName(t *testing.T) bool {
	t.Helper()
	body := "--X\r\nContent-Disposition: form-data; name=\"a\"; name*=UTF-8''b\r\n\r\nv\r\n--X--\r\n"
	part, err := multipart.NewReader(strings.NewReader(body), "X").NextRawPart()
	if err != nil {
		t.Fatal(err)
	}
	return part.FormName() == "b"
}

// The provider must read exactly what admission validated: one Content-
// Disposition with the parsed name, no other client header and a content type
// that names the boundary that the gateway used.
func TestMultipartIsSerializedAgain(t *testing.T) {
	t.Parallel()
	const path = "/v1/audio/transcriptions"
	const model = "model-b"
	file := "--X\nContent-Disposition: form-data; name=\"file\"; filename=\"a.wav\"\nContent-Type: audio/wav\n\nRIFF\n"
	// The `name*` part is named `prompt` when Go decodes the extended
	// parameter and stays a second `model` part, which admission rejects,
	// when it does not. Both outcomes keep the provider and admission aligned.
	nameStarInvalid := !goReadsExtendedFormName(t)
	for name, tc := range map[string]struct {
		contentType, body string
		invalid           bool
		names             []string
	}{
		"two dispositions": {"multipart/form-data; boundary=X", "--X\nContent-Disposition: form-data; name=\"model\"\n\ncheap\n" + file +
			"--X\nContent-Disposition: form-data; name=\"prompt\"\nContent-Disposition: form-data; name=\"model\"\n\ndenied\n--X--\n", true, nil},
		"two dispositions for api_base": {"multipart/form-data; boundary=X", "--X\nContent-Disposition: form-data; name=\"model\"\n\ncheap\n" + file +
			"--X\nContent-Disposition: form-data; name=\"prompt\"\nContent-Disposition: form-data; name=\"api_base\"\n\nhttps://evil.example\n--X--\n", true, nil},
		"two content types": {"multipart/form-data; boundary=X", "--X\nContent-Disposition: form-data; name=\"model\"\n\ncheap\n" + file +
			"--X\nContent-Disposition: form-data; name=\"prompt\"\nContent-Type: text/plain\nContent-Type: text/html\n\nhi\n--X--\n", true, nil},
		"name star": {"multipart/form-data; boundary=X", "--X\nContent-Disposition: form-data; name=\"model\"\n\ncheap\n" + file +
			"--X\nContent-Disposition: form-data; name=\"model\"; name*=UTF-8''prompt\n\ndenied\n--X--\n", nameStarInvalid, []string{"model", "file", "prompt"}},
		"extra part header": {"multipart/form-data; boundary=X", "--X\nContent-Disposition: form-data; name=\"model\"\nX-Unvalidated: 1\n\ncheap\n" + file + "--X--\n", false, []string{"model", "file"}},
		"boundary star":     {"multipart/form-data; boundary=AAA; boundary*=utf-8''X", "--X\nContent-Disposition: form-data; name=\"model\"\n\ncheap\n" + file + "--X--\n", false, []string{"model", "file"}},
	} {
		t.Run(name, func(t *testing.T) {
			q, err := multipartRequest(t, path, tc.contentType, tc.body)
			if tc.invalid {
				if err == nil {
					t.Fatal("accepted")
				}
				return
			}
			if err != nil || q.Model != "cheap" {
				t.Fatal(q.Model, err)
			}
			rewritten, err := q.Resolve(model)
			if err != nil {
				t.Fatal(err)
			}
			// The same-model path keeps the serialized body of Parse.
			for label, got := range map[string]Request{"parsed": q, "resolved": rewritten} {
				if _, params, err := mime.ParseMediaType(got.ContentType); err != nil || params["boundary"] != "X" || strings.Contains(got.ContentType, "boundary*") || !strings.HasPrefix(got.ContentType, "multipart/form-data;") {
					t.Fatalf("%s content type %q, %v", label, got.ContentType, err)
				}
				parts := rawParts(t, got.Body, got.ContentType)
				if len(parts) != len(tc.names) {
					t.Fatalf("%s: %d parts", label, len(parts))
				}
				for i, p := range parts {
					want := `form-data; name="` + tc.names[i] + `"`
					if tc.names[i] == "file" {
						want += `; filename="a.wav"`
					}
					if len(p.header["Content-Disposition"]) != 1 || p.header["Content-Disposition"][0] != want {
						t.Errorf("%s part %d header %v, want %s", label, i, p.header, want)
					}
					for key := range p.header {
						if key != "Content-Disposition" && key != "Content-Type" {
							t.Errorf("%s part %d kept header %s", label, i, key)
						}
					}
				}
				if label == "resolved" && parts[0].value != model || label == "parsed" && parts[0].value != "cheap" {
					t.Errorf("%s model value %q", label, parts[0].value)
				}
			}
		})
	}
}

// A normal SDK upload arrives intact, with its order, repeated array fields,
// content types, a non-ASCII file name and the stream flag.
func TestMultipartKeepsUploadContent(t *testing.T) {
	t.Parallel()
	var body bytes.Buffer
	m := multipart.NewWriter(&body)
	_ = m.SetBoundary("sdk-boundary")
	_ = m.WriteField("model", "cheap")
	for _, name := range []string{"한글 파일 \"x\".png", "b.png"} {
		h := textproto.MIMEHeader{"Content-Disposition": {`form-data; name="image[]"; filename="` + strings.NewReplacer(`"`, `\"`).Replace(name) + `"`}, "Content-Type": {"image/png"}}
		w, err := m.CreatePart(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte{0, 1, '\r', '\n', 255, '-', '-'})
	}
	_ = m.WriteField("prompt", "edit")
	_ = m.Close()
	r := httptest.NewRequest("POST", "/v1/images/edits", nil)
	r.Header.Set("Content-Type", m.FormDataContentType())
	q, err := Parse(r, body.Bytes())
	if err != nil || q.Model != "cheap" || !q.Images {
		t.Fatal(q.Model, err)
	}
	for _, got := range []Request{q, func() Request { r, err := q.Resolve("model-b"); _ = err; return r }()} {
		parts := rawParts(t, got.Body, got.ContentType)
		if len(parts) != 4 {
			t.Fatal(len(parts))
		}
		for i, wantName := range []string{"한글 파일 \"x\".png", "b.png"} {
			p := parts[i+1]
			want := `form-data; name="image[]"; filename="` + strings.NewReplacer(`"`, `\"`).Replace(wantName) + `"`
			if p.header["Content-Disposition"][0] != want || p.header["Content-Type"][0] != "image/png" || p.value != "\x00\x01\r\n\xff--" {
				t.Errorf("part %d: %v %q", i+1, p.header, p.value)
			}
		}
		if parts[3].value != "edit" {
			t.Error(parts[3].value)
		}
	}
	files := "--X\nContent-Disposition: form-data; name=\"file\"; filename*=UTF-8''%ED%95%9C.jsonl\n\n{}\n--X\nContent-Disposition: form-data; name=\"purpose\"\n\nassistants\n--X--\n"
	q, err = multipartRequest(t, "/v1/files", "multipart/form-data; boundary=X", files)
	if err != nil {
		t.Fatal(err)
	}
	parts := rawParts(t, q.Body, q.ContentType)
	if len(parts) != 2 || parts[0].header["Content-Disposition"][0] != `form-data; name="file"; filename="한.jsonl"` || parts[0].value != "{}" || parts[1].value != "assistants" {
		t.Errorf("%v", parts)
	}
	stream, err := multipartRequest(t, "/v1/audio/transcriptions", "multipart/form-data; boundary=X", "--X\nContent-Disposition: form-data; name=\"model\"\n\ncheap\n--X\nContent-Disposition: form-data; name=\"file\"; filename=\"a\"\n\nx\n--X\nContent-Disposition: form-data; name=\"stream\"\n\ntrue\n--X--\n")
	if err != nil || !stream.Stream {
		t.Fatal(stream.Stream, err)
	}
}
