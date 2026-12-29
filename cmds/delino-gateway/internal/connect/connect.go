// SPDX-License-Identifier: Apache-2.0

package connect

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/catalog"
	"github.com/delinoio/mono/oss-servers/gateway/plans"
)

// Caller runs one management action. A nil result discards the answer. It
// returns a *Problem for a refusal of the gateway.
type Caller interface {
	Call(ctx context.Context, action string, input, result any) error
}

// Problem is a refusal without any part of the input.
type Problem struct {
	Code      string
	Message   string `json:",omitempty"`
	Field     string `json:",omitempty"`
	Hint      string `json:",omitempty"`
	RequestID string `json:",omitempty"`
}

func (p *Problem) Error() string {
	message := "the gateway did not confirm the request (" + p.Code + ")"
	if p.Refused() {
		message = "the gateway refused the request (" + p.Code + ")"
	}
	return strings.TrimSpace(cmp.Or(p.Message, message) + " " + p.Hint)
}

// codeNotAttempted is the code of an account of a batch that ended before its
// call. The command makes this code itself, not the gateway.
const codeNotAttempted = "not_attempted"

// Refused reports that the gateway did not run the action. After any other
// failure, for example a lost or incomplete answer, the outcome is unknown.
func (p *Problem) Refused() bool {
	switch p.Code {
	case "unauthenticated", "permission_denied", "invalid_argument", "already_exists", "failed_precondition", "resource_exhausted", "not_found", codeNotAttempted:
		return true
	}
	return false
}

func problem(err error) *Problem {
	var p *Problem
	if errors.As(err, &p) {
		return p
	}
	return &Problem{Code: "unavailable", Message: err.Error()}
}

// Service is a catalog service that accepts one key.
type Service struct {
	ID, Name                    string
	Subscription                bool
	KeyURL, PolicyURL, GuideURL string
	// Reports is true when the vendor documents a usage API.
	Reports bool
	Plans   []plans.Plan
}

type preset struct {
	ID, Name, BaseURL, Kind, KeyURL, Service string
	RequiresKey                              bool
	Plans                                    []plans.Plan
	References                               map[string]string
}

// page accepts only a link that is safe to open in a browser.
func page(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return ""
	}
	return u.String()
}

func (p preset) service() Service {
	return Service{
		ID: p.ID, Name: cmp.Or(p.Name, p.ID), Subscription: p.Kind == "subscription",
		KeyURL: page(p.KeyURL), PolicyURL: page(p.References["Policy"]), GuideURL: page(p.References["Setup"]),
		Reports: p.References["Usage"] != "", Plans: p.Plans,
	}
}

// search returns the services of the gateway. It reads the catalog of this
// program when the caller cannot view the workspace, because a person who
// manages keys can connect an account without that permission. local reports
// this, since the two catalogs can differ.
func search(ctx context.Context, c Caller, query string) (found []preset, local bool, err error) {
	known, err := optional(c.Call(ctx, "catalog.search", map[string]string{"Query": query}, &found))
	if err != nil {
		return nil, false, err
	}
	if !known {
		raw, err := json.Marshal(catalog.Search(query))
		if err != nil {
			return nil, true, err
		}
		if err := json.Unmarshal(raw, &found); err != nil {
			return nil, true, err
		}
	}
	return slices.DeleteFunc(found, func(p preset) bool { return p.BaseURL == "" || !p.RequiresKey }), !known, nil
}

// Services lists the services that Lookup accepts.
func Services(ctx context.Context, c Caller, query string) ([]Service, error) {
	found, _, err := search(ctx, c, query)
	if err != nil {
		return nil, err
	}
	out := []Service{}
	seen := map[string]bool{}
	for _, p := range found {
		if name := cmp.Or(p.Service, p.ID); !seen[name] {
			seen[name] = true
			out = append(out, p.service())
		}
	}
	return out, nil
}

// Lookup finds a service by its name or by the ID of one of its presets.
func Lookup(ctx context.Context, c Caller, name string) (Service, error) {
	found, local, err := search(ctx, c, name)
	if err != nil {
		return Service{}, err
	}
	for _, match := range []func(preset) bool{
		func(p preset) bool { return p.ID == name },
		func(p preset) bool { return p.Service == name },
	} {
		if i := slices.IndexFunc(found, match); i >= 0 {
			return found[i].service(), nil
		}
	}
	if local {
		return Service{ID: name, Name: name}, nil // The gateway decides.
	}
	hint := "Search with catalog.search. For a provider without a preset, use provider.set, credential.set and pool.set."
	var names []string
	for _, p := range found {
		if len(names) < 5 {
			names = append(names, p.ID)
		}
	}
	if len(names) > 0 {
		hint = "Similar services: " + strings.Join(names, ", ") + "."
	}
	return Service{}, &Problem{Code: "not_found", Message: "The gateway has no preset for this service.", Hint: hint}
}

