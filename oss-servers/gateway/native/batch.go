// SPDX-License-Identifier: Apache-2.0

package native

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
)

// batchPurpose is the upload purpose of a batch input file.
const batchPurpose = "batch"

// BatchInputReason says why a batch input file is not accepted.
type BatchInputReason string

const (
	BatchInputEmpty       BatchInputReason = "no_request_lines"
	BatchInputLine        BatchInputReason = "invalid_line"
	BatchInputModel       BatchInputReason = "missing_model"
	BatchInputMixedModels BatchInputReason = "more_than_one_model"
	BatchInputSize        BatchInputReason = "size_out_of_range"
)

// BatchInputError locates the first refused line of a batch input file. It
// never holds file content.
type BatchInputError struct {
	Line   int
	Reason BatchInputReason
}

func (e BatchInputError) Error() string {
	return fmt.Sprintf("batch input line %d: %s", e.Line, e.Reason)
}

func (BatchInputError) Unwrap() error { return ErrInvalid }

// readBatchInput reads the JSON Lines of an uploaded batch input file. The
// provider runs the model that each line names, so the gateway must know it
// before it permits the batch. OpenAI permits one model in each file. Refuse
// every line that the provider could read in another way than the gateway.
func readBatchInput(data []byte) (*metering.Batch, error) {
	batch := &metering.Batch{}
	number := 0
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		number++
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		refuse := func(reason BatchInputReason) (*metering.Batch, error) {
			return nil, BatchInputError{number, reason}
		}
		// A provider can end a line at a carriage return.
		if bytes.IndexByte(line, '\r') >= 0 || !json.Valid(line) || uniqueFields(line) != nil {
			return refuse(BatchInputLine)
		}
		fields, ok := exactObject(line, "url", "body")
		if !ok {
			return refuse(BatchInputLine)
		}
		var url string
		body, ok := exactObject(fields["body"], "model")
		if !ok || json.Unmarshal(fields["url"], &url) != nil {
			return refuse(BatchInputLine)
		}
		var model string
		if json.Unmarshal(body["model"], &model) != nil || model == "" || len(model) > 1024 {
			return refuse(BatchInputModel)
		}
		if batch.Model != "" && batch.Model != model {
			return refuse(BatchInputMixedModels)
		}
		batch.Model = model
		limit, ok := batchOutputLimit(url, body)
		if !ok {
			return refuse(BatchInputLine)
		}
		if batch.Add(fields["body"], limit) != nil {
			return refuse(BatchInputSize)
		}
	}
	if batch.Requests == 0 {
		return nil, BatchInputError{number, BatchInputEmpty}
	}
	return batch, nil
}

// exactObject decodes a JSON object. A decoder of a provider can match field
// names without regard to case, so refuse another spelling of the names that
// the gateway reads.
func exactObject(raw []byte, names ...string) (map[string]json.RawMessage, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, false
	}
	for key := range fields {
		for _, name := range names {
			if key != name && strings.EqualFold(key, name) {
				return nil, false
			}
		}
	}
	return fields, true
}

// batchOutputLimit returns the output limit of one line, with the default of a
// direct call when the line sets none.
func batchOutputLimit(url string, body map[string]json.RawMessage) (int64, bool) {
	var limit int64
	for _, name := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		raw, ok := body[name]
		if !ok || string(raw) == "null" {
			continue
		}
		var value int64
		if json.Unmarshal(raw, &value) != nil || value <= 0 {
			return 0, false
		}
		limit = max(limit, value)
	}
	if limit != 0 {
		return limit, true
	}
	switch url {
	case "/v1/embeddings", "/v1/moderations":
		return 0, true
	}
	return 256, true
}
