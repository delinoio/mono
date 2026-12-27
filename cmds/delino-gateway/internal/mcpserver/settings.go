// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/delinoio/mono/cmds/delino-gateway/internal/connect"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type poolRow struct {
	Name, Owner string
	Strategy    string              `json:",omitempty"`
	Members     []poolMember        `json:",omitempty"`
	Models      map[string][]string `json:",omitempty"`
	Accounts    []poolAccount
	Available   int
	Total       int
	RetryAt     *time.Time `json:",omitempty"`
}

type poolMember struct {
	Key  string `jsonschema:"name of the account"`
	Tier int    `json:",omitempty"`
}

type poolAccount struct {
	Key       string
	Tier      int
	Available bool
	Reason    string     `json:",omitempty"`
	RetryAt   *time.Time `json:",omitempty"`
}

type poolsOutput struct{ Pools []poolRow }

type aliasRow struct {
	Name      string
	Strategy  string `json:",omitempty"`
	LocalOnly bool   `json:",omitempty"`
	Routes    []aliasRoute
}

type aliasRoute struct {
	Pool     string `json:",omitempty"`
	Provider string `json:",omitempty"`
	Key      string `json:",omitempty"`
	Model    string
	Priority int      `json:",omitempty"`
	Context  int64    `json:",omitempty"`
	Features []string `json:",omitempty"`
}

type aliasesOutput struct {
	Aliases   []aliasRow
	Total     int
	Truncated bool `json:",omitempty"`
}

type overviewOutput struct {
	Gateway, Workspace string
	Cloud              bool
	Level              Level
	Version            string
	Accounts           []accountLine
	Pools              []poolLine
	Aliases            []string
	NextSteps          []connect.Step
}

type accountLine struct {
	Name, Status string
	Pools        []string
	Until        *time.Time `json:",omitempty"`
}

type poolLine struct {
	Name             string
	Available, Total int
}

type modelsInput struct {
	Provider     string `json:"provider,omitempty"`
	Query        string `json:"query,omitempty" jsonschema:"part of the model ID"`
	UnpricedOnly bool   `json:"unpriced_only,omitempty" jsonschema:"only models without an input price, which the gateway denies by default"`
	Limit        int    `json:"limit,omitempty" jsonschema:"1 to 200. Default: 50"`
}

type modelRow struct {
	Provider, ID string
	rates
	Context           int64            `json:",omitempty"`
	Features          []string         `json:",omitempty"`
	Stale, Deprecated bool             `json:",omitempty"`
	RetiresAt         *time.Time       `json:",omitempty"`
	Review            *json.RawMessage `json:"-"`
}

type modelsOutput struct {
	// Prices are decimal USD per token.
	Models    []modelRow
	Total     int
	Truncated bool `json:",omitempty"`
}

type rates struct {
	InputUSD      string `json:",omitempty"`
	OutputUSD     string `json:",omitempty"`
	CachedUSD     string `json:",omitempty"`
	CacheWriteUSD string `json:",omitempty"`
	// Tiers replace the rates for a request with more input tokens.
	Tiers []metering.PriceTier `json:",omitempty"`
}

type reviewRow struct {
	Provider, Model   string
	Current, Proposed rates
	Source            string
	At                time.Time
	Proposal          string
}

type reviewsOutput struct {
	Reviews   []reviewRow
	Total     int
	Truncated bool `json:",omitempty"`
}

type providerInput struct {
	Provider string `json:"provider,omitempty"`
}

type usageInput struct {
	Days     int    `json:"days,omitempty" jsonschema:"period up to now in days. Default: 30"`
	From     string `json:"from,omitempty" jsonschema:"start of the period as YYYY-MM-DD in UTC. Replaces days"`
	To       string `json:"to,omitempty" jsonschema:"exclusive end of the period as YYYY-MM-DD in UTC"`
	GroupBy  string `json:"group_by,omitempty" jsonschema:"model, alias, provider, account, key, providerkey, user, team, customer, run, workspace or tag:NAME"`
	Alias    string `json:"alias,omitempty"`
	Model    string `json:"model,omitempty"`
	Provider string `json:"provider,omitempty"`
	Account  string `json:"account,omitempty" jsonschema:"name of a connected account"`
	Limit    int    `json:"limit,omitempty" jsonschema:"number of groups, most expensive first"`
}

