// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"cmp"
	"time"

	"github.com/delinoio/mono/oss/gateway/routing"
)

type modelHealth struct {
	Attempts, Successes, Errors, Timeouts            int64
	SuccessRate                                      *float64
	MeanLatencyMS                                    *float64
	Status                                           string
	LastObserved, LastProbe, IncidentAt, RecoveredAt time.Time
}

type providerInfo struct {
	provider
	Models map[string]modelHealth
}

type keyInfo struct {
	credentialInfo
	Quota         routing.Quota
	CooldownUntil *time.Time
	// Block explains an active cooldown. It is null when the credential is
	// available.
	Block *routing.Block
}

func (c credential) candidate(ws string) routing.Candidate {
	return routing.Candidate{Namespace: ws, Provider: c.Provider, Account: c.Provider + "/" + cmp.Or(c.Account, c.Name), Key: c.Name, QuotaGroup: c.QuotaGroup}
}

// Use the routing namespace and account exactly as dispatch does. An expired
// quota is unknown even if the retention sweep has not run yet.
func (s *state) keyInfo(ws string, c credential, now time.Time) keyInfo {
	candidate := c.candidate(ws)
	return keyInfo{masked(c), s.Routing.Quota(candidate, now), s.Routing.Cooldown(candidate, now), s.Routing.Block(candidate, now)}
}

func (s *state) providerInfo(ws string, cfg settings, now time.Time) []providerInfo {
	out := []providerInfo{}
	index := map[string]map[string]modelHealth{}
	for _, p := range namedSettings(cfg.Providers) {
		index[p.Name] = map[string]modelHealth{}
		out = append(out, providerInfo{provider: p, Models: index[p.Name]})
	}
	for _, a := range cfg.Aliases {
		for _, r := range a.Routes {
			models := index[r.Provider]
			if _, seen := models[r.Model]; seen || models == nil || cfg.Providers[r.Provider].Mock {
				continue
			}
			h := s.Routing.Health(routing.Candidate{Namespace: ws, Provider: r.Provider, Model: r.Model})
			row := modelHealth{Attempts: h.Attempts, Successes: h.Successes, Errors: h.Attempts - h.Successes, Timeouts: h.Timeouts, Status: "unknown", LastObserved: h.LastObserved, LastProbe: h.LastProbe, IncidentAt: h.IncidentAt, RecoveredAt: h.RecoveredAt}
			if h.Attempts > 0 {
				rate, ms := h.SuccessRate(), float64(h.Latency)/float64(time.Millisecond)
				row.SuccessRate, row.MeanLatencyMS = &rate, &ms
				switch {
				case now.Sub(h.LastObserved) > time.Hour:
					row.Status = "stale"
				case h.Unhealthy:
					row.Status = "unhealthy"
				default:
					row.Status = "healthy"
				}
			}
			models[r.Model] = row
		}
	}
	return out
}
