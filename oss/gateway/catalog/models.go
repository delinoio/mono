// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/oss/gateway/schema"
)

// Prices are decimal USD per token. An absent rate differs from an explicit zero.
type Update struct {
	ID, InputUSD, OutputUSD string
	Context                 int64
	Features                []string
	RetiresAt               *time.Time
	Replacement             string
}

type Source string

const (
	Manual   Source = "manual"
	Provider Source = "provider"
)

type Origin struct {
	Source      Source
	RefreshedAt time.Time
}

type Price struct {
	At                  time.Time
	InputUSD, OutputUSD string
}

type Model struct {
	Update
	Provider string
	Fields   map[string]Origin
	History  []Price
	Stale    bool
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
}

var (
	ErrInvalid     = errors.New("invalid model metadata")
	ErrUnavailable = errors.New("model inventory unavailable")
	decimal        = regexp.MustCompile(`^[0-9]{1,12}(\.[0-9]{1,24})?$`)
)

func validID(s string) bool {
	return s != "" && len(s) <= 512 && strings.TrimSpace(s) == s && !strings.ContainsAny(s, "\x00\n\r")
}

const invalidID = "Use 1 to 512 characters without surrounding spaces or line breaks."

func (u Update) validate() error {
	switch {
	case !validID(u.ID):
		return schema.New(ErrInvalid, "/ID", invalidID, "Use the exact model ID of the provider.")
	case u.Context < 0:
		return schema.New(ErrInvalid, "/Context", "The context limit must not be negative.", "")
	case len(u.Features) > 128:
		return schema.New(ErrInvalid, "/Features", "A model can have at most 128 features.", "")
	case u.Replacement != "" && (!validID(u.Replacement) || u.Replacement == u.ID):
		return schema.New(ErrInvalid, "/Replacement", "The replacement must be the ID of a different model.", "")
	}
	for i, f := range u.Features {
		if !validID(f) {
			return schema.New(ErrInvalid, schema.Path("Features", i), invalidID, "")
		}
	}
	for _, price := range []struct{ name, value string }{{"InputUSD", u.InputUSD}, {"OutputUSD", u.OutputUSD}} {
		if price.value != "" && !decimal.MatchString(price.value) {
			return schema.New(ErrInvalid, schema.Path(price.name), "A price must be a nonnegative decimal string in USD per token, without an exponent.", "For 2.50 USD per million tokens use 0.0000025.")
		}
	}
	return nil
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

// A fresh provider snapshot invalidates disappeared fields unless the operator
// supplied them. A manual edit never makes a missing upstream model available.
func (inv *Inventory) merge(provider string, u Update, source Source, now time.Time) {
	m := inv.Models[u.ID]
	m.ID, m.Provider = u.ID, provider
	if m.Fields == nil {
		m.Fields = make(map[string]Origin)
	}
	if source == Provider {
		m.Stale = false
	}
	replace := func(field string, present bool) bool {
		if present {
			m.Fields[field] = Origin{source, now}
			return true
		}
		if source == Provider && m.Fields[field].Source == Provider {
			delete(m.Fields, field)
			return true
		}
		return false
	}
	oldIn, oldOut := m.InputUSD, m.OutputUSD
	if replace("InputUSD", u.InputUSD != "") {
		m.InputUSD = u.InputUSD
	}
	if replace("OutputUSD", u.OutputUSD != "") {
		m.OutputUSD = u.OutputUSD
	}
	if oldIn != m.InputUSD || oldOut != m.OutputUSD {
		m.History = append(m.History, Price{now, m.InputUSD, m.OutputUSD})
	}
	if replace("Context", u.Context > 0) {
		m.Context = u.Context
	}
	if replace("Features", u.Features != nil) {
		m.Features = slices.Clone(u.Features)
	}
	if replace("RetiresAt", u.RetiresAt != nil) {
		m.RetiresAt = u.RetiresAt
	}
	if replace("Replacement", u.Replacement != "") {
		m.Replacement = u.Replacement
	}
	if source == Provider || m.Fields["ID"].Source == "" {
		m.Fields["ID"] = Origin{source, now}
	}
	inv.Models[u.ID] = m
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
	seen := map[string]bool{}
	for _, u := range updates {
		if seen[u.ID] || u.validate() != nil {
			return ErrInvalid
		}
		seen[u.ID] = true
	}
	for id, m := range inv.Models {
		if !seen[id] && m.Fields["ID"].Source == Provider {
			m.Stale = true
			inv.Models[id] = m
		}
	}
	for _, u := range updates {
		inv.merge(provider, u, Provider, now)
	}
	inv.Status.LastSuccess = now
	inv.Status.Failed = false
	return nil
}

type Selection struct {
	Provider, ID string
}

// Input is the decoder type of all catalog actions. Each action reads a subset.
type Input struct {
	Provider, Query string
	Update
	Models []Selection
	Days   int
}

func (s *State) Execute(workspace, action string, input json.RawMessage, now time.Time) (any, error) {
	var args Input
	if !validID(workspace) {
		return nil, ErrInvalid
	}
	if err := schema.DecodeLoose(input, &args, ErrInvalid); err != nil {
		return nil, err
	}
	switch action {
	case "catalog.search":
		return Search(args.Query), nil
	case "model.set":
		if !validID(args.Provider) {
			return nil, schema.New(ErrInvalid, "/Provider", invalidID, "")
		}
		if err := args.Update.validate(); err != nil {
			return nil, err
		}
		s.inventory(workspace, args.Provider).merge(args.Provider, args.Update, Manual, now)
		m, _ := s.Lookup(workspace, args.Provider, args.ID)
		return m, nil
	case "model.status":
		if inv := s.Workspaces[workspace][args.Provider]; inv != nil {
			return inv.Status, nil
		}
		return nil, ErrUnavailable
	case "model.compare":
		if len(args.Models) < 2 || len(args.Models) > 32 {
			return nil, schema.New(ErrInvalid, "/Models", "Select from 2 to 32 models.", "")
		}
		result := make([]Model, 0, len(args.Models))
		for _, ref := range args.Models {
			m, ok := s.Lookup(workspace, ref.Provider, ref.ID)
			if !ok {
				return nil, ErrUnavailable
			}
			result = append(result, m)
		}
		return result, nil
	case "model.list", "model.retirements":
		if args.Days < 0 || args.Days > 3650 {
			return nil, schema.New(ErrInvalid, "/Days", "This number must be from 0 to 3650.", "")
		}
		until := now.AddDate(0, 0, args.Days)
		result := []Model{}
		for provider, inv := range s.Workspaces[workspace] {
			if args.Provider != "" && provider != args.Provider {
				continue
			}
			for id := range inv.Models {
				m, _ := s.Lookup(workspace, provider, id)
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
