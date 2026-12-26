// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// A server stream sends its only request message in Send. When the caller's
// context ends during that send, Connect returns the error from Send and then
// closes the response. The record of the stream must hold the failure, not the
// success that a close without an earlier outcome records.
func TestRelayStreamInitialSendFailureLogsError(t *testing.T) {
	t.Parallel()
	calls := []struct {
		method string
		call   func(context.Context, *Client) error
	}{
		{"Exec", func(ctx context.Context, c *Client) error {
			_, err := c.relay.Exec(ctx, connect.NewRequest(&ownsandv1.ExecRequest{Command: []string{streamLogPayload}}))
			return err
		}},
		{"AttachExec", func(ctx context.Context, c *Client) error {
			_, err := c.relay.AttachExec(ctx, connect.NewRequest(&ownsandv1.AttachExecRequest{ExecId: streamLogPayload}))
			return err
		}},
		{"ReadFile", func(ctx context.Context, c *Client) error {
			_, err := c.relay.ReadFile(ctx, connect.NewRequest(&ownsandv1.ReadFileRequest{Path: streamLogPayload}))
			return err
		}},
	}
	ends := []struct {
		name string
		code connect.Code
		// context returns the request context and the function that ends it
		// while the request is in the transport.
		context func(context.Context) (context.Context, func())
	}{
		{"canceled", connect.CodeCanceled, func(parent context.Context) (context.Context, func()) {
			ctx, cancel := context.WithCancel(parent)
			return ctx, cancel
		}},
		{"deadline", connect.CodeDeadlineExceeded, func(parent context.Context) (context.Context, func()) {
			// The transport waits for this deadline, so it always ends the
			// context during the send.
			ctx, cancel := context.WithTimeout(parent, 50*time.Millisecond)
			t.Cleanup(cancel)
			return ctx, func() { <-ctx.Done() }
		}},
	}
	for _, call := range calls {
		for _, end := range ends {
			t.Run(call.method+"/"+end.name, func(t *testing.T) {
				t.Parallel()
				ctx, endContext := end.context(t.Context())
				sends := 0
				c, err := New(Options{
					BaseURL: "http://ownsand.invalid",
					APIKey:  testAPIKey,
					HTTPClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
						sends++
						endContext()
						<-req.Context().Done()
						return nil, req.Context().Err()
					})},
					LookupEnv: func(string) (string, bool) { return "", false },
				})
				if err != nil {
					t.Fatal(err)
				}
				logs := recordRPCs(c)

				err = call.call(ctx, c)

				if connect.CodeOf(err) != end.code {
					t.Fatalf("error = %v, want code %s", err, end.code)
				}
				if sends != 1 {
					t.Fatalf("sends = %d, want 1", sends)
				}
				recs := logs.all()
				if len(recs) != 1 || recs[0].message != "ownsand rpc failed" || recs[0].code != end.code.String() {
					t.Fatalf("records = %+v, want one failed record with code %s", recs, end.code)
				}
				if !errors.Is(err, ctx.Err()) {
					t.Fatalf("error = %v, want it to match %v", err, ctx.Err())
				}
				requireNoSecrets(t, logs, streamLogPayload)
			})
		}
	}
}
