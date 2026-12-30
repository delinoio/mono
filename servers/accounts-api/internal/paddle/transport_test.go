// SPDX-License-Identifier: FSL-1.1-ALv2

package paddle_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
)

func charge(t *testing.T, client *paddle.Client) error {
	t.Helper()
	_, err := client.CreateOneTimeCharge(context.Background(), "sub_1", paddle.Charge{ProductID: "pro", AmountCents: 2500, Description: "xx"})
	return err
}

// refusedDialClient returns a client whose connections are all refused. The
// real dialer runs and reports the failure to the client trace, but its control
// hook fails before the connect call. A closed loopback port is not reliable
// here, because another listener can take it before the test dials.
func refusedDialClient() *paddle.Client {
	dialer := &net.Dialer{Control: func(string, string, syscall.RawConn) error { return syscall.ECONNREFUSED }}
	return paddle.New(paddle.Config{
		BaseURL: "http://127.0.0.1:1",
		APIKey:  "key",
		Client:  &http.Client{Transport: &http.Transport{DialContext: dialer.DialContext}},
	})
}

func TestClassifyRefusedConnectionIsNotApplied(t *testing.T) {
	t.Parallel()
	client := refusedDialClient()
	err := charge(t, client)
	if err == nil {
		t.Fatal("charge with a refused connection succeeded")
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatalf("charge error = %v, want the refused connection", err)
	}
	if got := paddle.Classify(err); got != paddle.OutcomeNotApplied {
		t.Fatalf("Classify(refused dial) = %v, want OutcomeNotApplied (%v)", got, err)
	}
}

func TestClassifyResetAfterWriteIsUnknown(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The request was fully received; drop the connection without an answer.
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		_ = conn.Close()
	}))
	t.Cleanup(server.Close)
	client := paddle.New(paddle.Config{BaseURL: server.URL, APIKey: "key"})
	err := charge(t, client)
	if err == nil {
		t.Fatal("charge with a dropped connection succeeded")
	}
	if got := paddle.Classify(err); got != paddle.OutcomeUnknown {
		t.Fatalf("Classify(reset after write) = %v, want OutcomeUnknown (%v)", got, err)
	}
}

// scriptedTransport replays one transport scenario per call. Call 1 returns a
// canned 200 answer. Every later call fires the configured httptrace events the
// way net/http does when it hands a pooled connection to a request and then
// redials after the write failed, and returns a dial error.
type scriptedTransport struct {
	// reusedConn fires GotConn{Reused: true} on the later calls.
	reusedConn bool
	// dialFailure fires ConnectDone with an error on the later calls.
	dialFailure bool

	mu          sync.Mutex
	calls       int
	reusedConns int
	dialErrors  int
}

var errScriptedDial = errors.New("scripted dial refused")

func (s *scriptedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	s.mu.Lock()
	s.calls++
	call := s.calls
	s.mu.Unlock()
	if call == 1 {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"data":{"id":"sub_1","status":"active"}}`)),
			Request:    req,
		}, nil
	}
	trace := httptrace.ContextClientTrace(req.Context())
	if trace == nil {
		return nil, errors.New("scripted transport: request carries no client trace")
	}
	if s.reusedConn && trace.GotConn != nil {
		s.mu.Lock()
		s.reusedConns++
		s.mu.Unlock()
		trace.GotConn(httptrace.GotConnInfo{Reused: true})
	}
	if s.dialFailure && trace.ConnectDone != nil {
		s.mu.Lock()
		s.dialErrors++
		s.mu.Unlock()
		trace.ConnectDone("tcp", "127.0.0.1:1", errScriptedDial)
	}
	return nil, errScriptedDial
}

func TestClassifyFailureAfterReusedConnectionIsUnknown(t *testing.T) {
	t.Parallel()
	// The first call succeeds and leaves an idle connection. On the second call
	// the transport hands out that reused connection and, after the write
	// failed, redials and the dial fails. The dial failure alone would prove the
	// request unsent, but the reused connection may have carried it, so the
	// outcome must stay unknown. Each case removes one event to show that the
	// outcome depends on it.
	tests := []struct {
		name            string
		reusedConn      bool
		dialFailure     bool
		want            paddle.Outcome
		wantReusedConns int
		wantDialErrors  int
	}{
		{name: "reused connection then failed redial", reusedConn: true, dialFailure: true, want: paddle.OutcomeUnknown, wantReusedConns: 1, wantDialErrors: 1},
		// Without the redial failure nothing proves the request unsent.
		{name: "reused connection only", reusedConn: true, want: paddle.OutcomeUnknown, wantReusedConns: 1},
		// Without the reused connection the failed dial proves the request unsent.
		{name: "failed redial only", dialFailure: true, want: paddle.OutcomeNotApplied, wantDialErrors: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			transport := &scriptedTransport{reusedConn: tc.reusedConn, dialFailure: tc.dialFailure}
			client := paddle.New(paddle.Config{
				BaseURL: "http://paddle.invalid",
				APIKey:  "key",
				Client:  &http.Client{Transport: transport},
			})
			if err := charge(t, client); err != nil {
				t.Fatalf("first charge: %v", err)
			}
			err := charge(t, client)
			if err == nil {
				t.Fatal("second charge succeeded")
			}
			if !errors.Is(err, errScriptedDial) {
				t.Fatalf("second charge error = %v, want the scripted dial error", err)
			}
			transport.mu.Lock()
			reusedConns, dialErrors := transport.reusedConns, transport.dialErrors
			transport.mu.Unlock()
			if reusedConns != tc.wantReusedConns {
				t.Fatalf("GotConn{Reused: true} events = %d, want %d", reusedConns, tc.wantReusedConns)
			}
			if dialErrors != tc.wantDialErrors {
				t.Fatalf("failed ConnectDone events = %d, want %d", dialErrors, tc.wantDialErrors)
			}
			if got := paddle.Classify(err); got != tc.want {
				t.Fatalf("Classify() = %v, want %v (%v)", got, tc.want, err)
			}
		})
	}
}
