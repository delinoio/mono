// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/accounts-api/internal/api"
	"github.com/delinoio/mono/servers/accounts-api/internal/auth"
	"github.com/delinoio/mono/servers/accounts-api/internal/billing"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

const requestLimit = 1 << 20

// procedures returns the Connect procedure path of every RPC of every
// accounts-api service, read from the registered protobuf descriptors so that
// a new RPC is covered without a test change.
func procedures(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, name := range []protoreflect.FullName{
		"delino.accounts.v1.BillingAccountService",
		"delino.accounts.v1.CreditService",
		"delino.accounts.v1.BillingUsageService",
		"delino.accounts.v1.UsageService",
	} {
		desc, err := protoregistry.GlobalFiles.FindDescriptorByName(name)
		if err != nil {
			t.Fatalf("find %s: %v", name, err)
		}
		methods := desc.(protoreflect.ServiceDescriptor).Methods()
		for i := 0; i < methods.Len(); i++ {
			out = append(out, fmt.Sprintf("/%s/%s", name, methods.Get(i).Name()))
		}
	}
	if len(out) < 30 {
		t.Fatalf("found %d procedures, want every RPC of the four services", len(out))
	}
	return out
}

// bearerInterceptor adds an Authorization header to every request.
func bearerInterceptor(token string) connect.Interceptor {
	return connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			req.Header().Set("Authorization", "Bearer "+token)
			return next(ctx, req)
		}
	})
}

func gzipped(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// post sends body to a procedure without an Authorization header and returns
// the HTTP status and the response body. A negative contentLength sends the
// body chunked.
func post(t *testing.T, env *testenv.Env, procedure, contentType, encoding string, body []byte, contentLength int64) (int, string) {
	t.Helper()
	return postTo(t, env.URL, procedure, contentType, encoding, body, contentLength)
}

// postDeadline bounds one raw POST from the request to the end of the response
// body. It is far above the time a healthy fixture server needs and far under
// the package watchdog, so a stalled request fails its own subtest instead.
const postDeadline = 30 * time.Second

// postTo is post against the server at baseURL.
func postTo(t *testing.T, baseURL, procedure, contentType, encoding string, body []byte, contentLength int64) (int, string) {
	t.Helper()
	status, data, err := postWithin(t.Context(), postDeadline, baseURL, procedure, contentType, encoding, body, contentLength)
	if err != nil {
		t.Fatal(err)
	}
	return status, data
}

// postWithin sends one raw POST and returns the HTTP status and the response
// body. A context derived from parent with the given deadline stays live
// through the response body read and the body close. A deadline that expires
// before the response headers arrive and one that expires while the body is
// read return distinct errors, so that a failure names the stalled stage.
func postWithin(parent context.Context, deadline time.Duration, baseURL, procedure, contentType, encoding string, body []byte, contentLength int64) (int, string, error) {
	reqCtx, cancel := context.WithTimeout(parent, deadline)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, baseURL+procedure, io.NopCloser(bytes.NewReader(body)))
	if err != nil {
		return 0, "", fmt.Errorf("build POST %s: %w", procedure, err)
	}
	req.ContentLength = contentLength
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Connect-Protocol-Version", "1")
	if encoding != "" {
		req.Header.Set("Content-Encoding", encoding)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return 0, "", fmt.Errorf("POST %s: request did not return response headers within %s: %w", procedure, deadline, err)
		}
		return 0, "", fmt.Errorf("POST %s: %w", procedure, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return 0, "", fmt.Errorf("POST %s: response body read did not finish within %s (read %d bytes): %w", procedure, deadline, len(data), err)
		}
		return 0, "", fmt.Errorf("read response of %s: %w", procedure, err)
	}
	return resp.StatusCode, string(data), nil
}

