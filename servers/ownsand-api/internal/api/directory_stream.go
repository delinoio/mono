// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"time"

	"golang.org/x/sync/errgroup"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/servers/internal/connectcode"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/grants"
)

const directoryStreamCheckConcurrency = 16

type streamAccess struct {
	caller      auth.Principal
	org, member string
}

type streamAccessLossReason string

const (
	streamAccessLossDenied               streamAccessLossReason = "denied"
	streamAccessLossDirectoryUnavailable streamAccessLossReason = "directory_unavailable"
	streamAccessLossPassDeadline         streamAccessLossReason = "pass_deadline"
)

func (p *DataPlane) WatchDirectory(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.checkStreams(ctx)
		}
	}
}

func (p *DataPlane) checkStreams(ctx context.Context) {
	active := map[streamAccess]bool{}
	p.mu.Lock()
	for _, s := range p.sessions {
		active[streamAccess{s.principal, s.orgID, s.membership.ID}] = true
	}
	p.mu.Unlock()
	for _, g := range p.Grants.Requests() {
		active[streamAccess{g.Principal, g.OrgID, g.Membership.ID}] = true
	}
	// Bound the whole pass even if Accounts is unreachable. A missed check
	// closes the affected data path, but never deletes a resource.
	pass, cancel := context.WithTimeout(ctx, p.S.directoryPass())
	defer cancel()
	deadline, _ := pass.Deadline()
	keys := slices.Collect(maps.Keys(active))
	allowed := make([]bool, len(keys))
	failures := make([]error, len(keys))
	late := make([]bool, len(keys))
	var checks errgroup.Group
	checks.SetLimit(directoryStreamCheckConcurrency)
	for i, key := range keys {
		if pass.Err() != nil {
			break
		}
		checks.Go(func() error {
			// A slot can become free after the pass expired.
			if pass.Err() == nil {
				err := p.S.reauthorizeDataPath(auth.WithPrincipal(pass, key.caller), p.S.DB.Pool, key.org, key.member)
				late[i] = !time.Now().Before(deadline)
				allowed[i] = err == nil && !late[i]
				if !allowed[i] {
					failures[i] = err
				}
			}
			return nil
		})
	}
	_ = checks.Wait()
	if ctx.Err() != nil {
		return
	}
	for i, key := range keys {
		active[key] = allowed[i]
		if !allowed[i] {
			reason, code := streamAccessLoss(failures[i], late[i])
			p.S.Logger.WarnContext(ctx, "ownsand_stream_access_lost",
				slog.String("organization_id", key.org),
				slog.String("principal_id", key.caller.ID),
				slog.String("reason", string(reason)),
				slog.String("code", string(code)))
		}
	}
	denied := func(key streamAccess) bool { allowed, checked := active[key]; return checked && !allowed }
	revoked := p.Grants.RemoveMatching(func(g *grants.Grant) bool { return denied(streamAccess{g.Principal, g.OrgID, g.Membership.ID}) })
	p.mu.Lock()
	var sessions []*session
	for id, s := range p.sessions {
		if denied(streamAccess{s.principal, s.orgID, s.membership.ID}) {
			sessions = append(sessions, s)
			delete(p.sessions, id)
		}
	}
	p.mu.Unlock()
	p.revokeAccess(ctx, revoked, sessions, revocationTryQueue)
}

func streamAccessLoss(err error, late bool) (streamAccessLossReason, productaccess.Code) {
	code := directoryFailureCode(err)
	if err == nil {
		return streamAccessLossPassDeadline, code
	}
	cause := err
	var mapped *directoryAccessError
	if errors.As(err, &mapped) {
		cause = mapped.failure
	}
	switch {
	case errors.Is(cause, productaccess.ErrDenied):
		return streamAccessLossDenied, code
	case late:
		return streamAccessLossPassDeadline, code
	case errors.Is(cause, productaccess.ErrUnavailable):
		return streamAccessLossDirectoryUnavailable, code
	}
	switch connectcode.Of(cause) {
	case connect.CodeNotFound, connect.CodePermissionDenied, connect.CodeUnauthenticated:
		return streamAccessLossDenied, code
	}
	return streamAccessLossDirectoryUnavailable, code
}
