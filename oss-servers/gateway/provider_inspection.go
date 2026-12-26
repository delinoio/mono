// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/routing"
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
	// AccountStatus is the status of an owned account in account.usage. It also
	// covers a key that only the vendor's usage check rejected. It is empty for a
	// shared credential.
	AccountStatus accountStatus `json:",omitempty"`
}

// Use the routing namespace and account exactly as dispatch does. An expired
// quota is unknown even if the retention sweep has not run yet.
func (s *state) keyInfo(ws string, c credential, now time.Time) keyInfo {
	candidate := c.candidate(ws)
	info := keyInfo{credentialInfo: masked(c), Quota: s.Routing.Quota(candidate, now), CooldownUntil: s.Routing.Cooldown(candidate, now), Block: s.Routing.Block(candidate, now)}
	if c.Owner != "" {
		info.AccountStatus, _ = s.accountStatus(ws, c, now)
	}
	return info
}

func (s *state) providerInfo(ws string, cfg settings, now time.Time) []providerInfo {
	out := []providerInfo{}
	index := map[string]map[string]modelHealth{}
	for _, p := range namedSettings(cfg.Providers) {
		index[p.Name] = map[string]modelHealth{}
		out = append(out, providerInfo{provider: p, Models: index[p.Name]})
	}
	for _, a := range cfg.Aliases {
		for _, r := range s.resolvedRoutes(ws, s.space(ws), a.Routes, now) {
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