type usageLine struct {
	Group    string `json:",omitempty"`
	Requests int64
	Tokens   int64
	// CostUSD is the use at the prices of the gateway. For a subscription, it is
	// the value at list prices and not a charge.
	CostUSD  string
	Unpriced int64 `json:",omitempty"`
}

type usageOutput struct {
	From      time.Time
	To        *time.Time `json:",omitempty"`
	Total     usageLine
	Groups    []usageLine
	Truncated bool `json:",omitempty"`
}

type configInput struct {
	Section string `json:"section,omitempty" jsonschema:"one top-level field, such as Aliases, Pools, Policy, Providers or Queue. Empty: the complete document"`
}

type configOutput struct {
	Section string `json:",omitempty"`
	// JSON is the document or the section. preview_config and apply_config accept
	// the complete document, because JSON is valid YAML.
	JSON string
}

func usd(micros int64) string {
	sign := ""
	if micros < 0 {
		sign, micros = "-", -micros
	}
	return fmt.Sprintf("%s%d.%06d", sign, micros/1_000_000, micros%1_000_000)
}

func (s *Server) registerRead() {
	read(s, tool{name: "gateway_overview", title: "Gateway overview", description: "Show the selected gateway and workspace, the permission level of these tools, the accounts, pools and aliases, and what is missing. Start here."}, s.overview)
	read(s, tool{name: "diagnose_gateway", title: "Diagnose gateway", description: "Explain why requests fail and what to do: accounts that need a new key or wait for a reset, blocked credentials, pools without capacity, provider incidents, alerts, budgets and recent failed requests. With request_id, explain one request with its attempts and the denied routes. Sends no request to a provider."}, s.diagnose)
	s.registerAccountsRead()
	read(s, tool{name: "list_pools", title: "List pools", description: "List the account pools with their members, tiers, model names and the availability of each account."},
		func(ctx context.Context, _ none) (poolsOutput, error) {
			out := poolsOutput{Pools: []poolRow{}}
			err := s.cfg.Call(ctx, "pool.list", none{}, &out.Pools)
			for i := range out.Pools {
				for j := range out.Pools[i].Accounts {
					if a := &out.Pools[i].Accounts[j]; a.Reason != "" {
						a.Reason += ": " + explain(a.Reason)
					}
				}
			}
			return out, err
		})
	read(s, tool{name: "list_aliases", title: "List aliases", description: "List the model aliases that clients use as the model name, with their routes in fallback order."},
		func(ctx context.Context, _ none) (aliasesOutput, error) {
			var all []aliasRow
			err := s.cfg.Call(ctx, "alias.list", none{}, &all)
			items, total, cut := page(all, maxLimit)
			return aliasesOutput{items, total, cut}, err
		})
	read(s, tool{name: "list_models", title: "List models", description: "List the models of the connected providers with their price in USD per token, also for cache tokens and above a context length, and context size."}, s.models)
	read(s, tool{name: "list_price_reviews", title: "List price reviews", description: "List the large price changes that wait for a decision. The current price applies until resolve_price_review."},
		func(ctx context.Context, in providerInput) (reviewsOutput, error) {
			var all []reviewRow
			err := s.cfg.Call(ctx, "model.review", map[string]string{"Provider": in.Provider}, &all)
			items, total, cut := page(all, 0)
			return reviewsOutput{items, total, cut}, err
		})
	read(s, tool{name: "usage_report", title: "Usage report", description: "Total the requests, tokens and cost of a period, optionally in groups. For a subscription, CostUSD is the value at list prices and not a charge."}, s.usage)
	read(s, tool{name: "get_config", title: "Get configuration", description: "Return the settings of the workspace as JSON, completely or one section. They contain no credential."}, s.config)
	s.registerActions()
}

