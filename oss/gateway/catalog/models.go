// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/oss/gateway/metering"
)

// Prices are decimal USD per token. An absent rate differs from an explicit zero.
type Update struct {
	ID, InputUSD, OutputUSD string
	Context                 int64
	Features                []string
	RetiresAt               *time.Time
	Replacement             string
	// CachedUSD is the cache-read rate. CacheWriteUSD applies to all cache
	// lifetimes. Without them, those tokens use the input rate.
	CachedUSD     string               `json:",omitempty"`
	CacheWriteUSD string               `json:",omitempty"`
	Tiers         []metering.PriceTier `json:",omitempty"`
	// Deprecated reports that the provider's public API no longer serves the
	// model. It does not stop a route.
	Deprecated bool `json:",omitempty"`
}

// Source names who supplied a fact. A manual value always wins over a value
// from the provider or models.dev, until model.set clears it. A provider value
// wins over a value from models.dev.
type Source string

const (
	Manual    Source = "manual"
	Provider  Source = "provider"
	ModelsDev Source = "models.dev"
)

type Origin struct {
	Source      Source
	RefreshedAt time.Time
}

type Price struct {
	At time.Time
	Rates
}

type Model struct {
	Update
	Provider string
	Fields   map[string]Origin
	History  []Price
	Stale    bool
	// Hidden holds a source whose values a higher source partly replaces.
	Hidden map[Source]Layer `json:",omitempty"`
	// Review holds a price change that waits for a decision.
	Review *Review `json:",omitempty"`
	// ReferenceID and ReferenceAt name the models.dev provider and the time of
	// the data that this model reflects.
	ReferenceID string    `json:",omitempty"`
	ReferenceAt time.Time `json:",omitzero"`
}

type SyncStatus struct {
	LastAttempt, LastSuccess time.Time
	Failed                   bool
}

type Inventory struct {
	Status SyncStatus
	Models map[string]Model
}

// State is serialized by the enclosing installation transaction.
type State struct {
	Workspaces map[string]map[string]*Inventory
	Download   Download
	// Schedules holds the automatic model.sync of each provider.
	Schedules map[string]map[string]Schedule `json:",omitempty"`

	reference *Reference
	mappings  func(workspace string) map[string]Mapping
}

var (
	ErrInvalid = errors.New("invalid model metadata")
	// ErrReviewChanged reports a decision on a proposal that no longer applies.
	ErrReviewChanged = errors.New("price proposal changed")
	ErrUnavailable   = errors.New("model inventory unavailable")
	decimal          = regexp.MustCompile(`^[0-9]{1,12}(\.[0-9]{1,24})?$`)
)

func validID(s string) bool {
	return s != "" && len(s) <= 512 && strings.TrimSpace(s) == s && !strings.ContainsAny(s, "\x00\n\r")
}

func (u Update) valid() bool {
	if !validID(u.ID) || u.Context < 0 || len(u.Features) > 128 {
		return false
	}
	if u.Replacement != "" && (!validID(u.Replacement) || u.Replacement == u.ID) {
		return false
	}
	for _, f := range u.Features {
		if !validID(f) {
			return false
		}
	}
	for _, price := range []string{u.InputUSD, u.OutputUSD, u.CachedUSD, u.CacheWriteUSD} {
		if price != "" && !decimal.MatchString(price) {
			return false
		}
	}
	return metering.ValidTiers(u.Tiers, decimal.MatchString)
}

func (s *State) inventory(workspace, provider string) *Inventory {
	if s.Workspaces == nil {
		s.Workspaces = make(map[string]map[string]*Inventory)
	}
	if s.Workspaces[workspace] == nil {
		s.Workspaces[workspace] = make(map[string]*Inventory)
	}
	if s.Workspaces[workspace][provider] == nil {
		s.Workspaces[workspace][provider] = &Inventory{Models: make(map[string]Model)}
	}
	return s.Workspaces[workspace][provider]
}

func (s *State) Lookup(workspace, provider, id string) (Model, bool) {
	inv := s.Workspaces[workspace][provider]
	if inv == nil {
		return Model{}, false
	}
	m, ok := inv.Models[id]
	m.Stale = m.Stale || inv.Status.Failed
	return m, ok
}

// A fresh provider snapshot replaces all previous provider facts. A manual
// value stays in force until the operator clears it.
func (s *State) refresh(workspace, provider string, u Update, now time.Time) {
	inv := s.inventory(workspace, provider)
	m := inv.Models[u.ID]
	m.ID, m.Provider, m.Stale = u.ID, provider, false
	fresh := Layer{Update{ID: u.ID}, map[string]time.Time{}}
	fresh.set(u, now)
	m = m.settle(s.layers(workspace, m, map[Source]Layer{Provider: fresh}), now)
	m.Fields["ID"] = Origin{Provider, now}
	inv.Models[u.ID] = m
}

