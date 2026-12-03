// SPDX-License-Identifier: Apache-2.0

package sandrun_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/sandrun"
)

const invalidUTF8ID = "id-\xff-secret"

// unavailableTransport counts attempts and answers each with a 503, which the
// SDK treats as a transient failure.
func unavailableTransport(attempts *int) waitTransport {
	return func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		*attempts++
		return &http.Response{
			StatusCode: http.StatusServiceUnavailable,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(nil)),
		}, nil
	}
}

func newIdentifierClient(t *testing.T, transport http.RoundTripper) *sandrun.Client {
	t.Helper()
	client, err := sandrun.New(sandrun.Options{
		BaseURL: "https://example.test", APIKey: "test-key", HTTPClient: &http.Client{Transport: transport},
	})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func requireInvalidArgument(t *testing.T, err error, field string) {
	t.Helper()
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeInvalidArgument {
		t.Fatalf("error = %v, want a connect invalid_argument error", err)
	}
	if !strings.Contains(err.Error(), field) || strings.Contains(err.Error(), "secret") {
		t.Errorf("error %q must name %q and not the identifier", err, field)
	}
}

func TestWatchQueueRejectsInvalidUTF8OrganizationID(t *testing.T) {
	t.Parallel()
	attempts, gaps := 0, 0
	client := newIdentifierClient(t, unavailableTransport(&attempts))
	err := client.WatchQueue(t.Context(), invalidUTF8ID, func(sandrun.QueueEvent) error {
		gaps++
		return nil
	})
	requireInvalidArgument(t, err, "organization ID")
	if attempts != 0 || gaps != 0 {
		t.Errorf("attempts = %d, callbacks = %d, want 0 and 0", attempts, gaps)
	}
}

func TestWatchQueueStillRetriesValidIdentifier(t *testing.T) {
	t.Parallel()
	attempts := 0
	client := newIdentifierClient(t, unavailableTransport(&attempts))
	stop := errors.New("stop at gap")
	err := client.WatchQueue(t.Context(), "org", func(e sandrun.QueueEvent) error {
		if e.Kind == sandrun.QueueEventGap {
			return stop
		}
		return nil
	})
	if err != stop || attempts != 1 {
		t.Errorf("WatchQueue = %v after %d attempts, want the gap handler error after 1", err, attempts)
	}
}

func TestWaitDevSessionRejectsInvalidUTF8Identifiers(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, field string
		params      sandrun.WaitDevSessionParams
	}{
		{"organization", "organization ID", sandrun.WaitDevSessionParams{OrganizationID: invalidUTF8ID, DevSessionID: "session"}},
		{"dev session", "dev session ID", sandrun.WaitDevSessionParams{OrganizationID: "org", DevSessionID: invalidUTF8ID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			attempts := 0
			client := newIdentifierClient(t, unavailableTransport(&attempts))
			session, err := client.WaitDevSession(t.Context(), tc.params)
			requireInvalidArgument(t, err, tc.field)
			if session != nil || attempts != 0 {
				t.Errorf("session = %v, attempts = %d, want nil and 0", session, attempts)
			}
		})
	}
}

func TestWaitDevSessionStillRetriesValidIdentifiers(t *testing.T) {
	t.Parallel()
	attempts := 0
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	transport := waitTransport(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		attempts++
		if attempts == 2 {
			cancel()
		}
		return &http.Response{
			StatusCode: http.StatusServiceUnavailable,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(nil)),
		}, nil
	})
	client := newIdentifierClient(t, transport)
	_, err := client.WaitDevSession(ctx, sandrun.WaitDevSessionParams{OrganizationID: "org", DevSessionID: "session", Interval: 1})
	if !errors.Is(err, context.Canceled) || attempts < 2 {
		t.Errorf("WaitDevSession = %v after %d attempts, want context.Canceled after at least 2", err, attempts)
	}
}