// Account is what one account.connect call needs besides the service.
type Account struct {
	Name      string
	Key       Secret
	Tier      *int
	Plan      *plans.Plan
	ExpiresAt *time.Time
	// Issued is true when the provider returned the key to this process in its
	// sign-in flow. Such a key needs no further check.
	Issued bool
}

// Connector connects accounts with the management login of one person.
type Connector struct {
	Caller   Caller
	Commands Commands
	// pause waits between two status calls. Tests replace it.
	pause func(context.Context, time.Duration) error
}

type saved struct {
	Account struct {
		Provider  string
		Endpoints []string
		Status    struct{ LastAttempt time.Time }
	}
	Replaced bool
}

// Connect saves one account. The gateway stores all parts of it or nothing. The
// caller must have the statement of the person that the account is their own.
func (k *Connector) Connect(ctx context.Context, service Service, pool string, a Account) Result {
	out := Result{Name: a.Name, Service: service.ID, Pool: pool, CheckedBy: Unchecked}
	input := struct {
		Service, Name, Pool, Secret string
		OwnAccount                  bool
		Tier                        *int        `json:",omitempty"`
		Plan                        *plans.Plan `json:",omitempty"`
		ExpiresAt                   *time.Time  `json:",omitempty"`
	}{service.ID, a.Name, pool, a.Key.value, true, a.Tier, a.Plan, a.ExpiresAt}
	var answer saved
	err := k.Caller.Call(ctx, "account.connect", input, &answer)
	out.settle(k, service, a, answer, err)
	return out
}

// ConnectBatch connects the accounts one after another. When ctx ends, for
// example after an interrupt, it makes no more calls. Each account still has one
// result, so that the person sees which accounts were not sent to the gateway.
func (k *Connector) ConnectBatch(ctx context.Context, service Service, pool string, accounts []Account) []Result {
	results := make([]Result, 0, len(accounts))
	for _, a := range accounts {
		if ctx.Err() == nil {
			results = append(results, k.Connect(ctx, service, pool, a))
			continue
		}
		results = append(results, Result{
			Name: a.Name, Service: service.ID, Pool: pool, Status: Failed, CheckedBy: Unchecked, NextSteps: []Step{},
			Error: &Problem{Code: codeNotAttempted, Message: "Not attempted, because the command was interrupted before the call for this account. The command saved nothing for it.", Hint: "Repeat the command to connect it."},
		})
	}
	return results
}

func (r *Result) settle(k *Connector, service Service, a Account, answer saved, err error) {
	r.NextSteps = []Step{}
	if err != nil {
		r.Status, r.Error = Failed, problem(err)
		if !r.Error.Refused() {
			r.NextSteps = append(r.NextSteps, Step{Code: StepRetry, Text: "The outcome is unknown. List the accounts before you try again. Repeating the command with the same name is safe, because it replaces the key of the same account.", Command: k.Commands.account("list")})
		}
		if a.Issued {
			// Only this process had the key, so nobody can use it any more.
			when := "The gateway did not save the key that OpenRouter created for this sign-in."
			if !r.Error.Refused() {
				when = "If the account does not have the key that OpenRouter created for this sign-in, nothing uses that key."
			}
			r.step(StepCleanUp, when+" Delete it at "+openRouterSettings+".", "")
		}
		return
	}
	r.Status, r.Replaced = Unverified, answer.Replaced
	r.Providers = append([]string{answer.Account.Provider}, answer.Account.Endpoints...)
	r.at, r.service = answer.Account.Status.LastAttempt, service
	if a.Issued {
		r.Status, r.CheckedBy = Connected, BySignIn
	}
}

// Reconnect gives an existing account of the caller a new key. The gateway then
// ends the block of the account. own repeats the statement of the person, which
// the gateway needs only after a password recovery.
func (k *Connector) Reconnect(ctx context.Context, target Existing, a Account, own bool) Result {
	out := Result{Name: target.Name, Service: target.Service.ID, Pool: strings.Join(target.Pools, ", "), CheckedBy: Unchecked}
	input := struct {
		Name, Provider, Secret string
		OwnAccount             *bool       `json:",omitempty"`
		Plan                   *plans.Plan `json:",omitempty"`
		ExpiresAt              *time.Time  `json:",omitempty"`
	}{Name: target.Name, Provider: target.Providers[0], Secret: a.Key.value, Plan: a.Plan, ExpiresAt: a.ExpiresAt}
	if own {
		input.OwnAccount = &own
	}
	answer := saved{Replaced: true}
	err := k.Caller.Call(ctx, "credential.set", input, &answer.Account)
	out.settle(k, target.Service, a, answer, err)
	return out
}

// Existing is a connected account of the caller.
type Existing struct {
	Name             string
	Providers, Pools []string
	Service          Service
}