func (s *Server) overview(ctx context.Context, _ none) (overviewOutput, error) {
	target, err := s.cfg.Target(ctx)
	if err != nil {
		return overviewOutput{}, err
	}
	out := overviewOutput{Gateway: target.URL, Workspace: target.Workspace, Cloud: s.cfg.Commands.Cloud, Level: s.cfg.Level, Version: s.cfg.Version, Accounts: []accountLine{}, Pools: []poolLine{}, Aliases: []string{}, NextSteps: []connect.Step{}}
	reports, err := s.reports(ctx, "")
	if err != nil {
		return out, err
	}
	for i, r := range reports {
		if i < maxLimit {
			out.Accounts = append(out.Accounts, accountLine{r.Name, r.Status, r.Pools, r.Until})
		}
		for _, step := range r.NextSteps {
			if len(out.NextSteps) < 10 {
				step.Text = r.Name + ": " + step.Text
				out.NextSteps = append(out.NextSteps, step)
			}
		}
	}
	var pools []poolRow
	if err := s.cfg.Call(ctx, "pool.list", none{}, &pools); err != nil {
		return out, err
	}
	for i, p := range pools {
		if i < maxLimit {
			out.Pools = append(out.Pools, poolLine{p.Name, p.Available, p.Total})
		}
	}
	var aliases []aliasRow
	if err := s.cfg.Call(ctx, "alias.list", none{}, &aliases); err != nil {
		return out, err
	}
	for i, a := range aliases {
		if i < maxLimit {
			out.Aliases = append(out.Aliases, a.Name)
		}
	}
	if len(reports) == 0 {
		step := connect.Step{Code: connect.StepReconnect, Text: "No account is connected. Find a service with search_services and connect one of the person's accounts."}
		if s.cfg.Level.includes(Manage) {
			step.Tool = "connect_account"
		} else {
			step.Text += " This needs a server with --allow manage, or the command delino-gateway account connect."
		}
		out.NextSteps = append(out.NextSteps, step)
	}
	return out, nil
}

func (s *Server) models(ctx context.Context, in modelsInput) (modelsOutput, error) {
	var all []modelRow
	if err := s.cfg.Call(ctx, "model.list", map[string]string{"Provider": in.Provider}, &all); err != nil {
		return modelsOutput{}, err
	}
	all = slices.DeleteFunc(all, func(m modelRow) bool {
		return in.UnpricedOnly && m.InputUSD != "" || !strings.Contains(strings.ToLower(m.ID), strings.ToLower(in.Query))
	})
	slices.SortStableFunc(all, func(a, b modelRow) int {
		return cmp.Or(cmp.Compare(a.Provider, b.Provider), cmp.Compare(a.ID, b.ID))
	})
	items, total, cut := page(all, in.Limit)
	return modelsOutput{items, total, cut}, nil
}

func day(name, value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	at, err := time.Parse(time.DateOnly, value)
	if err != nil {
		return at, errors.New(name + " must be a date such as 2030-01-15")
	}
	return at, nil
}

func (s *Server) usage(ctx context.Context, in usageInput) (usageOutput, error) {
	var out usageOutput
	from, err := day("from", in.From)
	if err != nil {
		return out, err
	}
	to, err := day("to", in.To)
	if err != nil {
		return out, err
	}
	if from.IsZero() {
		end := s.cfg.now().UTC()
		if !to.IsZero() {
			end = to
		}
		from = end.AddDate(0, 0, -min(max(cmp.Or(in.Days, 30), 1), 3650))
	}
	query := map[string]string{"From": from.Format(time.RFC3339), "GroupBy": in.GroupBy, "Alias": in.Alias, "Model": in.Model, "Provider": in.Provider, "ProviderKey": in.Account}
	out.From, out.Groups = from, []usageLine{}
	if !to.IsZero() {
		query["To"], out.To = to.Format(time.RFC3339), &to
	}
	for name, value := range query {
		if value == "" {
			delete(query, name)
		}
	}
	type row struct{ Requests, Tokens, MicroUSD, Unpriced int64 }
	var answer struct {
		Requests, Tokens, MicroUSD, Unpriced int64
		Groups                               map[string]row
	}
	if err := s.cfg.Call(ctx, "usage.get", query, &answer); err != nil {
		return out, err
	}
	out.Total = usageLine{"", answer.Requests, answer.Tokens, usd(answer.MicroUSD), answer.Unpriced}
	type group struct {
		name string
		row
	}
	var groups []group
	for name, g := range answer.Groups {
		groups = append(groups, group{name, g})
	}
	slices.SortFunc(groups, func(a, b group) int {
		return cmp.Or(cmp.Compare(b.MicroUSD, a.MicroUSD), cmp.Compare(b.Requests, a.Requests), cmp.Compare(a.name, b.name))
	})
	groups, _, out.Truncated = page(groups, in.Limit)
	for _, g := range groups {
		out.Groups = append(out.Groups, usageLine{g.name, g.Requests, g.Tokens, usd(g.MicroUSD), g.Unpriced})
	}
	return out, nil
}

