// SPDX-License-Identifier: Apache-2.0

package connect

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/plans"
)

// Overview shows what the gateway knows about one account.
type Overview struct {
	Name             string
	Providers, Pools []string
	// Status is the status of account.usage: active, waiting_for_reset,
	// reconnect_needed, exhausted or unknown.
	Status string
	// Mine is false for the account of another person, which has no plan data.
	Mine     bool
	Until    *time.Time `json:",omitempty"`
	LastUsed *time.Time `json:",omitempty"`
	IdleDays int
	Plan     string          `json:",omitempty"`
	Windows  []plans.Reading `json:",omitempty"`
	FeeUSD   *string         `json:",omitempty"`
	RenewsAt *time.Time      `json:",omitempty"`
	KeyEnds  *time.Time      `json:",omitempty"`
	Value    *string         `json:"ListValueUSD,omitempty"`
	Ratio    *float64        `json:",omitempty"`
	// Models is null when the caller cannot read the model catalog.
	Models         *int     `json:",omitempty"`
	UnpricedModels int      `json:",omitempty"`
	ModelNames     []string `json:",omitempty"` // At most ten examples.
	// Aliases lists the aliases that reach the account.
	Aliases []string `json:",omitempty"`
}

type usageRow struct {
	Key              string
	Providers, Pools []string
	Status           string
	Until, LastUsed  *time.Time
	IdleDays         int
	Details          *struct {
		Plan                 *plans.Plan
		Windows              []plans.Reading
		FeeUSD, ListValueUSD *string
		RenewsAt, ExpiresAt  *time.Time
		Ratio                *float64
		ModelListAt          *time.Time
	}
}

func (k *Connector) usage(ctx context.Context) ([]usageRow, error) {
	var out struct{ Accounts []usageRow }
	err := k.Caller.Call(ctx, "account.usage", struct{}{}, &out)
	return out.Accounts, err
}

type modelRow struct {
	ID, Provider, InputUSD string
	Stale                  bool
	Review                 json.RawMessage
}

// workspace holds the lists that all accounts share. A caller without the view
// permission can still connect an account, so a missing list is not an error.
type workspace struct {
	accounts []usageRow
	models   []modelRow
	// indexed lists the providers whose models the scheduler of the gateway
	// reads. It is null without the permission to read the providers.
	indexed      map[string]bool
	aliases      map[string][]aliasRoute
	knowsModels  bool
	knowsAliases bool
}

type aliasRoute struct{ Key, Pool, Provider string }

func (r aliasRoute) reaches(row usageRow) bool {
	return r.Key == row.Key || r.Pool != "" && slices.Contains(row.Pools, r.Pool)
}

// Removal describes what removing one account does to the aliases that reach
// it. KnowsAliases and KnowsConfig are false when the gateway did not permit
// reading alias.list or config.get.
type Removal struct {
	// Deleted lists the aliases that lose every route and are deleted.
	Deleted []string `json:",omitempty"`
	// Surviving lists the aliases that keep working while losing a route or a
	// pool member.
	Surviving []string `json:",omitempty"`
	// ClearedDefault and ClearedShadow name the default and shadow alias that
	// the deletion clears.
	ClearedDefault, ClearedShadow string `json:",omitempty"`
	KnowsAliases, KnowsConfig     bool
}

func optional(err error) (bool, error) {
	var p *Problem
	if errors.As(err, &p) && p.Code == "permission_denied" {
		return false, nil
	}
	return err == nil, err
}

func (k *Connector) load(ctx context.Context) (workspace, error) {
	var w workspace
	var err error
	if w.accounts, err = k.usage(ctx); err != nil {
		return w, err
	}
	if w.knowsModels, err = optional(k.Caller.Call(ctx, "model.list", struct{}{}, &w.models)); err != nil {
		return w, err
	}
	var aliases []struct {
		Name   string
		Routes []aliasRoute
	}
	if w.knowsAliases, err = optional(k.Caller.Call(ctx, "alias.list", struct{}{}, &aliases)); err != nil {
		return w, err
	}
	var providers []providerRow
	if known, err := optional(k.Caller.Call(ctx, "provider.list", struct{}{}, &providers)); err != nil {
		return w, err
	} else if known {
		w.indexed = map[string]bool{}
		for _, p := range providers {
			w.indexed[p.Name] = slices.Contains(p.Operations, modelsOperation)
		}
	}
	w.aliases = map[string][]aliasRoute{}
	for _, a := range aliases {
		w.aliases[a.Name] = a.Routes
	}
	return w, nil
}