// Find returns an account of the caller. The service is empty for a provider
// without a preset.
func (k *Connector) Find(ctx context.Context, name string) (Existing, error) {
	rows, err := k.usage(ctx)
	if err != nil {
		return Existing{}, err
	}
	i := slices.IndexFunc(rows, func(r usageRow) bool { return r.Key == name && r.Details != nil })
	if i < 0 || len(rows[i].Providers) == 0 {
		return Existing{}, &Problem{Code: "not_found", Message: "You have no account with this name.", Hint: "List your accounts to see their names."}
	}
	out := Existing{Name: name, Providers: rows[i].Providers, Pools: rows[i].Pools}
	var providers []providerRow
	if err := k.Caller.Call(ctx, "provider.list", struct{}{}, &providers); err != nil {
		return Existing{}, err
	}
	base := ""
	for _, p := range providers {
		if p.Name == out.Providers[0] {
			base = p.BaseURL
		}
	}
	presets, _, err := search(ctx, k.Caller, "")
	if err != nil {
		return Existing{}, err
	}
	for _, p := range presets {
		if base != "" && catalog.SameBase(p.BaseURL, base) {
			out.Service = p.service()
			// A plan and a metered key can use one base URL.
			if out.Service.Subscription {
				break
			}
		}
	}
	return out, nil
}

// RemovalImpact describes what removing an account will change in the workspace.
type RemovalImpact struct {
	Providers, Pools              []string
	Mine                          bool
	Aliases                       []AliasRemoval
	ClearedDefault, ClearedShadow string
	AliasesUnavailable            bool
	AliasSettingsUnavailable      bool
}

// AliasRemoval records which direct routes and pool memberships an alias loses.
type AliasRemoval struct {
	Name         string
	Deleted      bool
	DirectRoutes []json.RawMessage
	Pools        []string
}

type removalRoute struct {
	aliasRoute
	raw json.RawMessage
}

func (r *removalRoute) UnmarshalJSON(data []byte) error {
	if err := json.Unmarshal(data, &r.aliasRoute); err != nil {
		return err
	}
	// Keep the whole route for approval, including settings that the preview summarizes.
	return r.raw.UnmarshalJSON(data)
}

// InspectRemoval reads the facts needed to approve removal of a visible account.
func (k *Connector) InspectRemoval(ctx context.Context, name string) (RemovalImpact, error) {
	rows, err := k.usage(ctx)
	if err != nil {
		return RemovalImpact{}, err
	}
	i := slices.IndexFunc(rows, func(row usageRow) bool { return row.Key == name })
	if i < 0 {
		return RemovalImpact{}, &Problem{Code: "not_found", Message: "There is no account with this name.", Hint: "List the accounts to see their names."}
	}
	row := rows[i]
	out := RemovalImpact{Providers: row.Providers, Pools: row.Pools, Mine: row.Details != nil}
	aliases, err := listAliases[removalRoute](ctx, k.Caller)
	if err != nil || aliases == nil {
		out.AliasesUnavailable = true
		return out, nil
	}
	var deleted []string
	for _, alias := range aliases {
		impact := AliasRemoval{Name: alias.Name}
		for _, route := range alias.Routes {
			if route.Key == name {
				impact.DirectRoutes = append(impact.DirectRoutes, route.raw)
			} else if route.Pool != "" && slices.Contains(out.Pools, route.Pool) && !slices.Contains(impact.Pools, route.Pool) {
				impact.Pools = append(impact.Pools, route.Pool)
			}
		}
		if len(impact.DirectRoutes) == 0 && len(impact.Pools) == 0 {
			continue
		}
		// Revocation strips direct routes. A pool route stays even if the pool is empty.
		impact.Deleted = len(impact.DirectRoutes) == len(alias.Routes)
		if impact.Deleted {
			deleted = append(deleted, alias.Name)
		}
		slices.Sort(impact.Pools)
		out.Aliases = append(out.Aliases, impact)
	}
	slices.SortFunc(out.Aliases, func(a, b AliasRemoval) int { return strings.Compare(a.Name, b.Name) })
	if len(deleted) == 0 {
		return out, nil
	}
	var settings *struct{ DefaultAlias, ShadowAlias string }
	if err := k.Caller.Call(ctx, "config.get", struct{}{}, &settings); err != nil || settings == nil {
		out.AliasSettingsUnavailable = true
		return out, nil
	}
	if slices.Contains(deleted, settings.DefaultAlias) {
		out.ClearedDefault = settings.DefaultAlias
	}
	if slices.Contains(deleted, settings.ShadowAlias) {
		out.ClearedShadow = settings.ShadowAlias
	}
	return out, nil
}

// Remove deletes the credential of an account and its place in the pools.
func (k *Connector) Remove(ctx context.Context, name string) error {
	return k.Caller.Call(ctx, "credential.revoke", map[string]string{"Name": name}, nil)
}