func (s *Server) config(ctx context.Context, in configInput) (configOutput, error) {
	var document map[string]json.RawMessage
	if err := s.cfg.Call(ctx, "config.get", none{}, &document); err != nil {
		return configOutput{}, err
	}
	var value any = document
	if in.Section != "" {
		section, ok := document[in.Section]
		if !ok {
			known := make([]string, 0, len(document))
			for name := range document {
				known = append(known, name)
			}
			slices.Sort(known)
			return configOutput{}, errors.New("there is no such section. The sections are " + strings.Join(known, ", "))
		}
		value = section
	}
	var text bytes.Buffer
	encoder := json.NewEncoder(&text)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return configOutput{}, err
	}
	if text.Len() > maxText {
		return configOutput{}, errors.New("the document has " + strconv.Itoa(text.Len()) + " bytes, which is too large for one result. Select a section, or use the command delino-gateway rpc config.get")
	}
	return configOutput{in.Section, strings.TrimSpace(text.String())}, nil
}

type poolInput struct {
	Name     string              `json:"name"`
	Strategy string              `json:"strategy,omitempty" jsonschema:"reset_soonest (default), balanced or ordered"`
	Members  []poolMember        `json:"members" jsonschema:"all accounts of the pool. A higher Tier serves only when no lower one can"`
	Models   map[string][]string `json:"models,omitempty" jsonschema:"upstream model IDs by the model name that a route uses. Omit it to keep the current names. An empty object removes them"`
}

type changed struct {
	Name string
	// Previous is the setting before the change, to change it back. Its type is
	// any, because the schema of a RawMessage describes a list of numbers.
	Previous any `json:",omitempty"`
}

func replaced(name string, before json.RawMessage) changed {
	if before == nil {
		return changed{Name: name}
	}
	return changed{name, before}
}

type aliasInput struct {
	Name     string          `json:"name" jsonschema:"model name for the clients"`
	Routes   []aliasSetRoute `json:"routes" jsonschema:"routes in fallback order"`
	Strategy string          `json:"strategy,omitempty" jsonschema:"priority (default), cost, latency or availability"`
}

type aliasSetRoute struct {
	Pool     string   `json:",omitempty" jsonschema:"name of a pool. It replaces Provider and Key"`
	Provider string   `json:",omitempty"`
	Key      string   `json:",omitempty" jsonschema:"name of the credential"`
	Model    string   `jsonschema:"model ID of the provider, or a model name of the pool"`
	Priority int      `json:",omitempty"`
	Context  int64    `json:",omitempty"`
	Features []string `json:",omitempty"`
}

type resolveInput struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Proposal string `json:"proposal" jsonschema:"Proposal of list_price_reviews"`
	Decision string `json:"decision" jsonschema:"accept or keep"`
}

type documentInput struct {
	YAML string `json:"yaml" jsonschema:"complete workspace document as YAML or JSON. Change the result of get_config"`
}

type applyInput struct {
	YAML         string `json:"yaml" jsonschema:"the document of preview_config"`
	Confirmation string `json:"confirmation,omitempty" jsonschema:"Confirmation of the preview of this tool, after the person agreed"`
}

type documentPreview struct {
	Version   uint64
	Changes   []documentChange
	Total     int
	Truncated bool `json:",omitempty"`
}

type documentChange struct{ Path, Operation string }

type policyInput struct {
	Policy       map[string]any `json:"policy" jsonschema:"complete policy as in describe_action policy.set. Key or Customer selects the target. Without both, it is the policy of the workspace"`
	Confirmation string         `json:"confirmation,omitempty" jsonschema:"Confirmation of the preview, after the person agreed"`
}

// previous finds the present setting, so that a person can change it back.
func (s *Server) previous(ctx context.Context, action, name string) (json.RawMessage, error) {
	var all []json.RawMessage
	if err := s.cfg.Call(ctx, action, none{}, &all); err != nil {
		return nil, err
	}
	for _, raw := range all {
		var item struct{ Name string }
		if json.Unmarshal(raw, &item) == nil && item.Name == name {
			return raw, nil
		}
	}
	return nil, nil
}

// presentPolicy returns the policy that policy.set replaces for the target, or
// nil without one. policy.get shows the policies of the workspace and of a
// customer only among the inherited ones, so read them from the settings.
func (s *Server) presentPolicy(ctx context.Context, target map[string]any) (json.RawMessage, error) {
	if _, key := target["Key"]; key {
		var answer struct{ Direct json.RawMessage }
		err := s.cfg.Call(ctx, "policy.get", target, &answer)
		return answer.Direct, err
	}
	var document struct {
		Policy    json.RawMessage
		Customers map[string]json.RawMessage
	}
	if err := s.cfg.Call(ctx, "config.get", none{}, &document); err != nil {
		return nil, err
	}
	if customer, ok := target["Customer"].(string); ok {
		return document.Customers[customer], nil
	}
	return document.Policy, nil
}

