// SPDX-License-Identifier: FSL-1.1-ALv2

// Package server holds the rate limits of the browser RPCs.
package server

import (
	"errors"
	"net/netip"
	"time"

	"connectrpc.com/connect"
	rpc "github.com/delinoio/mono/protos/delino/sandcrew/v1/sandcrewv1connect"
	"github.com/delinoio/mono/servers/internal/ratelimit"
)

type Limits struct {
	address, input, createUser, createOrg, passThrough *ratelimit.Limiter
}

func NewLimits(now func() time.Time) *Limits {
	return &Limits{
		address:     ratelimit.New(2, 60, now),
		input:       ratelimit.New(1, 60, now),
		createUser:  ratelimit.New(10.0/60, 10, now),
		createOrg:   ratelimit.New(1, 60, now),
		passThrough: ratelimit.New(1, 30, now),
	}
}

func exhausted() error {
	return connect.NewError(connect.CodeResourceExhausted, errors.New("rate limit exceeded"))
}

func (l *Limits) Address(ip netip.Addr) error {
	if ok, _ := l.address.Allow(ip.Unmap().String(), 1); !ok {
		return exhausted()
	}
	return nil
}

// RPC charges authenticated input, creation and pass-through calls. Refund the
// user reservation when the organization's limit prevents creation.
func (l *Limits) RPC(procedure, user, org string) error {
	switch procedure {
	case rpc.SessionServiceCreateSessionProcedure,
		rpc.SessionServiceRestartSessionFromTranscriptProcedure:
		ok, _, refund := l.createUser.Reserve(user)
		if !ok {
			return exhausted()
		}
		if ok, _ := l.createOrg.Allow(org, 1); !ok {
			refund()
			return exhausted()
		}
	case rpc.SessionServiceSendMessageProcedure,
		rpc.SessionServiceAnswerPermissionProcedure,
		rpc.SessionServiceCancelTurnProcedure,
		rpc.SessionServiceSetSessionModeProcedure,
		rpc.SessionServiceSetSessionConfigOptionProcedure:
		if ok, _ := l.input.Allow(user, 1); !ok {
			return exhausted()
		}
	case rpc.OrganizationServiceListOrganizationsProcedure,
		rpc.OrganizationServiceListRunnerProfilesProcedure,
		rpc.OrganizationServiceUpdateOrganizationSettingsProcedure,
		rpc.OrganizationServiceAllowRunnerProfileProcedure:
		if ok, _ := l.passThrough.Allow(user, 1); !ok {
			return exhausted()
		}
	}
	return nil
}
