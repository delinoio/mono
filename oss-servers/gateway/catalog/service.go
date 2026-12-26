// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"maps"
	"slices"
)

// ServicePreset is one provider of a service, with the defaults for
// provider.set.
type ServicePreset struct {
	ID   string
	Kind Kind
	ProviderDefaults
}

func (s setup) defaults() ProviderDefaults {
	return ProviderDefaults{
		BaseURL: s.baseURL, RequiresKey: s.requiresKey, Operations: slices.Clone(s.operations),
		Auth: s.auth, SessionHeader: s.session, ForwardUserAgent: s.forwardUserAgent,
	}
}

// ServicePresets returns every preset that accepts the same key as the named
// preset or service. The result is empty for an unknown name and for a preset
// without setup defaults or a key.
func ServicePresets(name string) []ServicePreset {
	service := setups[name].service
	if service == "" {
		service = name
	}
	var out []ServicePreset
	for _, id := range slices.Sorted(maps.Keys(setups)) {
		if s := setups[id]; s.requiresKey && (id == name || s.service != "" && s.service == service) {
			out = append(out, ServicePreset{id, s.kind, s.defaults()})
		}
	}
	return out
}

// SameBase reports whether two base URLs name the same API root.
func SameBase(a, b string) bool { return normalBase(a) == normalBase(b) }