// The settings that set_alias can express.
var (
	aliasFields = []string{"Name", "Routes", "Strategy"}
	routeFields = []string{"Pool", "Provider", "Key", "Model", "Priority", "Context", "Features"}
)

// hiddenAliasSettings names the settings of an alias that set_alias would
// remove, because it cannot express them.
func hiddenAliasSettings(raw json.RawMessage) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	var present map[string]any
	if json.Unmarshal(raw, &present) != nil {
		return nil, errors.New("the gateway returned an unexpected alias")
	}
	var out []string
	check := func(fields map[string]any, known []string) {
		for name, value := range fields {
			// Zero days of retention are a promise, and an absent value is null.
			set := !unset(value) || name == "RetentionDays" && value != nil
			if set && !slices.Contains(known, name) && !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	check(present, aliasFields)
	routes, _ := present["Routes"].([]any)
	for _, r := range routes {
		fields, _ := r.(map[string]any)
		check(fields, routeFields)
	}
	slices.Sort(out)
	return out, nil
}

func unset(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case bool:
		return !v
	case float64:
		return v == 0
	case []any:
		return len(v) == 0
	}
	return false
}

// changesProviders reports a change of an address that receives provider keys.
// The gateway accepts a field name in any letter case, so the path can have one
// too. An empty path means the complete document.
func changesProviders(changes []documentChange) bool {
	return slices.ContainsFunc(changes, func(c documentChange) bool {
		field, _, _ := strings.Cut(strings.TrimPrefix(c.Path, "/"), "/")
		return field == "" || strings.EqualFold(field, "Providers")
	})
}

func (s *Server) registerConfigure() {
	add(s, tool{"set_pool", "Set pool", "Create a pool of the person's own accounts or replace its complete settings. Call list_pools first and send all members.", writes, false},
		func(ctx context.Context, _ *mcp.CallToolRequest, in poolInput) (*mcp.CallToolResult, changed, error) {
			before, err := s.previous(ctx, "pool.list", in.Name)
			if err != nil {
				return nil, changed{}, err
			}
			models := in.Models
			if models == nil && before != nil {
				var present struct{ Models map[string][]string }
				if json.Unmarshal(before, &present) != nil {
					return nil, changed{}, errors.New("the gateway returned an unexpected pool")
				}
				models = present.Models
			}
			err = s.cfg.Call(ctx, "pool.set", map[string]any{"Name": in.Name, "Strategy": in.Strategy, "Members": in.Members, "Models": models}, nil)
			return nil, replaced(in.Name, before), err
		})
	add(s, tool{"set_alias", "Set alias", "Create a model alias or replace its complete settings. A route with Pool reaches every account of the pool that offers the model. Refuses an alias with settings that this tool does not have, such as LocalOnly or Rules.", writes, false},
		func(ctx context.Context, _ *mcp.CallToolRequest, in aliasInput) (*mcp.CallToolResult, changed, error) {
			before, err := s.previous(ctx, "alias.list", in.Name)
			if err != nil {
				return nil, changed{}, err
			}
			hidden, err := hiddenAliasSettings(before)
			if err != nil {
				return nil, changed{}, err
			}
			if len(hidden) > 0 {
				return nil, changed{}, errors.New("this alias has settings that set_alias would remove: " + strings.Join(hidden, ", ") + ". Nothing changed. Use run_action with alias.set and the complete alias from run_action with alias.list")
			}
			err = s.cfg.Call(ctx, "alias.set", map[string]any{"Name": in.Name, "Routes": in.Routes, "Strategy": in.Strategy}, nil)
			return nil, replaced(in.Name, before), err
		})
	add(s, tool{"resolve_price_review", "Resolve price review", "Accept a proposed price or keep the current one. Tell the person both prices first, also the cache rates and Tiers that differ.", writes, false},
		func(ctx context.Context, _ *mcp.CallToolRequest, in resolveInput) (*mcp.CallToolResult, modelRow, error) {
			var out modelRow
			err := s.cfg.Call(ctx, "model.resolve", map[string]string{"Provider": in.Provider, "ID": in.Model, "Proposal": in.Proposal, "Decision": in.Decision}, &out)
			return nil, out, err
		})
	read(s, tool{name: "preview_config", title: "Preview configuration", description: "Check a complete workspace document and list what it changes. It changes nothing."},
		func(ctx context.Context, in documentInput) (documentPreview, error) {
			out, _, _, err := s.previewDocument(ctx, in.YAML)
			return out, err
		})
	add(s, tool{"apply_config", "Apply configuration", "Replace the complete workspace configuration. Needs the approval of the person, who sees the changed paths. An earlier version returns with config.rollback.", destroys, false}, s.applyDocument)
	add(s, tool{"set_policy", "Set policy", "Replace the complete access policy and limits of the workspace, a virtual key or a customer. Needs the approval of the person.", destroys, false},
		func(ctx context.Context, req *mcp.CallToolRequest, in policyInput) (*mcp.CallToolResult, gated[changed], error) {
			query := map[string]any{}
			for name, value := range in.Policy {
				// The gateway accepts a field name in any letter case, but the
				// preview must show the target that the change has.
				for _, selector := range []string{"Key", "Customer"} {
					if !strings.EqualFold(name, selector) {
						continue
					}
					if name != selector {
						return nil, gated[changed]{}, errors.New("write the field " + name + " as " + selector)
					}
					if value != nil && value != "" {
						query[selector] = value
					}
				}
			}
			present, err := s.presentPolicy(ctx, query)
			if err != nil {
				return nil, gated[changed]{}, err
			}
			next, err := json.Marshal(in.Policy)
			if err != nil {
				return nil, gated[changed]{}, err
			}
			subject := "the workspace"
			if len(query) > 0 {
				raw, _ := json.Marshal(query)
				subject = string(raw)
			}
			p := preview{"Replace the access policy and the limits of " + subject + "?", []string{"New policy: " + string(next), "Current policy: " + cmp.Or(string(present), "none")}}
			confirmation := in.Confirmation
			in.Confirmation = ""
			res, out, ok, err := approve[changed](ctx, s, req, in, present, confirmation, p)
			if err != nil || !ok {
				return res, out, err
			}
			if err := s.cfg.Call(ctx, "policy.set", in.Policy, nil); err != nil {
				return nil, out, err
			}
			result := replaced(subject, present)
			out.Status, out.Result = statusDone, &result
			return nil, out, nil
		})
}