func (w workspace) overview(row usageRow) Overview {
	out := Overview{Name: row.Key, Providers: row.Providers, Pools: row.Pools, Status: row.Status, Until: row.Until, LastUsed: row.LastUsed, IdleDays: row.IdleDays}
	if d := row.Details; d != nil {
		out.Mine, out.Windows, out.FeeUSD, out.RenewsAt, out.KeyEnds, out.Value, out.Ratio = true, d.Windows, d.FeeUSD, d.RenewsAt, d.ExpiresAt, d.ListValueUSD, d.Ratio
		if d.Plan != nil {
			out.Plan = d.Plan.Name
		}
	}
	if w.knowsModels {
		count := 0
		// A priced model is the better example, because a route needs a price.
		var priced, unpriced []string
		for _, m := range w.models {
			if m.Stale || !slices.Contains(row.Providers, m.Provider) || slices.Contains(priced, m.ID) || slices.Contains(unpriced, m.ID) {
				continue
			}
			count++
			if m.InputUSD == "" {
				unpriced = append(unpriced, m.ID)
			} else {
				priced = append(priced, m.ID)
			}
		}
		slices.Sort(priced)
		slices.Sort(unpriced)
		names := slices.Concat(priced, unpriced)
		out.Models, out.UnpricedModels, out.ModelNames = &count, len(unpriced), names[:min(10, len(names))]
	}
	for name, routes := range w.aliases {
		if slices.ContainsFunc(routes, func(r aliasRoute) bool { return r.reaches(row) }) {
			out.Aliases = append(out.Aliases, name)
		}
	}
	slices.Sort(out.Aliases)
	return out
}

func (w workspace) removal(row usageRow, knowsConfig bool, defaultAlias, shadowAlias string) Removal {
	out := Removal{KnowsAliases: w.knowsAliases, KnowsConfig: knowsConfig}
	if !w.knowsAliases {
		return out
	}
	for name, routes := range w.aliases {
		if !slices.ContainsFunc(routes, func(r aliasRoute) bool { return r.reaches(row) }) {
			continue
		}
		if slices.ContainsFunc(routes, func(r aliasRoute) bool { return r.Key != row.Key }) {
			out.Surviving = append(out.Surviving, name)
		} else {
			out.Deleted = append(out.Deleted, name)
		}
	}
	slices.Sort(out.Deleted)
	slices.Sort(out.Surviving)
	if knowsConfig {
		if defaultAlias != "" && slices.Contains(out.Deleted, defaultAlias) {
			out.ClearedDefault = defaultAlias
		}
		if shadowAlias != "" && slices.Contains(out.Deleted, shadowAlias) {
			out.ClearedShadow = shadowAlias
		}
	}
	return out
}

func (w workspace) find(name string) *Overview {
	for _, row := range w.accounts {
		if row.Key == name {
			out := w.overview(row)
			return &out
		}
	}
	return nil
}

// Report is an account with everything that needs attention.
type Report struct {
	Overview
	NextSteps []Step
}

// AccountRemoval returns one account and what removing it does to the aliases
// that reach it.
func (k *Connector) AccountRemoval(ctx context.Context, name string) (Report, Removal, error) {
	w, err := k.load(ctx)
	if err != nil {
		return Report{}, Removal{}, err
	}
	i := slices.IndexFunc(w.accounts, func(r usageRow) bool { return r.Key == name })
	if i < 0 {
		return Report{}, Removal{}, &Problem{Code: "not_found", Message: "There is no account with this name.", Hint: "List the accounts to see their names."}
	}
	var cfg struct{ DefaultAlias, ShadowAlias string }
	knowsConfig, err := optional(k.Caller.Call(ctx, "config.get", struct{}{}, &cfg))
	if err != nil {
		return Report{}, Removal{}, err
	}
	o := w.overview(w.accounts[i])
	return Report{o, k.steps(w, o)}, w.removal(w.accounts[i], knowsConfig, cfg.DefaultAlias, cfg.ShadowAlias), nil
}

