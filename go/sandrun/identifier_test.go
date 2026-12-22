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
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/sandrun"
)

const invalidUTF8ID = "id-\xff-secret"

// rejectionTimeout bounds a call that must be rejected before any request, so
// that a missing rejection fails soon instead of retrying until the test
// binary's timeout.
const rejectionTimeout = 2 * time.Second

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
	ctx, cancel := context.WithTimeout(t.Context(), rejectionTimeout)
	defer cancel()
	err := client.WatchQueue(ctx, invalidUTF8ID, func(sandrun.QueueEvent) error {
		gaps++
		return errors.New("unexpected queue event")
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
			ctx, cancel := context.WithTimeout(t.Context(), rejectionTimeout)
			defer cancel()
			session, err := client.WaitDevSession(ctx, tc.params)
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

// newCountingExecClient returns a client whose transport and token source
// count their calls, so a test can prove that a rejected exec reached neither.
func newCountingExecClient(t *testing.T) (client *sandrun.Client, attempts, tokens *int) {
	t.Helper()
	return newCancelingExecClient(t, func() {})
}

// newCancelingExecClient is like newCountingExecClient and calls afterAttempt
// after each request, so a test can end the SDK's recovery wait.
func newCancelingExecClient(t *testing.T, afterAttempt func()) (client *sandrun.Client, attempts, tokens *int) {
	t.Helper()
	attempts, tokens = new(int), new(int)
	unavailable := unavailableTransport(attempts)
	client, err := sandrun.New(sandrun.Options{
		BaseURL: "https://example.test",
		TokenSource: func(context.Context) (string, error) {
			*tokens++
			return "test-key", nil
		},
		HTTPClient: &http.Client{Transport: waitTransport(func(req *http.Request) (*http.Response, error) {
			defer afterAttempt()
			return unavailable(req)
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	return client, attempts, tokens
}

func TestExecRejectsInvalidUTF8Input(t *testing.T) {
	t.Parallel()
	valid := sandrun.ExecParams{OrganizationID: "org", DevSessionID: "session", Command: []string{"true"}}
	for _, tc := range []struct {
		name, field string
		edit        func(*sandrun.ExecParams)
	}{
		{"organization", "organization ID", func(p *sandrun.ExecParams) { p.OrganizationID = invalidUTF8ID }},
		{"dev session", "dev session ID", func(p *sandrun.ExecParams) { p.DevSessionID = invalidUTF8ID }},
		{"exec ID", "exec ID", func(p *sandrun.ExecParams) { p.ExecID = invalidUTF8ID }},
		{"program", "command argument 0", func(p *sandrun.ExecParams) { p.Command = []string{invalidUTF8ID} }},
		{"later argument", "command argument 2", func(p *sandrun.ExecParams) { p.Command = []string{"echo", "ok", invalidUTF8ID} }},
		{"environment name", "environment variable name", func(p *sandrun.ExecParams) { p.Env = map[string]string{invalidUTF8ID: "v"} }},
		{"environment value", "environment variable value", func(p *sandrun.ExecParams) { p.Env = map[string]string{"K": invalidUTF8ID} }},
		{"working directory", "working directory", func(p *sandrun.ExecParams) { p.WorkingDirectory = invalidUTF8ID }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client, attempts, tokens := newCountingExecClient(t)
			p := valid
			tc.edit(&p)
			events := 0
			p.OnEvent = func(sandrun.ExecEvent) error {
				events++
				return nil
			}
			res, err := client.Exec(t.Context(), p)
			requireInvalidArgument(t, err, tc.field)
			var streamErr *sandrun.ExecStreamError
			if res != nil || errors.As(err, &streamErr) {
				t.Errorf("result = %v, error = %v, want a nil result and no *ExecStreamError", res, err)
			}
			if *attempts != 0 || *tokens != 0 || events != 0 {
				t.Errorf("attempts = %d, token calls = %d, events = %d, want 0, 0 and 0", *attempts, *tokens, events)
			}
		})
	}
}

func TestAttachExecRejectsInvalidUTF8Identifiers(t *testing.T) {
	t.Parallel()
	valid := sandrun.AttachParams{OrganizationID: "org", DevSessionID: "session", ExecID: "exec"}
	for _, tc := range []struct {
		name, field string
		edit        func(*sandrun.AttachParams)
	}{
		{"organization", "organization ID", func(p *sandrun.AttachParams) { p.OrganizationID = invalidUTF8ID }},
		{"dev session", "dev session ID", func(p *sandrun.AttachParams) { p.DevSessionID = invalidUTF8ID }},
		{"exec ID", "exec ID", func(p *sandrun.AttachParams) { p.ExecID = invalidUTF8ID }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client, attempts, tokens := newCountingExecClient(t)
			p := valid
			tc.edit(&p)
			events := 0
			p.OnEvent = func(sandrun.ExecEvent) error {
				events++
				return nil
			}
			res, err := client.AttachExec(t.Context(), p)
			requireInvalidArgument(t, err, tc.field)
			var streamErr *sandrun.ExecStreamError
			if res != nil || errors.As(err, &streamErr) {
				t.Errorf("result = %v, error = %v, want a nil result and no *ExecStreamError", res, err)
			}
			if *attempts != 0 || *tokens != 0 || events != 0 {
				t.Errorf("attempts = %d, token calls = %d, events = %d, want 0, 0 and 0", *attempts, *tokens, events)
			}
		})
	}
}

// TestExecStillSendsValidUnicodeInput guards the validation against
// rejecting valid non-ASCII input, including control characters and U+FFFD.
func TestExecStillSendsValidUnicodeInput(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client, attempts, tokens := newCancelingExecClient(t, cancel)
	_, err := client.Exec(ctx, sandrun.ExecParams{
		OrganizationID: "org\u00e9", DevSessionID: "\uc138\uc158", ExecID: "exec\ufffd",
		Command:          []string{"echo", "\u65e5\u672c\x01\t\n", ""},
		Env:              map[string]string{"K\u00e9": "v\ufffd\x00"},
		WorkingDirectory: "dir/\U0001F600",
	})
	if err == nil || strings.Contains(err.Error(), "UTF-8") {
		t.Fatalf("Exec = %v, want the canceled exec stream and no UTF-8 rejection", err)
	}
	if *attempts != 1 || *tokens != 1 {
		t.Errorf("attempts = %d, token calls = %d, want 1 and 1", *attempts, *tokens)
	}
}

func TestAttachExecStillSendsValidUnicodeIdentifiers(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client, attempts, tokens := newCancelingExecClient(t, cancel)
	_, err := client.AttachExec(ctx, sandrun.AttachParams{OrganizationID: "org\u00e9", DevSessionID: "\uc138\uc158", ExecID: "exec\ufffd"})
	if err == nil || strings.Contains(err.Error(), "UTF-8") {
		t.Fatalf("AttachExec = %v, want the canceled exec stream and no UTF-8 rejection", err)
	}
	if *attempts != 1 || *tokens != 1 {
		t.Errorf("attempts = %d, token calls = %d, want 1 and 1", *attempts, *tokens)
	}
}
