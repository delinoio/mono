// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/delinoio/mono/oss/gateway/catalog"
	"github.com/delinoio/mono/oss/gateway/routing"
	"github.com/delinoio/mono/oss/gateway/secrets"
)

type healthProbe struct {
	candidate routing.Candidate
	epoch     uint64
	provider  provider
	key       credential
}

// Only explicitly enabled OpenAI-compatible model indexes are probed.
// Use an empty health history for policy checks so an unhealthy model can
// recover. Never repurpose a user-restricted key for a background request.
func (g *gateway) claimProbe(s *state, now time.Time) (healthProbe, bool) {
	if g.cloud != nil && !g.cloud.Allowed(&s.Hybrid, now) {
		return healthProbe{}, false
	}
	for ws, sp := range s.Spaces {
		cfg := sp.Config
		if cfg.Health.ProbeInterval <= 0 {
			continue
		}
		for _, a := range cfg.Aliases {
			for _, r := range a.Routes {
				p := cfg.Providers[r.Provider]
				k, found := sp.Credentials[r.Key]
				if p.Mock || !slices.Contains(p.Operations, "/v1/models") || k.Users != nil || k.Keys != nil ||
					(p.RequiresKey || r.Key != "") && (!found || k.Provider != p.Name) {
					continue
				}
				c := routing.Candidate{
					Namespace: ws, Provider: r.Provider, Model: r.Model, Key: r.Key, QuotaGroup: k.QuotaGroup,
					Account: r.Provider + "/" + cmp.Or(k.Account, r.Key), Local: p.Local, Region: r.Region, RetentionDays: r.RetentionDays, Models: k.Models,
				}
				req := routing.Request{Workspace: ws, Key: "probe", IP: "127.0.0.1", Model: a.Name}
				route := routing.Alias{Workspace: ws, Name: a.Name, LocalOnly: a.LocalOnly, Candidates: []routing.Candidate{c}}
				var policy routing.State
				if _, err := policy.Plan(req, route, []routing.Policy{cfg.Policy.Access}, now); err != nil {
					continue
				}
				if s.Routing.ClaimProbe(c, now, cfg.Health) {
					return healthProbe{c, sp.Epoch, p, k}, true
				}
			}
		}
	}
	return healthProbe{}, false
}

// Capture status and quota metadata even when catalog parsing fails.
type probeTransport struct {
	status int
	header http.Header
}

func (t *probeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(req)
	if resp != nil {
		t.status, t.header = resp.StatusCode, resp.Header
	}
	return resp, err
}

func (p healthProbe) check(ctx context.Context, key string) (routing.Outcome, http.Header) {
	var transport probeTransport
	models, err := catalog.Fetch(ctx, &http.Client{Transport: &transport}, p.provider.BaseURL, key)
	switch transport.status {
	case 401:
		return routing.Unauthorized, transport.header
	case 402:
		return routing.Exhausted, transport.header
	case 403:
		// A key can lack only the permission to list models. That does not
		// show that the credential or the provider is unusable.
		return "", transport.header
	case 429:
		return routing.Throttled, transport.header
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return routing.Timeout, nil
	}
	if err == nil && slices.ContainsFunc(models, func(m catalog.Update) bool { return m.ID == p.candidate.Model }) {
		return routing.Success, transport.header
	}
	return routing.Failure, transport.header
}

func (g *gateway) probe(ctx context.Context) error {
	var p healthProbe
	var due bool
	err := g.db.Update(ctx, func(s *state) error { p, due = g.claimProbe(s, time.Now().UTC()); return nil })
	if err != nil || !due {
		return err
	}
	call, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c := p.candidate
	var key string
	var refreshErr error
	if c.Key != "" {
		key, refreshErr = secrets.Resolve(call, g.key, c.Namespace, c.Key, p.key.Value)
	}
	started := time.Now()
	var outcome routing.Outcome
	var header http.Header
	if refreshErr == nil {
		// A store lookup may have outlasted a grant, policy or credential.
		if err := g.db.View(ctx, func(s *state) error {
			if !p.current(s) || (g.cloud != nil && !g.cloud.Allowed(&s.Hybrid, time.Now())) {
				return errDenied
			}
			return nil
		}); err != nil {
			return err
		}
		started = time.Now()
		outcome, header = p.check(call, key)
	}
	elapsed := time.Since(started)
	return g.db.Update(ctx, func(s *state) error {
		if !p.current(s) {
			return nil
		}
		now := time.Now().UTC()
		sp := s.Spaces[c.Namespace]
		if c.Key != "" {
			k := sp.Credentials[c.Key]
			k.Status.Record(started.UTC(), refreshErr)
			sp.Credentials[c.Key] = k
		}
		if refreshErr == nil {
			s.Routing.UpdateQuota(c, header, now)
			s.Routing.ObserveProbe(c, outcome, header, elapsed, now, sp.Config.Health)
		}
		return nil
	})
}

func (p healthProbe) current(s *state) bool {
	c := p.candidate
	sp := s.Spaces[c.Namespace]
	if sp == nil || sp.Epoch != p.epoch || sp.Config.Providers[c.Provider].BaseURL != p.provider.BaseURL {
		return false
	}
	k, ok := sp.Credentials[c.Key]
	return c.Key == "" || ok && k.Revision == p.key.Revision
}
