// SPDX-License-Identifier: Apache-2.0

package native

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Only explicit native passthrough is supported. Do not accept transport
// overrides, alternate providers, credentials or arbitrary vendor extensions.
// Nested schemas (e.g. tool inputs) stay in their original representation.
// Claude Code sends context_management and safeguards, and Codex sends
// client_metadata, on ordinary calls.
var fieldsByPath = map[string]string{
	"/v1/chat/completions":       "model messages modalities audio prediction temperature top_p n stream stream_options stop max_tokens max_completion_tokens presence_penalty frequency_penalty logit_bias logprobs top_logprobs user seed tools tool_choice parallel_tool_calls functions function_call response_format service_tier reasoning_effort verbosity web_search_options store metadata safety_identifier prompt_cache_key prompt_cache_retention",
	"/v1/responses":              "model input instructions previous_response_id tools tool_choice parallel_tool_calls temperature top_p max_output_tokens max_tool_calls reasoning text stream stream_options include store user metadata truncation service_tier background modalities top_logprobs safety_identifier prompt_cache_key prompt_cache_retention context_management client_metadata",
	"/v1/responses/input_tokens": "model input instructions previous_response_id tools tool_choice parallel_tool_calls reasoning text truncation",
	"/v1/embeddings":             "model input dimensions encoding_format user",
	"/v1/messages":               "model messages max_tokens system metadata stop_sequences stream temperature top_k top_p tools tool_choice thinking output_config output_format service_tier cache_control context_management safeguards",
	"/v1/messages/count_tokens":  "model messages system tools tool_choice thinking output_config output_format cache_control context_management",
	"/v1/images/generations":     "model prompt n size quality style response_format user background moderation output_format output_compression partial_images stream",
	"/v1/images/edits":           "model prompt images mask n size quality response_format user background input_fidelity output_format output_compression partial_images stream",
	"/v1/audio/speech":           "model input voice instructions response_format speed stream_format",
	"/v1/batches":                "input_file_id endpoint completion_window metadata output_expires_after",
	"/api/v1/videos":             "model prompt previous_job_id input_references creativity duration seconds aspect_ratio resolution size image_url input_reference images reference_images frame_images generate_audio seed negative_prompt",
	"/v1/rerank":                 "model query documents top_n return_documents max_tokens_per_doc max_chunks_per_doc rank_fields priority",
	"/v1/moderations":            "model input",
	"/v1/ocr":                    "model document pages include_image_base64 image_limit image_min_size bbox_annotation_format document_annotation_format document_annotation_prompt table_format extract_header extract_footer",
	"/v1/search":                 "model query search_domain_filter max_results max_tokens max_tokens_per_page search_recency_filter search_after_date_filter search_before_date_filter last_updated_after_filter last_updated_before_filter country search_language_filter",
}

// geminiEmbedFields are the EmbedContentRequest fields that a native Gemini
// client can send in each batchEmbedContents item, in both JSON spellings.
const geminiEmbedFields = "model content taskType task_type title outputDimensionality output_dimensionality"

// geminiGenerateFields are the GenerateContentRequest fields that a native
// Gemini client can nest in countTokens as generateContentRequest.
const geminiGenerateFields = "model contents generationConfig generation_config tools toolConfig tool_config systemInstruction system_instruction safetySettings safety_settings"

func (q Request) validateFields(fields map[string]json.RawMessage) error {
	allowed := fieldsByPath[q.Path]
	if gemini.MatchString(q.Path) {
		allowed = "contents generationConfig generation_config tools toolConfig tool_config systemInstruction system_instruction safetySettings safety_settings content taskType task_type title outputDimensionality output_dimensionality instances parameters"
		switch {
		case q.geminiBatchEmbed():
			allowed = "requests"
		case q.geminiEmbedContent():
			allowed += " model"
		case q.geminiCountTokens():
			allowed += " generateContentRequest"
		}
	}
	if err := allowedFields(fields, allowed); err != nil {
		return err
	}
	if raw := fields["service_tier"]; present(raw) && !q.supportsServiceTier(raw) {
		return ErrInvalid
	}
	if q.geminiBatchEmbed() {
		return q.validateBatchEmbed(fields["requests"])
	}
	if raw, ok := fields["generateContentRequest"]; ok {
		return q.validateGenerateContentRequest(fields, raw)
	}
	return nil
}

// Route rates cannot account for a client selecting a premium service tier.
func (q Request) supportsServiceTier(raw json.RawMessage) bool {
	var tier string
	if json.Unmarshal(raw, &tier) != nil {
		return false
	}
	switch q.Path {
	case "/v1/chat/completions", "/v1/responses":
		return tier == "auto" || tier == "default" || tier == "flex" || tier == "on_demand"
	case "/v1/messages":
		return tier == "auto" || tier == "standard_only"
	default:
		return false
	}
}

