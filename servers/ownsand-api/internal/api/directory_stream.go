// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"log/slog"
	"time"

	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/grants"
)

type streamAccess struct {
	caller      auth.Principal
	org, member string
}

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
	pass, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for key := range active {
		err := p.S.reauthorizeDataPath(auth.WithPrincipal(pass, key.caller), p.S.DB.Pool, key.org, key.member)
		if err != nil && ctx.Err() == nil {
			p.S.Logger.WarnContext(ctx, "ownsand_stream_access_lost", slog.String("organization_id", key.org), slog.String("principal_id", key.caller.ID))
			active[key] = false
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
	p.revokeAccess(ctx, revoked, sessions)
}