// A manual edit never makes a missing upstream model available.
func (s *State) edit(workspace, provider string, u Update, clear []string, now time.Time) {
	inv := s.inventory(workspace, provider)
	// Do not start from the view of model.list. It reports a failed index as a
	// stale model, and saving that would outlast the failure.
	m := s.current(workspace, provider, u.ID)
	m.ID, m.Provider = u.ID, provider
	manual := m.layer(Manual)
	for _, name := range clear {
		manual.clear(name)
	}
	manual.set(u, now)
	m = m.settle(s.layers(workspace, m, map[Source]Layer{Manual: manual}), now)
	if m.Fields["ID"].Source == "" {
		m.Fields["ID"] = Origin{Manual, now}
	}
	inv.Models[u.ID] = m
}

// ValidIndex checks a complete provider response. One invalid or repeated model
// rejects all of it.
func ValidIndex(updates []Update) bool {
	seen := map[string]bool{}
	for _, u := range updates {
		if seen[u.ID] || !u.valid() {
			return false
		}
		seen[u.ID] = true
	}
	return true
}

// Sync applies a complete provider response. Record nil after a failed fetch.
// Commit the failure status even when this returns ErrUnavailable.
func (s *State) Sync(workspace, provider string, updates []Update, now time.Time) error {
	if !validID(workspace) || !validID(provider) {
		return ErrInvalid
	}
	inv := s.inventory(workspace, provider)
	if now.Before(inv.Status.LastAttempt) {
		return ErrInvalid
	}
	inv.Status.LastAttempt = now
	inv.Status.Failed = true
	if updates == nil {
		return ErrUnavailable
	}
	if !ValidIndex(updates) {
		return ErrInvalid
	}
	seen := map[string]bool{}
	for _, u := range updates {
		seen[u.ID] = true
	}
	for id, m := range inv.Models {
		if seen[id] {
			continue
		}
		switch m.Fields["ID"].Source {
		case Provider:
			m.Stale = true
			inv.Models[id] = m
		case ModelsDev:
			// The provider's own index decides which models exist.
			inv.withdraw(id, now)
		}
	}
	for _, u := range updates {
		s.refresh(workspace, provider, u, now)
	}
	inv.Status.LastSuccess = now
	inv.Status.Failed = false
	return nil
}

type Selection struct {
	Provider, ID string
}

func (s *State) Execute(workspace, action string, input json.RawMessage, now time.Time) (any, error) {
	var args struct {
		Provider, Query string
		Update
		// Clear names manual values that model.set removes.
		Clear []string
		// Proposal and Decision answer one entry of model.review. All includes
		// the entries whose current price was kept.
		Proposal string
		Decision Decision
		All      bool
		Models   []Selection
		Days     int
	}
	if !validID(workspace) || len(input) > 0 && json.Unmarshal(input, &args) != nil {
		return nil, ErrInvalid
	}
	switch action {
	case "catalog.search":
		return Search(args.Query), nil
	case "model.set":
		if !validID(args.Provider) || !args.Update.valid() {
			return nil, ErrInvalid
		}
		for i, name := range args.Clear {
			known := slices.ContainsFunc(fields, func(f field) bool { return f.name == name && !f.present(args.Update) })
			if !known || slices.Contains(args.Clear[:i], name) {
				return nil, ErrInvalid
			}
		}
		s.edit(workspace, args.Provider, args.Update, args.Clear, now)
		m, _ := s.Lookup(workspace, args.Provider, args.ID)
		return m, nil
	case "model.review":
		return s.reviews(workspace, args.Provider, args.All), nil
	case "model.resolve":
		return s.decide(workspace, args.Provider, args.ID, args.Proposal, args.Decision, now)
	case "model.status":
		if inv := s.Workspaces[workspace][args.Provider]; inv != nil {
			return inv.Status, nil
		}
		return nil, ErrUnavailable
	case "model.compare":
		if len(args.Models) < 2 || len(args.Models) > 32 {
			return nil, ErrInvalid
		}
		result := make([]Model, 0, len(args.Models))
		for _, ref := range args.Models {
			m, ok := s.view(workspace, ref.Provider, ref.ID)
			if !ok {
				return nil, ErrUnavailable
			}
			result = append(result, m)
		}
		return result, nil
	case "model.list", "model.retirements":
		if args.Days < 0 || args.Days > 3650 {
			return nil, ErrInvalid
		}
		until := now.AddDate(0, 0, args.Days)
		result := []Model{}
		for provider, ids := range s.known(workspace) {
			if args.Provider != "" && provider != args.Provider {
				continue
			}
			for id := range ids {
				m, _ := s.view(workspace, provider, id)
				if action == "model.retirements" && (m.RetiresAt == nil || m.RetiresAt.After(until)) {
					continue
				}
				result = append(result, m)
			}
		}
		slices.SortFunc(result, func(a, b Model) int {
			if c := strings.Compare(a.Provider, b.Provider); c != 0 {
				return c
			}
			return strings.Compare(a.ID, b.ID)
		})
		return result, nil
	default:
		return nil, ErrInvalid
	}
}
