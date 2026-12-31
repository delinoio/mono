// SPDX-License-Identifier: Apache-2.0

package config

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode"
)

// ImportReport is an editable proposal, never an active configuration. Convert
// selected routes to a workspace revision with registered keys before applying.
type ImportReport struct {
	Routes   []Route
	Warnings []Warning
}

type Route struct {
	Alias, Provider, Model, BaseURL string
	Fallbacks                       []string
	RequiresKey                     bool
}

type Warning struct {
	Path, Reason string
}

func (r *ImportReport) warn(path, reason string) {
	r.Warnings = append(r.Warnings, Warning{path, reason})
}

// Never echo arbitrary field names, values or parser diagnostics. In particular,
// imported API keys and credential references do not cross this boundary.
func (r *ImportReport) unsupported(path string, settings map[string]any, supported ...string) {
	for k := range settings {
		if !slices.Contains(supported, k) {
			r.warn(path, "Unsupported settings were omitted. Register credentials separately.")
			return
		}
	}
}

// Restrict removes proposed endpoints that the installation does not approve.
// The routes stay editable, so their fallback order survives.
func (r *ImportReport) Restrict(approved func(string) bool) {
	for i := range r.Routes {
		if route := &r.Routes[i]; route.BaseURL != "" && !approved(route.BaseURL) {
			route.BaseURL = ""
			r.warn(fmt.Sprintf("/Routes/%d/BaseURL", i), "Removed an endpoint that is not approved here. Use an approved provider origin.")
		}
	}
}

func validName(name string) bool {
	return name != "" && len(name) <= 512 && !strings.ContainsAny(name, "*?#@\\") && strings.TrimSpace(name) == name && strings.IndexFunc(name, unicode.IsControl) < 0
}

func Import(source string) (ImportReport, error) {
	data, err := yamlObject(source, strings.ToLower, schemaFields)
	if err != nil {
		return ImportReport{}, err
	}
	models, ok := data["model_list"].([]any)
	if !ok || len(models) == 0 {
		return ImportReport{}, yamlError("/model_list", "A LiteLLM configuration needs a model_list with at least one entry.")
	}
	report := ImportReport{Routes: []Route{}, Warnings: []Warning{}}
	report.unsupported("/", data, "model_list", "router_settings", "litellm_settings", "fallbacks")
	known := map[string]bool{}
	for i, item := range models {
		path := fmt.Sprintf("/model_list/%d", i)
		entry, _ := item.(map[string]any)
		params, _ := entry["litellm_params"].(map[string]any)
		alias, _ := entry["model_name"].(string)
		model, _ := params["model"].(string)
		if !validName(alias) || !validName(model) {
			report.warn(path, "Supply explicit model_name and litellm_params.model values without wildcards.")
			continue
		}
		report.unsupported(path, entry, "model_name", "litellm_params")
		report.unsupported(path+"/litellm_params", params, "model", "api_base", "api_key", "custom_llm_provider")
		provider, name, qualified := strings.Cut(model, "/")
		if !qualified {
			provider, name = "openai", model
		}
		if custom, ok := params["custom_llm_provider"]; ok {
			provider, _ = custom.(string)
			name = strings.TrimPrefix(model, provider+"/")
		}
		if _, specified := params["custom_llm_provider"]; !qualified && !specified {
			report.warn(path+"/litellm_params/model", "Unqualified model. Confirm the proposed OpenAI provider before use.")
		}
		if !validName(provider) || !validName(name) {
			report.warn(path, "Specify the provider and model separately.")
			continue
		}
		route := Route{Alias: alias, Provider: provider, Model: name, RequiresKey: true}
		if base, exists := params["api_base"]; exists {
			endpoint, _ := base.(string)
			u, err := url.Parse(endpoint)
			if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
				report.warn(path+"/litellm_params/api_base", "Excluded endpoint. Supply an HTTP(S) base URL without credentials, query or fragment.")
				continue
			}
			route.BaseURL = endpoint
		}
		if _, found := params["api_key"]; found {
			report.warn(path+"/litellm_params/api_key", "Credential discarded. Select a registered provider key.")
		}
		if known[alias] {
			report.warn(path+"/model_name", "Duplicate alias. Review deployment order or exclude the conflicting route.")
		}
		known[alias] = true
		report.Routes = append(report.Routes, route)
	}
	report.readFallbacks(data, known)
	return report, nil
}

func (report *ImportReport) readFallbacks(data map[string]any, known map[string]bool) {
	fallbacks := map[string][]string{}
	for _, section := range []string{"", "router_settings", "litellm_settings"} {
		settings := data
		path := "/"
		if section != "" {
			value, present := data[section]
			if !present {
				continue
			}
			path += section + "/"
			var ok bool
			settings, ok = value.(map[string]any)
			if !ok {
				report.warn(path, "Expected a settings mapping.")
				continue
			}
			report.unsupported(path, settings, "fallbacks")
		}
		raw, found := settings["fallbacks"]
		if !found {
			continue
		}
		list, ok := raw.([]any)
		if !ok {
			report.warn(path+"fallbacks", "Expected a list of fallback mappings.")
			continue
		}
		for i, entry := range list {
			location := fmt.Sprintf("%sfallbacks/%d", path, i)
			mapping, ok := entry.(map[string]any)
			if !ok || len(mapping) != 1 {
				report.warn(location, "Each fallback mapping must name one source alias.")
				continue
			}
			for alias, rawTargets := range mapping {
				targets, ok := rawTargets.([]any)
				if !ok || !known[alias] || fallbacks[alias] != nil {
					report.warn(location, "Unknown source, duplicate mapping or invalid target list.")
					continue
				}
				fallbacks[alias] = []string{}
				seen := map[string]bool{}
				for _, rawTarget := range targets {
					target, _ := rawTarget.(string)
					if !known[target] || target == alias || seen[target] {
						report.warn(location, "Removed unresolved, repeated or self-referencing target.")
						continue
					}
					seen[target] = true
					fallbacks[alias] = append(fallbacks[alias], target)
				}
			}
		}
	}
	// Preserve list order, but never propose a fallback cycle. A single
	// depth-first traversal removes back edges across all mappings.
	visiting, done := map[string]bool{}, map[string]bool{}
	var visit func(string)
	visit = func(alias string) {
		if done[alias] {
			return
		}
		visiting[alias] = true
		filtered := fallbacks[alias][:0]
		for _, target := range fallbacks[alias] {
			if visiting[target] {
				report.warn("/fallbacks", "A fallback formed a cycle and was excluded.")
				continue
			}
			visit(target)
			filtered = append(filtered, target)
		}
		fallbacks[alias] = filtered
		visiting[alias] = false
		done[alias] = true
	}
	for i := range report.Routes {
		visit(report.Routes[i].Alias)
		report.Routes[i].Fallbacks = fallbacks[report.Routes[i].Alias]
	}
}
