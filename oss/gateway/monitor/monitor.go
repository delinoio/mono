// SPDX-License-Identifier: Apache-2.0

// Package monitor stores only aggregate telemetry, incident history and signed
// delivery work. Mutations run inside the caller's database transaction.
package monitor

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"regexp"
	"time"
)

type Kind string

const (
	Anomaly     Kind = "anomaly"
	Incident    Kind = "incident"
	Budget      Kind = "budget"
	Retirement  Kind = "retirement"
	RuntimeStop Kind = "run.stop"
)

type Sample struct {
	Workspace, Key, Provider, Model string
	Tokens, MicroUSD                int64
	Failed, Mock, KeyFailure        bool
	Latency                         time.Duration
}

type Rule struct {
	Name              string
	Kind              Kind
	Dimension, Metric string
	Threshold         float64
	Destination       string
	MaxAttempts       int
}

type Config struct {
	Rules   []Rule
	Publish []Publication
}

type State struct {
	Workspaces map[string]*Workspace
}

type Workspace struct {
	Config     Config
	History    map[string]map[int64]*Stats
	Services   map[string]*Service
	Deliveries []Delivery
	Alerts     []Alert `json:",omitempty"`
	Active     map[string]bool
	// Ends records the end of the bounded window that an active latch belongs
	// to. Purge drops such a latch after the window leaves history retention.
	Ends      map[string]time.Time `json:",omitempty"`
	LastPurge time.Time
}

func (s *State) workspace(id string) *Workspace {
	if s.Workspaces == nil {
		s.Workspaces = make(map[string]*Workspace)
	}
	if s.Workspaces[id] == nil {
		s.Workspaces[id] = &Workspace{History: make(map[string]map[int64]*Stats), Services: make(map[string]*Service), Active: make(map[string]bool)}
	}
	return s.Workspaces[id]
}

