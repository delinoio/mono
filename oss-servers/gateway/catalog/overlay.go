// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"maps"
	"slices"
	"time"
)

// Attach supplies the shared models.dev data for one transaction. mappings
// returns the models.dev provider of each registered provider in a workspace.
// Attach again after a change of the registered providers.
// Neither is part of the serialized state.
func (s *State) Attach(r *Reference, mappings func(workspace string) map[string]Mapping) {
	seen := map[string]map[string]Mapping{}
	s.reference = r
	s.mappings = func(workspace string) map[string]Mapping {
		m, ok := seen[workspace]
		if !ok {
			m = mappings(workspace)
			seen[workspace] = m
		}
		return m
	}
}

func (s *State) section(workspace, provider string) (Section, Mapping, bool) {
	if s.reference == nil || s.mappings == nil {
		return Section{}, Mapping{}, false
	}
	mapping, ok := s.mappings(workspace)[provider]
	if !ok {
		return Section{}, Mapping{}, false
	}
	section, ok := s.reference.Providers[mapping.ModelsDevID]
	return section, mapping, ok
}

// layers completes a set of layers with the facts that the model already has.
// The models.dev facts come from the shared reference when it is at least as
// new as the data that the model reflects. A replica can lag behind another.
func (s *State) layers(workspace string, m Model, given map[Source]Layer) map[Source]Layer {
	out := maps.Clone(given)
	for _, source := range precedence {
		if _, ok := out[source]; !ok {
			out[source] = m.layer(source)
		}
	}
	section, mapping, ok := s.section(workspace, m.Provider)
	if !ok || m.ReferenceID != mapping.ModelsDevID || section.RefreshedAt.Before(m.ReferenceAt) {
		return out
	}
	if u, listed := section.Models[m.ID]; listed {
		out[ModelsDev] = referenceLayer(m, u, mapping.Kind, section.RefreshedAt)
	}
	return out
}

// A models.dev price of zero can mean a free tier, a plan or a missing price.
// It never makes a route Free. For a subscription preset it is a known rate of
// zero, because the plan has no charge per token. For a metered preset it stays
// unknown, so that the gateway does not record paid usage as zero cost. A
// models.dev price in force that becomes zero needs a review instead. A manual
// price does not count, because clearing it must not reveal the zero.
func referenceLayer(m Model, u Update, kind Kind, at time.Time) Layer {
	inForce := m.Fields["InputUSD"].Source == ModelsDev || m.Fields["OutputUSD"].Source == ModelsDev
	if kind != Subscription && u.Rates().zero() && !inForce {
		u.InputUSD, u.OutputUSD, u.CachedUSD, u.CacheWriteUSD, u.Tiers = "", "", "", "", nil
	}
	l := Layer{Update{ID: u.ID}, map[string]time.Time{}}
	l.set(u, at)
	return l
}

// adopted returns the model with the current models.dev facts. The result is
// false when there is nothing newer to add, or when the provider's own index
// does not list the model.
func (s *State) adopted(workspace, provider, id string) (Model, bool) {
	section, mapping, ok := s.section(workspace, provider)
	if !ok {
		return Model{}, false
	}
	u, listed := section.Models[id]
	if !listed {
		return Model{}, false
	}
	var m Model
	known := false
	if inv := s.Workspaces[workspace][provider]; inv != nil {
		if m, known = inv.Models[id]; m.Fields["ID"].Source != Provider && !inv.Status.LastSuccess.IsZero() {
			return Model{}, false
		}
	}
	if m.ReferenceID == mapping.ModelsDevID && !section.RefreshedAt.After(m.ReferenceAt) {
		return Model{}, false
	}
	m.ID, m.Provider, m.ReferenceID, m.ReferenceAt = id, provider, mapping.ModelsDevID, section.RefreshedAt
	layers := map[Source]Layer{Manual: m.layer(Manual), Provider: m.layer(Provider), ModelsDev: referenceLayer(m, u, mapping.Kind, section.RefreshedAt)}
	m = m.settle(layers, section.RefreshedAt)
	if !known {
		m.Fields["ID"] = Origin{ModelsDev, section.RefreshedAt}
	}
	return m, true
}

