// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/internal/credstore"
)

func TestSessionExecInterruptedDuringSetup(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tr := &countingTransport{}
	f.httpClient = &http.Client{Transport: tr}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			r := f.runContext(ctx, "", "--org", f.org, "--output", format, "session", "exec", "session", "--", "command")
			const want = "error: interrupted. The command did not start: context canceled\n"
			if r.code != ExitInterrupted || r.stdout != "" || r.stderr != want {
				t.Errorf("session exec exited %d, stdout = %q, stderr = %q, want exit %d and only stderr %q", r.code, r.stdout, r.stderr, ExitInterrupted, want)
			}
		})
	}
	tr.assertNoRequests(t)
}

func TestSessionExecInvalidCredentialsDuringSetup(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if err := os.WriteFile(filepath.Join(f.dir, credstore.FileName), []byte("invalid credential file"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := f.run("", "--org", f.org, "session", "exec", "session", "--", "command")
	const want = "error: the credential file is not valid; run 'delino logout' and 'delino login'\n"
	if r.code != ExitError || r.stdout != "" || r.stderr != want {
		t.Errorf("session exec exited %d, stdout = %q, stderr = %q, want exit %d and only stderr %q", r.code, r.stdout, r.stderr, ExitError, want)
	}
}

func TestSessionExecCanceledSetupWithoutOrganization(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	r := f.runContext(ctx, "", "session", "exec", "session", "--", "command")
	const want = "error: this command needs an organization: pass --org, set SANDRUN_ORG or run 'delino sandrun org use <organization-id>'\n" +
		"Run 'delino sandrun help' for usage.\n"
	if r.code != ExitUsage || r.stdout != "" || r.stderr != want {
		t.Errorf("session exec exited %d, stdout = %q, stderr = %q, want exit %d and only stderr %q", r.code, r.stdout, r.stderr, ExitUsage, want)
	}
}

// An interrupt that ends the credential lookup of the initial exec returns a
// bare error from the SDK, because no request was sent. The command must still
// exit as interrupted and offer no attach command.
func TestFinishExecInterruptedBeforeStart(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	a := &app{}
	err := a.finishExec(ctx, "session", newExecWriter(ctx, a), nil, fmt.Errorf("refresh: %w", context.Canceled))
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != ExitInterrupted {
		t.Fatalf("error = %#v, want exit code %d", err, ExitInterrupted)
	}
	if !strings.Contains(ee.msg, "did not start") || strings.Contains(ee.msg, "attach") {
		t.Errorf("message = %q, want a not-started report without an attach command", ee.msg)
	}
}