// TestPostWithinTimeoutStages checks that a raw POST that stalls before the
// response headers, or after a partial response body, fails within the
// deadline with a diagnostic for its own stage. The synthetic handlers do not
// watch the request context, so each has an independent release channel that
// the test closes to let the handler return and the server close.
func TestPostWithinTimeoutStages(t *testing.T) {
	t.Parallel()
	const fixtureDeadline = 200 * time.Millisecond
	// A handler that never returns without a release would hold the test open
	// until the package watchdog, so the whole subtest is bounded as well.
	const releaseBound = 10 * time.Second
	for _, tc := range []struct {
		name    string
		handler func(w http.ResponseWriter, release <-chan struct{})
		want    string
		notWant string
	}{
		{
			name: "stall before response headers",
			handler: func(_ http.ResponseWriter, release <-chan struct{}) {
				<-release
			},
			want:    "request did not return response headers within",
			notWant: "response body read did not finish within",
		},
		{
			name: "stall after a partial response body",
			handler: func(w http.ResponseWriter, release <-chan struct{}) {
				w.Header().Set("Content-Length", "100")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("partial"))
				w.(http.Flusher).Flush()
				<-release
			},
			want:    "response body read did not finish within",
			notWant: "request did not return response headers within",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			release := make(chan struct{})
			handlerDone := make(chan struct{})
			var consumed atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(handlerDone)
				// Consume the request first, so that the stall is in the
				// response and not in the request upload.
				if _, err := io.Copy(io.Discard, r.Body); err == nil {
					consumed.Store(true)
				}
				tc.handler(w, release)
			}))
			// Cleanups run last in, first out: the release runs before the
			// server close, which waits for active handlers.
			t.Cleanup(srv.Close)
			var releaseOnce sync.Once
			releaseHandler := func() { releaseOnce.Do(func() { close(release) }) }
			t.Cleanup(releaseHandler)
			releaseTimer := time.AfterFunc(releaseBound, releaseHandler)
			t.Cleanup(func() { releaseTimer.Stop() })

			start := time.Now()
			status, body, err := postWithin(t.Context(), fixtureDeadline, srv.URL, "/stall", "application/proto", "", []byte("request"), 7)
			elapsed := time.Since(start)
			if err == nil {
				t.Fatalf("stalled POST returned status %d body %q, want a deadline error", status, body)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to contain %q", err, tc.want)
			}
			if strings.Contains(err.Error(), tc.notWant) {
				t.Errorf("error = %q, want it not to contain %q", err, tc.notWant)
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("error = %v, want it to wrap context.DeadlineExceeded", err)
			}
			if elapsed < fixtureDeadline || elapsed > releaseBound/2 {
				t.Errorf("stalled POST took %s, want about the %s fixture deadline", elapsed, fixtureDeadline)
			}
			if !consumed.Load() {
				t.Error("the handler did not consume the request before it stalled")
			}

			// The handler ignores request cancellation: it returns only after
			// the independent release, so cleanup is reachable.
			select {
			case <-handlerDone:
				t.Error("the handler returned before its release")
			default:
			}
			releaseHandler()
			select {
			case <-handlerDone:
			case <-time.After(releaseBound):
				t.Fatal("the handler did not return after its release")
			}
		})
	}
}

func wantResourceExhausted(t *testing.T, label string, status int, body string) {
	t.Helper()
	if status != http.StatusTooManyRequests || !strings.Contains(body, `"code":"resource_exhausted"`) {
		t.Errorf("%s: status %d body %q, want 429 resource_exhausted", label, status, body)
	}
}

// TestRequestSizeLimit checks that every procedure rejects an oversized
// request, also a compressed one that inflates over the limit, with
// resource_exhausted before the authentication interceptor sees it.
func TestRequestSizeLimit(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	oversized := make([]byte, 2*requestLimit)
	// 4 MiB of empty `reports` entries: field 1, length 0.
	emptyReports := bytes.Repeat([]byte{0x0a, 0x00}, 2*requestLimit)

	for _, procedure := range procedures(t) {
		status, body := post(t, env, procedure, "application/proto", "", oversized, int64(len(oversized)))
		wantResourceExhausted(t, procedure+" raw", status, body)
		status, body = post(t, env, procedure, "application/proto", "", oversized, -1)
		wantResourceExhausted(t, procedure+" chunked", status, body)
		status, body = post(t, env, procedure, "application/proto", "", emptyReports, int64(len(emptyReports)))
		wantResourceExhausted(t, procedure+" empty reports", status, body)
		status, body = post(t, env, procedure, "application/json", "", append([]byte(`{"x":"`), append(oversized, '"', '}')...), -1)
		wantResourceExhausted(t, procedure+" json", status, body)
		// A small compressed body that inflates to 4 MiB.
		bomb := gzipped(t, emptyReports)
		if len(bomb) > requestLimit/8 {
			t.Fatalf("test body: bomb has %d bytes, want a small compressed body", len(bomb))
		}
		status, body = post(t, env, procedure, "application/proto", "gzip", bomb, int64(len(bomb)))
		wantResourceExhausted(t, procedure+" gzip bomb", status, body)
	}

	// The requests were rejected before authentication: no credential check
	// ran, so nothing was logged as an authentication rejection.
	if logs := env.Logs.String(); strings.Contains(logs, "auth_rejected") {
		t.Errorf("an oversized request reached the authentication interceptor:\n%s", logs)
	}
}

