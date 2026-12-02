// SPDX-License-Identifier: FSL-1.1-ALv2

package paddle_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
)

func charge(t *testing.T, client *paddle.Client) error {
	t.Helper()
	_, err := client.CreateOneTimeCharge(context.Background(), "sub_1", paddle.Charge{ProductID: "pro", AmountCents: 2500, Description: "xx"})
	return err
}

// closedLoopbackURL returns the URL of a loopback port with no listener.
func closedLoopbackURL(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return "http://" + addr
}

func TestClassifyRefusedConnectionIsNotApplied(t *testing.T) {
	t.Parallel()
	client := paddle.New(paddle.Config{BaseURL: closedLoopbackURL(t), APIKey: "key"})
	err := charge(t, client)
	if err == nil {
		t.Fatal("charge to a closed port succeeded")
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

func TestClassifyFailureAfterReusedConnectionIsUnknown(t *testing.T) {
	t.Parallel()
	// The first call succeeds and leaves an idle connection; the server then
	// stops. The second call reuses (or may have written to) that connection,
	// so even though a later redial is refused, the call is not proved unsent.
	var drop bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if drop {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"id":"sub_1","status":"active"}}`))
	}))
	t.Cleanup(server.Close)
	client := paddle.New(paddle.Config{BaseURL: server.URL, APIKey: "key"})
	if err := charge(t, client); err != nil {
		t.Fatalf("first charge: %v", err)
	}
	drop = true
	if got := paddle.Classify(charge(t, client)); got != paddle.OutcomeUnknown {
		t.Fatalf("Classify(failure on reused connection) = %v, want OutcomeUnknown", got)
	}
}