// Accounts returns the accounts that the caller can see. A name selects one.
func (k *Connector) Accounts(ctx context.Context, name string) ([]Report, error) {
	w, err := k.load(ctx)
	if err != nil {
		return nil, err
	}
	out := []Report{}
	for _, row := range w.accounts {
		if name == "" || row.Key == name {
			o := w.overview(row)
			out = append(out, Report{o, k.steps(w, o)})
		}
	}
	if name != "" && len(out) == 0 {
		return nil, &Problem{Code: "not_found", Message: "There is no account with this name.", Hint: "List the accounts to see their names."}
	}
	return out, nil
}

// reconnectNeeded is the status of account.usage for an account that needs its
// person.
const reconnectNeeded = "reconnect_needed"

func (k *Connector) reconnect(name string) Step {
	return Step{
		Code: StepReconnect,
		Text: "The provider refused the key, or the account needs your confirmation again. Replace the key. " +
			"If the gateway asks you to confirm the account again, read the provider's policy and add --own-account yourself only if the account is yours and the provider's terms allow this use.",
		Command: k.Commands.account("reconnect", quote(name)),
	}
}

// steps lists what an account needs, most important first.
func (k *Connector) steps(w workspace, o Overview) []Step {
	out := []Step{}
	add := func(code StepCode, text, command string) {
		out = append(out, Step{Code: code, Text: text, Command: command})
	}
	if !o.Mine {
		if o.Status == reconnectNeeded {
			add(StepReconnect, "The account needs a new key. Only its owner can replace it.", "")
		}
		return out
	}
	if o.Status == reconnectNeeded {
		out = append(out, k.reconnect(o.Name))
	}
	if o.Models != nil && *o.Models == 0 {
		const unknown = "The gateway knows of no models for this account. "
		if w.indexed == nil {
			add(StepModels, unknown+"Add each model that you want with model.set, or read the index of the provider with model.sync.", "")
		} else if i := slices.IndexFunc(o.Providers, func(name string) bool { return w.indexed[name] }); i >= 0 {
			add(StepModels, unknown+"The next model sync can add them.", k.Commands.rpc("model.sync", map[string]string{"Provider": o.Providers[i], "Key": o.Name}))
		} else {
			add(StepModels, unknown+"No scheduled sync reads them, because the provider does not permit "+modelsOperation+". Add each model that you want with model.set: its Provider, ID, Context, InputUSD and OutputUSD.", "")
		}
	}
	if w.knowsAliases && len(o.Aliases) == 0 && len(o.Pools) > 0 {
		command := ""
		if alias := w.freeAlias(o.Pools[0]); alias != "" && len(o.ModelNames) > 0 {
			command = k.Commands.rpc("alias.set", map[string]any{"Name": alias, "Routes": []map[string]string{{"Pool": o.Pools[0], "Model": o.ModelNames[0]}}})
		}
		add(StepRoute, "No alias uses the pool "+o.Pools[0]+", so no client can use the account. Create an alias with a route to the pool and the model that you want.", command)
	}
	if o.UnpricedModels > 0 {
		add(StepPrices, "Some models have no price. The gateway cannot measure their use and denies them by default. Set the prices of the models that you use with model.set.", "")
	}
	if slices.ContainsFunc(w.models, func(m modelRow) bool { return m.pending() && slices.Contains(o.Providers, m.Provider) }) {
		add(StepReviewPrices, "A large price change waits for your decision.", k.Commands.rpc("model.review", nil))
	}
	if o.FeeUSD == nil && len(o.Windows) > 0 || slices.ContainsFunc(o.Windows, func(r plans.Reading) bool { return r.Kind == plans.Monthly && r.ResetsAt == nil }) {
		add(StepPlan, "The plan has no fee or no billing date, so the gateway cannot compare the fee with your usage or show the renewal. Enter the tier and the next renewal date.", k.Commands.rpc("credential.set", map[string]any{"Name": o.Name, "Provider": o.Providers[0], "Plan": map[string]string{"Name": "TIER", "CycleStart": "YYYY-MM-DDT00:00:00Z"}}))
	}
	return out
}

func (m modelRow) pending() bool {
	var review *struct{ Kept bool }
	return json.Unmarshal(m.Review, &review) == nil && review != nil && !review.Kept
}

// freeAlias suggests an alias name that replaces nothing.
func (w workspace) freeAlias(pool string) string {
	for _, name := range []string{"coding", pool} {
		if _, taken := w.aliases[name]; !taken {
			return name
		}
	}
	return ""
}