// AdoptStored gives the current models.dev facts to the models that already
// hold such facts or manual values. It adds no other model to the state. It
// reports whether a model changed.
func (s *State) AdoptStored(workspace string) bool {
	changed := false
	for provider, inv := range s.Workspaces[workspace] {
		if _, _, ok := s.section(workspace, provider); !ok {
			continue
		}
		for id, m := range inv.Models {
			edited := func(f field) bool { return m.Fields[f.name].Source == Manual }
			if m.ReferenceID != "" || slices.ContainsFunc(fields, edited) {
				changed = s.Adopt(workspace, provider, id) || changed
			}
		}
	}
	return changed
}

// Adopt stores the current models.dev facts of one model in the workspace. The
// caller names only models that a route uses, so that the state does not hold a
// copy of the catalog. It reports whether the model changed.
func (s *State) Adopt(workspace, provider, id string) bool {
	m, ok := s.adopted(workspace, provider, id)
	if ok {
		s.inventory(workspace, provider).Models[id] = m
	}
	return ok
}

// current returns the stored model with the current models.dev facts.
func (s *State) current(workspace, provider, id string) Model {
	if m, ok := s.adopted(workspace, provider, id); ok {
		return m
	}
	if inv := s.Workspaces[workspace][provider]; inv != nil {
		return inv.Models[id]
	}
	return Model{}
}

// view returns a model as model.list shows it. It adds the models.dev facts of
// a model that no route uses yet, without storing them.
func (s *State) view(workspace, provider, id string) (Model, bool) {
	if m, ok := s.adopted(workspace, provider, id); ok {
		if inv := s.Workspaces[workspace][provider]; inv != nil {
			m.Stale = m.Stale || inv.Status.Failed
		}
		return m, true
	}
	return s.Lookup(workspace, provider, id)
}

// knownProvider reports whether the catalog lists a provider in the workspace.
// A provider with only models.dev models has no stored inventory.
func (s *State) knownProvider(workspace, provider string) bool {
	if s.Workspaces[workspace][provider] != nil {
		return true
	}
	section, _, ok := s.section(workspace, provider)
	return ok && len(section.Models) > 0
}

// known lists the models of a workspace by provider. models.dev adds models
// only for a provider without a successful index of its own.
func (s *State) known(workspace string) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for provider, inv := range s.Workspaces[workspace] {
		out[provider] = map[string]bool{}
		for id := range inv.Models {
			out[provider][id] = true
		}
	}
	if s.reference == nil || s.mappings == nil {
		return out
	}
	for provider := range s.mappings(workspace) {
		if inv := s.Workspaces[workspace][provider]; inv != nil && !inv.Status.LastSuccess.IsZero() {
			continue
		}
		section, _, _ := s.section(workspace, provider)
		for id := range section.Models {
			if out[provider] == nil {
				out[provider] = map[string]bool{}
			}
			out[provider][id] = true
		}
	}
	return out
}

// Reconcile removes the models.dev facts that belong to another vendor than the
// provider's current base URL. It reports whether a model changed.
func (s *State) Reconcile(workspace string, now time.Time) bool {
	if s.mappings == nil {
		return false
	}
	mappings := s.mappings(workspace)
	changed := false
	for provider, inv := range s.Workspaces[workspace] {
		for id, m := range inv.Models {
			if m.ReferenceID != "" && m.ReferenceID != mappings[provider].ModelsDevID {
				inv.withdraw(id, now)
				changed = true
			}
		}
	}
	return changed
}

// withdraw removes the models.dev facts of a model. A model that only
// models.dev listed disappears unless it has manual values. A pending change of
// the provider's own price stays in review.
func (inv *Inventory) withdraw(id string, now time.Time) {
	m := inv.Models[id]
	manual, provided := m.layer(Manual), m.layer(Provider)
	origin := m.Fields["ID"]
	if origin.Source == ModelsDev {
		if len(manual.At) == 0 {
			delete(inv.Models, id)
			return
		}
		origin = Origin{Source: Manual}
	}
	held := map[Source]Layer{Provider: m.held()[Provider]}
	next := m.settleFrom(held, map[Source]Layer{Manual: manual, Provider: provided}, now)
	next.Fields["ID"] = origin
	next.ReferenceID, next.ReferenceAt = "", time.Time{}
	inv.Models[id] = next
}
