// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// readResponseBody reads the whole body of a Connect JSON response. A read
// error is a failure: a short body must never pass as a complete response.
func readResponseBody(res *http.Response) ([]byte, error) {
	out, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, fmt.Errorf("read the response body (HTTP %d, %d bytes read): %w", res.StatusCode, len(out), err)
	}
	return out, nil
}

// connectJSONError is the body of a Connect unary error over JSON.
type connectJSONError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// checkReplaceLimitsRejection decodes the complete Connect JSON error body of
// a rejected ReplaceDeviceLimits request. It fails on a body that is
// truncated, malformed or followed by other data, and checks the HTTP status,
// the Connect error code and the "limits.<field>" diagnostic of the message.
func checkReplaceLimitsRejection(status int, body []byte, field string) error {
	if status != http.StatusBadRequest {
		return fmt.Errorf("HTTP status %d, want %d: %s", status, http.StatusBadRequest, body)
	}
	var e connectJSONError
	if err := decodeCompleteJSON(body, &e); err != nil {
		return fmt.Errorf("decode the error body: %w: %q", err, body)
	}
	if e.Code != "invalid_argument" {
		return fmt.Errorf("error code %q, want invalid_argument: %s", e.Code, body)
	}
	if !strings.Contains(e.Message, "limits."+field) {
		return fmt.Errorf("error message %q does not name limits.%s", e.Message, field)
	}
	return nil
}

// checkReplaceLimitsSuccess decodes the complete ReplaceDeviceLimitsResponse
// (protojson, no unknown fields) of an accepted request and checks that the
// applied limits it reports equal want.
func checkReplaceLimitsSuccess(status int, body []byte, want *ownsandv1.DeviceLimits) error {
	if status != http.StatusOK {
		return fmt.Errorf("HTTP status %d, want %d: %s", status, http.StatusOK, body)
	}
	var res ownsandv1.ReplaceDeviceLimitsResponse
	if err := (protojson.UnmarshalOptions{}).Unmarshal(body, &res); err != nil {
		return fmt.Errorf("decode the response body: %w: %q", err, body)
	}
	if !proto.Equal(res.GetDevice().GetLimits(), want) {
		return fmt.Errorf("applied limits = %v, want %v", res.GetDevice().GetLimits(), want)
	}
	return nil
}

// decodeCompleteJSON decodes exactly one JSON value that spans the whole body.
func decodeCompleteJSON(body []byte, v any) error {
	dec := json.NewDecoder(strings.NewReader(string(body)))
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("data after the JSON value (%v)", err)
	}
	return nil
}