// previewDocument also returns the confirmation of the gateway, which binds the
// document to the present configuration, and all changed paths.
func (s *Server) previewDocument(ctx context.Context, yaml string) (documentPreview, string, []documentChange, error) {
	var answer struct {
		Version      uint64
		Changes      []documentChange
		Confirmation string
	}
	err := s.cfg.Call(ctx, "config.preview", map[string]string{"YAML": yaml}, &answer)
	items, total, cut := page(answer.Changes, maxLimit)
	return documentPreview{answer.Version, items, total, cut}, answer.Confirmation, answer.Changes, err
}

type appliedDocument struct {
	Version uint64
	Changes int
}

func (s *Server) applyDocument(ctx context.Context, req *mcp.CallToolRequest, in applyInput) (*mcp.CallToolResult, gated[appliedDocument], error) {
	var none gated[appliedDocument]
	_, stamp, changes, err := s.previewDocument(ctx, in.YAML)
	if err != nil {
		return nil, none, err
	}
	// The address of a provider decides where its key goes.
	providers := changesProviders(changes)
	if providers && !s.cfg.Level.includes(Manage) {
		return nil, none, errors.New("this document changes a provider, and a provider receives keys. Start the server with --allow manage, or leave Providers as it is")
	}
	p := preview{Summary: fmt.Sprintf("Replace the configuration of the workspace? It changes %d settings.", len(changes))}
	if providers {
		p.Details = append(p.Details, "It changes where the gateway sends requests and provider keys.")
	}
	for i, c := range changes {
		if i == 40 {
			p.Details = append(p.Details, fmt.Sprintf("and %d more", len(changes)-i))
			break
		}
		p.Details = append(p.Details, c.Operation+" "+c.Path)
	}
	res, out, ok, err := approve[appliedDocument](ctx, s, req, in.YAML, stamp, in.Confirmation, p)
	if err != nil || !ok {
		return res, out, err
	}
	var applied struct{ Version uint64 }
	if err := s.cfg.Call(ctx, "config.apply", map[string]string{"YAML": in.YAML, "Confirmation": stamp}, &applied); err != nil {
		return nil, out, err
	}
	out.Status, out.Result = statusDone, &appliedDocument{applied.Version, len(changes)}
	return nil, out, nil
}
