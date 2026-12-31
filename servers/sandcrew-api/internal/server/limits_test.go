// SPDX-License-Identifier: FSL-1.1-ALv2

package server

import (
	"fmt"
	"net/netip"
	"testing"
	"time"

	"connectrpc.com/connect"
	rpc "github.com/delinoio/mono/protos/delino/sandcrew/v1/sandcrewv1connect"
)

func TestLimits(t *testing.T) {
	t.Parallel()
	now := time.Now()
	l := NewLimits(func() time.Time { return now })
	check := func(err error, ok bool) {
		t.Helper()
		if ok && err != nil || !ok && connect.CodeOf(err) != connect.CodeResourceExhausted {
			t.Fatal(ok, err)
		}
	}
	ip := netip.MustParseAddr("127.0.0.1")
	for i := range 61 {
		check(l.Address(ip), i < 60)
		check(l.RPC(rpc.SessionServiceSendMessageProcedure, "u", "org"), i < 60)
		check(l.RPC(rpc.SessionServiceCreateSessionProcedure, fmt.Sprint(i), "org"), i < 60)
	}
	check(l.RPC(rpc.SessionServiceCancelTurnProcedure, "u", "other"), false)
	for i := range 11 {
		check(l.RPC(rpc.SessionServiceRestartSessionFromTranscriptProcedure, "60", "other"), i < 10)
	}
	now = now.Add(time.Second / 2)
	check(l.Address(ip), true)
	check(l.Address(ip), false)
	now = now.Add(6 * time.Second)
	check(l.RPC(rpc.SessionServiceCreateSessionProcedure, "60", "other"), true)
}
