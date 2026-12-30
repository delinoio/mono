// SPDX-License-Identifier: Apache-2.0

// Package monitor stores only aggregate telemetry, incident history and signed
// delivery work. Mutations run inside the caller's database transaction.
package monitor

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

type Kind string

const (
	Anomaly     Kind = "anomaly"
	Incident    Kind = "incident"
	Budget      Kind = "budget"
	Retirement  Kind = "retirement"
	RuntimeStop Kind = "run.stop"
	// PoolCapacity, CredentialState and Renewal watch the accounts of people.
	PoolCapacity    Kind = "pool"
	CredentialState Kind = "credential"
	Renewal         Kind = "renewal"
)

type Sample struct {
	Workspace, Key, Provider, Model string
	Tokens, MicroUSD                int64
	Failed, Mock, KeyFailure        bool
	Latency                         time.Duration
}

// EnumValues omits RuntimeStop, because only the gateway creates that event.
func (Kind) EnumValues() []string {
	return schema.Names(Anomaly, Budget, Incident, Retirement, PoolCapacity, CredentialState, Renewal)
}

// Dimension groups the samples of an anomaly rule.
type Dimension string

const (
	ByWorkspace Dimension = "workspace"
	ByKey       Dimension = "key"
	ByProvider  Dimension = "provider"
	ByModel     Dimension = "model"
)

func (Dimension) EnumValues() []string {
	return schema.Names(ByWorkspace, ByKey, ByProvider, ByModel)
}

// Metric is the value that an anomaly rule compares with its baseline.
type Metric string

const (
	Requests  Metric = "requests"
	Tokens    Metric = "tokens"
	Cost      Metric = "cost"
	ErrorRate Metric = "error_rate"
)

// A pool rule uses one of these metrics instead.
const (
	// Unavailable is the percentage of the accounts that cannot serve now. It is
	// the default.
	Unavailable Metric = "unavailable"
	// Depletion is the number of hours until no account is expected to have
	// allowance.
	Depletion Metric = "depletion"
)

var (
	anomalyMetrics = schema.Names(Requests, Tokens, Cost, ErrorRate)
	poolMetrics    = schema.Names(Unavailable, Depletion)
)

func (Metric) EnumValues() []string { return slices.Concat(anomalyMetrics, poolMetrics) }

type Rule struct {
	Name        string
	Kind        Kind
	Dimension   Dimension
	Metric      Metric
	Threshold   float64
	Destination string
	MaxAttempts int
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
	// Discarded counts the held deliveries that retention removed.
	Discarded int `json:",omitempty"`
	// Announced lists the open incidents that already have a webhook event.
	Announced []Announcement `json:",omitempty"`
	Alerts    []Alert        `json:",omitempty"`
	Active    map[string]bool
	// Ends records the end of the bounded window that an active latch belongs
	// to. Purge drops such a latch after the window leaves history retention.
	Ends      map[string]time.Time `json:",omitempty"`
	LastPurge time.Time
}

