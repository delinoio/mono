// SPDX-License-Identifier: FSL-1.1-ALv2

package email

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"
)

const resendPayloadConflictCode = "invalid_idempotent_request"

type resendResponseKey struct{}

// maxAcknowledgementBody bounds the body of a successful Resend response. A
// valid acknowledgement is a small JSON object with the email ID.
const maxAcknowledgementBody = 64 << 10

// errAcknowledgementInvalid marks a 2xx body that is not exactly one UTF-8
// JSON object with a nonblank email ID. It carries no provider text.
var errAcknowledgementInvalid = errors.New("resend acknowledgement is not valid")

// errAcknowledgementRead marks a failed read of a 2xx body, including an
// expired request deadline or HTTP client timeout. It carries no provider
// text. The transport reads below the HTTP client, so the raw read error can
// be a bare context cancellation, which errorKind could not tell from a
// provider failure.
var errAcknowledgementRead = errors.New("resend acknowledgement could not be read")

// errResponseBodyRead marks a failed read of a non-2xx body: the request
// context or the HTTP client timeout ended it, or the connection broke
// before the body ended. The SDK drops that read error and reports only the
// status text, so without this marker errorKind would log a stalled 503 as a
// provider failure. It carries no provider text and does not change whether
// the status confirms a rejection.
var errResponseBodyRead = errors.New("resend error response could not be read")

type resendResponse struct {
	status          int
	payloadConflict bool
	// responseBodyErr is set to errResponseBodyRead when reading a non-2xx
	// body failed with an error other than a clean end of the body.
	responseBodyErr error
	// acknowledgementErr is set when the transport could not confirm a 2xx
	// acknowledgement: the body read failed or exceeded the bound, or the
	// body is not exactly one JSON object with a nonblank ID. The error
	// carries no provider text.
	acknowledgementErr error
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
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if resp.StatusCode != http.StatusNoContent && resp.Body != nil {
			validateAcknowledgement(resp, outcome)
		}
		return resp, nil
	}
	if resp.Body == nil {
		return resp, nil
	}
	// Record a failed body read for every non-2xx status, so Send can tell a
	// body that stalled or broke from a complete provider error. The bytes
	// stay available to the SDK.
	resp.Body = struct {
		io.Reader
		io.Closer
	}{&errorBodyReader{r: resp.Body, outcome: outcome}, resp.Body}
	if resp.StatusCode != http.StatusConflict {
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

// errorBodyReader passes the bytes of a non-2xx body through and records any
// read error other than a clean EOF in the outcome. The SDK runs the reads in
// the Send goroutine, so the outcome needs no lock.
type errorBodyReader struct {
	r       io.Reader
	outcome *resendResponse
}

func (e *errorBodyReader) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if err != nil && err != io.EOF {
		e.outcome.responseBodyErr = errResponseBodyRead
	}
	return n, err
}

// validateAcknowledgement reads the whole 2xx body under a size bound and
// requires a clean EOF, valid UTF-8, exactly one JSON object and a nonblank
// string "id".
// The SDK decodes only the first JSON value and ignores read errors that
// follow it, so without this check a truncated or padded acknowledgement
// would count as provider acceptance. The read runs inside the request
// context and the HTTP client timeout. On success the body is replaced with
// the validated bytes. On failure the body is replaced with an empty body and
// the outcome records the error, so Send reports an unconfirmed acceptance
// and the SDK never sees unvalidated provider text.
func validateAcknowledgement(resp *http.Response, outcome *resendResponse) {
	original := resp.Body
	data, readErr := io.ReadAll(io.LimitReader(original, maxAcknowledgementBody+1))
	_ = original.Close()
	var err error
	if readErr != nil {
		err = errAcknowledgementRead
	} else {
		err = checkAcknowledgement(data)
	}
	if err != nil {
		outcome.acknowledgementErr = err
		data = nil
	}
	resp.Body = io.NopCloser(bytes.NewReader(data))
	resp.ContentLength = int64(len(data))
}

func checkAcknowledgement(data []byte) error {
	if len(data) > maxAcknowledgementBody {
		return errAcknowledgementInvalid
	}
	// encoding/json replaces invalid UTF-8 in a string with U+FFFD, which
	// would turn malformed bytes into a nonblank ID.
	if !utf8.Valid(data) {
		return errAcknowledgementInvalid
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	var ack struct {
		ID string `json:"id"`
	}
	if err := dec.Decode(&ack); err != nil || strings.TrimSpace(ack.ID) == "" {
		return errAcknowledgementInvalid
	}
	// Anything after the first value, other than whitespace, is invalid.
	if _, err := dec.Token(); err != io.EOF {
		return errAcknowledgementInvalid
	}
	return nil
}
