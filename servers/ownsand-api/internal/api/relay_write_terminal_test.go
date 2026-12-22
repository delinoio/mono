// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestRelayWriteFileTerminalBeforeCredit(t *testing.T) {
	t.Parallel()
	for _, terminal := range writeTerminalResponses() {
		t.Run(terminal.name, func(t *testing.T) {
			c := startWriteCall(t, 15*time.Second, 0)
			defer c.releaseWriteResult()
			grant := c.env.App.Plane.Grants.Get(c.grant)
			if grant == nil {
				t.Fatal("the write grant was lost")
			}
			conn := c.env.App.Plane.Relays.Get(grant.DeviceID, grant.ChannelGen)
			if conn == nil {
				t.Fatal("the fake agent's relay connection was lost")
			}
			c.relay.SendFrame(datapath.MustNewFrame(c.stream, c.sandboxID, terminal.payload))
			err := c.waitDone(t, 3*time.Second)
			want, isError := terminal.payload.(*ownsandv1.ErrorDetail)
			if !isError {
				want = &ownsandv1.ErrorDetail{
					Code:             ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE,
					Message:          "the agent ended the relay stream",
					SessionEndReason: terminal.payload.(*ownsandv1.SessionEnd).GetReason(),
				}
			}
			code := connect.Code(want.GetCode())
			if testenv.Code(err) != code || !proto.Equal(errDetail(err), want) {
				t.Fatalf("WriteFile = %v, detail %v, want %s with %v", err, errDetail(err), code, want)
			}
			waitRelayRPC(t, c.env, c.grant, code)
			if got := conn.StreamCount(); got != 0 {
				t.Fatalf("open streams after agent ended the call = %d, want 0", got)
			}

			c.relay.SendFrame(datapath.MustNewFrame(c.stream, c.sandboxID, &ownsandv1.RelayWindowUpdate{IncrementBytes: 8 << 20}))
			awaitRelayDispatchAndSend(t, t.Context(), c.relay, conn, c.sandboxID)
			for _, f := range c.relay.Frames() {
				if f.GetStreamId() == c.stream && (f.GetFileWriteChunk() != nil || f.GetRelayStreamClose() != nil) {
					t.Fatalf("agent saw %s for a write it rejected before credit", f.GetKind())
				}
			}
		})
	}
}

// waitForCreditWait blocks until the handler of the call waits for send
// credit on its relay stream. Stream allocation alone does not show that: the
// request gate can emit the stream open before the handler forwards the write.
// It fails if the call ends first or the wait never starts.
func (c *writeResultCall) waitForCreditWait(t *testing.T) {
	t.Helper()
	grant := c.env.App.Plane.Grants.Get(c.grant)
	if grant == nil {
		t.Fatal("the write grant was lost")
	}
	conn := c.env.App.Plane.Relays.Get(grant.DeviceID, grant.ChannelGen)
	if conn == nil {
		t.Fatal("the fake agent's relay connection was lost")
	}
	creditWait := conn.WatchCreditWaitForTest(c.stream)
	select {
	case <-creditWait:
	case err := <-c.done:
		t.Fatalf("WriteFile ended with %v before it waited for send credit", err)
	case <-time.After(5 * time.Second):
		t.Fatal("WriteFile never reached the send credit wait")
	}
}

// TestRelayWriteFileNoCreditLocalExit ends a write that waits for send credit
// by the server deadline and by the caller's cancellation. Both cases first
// observe the stream waiting for credit. The deadline case keeps the caller
// live, so only the server deadline can end the call. The cancellation case
// gives the server a deadline that is far away and requires the canceled
// result before the earliest moment that deadline can fire, so the deadline
// cannot stand in for the cancellation.
func TestRelayWriteFileNoCreditLocalExit(t *testing.T) {
	t.Parallel()
	for _, code := range []connect.Code{connect.CodeDeadlineExceeded, connect.CodeCanceled} {
		t.Run(code.String(), func(t *testing.T) {
			deadline := 3 * time.Second
			if code == connect.CodeCanceled {
				deadline = 20 * time.Second
			}
			c := startWriteCall(t, deadline, 0)
			defer c.releaseWriteResult()
			c.waitForCreditWait(t)
			if code == connect.CodeCanceled {
				c.cancel()
			}
			if err := c.waitDone(t, 5*time.Second); testenv.Code(err) != code {
				t.Fatalf("WriteFile = %v, want %s", err, code)
			}
			if code == connect.CodeCanceled {
				// The server's own record must exist before its deadline can
				// fire; a server that stays pending until the deadline fails here.
				waitRelayRPCWithin(t, c.env, c.grant, code, time.Until(c.startedAt.Add(deadline)))
				for _, rec := range relayRPCRecords(c.env) {
					if rec.GrantID == c.grant && rec.Code == connect.CodeDeadlineExceeded.String() {
						t.Fatalf("the server deadline ended the call: %v", relayRPCLines(c.env, c.grant))
					}
				}
			} else {
				waitRelayRPC(t, c.env, c.grant, code)
			}
			c.relay.WaitFrame("stream close", func(f *ownsandv1.DataFrame) bool {
				return f.GetStreamId() == c.stream && f.GetRelayStreamClose() != nil
			})
			for _, f := range c.relay.Frames() {
				if f.GetStreamId() == c.stream && f.GetFileWriteChunk() != nil {
					t.Fatal("the relay forwarded a write without credit")
				}
			}
		})
	}
}