var errConfig = errors.New("invalid monitoring configuration or destination")
var name = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9 _-]{0,63}$`)

func (cfg Config) Validate(workspace string) error {
	seen := make(map[string]bool)
	for _, r := range cfg.Rules {
		if !name.MatchString(r.Name) || seen[r.Name] || r.Threshold <= 0 || math.IsNaN(r.Threshold) || math.IsInf(r.Threshold, 0) ||
			!(r.recordOnly() || validTarget(workspace, r.Destination, r.MaxAttempts)) {
			return errConfig
		}
		seen[r.Name] = true
		switch r.Kind {
		case Anomaly:
			if r.Threshold <= 1 {
				return errConfig
			}
			switch r.Dimension {
			case "workspace", "key", "provider", "model":
			default:
				return errConfig
			}
			switch r.Metric {
			case "requests", "tokens", "cost", "error_rate":
			default:
				return errConfig
			}
		case Budget:
			if r.Threshold > 100 {
				return errConfig
			}
		case Incident, Retirement:
			if math.Trunc(r.Threshold) != r.Threshold {
				return errConfig
			}
		default:
			return errConfig
		}
	}
	seen = make(map[string]bool)
	for _, p := range cfg.Publish {
		if !name.MatchString(p.Label) || seen[p.Label] || p.Provider == "" || p.Model == "" || len(p.Fields) == 0 {
			return errConfig
		}
		seen[p.Label] = true
		for _, field := range p.Fields {
			switch field {
			case "health", "availability", "incidents", "updated":
			default:
				return errConfig
			}
		}
	}
	return nil
}

func decode(raw json.RawMessage, out any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || d.Decode(out) != nil || d.Decode(new(json.RawMessage)) != io.EOF {
		return errConfig
	}
	return nil
}

// Execute requires an authorized workspace. Only admins may configure or replay.
func (s *State) Execute(workspace, action string, input json.RawMessage, now time.Time) (any, error) {
	if workspace == "" {
		return nil, errConfig
	}
	switch action {
	case "monitor.get":
		w := s.workspace(workspace)
		deliveries := append([]Delivery(nil), w.Deliveries...)
		for i := range deliveries {
			deliveries[i].Lease = ""
		}
		return struct {
			Config     Config
			Deliveries []Delivery
			Alerts     []Alert
		}{w.Config, deliveries, append([]Alert{}, w.Alerts...)}, nil
	case "status.get":
		return s.workspace(workspace).status(now), nil
	case "monitor.configure":
		var cfg Config
		if decode(input, &cfg) != nil || cfg.Validate(workspace) != nil {
			return nil, errConfig
		}
		w := s.workspace(workspace)
		w.Config = cfg
		w.Active = make(map[string]bool)
		w.Ends = nil
		return cfg, nil
	case "monitor.replay":
		var req struct{ ID string }
		if decode(input, &req) != nil {
			return nil, errConfig
		}
		for i := range s.workspace(workspace).Deliveries {
			d := &s.Workspaces[workspace].Deliveries[i]
			if d.Event.ID == req.ID && d.Held {
				d.Held = false
				d.Attempts = 0
				d.Next = now
				return d.Event, nil
			}
		}
	}
	return nil, errors.New("unknown action or unavailable delivery")
}

type Stats struct {
	Count, Errors               int64
	Tokens, MicroUSD, LatencyMS float64
}

func (b *Stats) add(v Sample) {
	b.Count++
	if v.Failed {
		b.Errors++
	}
	b.Tokens += float64(v.Tokens)
	b.MicroUSD += float64(v.MicroUSD)
	b.LatencyMS += float64(v.Latency) / float64(time.Millisecond)
}
func (b Stats) value(metric string) float64 {
	switch metric {
	case "tokens":
		return b.Tokens
	case "cost":
		return b.MicroUSD
	case "error_rate":
		return float64(b.Errors) / float64(b.Count)
	default:
		return float64(b.Count)
	}
}

// Observe compares the current UTC hour with populated matching hours in
// the previous four weeks. Missing observations never count as zero.
func (s *State) Observe(v Sample, now time.Time) {
	record(v)
	if v.Mock || v.Workspace == "" {
		return
	}
	w := s.workspace(v.Workspace)
	w.purge(now)
	if v.Provider != "" && v.Model != "" && !v.KeyFailure {
		w.health(v, now)
	}
	start := now.UTC().Truncate(time.Hour)
	for dim, scope := range map[string]string{"workspace": v.Workspace, "key": v.Key, "provider": v.Provider, "model": v.Model} {
		if scope == "" {
			continue
		}
		k := dim + ":" + scope
		if w.History[k] == nil {
			w.History[k] = make(map[int64]*Stats)
		}
		windows := w.History[k]
		bucket := windows[start.Unix()]
		if bucket == nil {
			bucket = &Stats{}
			windows[start.Unix()] = bucket
		}
		bucket.add(v)
		for _, r := range w.Config.Rules {
			if r.Kind != Anomaly || r.Dimension != dim {
				continue
			}
			var sum, count float64
			for week := 1; week <= 4; week++ {
				b := windows[start.AddDate(0, 0, -7*week).Unix()]
				if b != nil {
					sum += b.value(r.Metric)
					count++
				}
			}
			if count == 0 {
				continue
			}
			baseline := sum / count
			observed := bucket.value(r.Metric)
			if observed > baseline*r.Threshold {
				w.enqueue(r, Event{Workspace: v.Workspace, Scope: scope, Start: start, End: start.Add(time.Hour), Baseline: baseline, Observed: observed}, now)
			}
		}
	}
}

// Notify evaluates consumption percentages and days before model retirement.
// A rule fires again after the scope returns to its permitted range.
func (s *State) Notify(workspace string, kind Kind, scope string, value float64, now time.Time) {
	s.NotifyUntil(workspace, kind, scope, value, time.Time{}, now)
}

// NotifyUntil is Notify for a scope that identifies one bounded window, such
// as a calendar budget period, which ends at end. Each window keeps its own
// latch, so a late value for an earlier window cannot change the latch of a
// later window. The latch is kept for the history retention period after the
// window ends to absorb late settlements, and is then purged.
func (s *State) NotifyUntil(workspace string, kind Kind, scope string, value float64, end, now time.Time) {
	if workspace == "" || scope == "" || math.IsNaN(value) || math.IsInf(value, 0) {
		return
	}
	w := s.workspace(workspace)
	for _, r := range w.Config.Rules {
		if r.Kind != kind {
			continue
		}
		k := r.Name + ":" + scope
		active := kind == Budget && value >= r.Threshold || kind == Retirement && value <= r.Threshold
		if !active {
			// An absent latch is inactive. Deleting it keeps the per-window
			// latches bounded.
			delete(w.Active, k)
			delete(w.Ends, k)
			continue
		}
		if !w.Active[k] {
			w.enqueue(r, Event{Workspace: workspace, Scope: scope, Start: now, Observed: value}, now)
		}
		if w.Active == nil {
			w.Active = make(map[string]bool)
		}
		w.Active[k] = true
		if !end.IsZero() {
			if w.Ends == nil {
				w.Ends = make(map[string]time.Time)
			}
			w.Ends[k] = end
		}
	}
}

func (w *Workspace) purge(now time.Time) {
	if now.Before(w.LastPurge.Add(time.Hour)) {
		return
	}
	w.LastPurge = now
	cutoff := now.Add(-30 * 24 * time.Hour)
	for k, end := range w.Ends {
		if end.Before(cutoff) {
			delete(w.Active, k)
			delete(w.Ends, k)
		}
	}
	for k, byTime := range w.History {
		for t := range byTime {
			if t < cutoff.Unix() {
				delete(byTime, t)
			}
		}
		if len(byTime) == 0 {
			delete(w.History, k)
		}
	}
	for k, svc := range w.Services {
		svc.purge(cutoff)
		if svc.Updated.Before(cutoff) && svc.Failures == 0 {
			delete(w.Services, k)
		}
	}
	kept := w.Deliveries[:0]
	for _, d := range w.Deliveries {
		if d.Acknowledged.IsZero() || !d.Acknowledged.Before(cutoff) {
			kept = append(kept, d)
		}
	}
	w.Deliveries = kept
	w.purgeAlerts(cutoff)
}
