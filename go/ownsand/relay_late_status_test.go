// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/relaybinding"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// TestRelayAttemptStatusAtRecoveryCutoff checks that a wire status that the
// open call returns at or after the recovery cutoff maps to the recovery
// deadline error with the earlier timely failure, although the timer callback
// has not cancelled the attempt yet. A status before the cutoff keeps its own
// classification.
func TestRelayAttemptStatusAtRecoveryCutoff(t *testing.T) {
	t.Parallel()
	for _, method := range []string{ownsandv1connect.RelayServiceExecProcedure, ownsandv1connect.RelayServiceAttachExecProcedure} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			for _, tc := range []struct {
				name    string
				errCode string
				code    connect.Code
				late    bool
			}{
				{name: "late_terminal_status", errCode: "not_found", code: connect.CodeNotFound, late: true},
				{name: "late_retryable_status", errCode: "unavailable", code: connect.CodeUnavailable, late: true},
				{name: "timely_terminal_status_control", errCode: "not_found", code: connect.CodeNotFound},
				{name: "timely_retryable_status_control", errCode: "unavailable", code: connect.CodeUnavailable},
			} {
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					const window = time.Minute
					rec := newRecovery(window)
					prior := errors.New(firstRelayFailure)
					rec.fail(prior)
					grant := lateStallGrant(t)
					rt := relayReadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
						resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Request: req}
						if req.URL.Path == ownsandv1connect.DataPathServiceAuthorizeRelayProcedure {
							_ = req.Body.Close()
							resp.Header.Set("Content-Type", "application/proto")
							resp.Body = io.NopCloser(bytes.NewReader(grant))
							return resp, nil
						}
						if tc.late {
							// Move the monotonic clock to the cutoff. The
							// timer is armed for a minute, so it has not
							// cancelled the attempt when the status decodes.
							rec.mu.Lock()
							rec.used = window
							rec.mu.Unlock()
						}
						// The status arrives in the end-of-stream envelope, so
						// stream.Err() decodes it.
						payload := `{"error":{"code":"` + tc.errCode + `","message":"relay status"}}`
						wire := binary.BigEndian.AppendUint32([]byte{0x02}, uint32(len(payload)))
						resp.Header.Set("Content-Type", "application/connect+proto")
						resp.Body = io.NopCloser(strings.NewReader(string(wire) + payload))
						return resp, nil
					})
					s := lateStallClient(t, rt)
					id := mustID(t)
					op := &execOp{s: s, execID: id, rec: rec}
					if method == ownsandv1connect.RelayServiceExecProcedure {
						req := &ownsandv1.ExecRequest{OrganizationId: s.org, SandboxId: s.id, ExecId: id, Command: []string{"run"}, BindingSalt: make([]byte, 32)}
						op.req, op.needExec = req, true
						op.grant = newRelayGrant(s, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, id, relaybinding.ExecDigest(req))
					} else {
						op.grant = newRelayGrant(s, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_ATTACH_EXEC, id, nil)
					}
					at := op.relayAttempt(t.Context())
					if tc.late {
						if !errors.Is(at.err, errRecoveryDeadline) || !errors.Is(at.err, prior) {
							t.Fatalf("attempt error = %v, want the recovery deadline wrapping the timely failure", at.err)
						}
						return
					}
					var got *connect.Error
					if errors.Is(at.err, errRecoveryDeadline) || !errors.As(at.err, &got) || got.Code() != tc.code {
						t.Fatalf("attempt error = %v, want the %v status unchanged", at.err, tc.code)
					}
				})
			}
		})
	}
}