// ValidState checks durable fields without requiring a live webhook endpoint.
func (s *State) ValidState() bool {
	labels := map[string]bool{}
	for id, w := range s.Workspaces {
		if w == nil || w.Config.validate(id, false) != nil {
			return false
		}
		for _, p := range w.Config.Publish {
			if labels[p.Label] {
				return false
			}
			labels[p.Label] = true
		}
		for _, d := range w.Deliveries {
			if d.Held && d.HeldAt.IsZero() {
				return false
			}
		}
	}
	return true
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

const invalidName = "Use 1 to 64 letters, digits, spaces, underscores or hyphens. Start with a letter or digit."

var name = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9 _-]{0,63}$`)

func (cfg Config) Validate(workspace string) error {
	return cfg.validate(workspace, true)
}

func (cfg Config) validate(workspace string, checkTargets bool) error {
	seen := make(map[string]bool)
	for i, r := range cfg.Rules {
		path := schema.Path("Rules", i)
		invalid := func(field, message, hint string) error {
			return schema.New(errConfig, path+schema.Path(field), message, hint)
		}
		switch {
		case !name.MatchString(r.Name):
			return invalid("Name", invalidName, "")
		case seen[r.Name]:
			return invalid("Name", "Each rule needs a different name.", "")
		case r.Threshold <= 0 || math.IsNaN(r.Threshold) || math.IsInf(r.Threshold, 0):
			return invalid("Threshold", "The threshold must be positive.", "")
		case r.recordOnly():
		case r.Destination == "":
			return invalid("Destination", "Delivery attempts need a webhook destination.", "Omit Destination and MaxAttempts to record the alerts without a webhook.")
		case r.MaxAttempts < 1 || r.MaxAttempts > 20:
			return invalid("MaxAttempts", "This number must be from 1 to 20.", "")
		case checkTargets && !validTarget(workspace, r.Destination, r.MaxAttempts):
			return invalid("Destination", "This webhook destination is not configured for the workspace.", "Use the Name of an entry for this workspace in the WEBHOOKS setting.")
		}
		seen[r.Name] = true
		if r.Dimension != "" && !slices.Contains(r.Dimension.EnumValues(), string(r.Dimension)) {
			return schema.OneOf(errConfig, path+"/Dimension", r.Dimension)
		}
		if r.Metric != "" && !slices.Contains(r.Metric.EnumValues(), string(r.Metric)) {
			switch r.Kind {
			case Anomaly:
				return invalid("Metric", "The metric of an anomaly rule must be requests, tokens, cost or error_rate.", "")
			case PoolCapacity:
				return invalid("Metric", "The metric of a pool rule must be unavailable or depletion.", "")
			default:
				return schema.OneOf(errConfig, path+"/Metric", r.Metric)
			}
		}
		switch r.Kind {
		case Anomaly:
			if r.Threshold <= 1 {
				return invalid("Threshold", "An anomaly threshold is a multiple of the baseline and must be greater than 1.", "")
			}
			if !slices.Contains(r.Dimension.EnumValues(), string(r.Dimension)) {
				return schema.OneOf(errConfig, path+"/Dimension", r.Dimension)
			}
			if !slices.Contains(anomalyMetrics, string(r.Metric)) {
				return invalid("Metric", "The metric of an anomaly rule must be requests, tokens, cost or error_rate.", "")
			}
		case Budget:
			if r.Threshold > 100 {
				return invalid("Threshold", "A budget threshold is a percentage and must be at most 100.", "")
			}
		case PoolCapacity:
			if r.Metric != "" && !slices.Contains(poolMetrics, string(r.Metric)) {
				return invalid("Metric", "The metric of a pool rule must be unavailable or depletion.", "")
			}
			if r.Metric != Depletion && r.Threshold > 100 {
				return invalid("Threshold", "This threshold is a percentage of the accounts and must be at most 100.", "")
			}
		case Incident, Retirement, CredentialState, Renewal:
			if math.Trunc(r.Threshold) != r.Threshold {
				return invalid("Threshold", "This threshold must be a whole number.", "Incident rules count failures. Retirement, credential and renewal rules count days.")
			}
		default:
			return schema.OneOf(errConfig, path+"/Kind", r.Kind)
		}
	}
	seen = make(map[string]bool)
	for i, p := range cfg.Publish {
		path := schema.Path("Publish", i)
		switch {
		case !name.MatchString(p.Label):
			return schema.New(errConfig, path+"/Label", invalidName, "")
		case seen[p.Label]:
			return schema.New(errConfig, path+"/Label", "Each publication needs a different label.", "")
		case p.Provider == "":
			return schema.New(errConfig, path+"/Provider", "A publication needs a provider.", "")
		case p.Model == "":
			return schema.New(errConfig, path+"/Model", "A publication needs an upstream model.", "")
		case len(p.Fields) == 0:
			return schema.New(errConfig, path+"/Fields", "Select at least one field to publish.", "")
		}
		seen[p.Label] = true
		for j, field := range p.Fields {
			if !slices.Contains(field.EnumValues(), string(field)) {
				return schema.OneOf(errConfig, path+schema.Path("Fields", j), field)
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

// ReplayInput selects one held delivery by its event ID.
type ReplayInput struct{ ID string }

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
			Discarded  int
			Alerts     []Alert
		}{w.Config, deliveries, w.Discarded, append([]Alert{}, w.Alerts...)}, nil
	case "status.get":
		return s.workspace(workspace).status(now), nil
	case "monitor.configure":
		var cfg Config
		if err := schema.Decode(input, &cfg, errConfig); err != nil {
			return nil, err
		}
		if err := cfg.Validate(workspace); err != nil {
			return nil, err
		}
		if err := s.checkLabels(workspace, cfg.Publish); err != nil {
			return nil, err
		}
		s.workspace(workspace).configure(cfg)
		return cfg, nil
	case "monitor.replay":
		var req ReplayInput
		if err := schema.Decode(input, &req, errConfig); err != nil {
			return nil, err
		}
		for i := range s.workspace(workspace).Deliveries {
			d := &s.Workspaces[workspace].Deliveries[i]
			if d.Event.ID == req.ID && d.Held {
				d.Held = false
				d.HeldAt = time.Time{}
				d.Attempts = 0
				d.Next = now
				return d.Event, nil
			}
		}
		return nil, schema.New(errConfig, "/ID", "No held delivery of this workspace has this event ID.", "Call monitor.get and use the Event.ID of a delivery with Held set to true.")
	}
	return nil, errors.New("unknown action or unavailable delivery")
}

func (w *Workspace) configure(cfg Config) {
	previous := make(map[string]Rule, len(w.Config.Rules))
	for _, rule := range w.Config.Rules {
		previous[rule.Name] = rule
	}
	unchanged := make(map[string]bool, len(cfg.Rules))
	for _, rule := range cfg.Rules {
		unchanged[rule.Name] = previous[rule.Name] == rule
	}
	keep := func(key string) bool {
		// Rule names cannot contain colons, but scopes can.
		name, _, ok := strings.Cut(key, ":")
		return ok && unchanged[name]
	}
	for key := range w.Active {
		if !keep(key) {
			delete(w.Active, key)
		}
	}
	for key := range w.Ends {
		if !keep(key) {
			delete(w.Ends, key)
		}
	}
	w.Config = cfg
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
func (b Stats) value(metric Metric) float64 {
	switch metric {
	case Tokens:
		return b.Tokens
	case Cost:
		return b.MicroUSD
	case ErrorRate:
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
	for dim, scope := range map[Dimension]string{ByWorkspace: v.Workspace, ByKey: v.Key, ByProvider: v.Provider, ByModel: v.Model} {
		if scope == "" {
			continue
		}
		k := string(dim) + ":" + scope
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
	s.notify(workspace, kind, scope, func(r Rule) (float64, bool) {
		return value, kind == Budget && value >= r.Threshold || kind == Retirement && value <= r.Threshold
	}, end, now)
}

func (s *State) notify(workspace string, kind Kind, scope string, evaluate func(Rule) (value float64, active bool), end, now time.Time) {
	w := s.workspace(workspace)
	for _, r := range w.Config.Rules {
		if r.Kind != kind {
			continue
		}
		k := r.Name + ":" + scope
		value, active := evaluate(r)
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

// latchRetention is how long history, the latch of an ended window,
// acknowledged and held deliveries and recorded alerts stay.
const latchRetention = 30 * 24 * time.Hour

func (w *Workspace) purge(now time.Time) {
	if now.Before(w.LastPurge.Add(time.Hour)) {
		return
	}
	w.LastPurge = now
	cutoff := now.Add(-latchRetention)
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
	discarded, workspace := 0, ""
	for _, d := range w.Deliveries {
		switch {
		case !d.Acknowledged.IsZero() && d.Acknowledged.Before(cutoff):
		case d.Held && d.HeldAt.Before(cutoff):
			discarded++
			workspace = d.Event.Workspace
		default:
			// A pending delivery stays until it is acknowledged or held.
			kept = append(kept, d)
		}
	}
	w.Deliveries = kept
	if discarded > 0 {
		w.Discarded += discarded
		slog.Warn("held webhook deliveries discarded", "workspace_id", workspace, "count", discarded, "total", w.Discarded)
	}
	w.purgeAnnouncements()
	w.purgeAlerts(cutoff)
}
