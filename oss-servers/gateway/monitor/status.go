// SPDX-License-Identifier: Apache-2.0

package monitor

import (
	"maps"
	"math/bits"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

type Publication struct {
	Provider, Model, Label string
	Fields                 []PublicField
}

// PublicField selects one part of the public status page.
type PublicField string

const (
	PublicHealth       PublicField = "health"
	PublicAvailability PublicField = "availability"
	PublicIncidents    PublicField = "incidents"
	PublicUpdated      PublicField = "updated"
)

func (PublicField) EnumValues() []string {
	return schema.Names(PublicHealth, PublicAvailability, PublicIncidents, PublicUpdated)
}

type Outage struct {
	Started   time.Time
	Recovered *time.Time
	Impact    string
}

type Service struct {
	Provider, Model string
	Updated         time.Time
	Failures        int
	Incidents       []Outage
	Days            map[string]*Stats
}
type Status struct {
	Service
	Health       string
	Availability map[string]float64
}

// incidentScope is the Scope of the incident events of a service.
func incidentScope(provider, model string) string { return provider + "/" + model }

// Prefix the provider length to avoid ambiguous names and JSONB-incompatible
// NUL separators in durable state.
func serviceID(provider, model string) string {
	return strconv.Itoa(len(provider)) + ":" + provider + model
}

func (w *Workspace) health(v Sample, now time.Time) {
	key := serviceID(v.Provider, v.Model)
	service := w.Services[key]
	if service == nil {
		service = &Service{Provider: v.Provider, Model: v.Model, Days: map[string]*Stats{}}
		w.Services[key] = service
	}
	service.Updated = now
	day := now.UTC().Format(time.DateOnly)
	if service.Days[day] == nil {
		service.Days[day] = &Stats{}
	}
	service.Days[day].add(v)
	if v.Failed {
		if service.Failures == 0 {
			service.Incidents = append(service.Incidents, Outage{Started: now, Impact: "Requests failed"})
		}
		service.Failures++
	} else if service.Failures > 0 {
		service.Incidents[len(service.Incidents)-1].Recovered = &now
		service.Failures = 0
	} else {
		return
	}

	o := service.Incidents[len(service.Incidents)-1]
	for _, r := range w.Config.Rules {
		if r.Kind == Incident && float64(service.Failures) >= r.Threshold {
			w.enqueue(r, Event{Workspace: v.Workspace, Scope: incidentScope(v.Provider, v.Model), Start: o.Started, Observed: float64(service.Failures)}, now)
		}
	}
}

func (s *Service) purge(cutoff time.Time) {
	for day := range s.Days {
		if day < cutoff.UTC().Format(time.DateOnly) {
			delete(s.Days, day)
		}
	}
	s.Incidents = slices.DeleteFunc(s.Incidents, func(v Outage) bool { return v.Recovered != nil && v.Recovered.Before(cutoff) })
}

func (v Service) health(now time.Time) string {
	switch {
	case v.Updated.IsZero():
		return "unknown"
	case now.Sub(v.Updated) > time.Hour:
		return "stale"
	case v.Failures > 0:
		return "degraded"
	default:
		return "healthy"
	}
}

func (v Service) status(now time.Time) Status {
	row := Status{Service: v, Health: v.health(now), Availability: map[string]float64{}}
	for d, b := range v.Days {
		if b.Count > 0 {
			row.Availability[d] = 100 * (1 - b.value(ErrorRate))
		}
	}
	return row
}

func (v Service) publicAvailability() map[string]float64 {
	availability := make(map[string]float64)
	for day, stats := range v.Days {
		if stats == nil || stats.Count <= 0 || stats.Errors < 0 || stats.Errors > stats.Count {
			continue
		}
		// Divide the scaled success count before converting to float. The wide
		// product keeps the calculation exact even for large request counts.
		high, low := bits.Mul64(uint64(stats.Count-stats.Errors), 10_000)
		hundredths, _ := bits.Div64(high, low, uint64(stats.Count))
		availability[day] = float64(hundredths) / 100
	}
	return availability
}

func (w *Workspace) status(now time.Time) []Status {
	result := make([]Status, 0, len(w.Services))
	for _, v := range w.Services {
		result = append(result, v.status(now))
	}
	slices.SortFunc(result, func(a, b Status) int {
		if a.Provider != b.Provider {
			return strings.Compare(a.Provider, b.Provider)
		}
		return strings.Compare(a.Model, b.Model)
	})
	return result
}

func (w *Workspace) publishes(label string) bool {
	return w != nil && slices.ContainsFunc(w.Config.Publish, func(p Publication) bool { return p.Label == label })
}

// checkLabels rejects a new public label that another workspace publishes. The
// public status page names no workspace, so the label alone must identify a
// service. A label that the workspace already publishes stays valid, so a shared
// label from an earlier version does not block other changes. The error names
// no other workspace.
func (s *State) checkLabels(workspace string, next []Publication) error {
	own := s.Workspaces[workspace]
	for i, p := range next {
		if own.publishes(p.Label) {
			continue
		}
		for id, other := range s.Workspaces {
			if id != workspace && other.publishes(p.Label) {
				return schema.New(errConfig, schema.Path("Publish", i, "Label"), "The public status page already uses this label.", "Use a different label.")
			}
		}
	}
	return nil
}

// PublicStatus deliberately has no fields for upstream addresses, provider IDs,
// request or traffic counts. Only a separately configured label is public.
type PublicStatus struct {
	Label        string
	Health       string             `json:",omitempty"`
	Availability map[string]float64 `json:",omitempty"`
	Incidents    []Outage           `json:",omitempty"`
	Updated      *time.Time         `json:",omitempty"`
}

func (s *State) Public(now time.Time) []PublicStatus {
	result := []PublicStatus{}
	seen := make(map[string]int)
	// The order of the workspaces decides the number of a shared label, so it
	// must not change between two reads.
	for _, id := range slices.Sorted(maps.Keys(s.Workspaces)) {
		w := s.Workspaces[id]
		for _, p := range w.Config.Publish {
			row := PublicStatus{Label: p.Label}
			// An earlier version accepted one label in two workspaces. A label
			// cannot contain parentheses, so a numbered label is never taken.
			seen[p.Label]++
			if n := seen[p.Label]; n > 1 {
				row.Label += " (" + strconv.Itoa(n) + ")"
			}
			v := w.Services[serviceID(p.Provider, p.Model)]
			if v == nil {
				v = &Service{}
			}
			for _, field := range p.Fields {
				switch field {
				case PublicHealth:
					row.Health = v.health(now)
				case PublicAvailability:
					row.Availability = v.publicAvailability()
				case PublicIncidents:
					row.Incidents = v.Incidents
				case PublicUpdated:
					if !v.Updated.IsZero() {
						updated := v.Updated
						row.Updated = &updated
					}
				}
			}
			result = append(result, row)
		}
	}
	slices.SortFunc(result, func(a, b PublicStatus) int { return strings.Compare(a.Label, b.Label) })
	return result
}