func allowedFields(fields map[string]json.RawMessage, allowed string) error {
	for name := range fields {
		if name == "" || strings.ContainsAny(name, " \r\n\t") || !strings.Contains(" "+allowed+" ", " "+name+" ") {
			return ErrInvalid
		}
	}
	return nil
}

func (q Request) geminiBatchEmbed() bool {
	return strings.HasSuffix(q.Operation, ":batchEmbedContents")
}

func (q Request) geminiEmbedContent() bool {
	return strings.HasSuffix(q.Operation, ":embedContent")
}

func (q Request) geminiCountTokens() bool {
	return strings.HasSuffix(q.Operation, ":countTokens")
}

// namesPathModel reports whether a body model selector repeats the path model.
// The path model is the only selector that admission and routing evaluate, so
// a body that names another model must not reach the provider.
func (q Request) namesPathModel(raw json.RawMessage) bool {
	var name string
	return json.Unmarshal(raw, &name) == nil && name == "models/"+q.Model
}

// validateGenerateContentRequest checks the wrapped countTokens shape. Gemini
// accepts either contents or generateContentRequest, never both, and requires
// the nested model.
func (q Request) validateGenerateContentRequest(fields map[string]json.RawMessage, raw json.RawMessage) error {
	if _, ok := fields["contents"]; ok {
		return ErrInvalid
	}
	var nested map[string]json.RawMessage
	if json.Unmarshal(raw, &nested) != nil || allowedFields(nested, geminiGenerateFields) != nil || !q.namesPathModel(nested["model"]) {
		return ErrInvalid
	}
	return nil
}

// validateBatchEmbed checks the native batchEmbedContents envelope. Gemini
// requires that the model of each item matches the batch model, so an item that
// names another model is rejected instead of being sent to the provider.
func (q Request) validateBatchEmbed(raw json.RawMessage) error {
	var items []map[string]json.RawMessage
	if json.Unmarshal(raw, &items) != nil || len(items) == 0 {
		return ErrInvalid
	}
	for _, item := range items {
		if item == nil || allowedFields(item, geminiEmbedFields) != nil {
			return ErrInvalid
		}
		if model, ok := item["model"]; ok && !q.namesPathModel(model) {
			return ErrInvalid
		}
	}
	return nil
}

// resolveGeminiModel rewrites the model selectors that a native Gemini body
// repeats, so that they keep matching the rewritten path model. Other bodies
// stay unchanged.
func (q Request) resolveGeminiModel(model string) ([]byte, error) {
	switch {
	case q.geminiBatchEmbed():
		return resolveBatchEmbed(q.Body, model)
	case !q.geminiEmbedContent() && !q.geminiCountTokens():
		return q.Body, nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(q.Body, &fields) != nil || fields == nil {
		return nil, ErrInvalid
	}
	name, _ := json.Marshal("models/" + model)
	if raw, ok := fields["generateContentRequest"]; ok {
		var nested map[string]json.RawMessage
		if json.Unmarshal(raw, &nested) != nil || nested == nil {
			return nil, ErrInvalid
		}
		nested["model"] = name
		var err error
		if fields["generateContentRequest"], err = json.Marshal(nested); err != nil {
			return nil, err
		}
	} else if _, ok := fields["model"]; ok {
		fields["model"] = name
	} else {
		return q.Body, nil
	}
	return json.Marshal(fields)
}

// resolveBatchEmbed sets the model of each batchEmbedContents item that names
// one to the resolved provider model, so that the items keep matching the
// rewritten path model. Items without a model stay unchanged.
func resolveBatchEmbed(body []byte, model string) ([]byte, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil || fields == nil {
		return nil, ErrInvalid
	}
	var items []map[string]json.RawMessage
	if json.Unmarshal(fields["requests"], &items) != nil {
		return nil, ErrInvalid
	}
	name, _ := json.Marshal("models/" + model)
	for _, item := range items {
		if item == nil {
			return nil, ErrInvalid
		}
		if _, ok := item["model"]; ok {
			item["model"] = name
		}
	}
	var err error
	if fields["requests"], err = json.Marshal(items); err != nil {
		return nil, err
	}
	return json.Marshal(fields)
}

// Reject duplicate object keys at every depth. Otherwise authorization and
// provider JSON parsers may disagree on which model, grant or tool was sent.
func uniqueFields(body []byte) error {
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	var visit func(int) error
	visit = func(depth int) error {
		if depth > 128 {
			return ErrInvalid
		}
		token, err := d.Token()
		if err != nil {
			return err
		}
		open, ok := token.(json.Delim)
		if !ok {
			return nil
		}
		seen := map[string]bool{}
		for d.More() {
			if open == '{' {
				key, err := d.Token()
				if err != nil {
					return err
				}
				name, ok := key.(string)
				if !ok || seen[name] {
					return ErrInvalid
				}
				seen[name] = true
			}
			if err := visit(depth + 1); err != nil {
				return err
			}
		}
		_, err = d.Token()
		return err
	}
	return visit(0)
}
