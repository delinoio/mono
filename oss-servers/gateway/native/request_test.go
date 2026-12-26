// SPDX-License-Identifier: Apache-2.0

package native

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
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
