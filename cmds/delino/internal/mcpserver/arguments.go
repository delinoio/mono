// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type toolArgumentValidationKey struct{}

type toolArgumentValidation struct {
	entered       bool
	durationField string
	durationErr   error
	// exactOutput is the handler output marshaled without a float64 round
	// trip. addTool sets it for a successful call.
	exactOutput json.RawMessage
}

func (s *Server) validateToolArguments(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		call, ok := req.(*mcp.CallToolRequest)
		if !ok || call.Params == nil || !s.names[call.Params.Name] {
			return next(ctx, method, req)
		}

		// Inspect the original numbers before the SDK converts them to float64.
		// Let the typed adapter run so its schema and decode diagnostics take precedence.
		field, durationErr := validateDurationArguments(call.Params)
		validation := &toolArgumentValidation{durationField: field, durationErr: durationErr}
		result, err := next(context.WithValue(ctx, toolArgumentValidationKey{}, validation), method, req)
		if err != nil {
			return result, err
		}
		if res, ok := result.(*mcp.CallToolResult); ok && res != nil && !res.IsError {
			restoreExactOutput(res, validation.exactOutput)
		}
		if validation.entered {
			return result, nil
		}
		if res, ok := result.(*mcp.CallToolResult); ok && res != nil && res.GetError() != nil {
			diagnostic := res.GetError().Error()
			if validation.durationErr != nil && !strings.Contains(diagnostic, validation.durationField) {
				diagnostic = fmt.Sprintf("%s (%s)", diagnostic, validation.durationErr)
			}
			// SetError fills in the formatted diagnostic only when Content is empty.
			res.Content = nil
			res.SetError(invalid("%s", diagnostic))
		}
		return result, nil
	}
}

func addTool[In, Out any](server *Server, tool *mcp.Tool, handler mcp.ToolHandlerFor[In, Out]) {
	server.names[tool.Name] = true
	mcp.AddTool(server.mcp, tool, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		if validation, ok := ctx.Value(toolArgumentValidationKey{}).(*toolArgumentValidation); ok {
			validation.entered = true
			if validation.durationErr != nil {
				var zero Out
				return nil, zero, invalid("%v", validation.durationErr)
			}
		}
		res, out, err := handler(ctx, req, in)
		if err == nil {
			if validation, ok := ctx.Value(toolArgumentValidationKey{}).(*toolArgumentValidation); ok {
				validation.exactOutput = exactJSON(out)
			}
		}
		return res, out, err
	})
}

// exactJSON marshals v as the SDK does for structured content, except that it
// keeps every number as written. The SDK decodes the marshaled output into
// float64 values to validate it and applies defaults to the result, which
// rounds an integer above 2^53 (9007199254740993 becomes 9007199254740992).
// Decoding with json.Number and encoding the generic value again gives the
// same document as the SDK, with the same sorted keys, and exact integers.
// It returns nil when v does not marshal to one JSON value.
func exactJSON(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		return nil
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil
	}
	exact, err := json.Marshal(generic)
	if err != nil {
		return nil
	}
	return exact
}

// restoreExactOutput replaces the structured content of a tool result, and
// the text fallback that the SDK builds from it, with the exact output that
// addTool recorded. The SDK has already validated the output, so this only
// changes how large integers are written. The text of a handler that set its
// own content stays as it is.
//
// Workaround scope: every tool added with addTool. Remove it when the MCP Go
// SDK keeps integer precision when it applies the output schema.
func restoreExactOutput(res *mcp.CallToolResult, exact json.RawMessage) {
	if exact == nil {
		return
	}
	sdk, ok := res.StructuredContent.(json.RawMessage)
	if !ok || sdk == nil {
		return
	}
	for _, c := range res.Content {
		if text, ok := c.(*mcp.TextContent); ok && text.Text == string(sdk) {
			text.Text = string(exact)
		}
	}
	res.StructuredContent = exact
}

func validateDurationArguments(params *mcp.CallToolParamsRaw) (string, error) {
	switch params.Name {
	case "wait_session", "exec", "exec_output", "sync", "download", "transfer_status":
	default:
		return "", nil
	}

	var args map[string]json.RawMessage
	if err := json.Unmarshal(params.Arguments, &args); err != nil {
		return "", nil // The SDK reports malformed arguments.
	}
	const waitField, timeoutField = "wait_seconds", "timeout_seconds"
	const maxWaitSeconds = int64(MaxWait / time.Second)
	if !validDurationNumber(args[waitField], maxWaitSeconds) {
		return waitField, fmt.Errorf("%s must be between 0 and %d in whole seconds", waitField, maxWaitSeconds)
	}
	if params.Name == "exec" && !validDurationNumber(args[timeoutField], maxExecTimeoutSeconds) {
		return timeoutField, fmt.Errorf("%s must be between 0 and %d in whole seconds", timeoutField, maxExecTimeoutSeconds)
	}
	return "", nil
}

// validDurationNumber checks the exact value of a JSON number. The SDK checks
// whether missing, null and non-numeric values match the tool schema.
func validDurationNumber(raw json.RawMessage, maxSeconds int64) bool {
	if len(raw) == 0 || (raw[0] != '-' && (raw[0] < '0' || raw[0] > '9')) {
		return true
	}
	_, ok := parseWholeNumber(raw, maxSeconds)
	return ok
}

// parseWholeNumber decodes a valid JSON number without rounding.
func parseWholeNumber(raw json.RawMessage, maxValue int64) (int64, bool) {
	mantissa, negative := strings.CutPrefix(string(raw), "-")
	var exponent string
	if i := strings.IndexAny(mantissa, "eE"); i >= 0 {
		mantissa, exponent = mantissa[:i], mantissa[i+1:]
	}
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return 0, true
	}
	if negative {
		return 0, false
	}

	power := 0
	if exponent != "" {
		var err error
		power, err = strconv.Atoi(exponent)
		if err != nil {
			return 0, false
		}
	}
	significant := strings.TrimRight(digits, "0")
	places := len(fraction) - (len(digits) - len(significant))
	// Bound the shift before expanding it. Negative shifts leave a fractional
	// part, and a result with more digits than the limit is out of range.
	maxDigits := len(strconv.FormatInt(maxValue, 10))
	if power < places || power > places+maxDigits-len(significant) {
		return 0, false
	}
	value, err := strconv.ParseInt(significant+strings.Repeat("0", power-places), 10, 64)
	return value, err == nil && value <= maxValue
}

// execOutputOffsetArgument keeps the generated integer schema. The SDK v1.8
// adapter rounds numbers through float64 before typed decoding, so discard
// that copy. Read the original JSON until the SDK preserves input integers.
type execOutputOffsetArgument int64

func (*execOutputOffsetArgument) UnmarshalJSON([]byte) error {
	return nil
}

func execOutputOffsets(raw json.RawMessage) (stdout, stderr int64, err error) {
	// The typed adapter has already checked the presence and type of both
	// offsets. Decode their original JSON number tokens for the Attach call.
	var args map[string]json.RawMessage
	if err := json.Unmarshal(raw, &args); err != nil {
		return 0, 0, invalid("cannot read exec_output offsets: %v", err)
	}
	for _, offset := range []struct {
		field string
		value *int64
	}{
		{"stdout_offset", &stdout},
		{"stderr_offset", &stderr},
	} {
		value, ok := parseWholeNumber(args[offset.field], math.MaxInt64)
		if !ok {
			return 0, 0, invalid("%s must be a whole number between 0 and %d", offset.field, int64(math.MaxInt64))
		}
		*offset.value = value
	}
	return stdout, stderr, nil
}