// TestRequestSizeLimitBoundary checks the exact edge of the request limit on
// every procedure, plain and gzip-compressed: a message of exactly 1 MiB
// (decoded) reaches the interceptors, and a message of one byte more fails
// with resource_exhausted before any interceptor runs. The service is mounted
// through the production handler options with a recording interceptor that
// rejects every call as unauthenticated, so no database is needed.
func TestRequestSizeLimitBoundary(t *testing.T) {
	t.Parallel()
	var calls atomic.Int64
	recorder := connect.UnaryInterceptorFunc(func(connect.UnaryFunc) connect.UnaryFunc {
		return func(context.Context, connect.AnyRequest) (connect.AnyResponse, error) {
			calls.Add(1)
			return nil, connect.NewError(connect.CodeUnauthenticated, fmt.Errorf("recorded"))
		}
	})
	mux := http.NewServeMux()
	for _, mount := range api.New(api.Deps{}).Mounts(recorder) {
		mux.Handle(mount.Path, mount.Handler)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	// Both bodies decode as a message of every request type: field 1 with
	// length 0 is an empty entry of `reports`, or an unknown field that
	// protobuf skips, so decoding succeeds and only the size differs.
	// 524,288 such entries are exactly 1 MiB.
	atLimit := bytes.Repeat([]byte{0x0a, 0x00}, requestLimit/2)
	// One byte more: the last entry carries a non-canonical two-byte length
	// (0x80 0x00 is length 0), which adds a single byte to the message.
	overLimit := append(bytes.Repeat([]byte{0x0a, 0x00}, requestLimit/2-1), 0x0a, 0x80, 0x00)
	if len(atLimit) != requestLimit || len(overLimit) != requestLimit+1 {
		t.Fatalf("test body: %d and %d bytes, want %d and %d", len(atLimit), len(overLimit), requestLimit, requestLimit+1)
	}

	for _, procedure := range procedures(t) {
		for _, enc := range []struct {
			name, header string
			encode       func(*testing.T, []byte) []byte
		}{
			{"plain", "", func(_ *testing.T, b []byte) []byte { return b }},
			{"gzip", "gzip", gzipped},
		} {
			label := procedure + " " + enc.name

			before := calls.Load()
			body := enc.encode(t, atLimit)
			status, resp := postTo(t, srv.URL, procedure, "application/proto", enc.header, body, int64(len(body)))
			if status != http.StatusUnauthorized || !strings.Contains(resp, `"code":"unauthenticated"`) {
				t.Errorf("%s at the limit: status %d body %q, want 401 unauthenticated", label, status, resp)
			}
			if got := calls.Load() - before; got != 1 {
				t.Errorf("%s at the limit: interceptor calls = %d, want 1", label, got)
			}

			before = calls.Load()
			body = enc.encode(t, overLimit)
			status, resp = postTo(t, srv.URL, procedure, "application/proto", enc.header, body, int64(len(body)))
			wantResourceExhausted(t, label+" over the limit", status, resp)
			if got := calls.Load() - before; got != 0 {
				t.Errorf("%s over the limit: interceptor calls = %d, want 0", label, got)
			}
		}
	}
}

// TestRequestSizeLimitKeepsSmallRequests checks that the limit leaves small
// requests alone: an unauthenticated one still fails with unauthenticated.
func TestRequestSizeLimitKeepsSmallRequests(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	small, err := proto.Marshal(&accountsv1.ListBillingStatusChangesRequest{Service: ownsand})
	if err != nil {
		t.Fatal(err)
	}
	status, body := post(t, env, "/delino.accounts.v1.UsageService/ListBillingStatusChanges", "application/proto", "", small, int64(len(small)))
	if status != http.StatusUnauthorized || !strings.Contains(body, `"code":"unauthenticated"`) {
		t.Errorf("small unauthenticated request: status %d body %q, want 401 unauthenticated", status, body)
	}
	// A request just under the limit passes the size check and is rejected by
	// the authentication interceptor instead.
	nearLimit := bytes.Repeat([]byte{0x0a, 0x00}, (requestLimit-1024)/2)
	status, body = post(t, env, "/delino.accounts.v1.UsageService/ReportUsage", "application/proto", "", nearLimit, int64(len(nearLimit)))
	if status != http.StatusUnauthorized || !strings.Contains(body, `"code":"unauthenticated"`) {
		t.Errorf("request under the limit: status %d body %q, want 401 unauthenticated", status, body)
	}
}

// maximumUsageOrganizationID returns the index-th of 500 distinct 128-byte
// organization IDs made only of the printable ASCII characters that JSON must
// escape, `"` and `\`, so that protojson writes every byte as two bytes. The
// first nine bytes encode the index in binary (`"` is 0, `\` is 1; 2^9 = 512
// covers 500 reports) and the rest repeat tail, which separates the IDs of
// the binary and the protojson request: the usage window is keyed by
// organization ID, so the two requests must not report the same IDs.
func maximumUsageOrganizationID(index int, tail byte) string {
	id := make([]byte, 128)
	for i := range id {
		id[i] = tail
		if i < 9 {
			id[i] = '"'
			if index>>(8-i)&1 == 1 {
				id[i] = '\\'
			}
		}
	}
	return string(id)
}

// TestReportUsageMaximumRequest checks that the largest valid ReportUsage
// request (500 reports, 128-byte organization IDs that JSON escapes in full,
// large int64 values) is far under the limit and still succeeds over the
// binary and JSON encodings.
func TestReportUsageMaximumRequest(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	token := env.Issuer.MachineToken(t, testenv.UsageClientID, auth.ScopeReportUsage)
	start := window(env.Clock.Now()).Add(-billing.WindowLength)
	build := func(tail byte) *accountsv1.ReportUsageRequest {
		reports := make([]*accountsv1.UsageReport, 500)
		for i := range reports {
			reports[i] = report(maximumUsageOrganizationID(i, tail), meterEgress, start, math.MaxInt64-int64(i), math.MaxInt64-int64(i))
		}
		return &accountsv1.ReportUsageRequest{Reports: reports}
	}
	// The binary request keeps the IDs at 128 bytes: about 77 KiB (79,000
	// bytes). In protojson every `"` and `\` takes two bytes, so each ID takes
	// 256 bytes plus its quotes: about 207 KiB (212,012 bytes), which includes
	// the 64,000 bytes that escaping adds to the 144 KiB of IDs without
	// escapes. protojson may add a space after a separator (its output is not
	// stable), so the guards below are ranges and not exact sizes.
	binaryBuild, jsonBuild := build('"'), build('\\')
	jsonBytes, err := protojson.Marshal(jsonBuild)
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]bool)
	for _, req := range []*accountsv1.ReportUsageRequest{binaryBuild, jsonBuild} {
		for _, r := range req.GetReports() {
			id := r.GetOrganizationId()
			if len(id) != 128 || strings.Trim(id, `"\\`) != "" || seen[id] {
				t.Fatalf("test fixture: organization ID %q is not a distinct 128-byte ID of escaped characters", id)
			}
			seen[id] = true
		}
	}
	// Without escaping the IDs the request has about 144 KiB, so more than
	// 180 KiB shows that the measured request has every ID escaped.
	if len(jsonBytes) <= 180<<10 {
		t.Errorf("protojson request size = %d bytes, want over %d bytes with every ID escaped", len(jsonBytes), 180<<10)
	}
	for name, size := range map[string]int{"binary": proto.Size(binaryBuild), "protojson": len(jsonBytes)} {
		if size < 64<<10 || size > requestLimit/4 {
			t.Errorf("%s request size = %d bytes, want far under the %d byte limit", name, size, requestLimit)
		}
	}

	for _, tc := range []struct {
		name  string
		opts  []connect.ClientOption
		build *accountsv1.ReportUsageRequest
	}{
		{"binary", nil, binaryBuild},
		{"protojson", []connect.ClientOption{connect.WithProtoJSON()}, jsonBuild},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := accountsv1connect.NewUsageServiceClient(http.DefaultClient, env.URL, append(tc.opts,
				connect.WithInterceptors(bearerInterceptor(token)))...)
			resp, err := client.ReportUsage(ctx(), connect.NewRequest(tc.build))
			if err != nil {
				t.Fatalf("ReportUsage with 500 reports: %v", err)
			}
			if got := len(resp.Msg.GetResults()); got != 500 {
				t.Errorf("results = %d, want 500", got)
			}
		})
	}
}

// TestRequestSizeLimitKeepsWebhookLimit checks that the Paddle webhook keeps
// its own 1 MiB body limit, which answers 413 and not a Connect error.
func TestRequestSizeLimitKeepsWebhookLimit(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	if status := env.PostWebhook(make([]byte, requestLimit+1), ""); status != http.StatusRequestEntityTooLarge {
		t.Errorf("webhook over 1 MiB: status %d, want 413", status)
	}
}
