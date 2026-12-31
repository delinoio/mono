// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

const wantGitHubInstallBrowserSignIn = "Before you open the URL, sign in to Delino Console at https://console.delino.io in the same browser. Use the Delino account and organization that generated the URL."

func TestGitHubInstallURLHelp(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := f.ok("", "github", "install-url", "--org", f.org, "--help")
	if !strings.Contains(r.stdout, wantGitHubInstallBrowserSignIn) || r.stderr != "" {
		t.Errorf("help stdout = %q, stderr = %q, want the browser instruction on stdout only", r.stdout, r.stderr)
	}
	if calls := f.srv.Calls(sandrunv1connect.GitHubServiceCreateGitHubInstallUrlProcedure); calls != 0 {
		t.Errorf("help made %d install URL requests, want 0", calls)
	}
}

type gitHubInstallURLFixture struct {
	sandrunv1connect.UnimplementedGitHubServiceHandler
	response *sandrunv1.CreateGitHubInstallUrlResponse
}

func (f gitHubInstallURLFixture) CreateGitHubInstallUrl(context.Context, *connect.Request[sandrunv1.CreateGitHubInstallUrlRequest]) (*connect.Response[sandrunv1.CreateGitHubInstallUrlResponse], error) {
	return connect.NewResponse(f.response), nil
}

func TestGitHubInstallURLOutput(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	const url = "https://github.com/apps/sandrun/installations/new?state=test-state"
	const expiry = "2030-01-02T03:04:05Z"
	_, handler := sandrunv1connect.NewGitHubServiceHandler(gitHubInstallURLFixture{
		response: &sandrunv1.CreateGitHubInstallUrlResponse{
			Url:        url,
			ExpireTime: timestamppb.New(time.Date(2030, time.January, 2, 3, 4, 5, 0, time.UTC)),
		},
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	f.env[EnvAPIURL] = srv.URL
	f.httpClient = srv.Client()

	text := f.ok("", "github", "install-url", "--org", f.org)
	if text.stdout != url+"\n" {
		t.Errorf("text stdout = %q, want the URL and a newline", text.stdout)
	}
	wantStderr := wantGitHubInstallBrowserSignIn + "\nOpen the URL before " + expiry + ". Delino Console completes the link.\n"
	if text.stderr != wantStderr {
		t.Errorf("text stderr = %q, want %q", text.stderr, wantStderr)
	}

	jsonOutput := f.ok("", "github", "install-url", "--org", f.org, "--output", "json")
	var response map[string]string
	if err := json.Unmarshal([]byte(jsonOutput.stdout), &response); err != nil {
		t.Fatalf("decode install URL JSON: %v", err)
	}
	if len(response) != 2 || response["url"] != url || response["expire_time"] != expiry || jsonOutput.stderr != "" {
		t.Errorf("JSON stdout = %q, stderr = %q, want the URL and expiry on stdout only", jsonOutput.stdout, jsonOutput.stderr)
	}
}

type installURLFailingWriter struct{ err error }

func (w installURLFailingWriter) Write([]byte) (int, error) { return 0, w.err }

func TestGitHubInstallURLWriteError(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	writeErr := errors.New("stdout write failed")
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			var stderr bytes.Buffer
			code := Run(context.Background(), Env{
				Args:   []string{"github", "install-url", "--org", f.org, "--output", format},
				Stdout: installURLFailingWriter{err: writeErr},
				Stderr: &stderr,
				LookupEnv: func(key string) (string, bool) {
					value, ok := f.env[key]
					return value, ok
				},
			})
			if code != ExitError || stderr.String() != "error: "+writeErr.Error()+"\n" {
				t.Fatalf("exit = %d, stderr = %q, want exit %d and only the write error", code, stderr.String(), ExitError)
			}
		})
	}
}

// installURLFailAfterWriter accepts the first okWrites writes and then fails.
type installURLFailAfterWriter struct {
	okWrites int
	err      error
	buf      bytes.Buffer
}

func (w *installURLFailAfterWriter) Write(p []byte) (int, error) {
	if w.okWrites == 0 {
		return 0, w.err
	}
	w.okWrites--
	return w.buf.Write(p)
}

func TestGitHubInstallURLGuidanceWriteError(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	const url = "https://github.com/apps/sandrun/installations/new?state=test-state"
	_, handler := sandrunv1connect.NewGitHubServiceHandler(gitHubInstallURLFixture{
		response: &sandrunv1.CreateGitHubInstallUrlResponse{
			Url:        url,
			ExpireTime: timestamppb.New(time.Date(2030, time.January, 2, 3, 4, 5, 0, time.UTC)),
		},
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	f.env[EnvAPIURL] = srv.URL
	f.httpClient = srv.Client()

	tests := []struct {
		name string
		// okWrites is the number of standard error writes that succeed before the failure.
		okWrites   int
		wantStderr string
	}{
		{name: "sign-in instruction", okWrites: 0, wantStderr: ""},
		{name: "expiry", okWrites: 1, wantStderr: wantGitHubInstallBrowserSignIn + "\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			writeErr := errors.New("stderr write failed")
			var stdout bytes.Buffer
			stderr := &installURLFailAfterWriter{okWrites: tt.okWrites, err: writeErr}
			code := Run(context.Background(), Env{
				Args:       []string{"github", "install-url", "--org", f.org},
				Stdout:     &stdout,
				Stderr:     stderr,
				HTTPClient: f.httpClient,
				LookupEnv: func(key string) (string, bool) {
					value, ok := f.env[key]
					return value, ok
				},
			})
			if code != ExitError {
				t.Errorf("exit = %d, want %d", code, ExitError)
			}
			if stdout.String() != url+"\n" {
				t.Errorf("stdout = %q, want the URL and a newline", stdout.String())
			}
			if stderr.buf.String() != tt.wantStderr {
				t.Errorf("accepted stderr = %q, want %q", stderr.buf.String(), tt.wantStderr)
			}
		})
	}
}
