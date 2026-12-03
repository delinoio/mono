// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/delinoio/mono/go/ownsand/validate"
)

// TestExecRejectsInvalidUTF8BeforeTransport checks that malformed text fails
// locally with a validation error, before the SDK selects a transport, so no
// peer setup, relay authorization or relay call happens and nothing retries.
func TestExecRejectsInvalidUTF8BeforeTransport(t *testing.T) {
	t.Parallel()
	const bad = "secret\xff"
	for _, tc := range []struct {
		name   string
		params ExecParams
		field  string
	}{
		{"command", ExecParams{Command: []string{"run", bad}}, "command"},
		{"env key", ExecParams{Command: []string{"run"}, Env: map[string]string{bad: "v"}}, "env"},
		{"env value", ExecParams{Command: []string{"run"}, Env: map[string]string{"K": bad}}, "env"},
		{"working directory", ExecParams{Command: []string{"run"}, WorkingDirectory: bad}, "working_directory"},
	} {
		for _, transport := range []Transport{TransportAuto, TransportRelay} {
			t.Run(tc.name+"/"+transport.String(), func(t *testing.T) {
				cp := newFakeCP(t)
				s := cp.handle(t, cp.client(t, transport))
				_, err := s.Exec(context.Background(), tc.params)
				var ve *validate.Error
				if !errors.As(err, &ve) || ve.Field != tc.field {
					t.Fatalf("want validation error on %s, got %v", tc.field, err)
				}
				if strings.Contains(err.Error(), "secret") {
					t.Fatalf("error %q leaks the value", err)
				}
				if n := cp.iceCallCount(); n != 0 {
					t.Fatalf("GetIceServers called %d times, want 0", n)
				}
				if n := cp.openSessionCount(); n != 0 {
					t.Fatalf("OpenSession called %d times, want 0", n)
				}
				if n := len(cp.authRequests()); n != 0 {
					t.Fatalf("AuthorizeRelay called %d times, want 0", n)
				}
				if exec, attach := cp.relayCount("Exec"), cp.relayCount("AttachExec"); exec != 0 || attach != 0 {
					t.Fatalf("relay calls: Exec = %d, AttachExec = %d, want 0", exec, attach)
				}
			})
		}
	}
}
