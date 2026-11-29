// SPDX-License-Identifier: FSL-1.1-ALv2

package email

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
)

const resendPayloadConflictCode = "invalid_idempotent_request"

type resendResponseKey struct{}

type resendResponse struct {
	status          int
	payloadConflict bool
}

// rejected reports whether the HTTP status confirms that Resend rejected
// this attempt. A timeout or a conflict with an in-progress request leaves
// acceptance unknown.
func (r resendResponse) rejected() bool {
	return r.status >= 400 && r.status < 500 &&
		r.status != http.StatusRequestTimeout && r.status != http.StatusConflict
}

type resendTransport struct {
	http.RoundTripper
}

// RoundTrip captures the response status and conflict code. The SDK drops the
// response on error. Keep the capture until the SDK exposes both fields.
func (t resendTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	outcome, ok := req.Context().Value(resendResponseKey{}).(*resendResponse)
	if !ok {
		return t.RoundTripper.RoundTrip(req)
	}
	resp, err := t.RoundTripper.RoundTrip(req)
	if err != nil || resp == nil {
		return resp, err
	}
	outcome.status = resp.StatusCode
	if resp.StatusCode != http.StatusConflict || resp.Body == nil {
		return resp, nil
	}

	// Bound the inspection and leave the body available to the SDK.
	const maxErrorBody = 4096
	body := bufio.NewReaderSize(resp.Body, maxErrorBody+1)
	resp.Body = struct {
		io.Reader
		io.Closer
	}{body, resp.Body}
	data, peekErr := body.Peek(maxErrorBody + 1)
	if peekErr == io.EOF {
		var response struct {
			Name string `json:"name"`
		}
		outcome.payloadConflict = json.Unmarshal(data, &response) == nil && response.Name == resendPayloadConflictCode
	}
	return resp, nil
}
