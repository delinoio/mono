// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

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

// These tests need no database and run without OWNSAND_E2E.

type failingReader struct{ data string }

func (r *failingReader) Read(p []byte) (int, error) {
	if r.data == "" {
		return 0, io.ErrUnexpectedEOF
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

func TestReadResponseBodyReportsReadErrors(t *testing.T) {
	t.Parallel()
	res := &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(&failingReader{data: `{"code":"invalid_argument","mess`})}
	if _, err := readResponseBody(res); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("read error = %v, want io.ErrUnexpectedEOF", err)
	}
	ok := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`))}
	if out, err := readResponseBody(ok); err != nil || string(out) != "{}" {
		t.Fatalf("complete body = %q, %v", out, err)
	}
}

func TestCheckReplaceLimitsRejection(t *testing.T) {
	t.Parallel()
	const complete = `{"code":"invalid_argument","message":"limits.memory_mib is required"}`
	cases := []struct {
		name    string
		status  int
		body    string
		wantErr bool
	}{
		{"complete rejection", http.StatusBadRequest, complete, false},
		{"truncated after the code", http.StatusBadRequest, `{"code":"invalid_argument","message":"limits.memory_mib is requ`, true},
		{"truncated before the closing brace", http.StatusBadRequest, strings.TrimSuffix(complete, "}"), true},
		{"empty body", http.StatusBadRequest, ``, true},
		{"raw substrings without a JSON object", http.StatusBadRequest, `invalid_argument limits.memory_mib`, true},
		{"trailing data", http.StatusBadRequest, complete + `{`, true},
		{"wrong code", http.StatusBadRequest, `{"code":"internal","message":"limits.memory_mib is required"}`, true},
		{"wrong field", http.StatusBadRequest, `{"code":"invalid_argument","message":"limits.disk_gib is required"}`, true},
		{"code only in the message", http.StatusBadRequest, `{"code":"unknown","message":"invalid_argument limits.memory_mib"}`, true},
		{"wrong status", http.StatusOK, complete, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := checkReplaceLimitsRejection(tc.status, []byte(tc.body), "memory_mib")
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, want error: %v", err, tc.wantErr)
			}
		})
	}
}

func TestCheckReplaceLimitsSuccess(t *testing.T) {
	t.Parallel()
	want := &ownsandv1.DeviceLimits{VcpuCount: 0, MemoryMib: 0, DiskGib: 0, VcpuOvercommitPercent: 100}
	const complete = `{"device":{"deviceId":"d","limits":{"vcpuCount":0,"memoryMib":"0","diskGib":"0","vcpuOvercommitPercent":100}}}`
	cases := []struct {
		name    string
		status  int
		body    string
		wantErr bool
	}{
		{"complete response", http.StatusOK, complete, false},
		{"truncated response", http.StatusOK, complete[:len(complete)-8], true},
		{"empty body", http.StatusOK, ``, true},
		{"empty object", http.StatusOK, `{}`, true},
		{"unknown field", http.StatusOK, `{"device":{"limits":{"vcpuOvercommitPercent":100}},"extra":1}`, true},
		{"other limits", http.StatusOK, `{"device":{"limits":{"vcpuCount":2,"vcpuOvercommitPercent":100}}}`, true},
		{"wrong status", http.StatusBadRequest, complete, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := checkReplaceLimitsSuccess(tc.status, []byte(tc.body), want)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, want error: %v", err, tc.wantErr)
			}
		})
	}
}
