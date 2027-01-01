// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/guard"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/ledger"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/delinoio/mono/oss-servers/gateway/native"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
)

// The ledger chooses one index into the ranked routes, prices and quotes.
// None of these values authorizes a later retry without a fresh plan.
type decision struct {
	Request         routing.Request
	Plan            routing.Plan
	Admission       ledger.Request
	Prices          []metering.Price
	Quotes          []metering.Quote
	Guards          []guard.Policy
	Choices         []choice
	shortCacheWrite bool
	longCacheWrite  bool
}

func featureNames(names []string) []string {
	normalized := make([]string, 0, len(names))
	for _, name := range names {
		name = strings.ToLower(strings.TrimSpace(name))
		switch name {
		case "stream":
			name = "streaming"
		case "tool_calls", "function_calling":
			name = "tools"
		case "structured", "structured_output", "response_format":
			name = "structured_outputs"
		case "image", "vision":
			name = "images"
		}
		normalized = append(normalized, name)
	}
	return normalized
}

func requirements(q native.Request) []string {
	var names []string
	if q.Stream {
		names = append(names, "streaming")
	}
	if q.Tools {
		names = append(names, "tools")
	}
	if q.Structured {
		names = append(names, "structured_outputs")
	}
	if q.Images {
		names = append(names, "images")
	}
	if q.Reasoning {
		names = append(names, "reasoning")
	}
	return names
}

// Rules inspect submitted content. An alias name, field name or tool schema
// should not activate a keyword merely because it appears in the wire format.
// A native Gemini batchEmbedContents body carries its content in "requests"
// items and a wrapped countTokens body in "generateContentRequest"; only their
// content fields are read, not their model or task selectors.
func selectionText(body []byte) string {
	var root any
	if json.Unmarshal(body, &root) != nil {
		return ""
	}
	var b strings.Builder
	var walk func(any)
	walk = func(value any) {
		switch v := value.(type) {
		case string:
			b.WriteString(v)
			b.WriteByte(' ')
		case []any:
			for _, item := range v {
				walk(item)
			}
		case map[string]any:
			for _, name := range []string{"messages", "content", "text", "input", "prompt", "contents", "parts", "query", "documents", "requests", "generateContentRequest"} {
				if child, ok := v[name]; ok {
					walk(child)
				}
			}
		}
	}
	walk(root)
	return strings.TrimSpace(b.String())
}

func outputCap(q native.Request) int64 {
	if q.MaxTokens != 0 {
		return q.MaxTokens
	}
	switch q.Operation {
	case "/v1/chat/completions", "/v1/responses", "/v1/messages", "/v1/realtime":
		return 256
	}
	if strings.HasSuffix(q.Operation, ":generateContent") || strings.HasSuffix(q.Operation, ":streamGenerateContent") {
		return 256
	}
	return 0
}

func smallerLimit(a, b int64) int64 {
	if a == 0 || b == 0 {
		return max(a, b)
	}
	return min(a, b)
}

func (d *decision) scopes(access keys.Access, cfg settings, customer string) ([]ledger.Scope, []routing.Policy, error) {
	ws := access.Workspace
	keyPolicy := cfg.Keys[access.KeyID]
	if customer != "" && !keyPolicy.TrustedCustomer {
		return nil, nil, errDenied
	}
	d.Admission.Granted = keyPolicy.Priorities
	policies := []routing.Policy{{Models: access.Models, Providers: access.Providers}}
	var scopes []ledger.Scope
	add := func(kind, id string, p policy) {
		policies = append(policies, p.Access)
		if p.Guard.Enabled() {
			d.Guards = append(d.Guards, p.Guard)
		}
		scopes = append(scopes, ledger.Scope{ID: ws + "/" + kind + "/" + id, Limits: p.Limits})
	}
	add("workspace", ws, cfg.Policy)
	if customer != "" {
		add("customer", customer, cfg.Customers[customer])
	}
	// Keep the logical key's policy in force even if it has no explicit cap.
	limits := access.Limits
	if !slices.ContainsFunc(limits, func(l keys.Limit) bool { return l.Kind == "key" && l.ID == access.KeyID }) {
		limits = append(slices.Clone(limits), keys.Limit{Kind: "key", ID: access.KeyID})
	}
	for _, limit := range limits {
		p := cfg.Keys[limit.ID]
		p.Limits.Budget = smallerLimit(p.Limits.Budget, limit.MicroUSD)
		p.Limits.Tokens = smallerLimit(p.Limits.Tokens, limit.Tokens)
		p.Limits.Requests = smallerLimit(p.Limits.Requests, limit.Requests)
		if p.Priorities != nil && limit.ID != access.KeyID {
			d.Admission.Granted = slices.DeleteFunc(slices.Clone(d.Admission.Granted), func(v string) bool { return !slices.Contains(p.Priorities, v) })
		}
		add(limit.Kind, limit.ID, p)
	}
	return scopes, policies, nil
}

// The same provider account may have multiple keys. Keep resource affinity
// separate from quota grouping and from each physical key's concurrency.
func configuredCandidate(ws string, sp *space, r route) routing.Candidate {
	p := sp.Config.Providers[r.Provider]
	k := sp.Credentials[r.Key]
	return routing.Candidate{
		Namespace: ws, Provider: r.Provider, Key: r.Key, Account: routeAccount(r, k), QuotaGroup: k.QuotaGroup, Home: k.home(), Binding: resourceBinding(r, k),
		Model: r.Model, Region: r.Region, Version: r.Version, Features: r.Features, Context: r.Context,
		Priority: r.Priority, KeyPriority: r.KeyPriority, Weight: r.Weight, Timeout: time.Duration(r.TimeoutSeconds) * time.Second,
		RetentionDays: r.RetentionDays, Local: p.Local || p.Mock, Mock: p.Mock, Users: k.Users, Keys: k.Keys, Models: k.Models,
	}
}

func routeAccount(r route, k credential) string {
	if k.serves(r.Provider) {
		return k.account()
	}
	return r.Provider + "/" + cmp.Or(k.Account, r.Key)
}

// resourceBinding separates the resources of a further provider from those of the
// first one. No name contains a control character, so the result is unique.
func resourceBinding(r route, k credential) string {
	if r.Provider == k.Provider || !k.serves(r.Provider) {
		return ""
	}
	return r.Provider + "\n" + k.account()
}

func routeCandidate(s *state, ws string, sp *space, r route, access keys.Access, op string, now time.Time) (routing.Candidate, metering.Price, string) {
	p, ok := sp.Config.Providers[r.Provider]
	k := sp.Credentials[r.Key]
	c := configuredCandidate(ws, sp, r)
	if !ok {
		return c, r.Price, "provider_unavailable"
	}
	if reason := operationDenial(p, op); reason != "" {
		return c, r.Price, reason
	}
	if p.RequiresKey && r.Key == "" || r.Key != "" && (!k.serves(r.Provider) || len(k.Value.Ciphertext) == 0) {
		return c, r.Price, "credential_unavailable"
	}
	if reason := s.ownerDenial(ws, k, access); reason != "" {
		return c, r.Price, reason
	}
	// Re-admit the candidate for a fresh resolution after the wait, never for
	// reuse of stale plaintext.
	if k.unresolved(now) {
		return c, r.Price, "credential_unavailable"
	}
	price := r.Price
	if p.Mock {
		price = metering.Price{Free: true, BytesPerToken: r.BytesPerToken, ExpectedOutput: r.ExpectedOutput}
		if c.Context == 0 {
			c.Context = 8192
		}
		if c.Features == nil {
			c.Features = []string{"streaming", "tools", "reasoning", "structured_outputs", "images"}
		}
	} else if m, found := s.Catalog.Lookup(ws, r.Provider, r.Model); found {
		if m.Stale {
			return c, price, "stale_model"
		}
		if m.RetiresAt != nil && !now.Before(*m.RetiresAt) {
			return c, price, "retired_model"
		}
		if c.Features == nil {
			c.Features = m.Features
		}
		c.Context = smallerLimit(c.Context, m.Context)
		price = m.Rates().Fill(price)
	}
	c.Features = featureNames(c.Features)
	return c, price, ""
}

// A call that omits its model on a path that takes the default alias is an
// invalid request when the workspace has no default alias.
func missingDefaultAlias(cfg settings, q native.Request) bool {
	return q.NeedsDefaultAlias() && cfg.DefaultAlias == ""
}

type routeIndex struct{ provider, key, model, version string }

func indexOfRoute(c routing.Candidate) routeIndex {
	return routeIndex{c.Provider, c.Key, c.Model, c.Version}
}

type planningBody struct {
	text        string
	measurement metering.Measurement
}

func measureRequest(body []byte) metering.Measurement {
	if len(body) == 0 {
		body = []byte("{}")
	}
	return metering.Measure(body)
}

func plan(s *state, access keys.Access, q native.Request, headers http.Header, ip, id, account string, skip []routing.Candidate, now time.Time) (decision, error) {
	return planRequest(s, access, q, nil, headers, ip, id, account, skip, now)
}

func planRequest(s *state, access keys.Access, q native.Request, body *planningBody, headers http.Header, ip, id, account string, skip []routing.Candidate, now time.Time) (decision, error) {
	var d decision
	ws := access.Workspace
	sp := s.Spaces[ws]
	if ws == "" || access.KeyID == "" || sp == nil {
		return d, errDenied
	}
	cfg := sp.Config
	if missingDefaultAlias(cfg, q) {
		return d, errInvalid
	}
	name := cmp.Or(q.Model, cfg.DefaultAlias)
	a, ok := cfg.Aliases[name]
	if !ok || name == "" {
		return d, routing.ErrNoRoute
	}
	if q.Workload != nil {
		a = batchAlias(cfg, a, q.Workload.Model)
	}
	customer := headers.Get("X-Delino-Gateway-Customer")
	if len(headers.Values("X-Delino-Gateway-Customer")) > 1 || len(headers.Values("X-Delino-Gateway-Priority")) > 1 {
		return d, errInvalid
	}
	d.Admission = ledger.Request{ID: id, Workspace: ws, Queue: cfg.Queue, Priority: headers.Get("X-Delino-Gateway-Priority"), AllowUnknownPrice: cfg.AllowUnknownPrice, AllowUnverified: cfg.AllowUnverified}
	scopes, policies, err := d.scopes(access, cfg, customer)
	if err != nil {
		return d, err
	}
	d.Request = routing.Request{
		ID: id, Workspace: ws, Key: access.KeyID, User: access.Owner, IP: ip, Model: name, Account: account,
		Task: headers.Get("X-Delino-Gateway-Task"), Session: native.Session(headers, q), Features: requirements(q), Output: outputCap(q),
	}
	if len(a.Rules) > 0 {
		if body == nil {
			d.Request.Text = selectionText(q.Body)
		} else {
			d.Request.Text = body.text
		}
		d.Request.Complexity = (len(d.Request.Text) + 3) / 4
	}
	if d.Request.Output < 0 {
		return d, errInvalid
	}
	if q.Workload != nil {
		d.Request.TokenQuota = routing.SeparateTokenQuota
	}
	alias := routing.Alias{Workspace: ws, Name: name, Strategy: a.Strategy, LocalOnly: a.LocalOnly}
	prices := map[routeIndex]metering.Price{}
	quotes := map[routeIndex]metering.Quote{}
	permitted, err := routing.Intersect(policies...)
	if err != nil {
		return d, err
	}
	permitted.LocalOnly = permitted.LocalOnly || a.LocalOnly
	routes, choices, denied := s.planRoutes(ws, sp, a, access, q.Operation, now)
	d.Choices = choices
	// Prepare has already authenticated the response handle and fixed its
	// account. A report can only settle an existing create's reservation.
	responseReport := account != "" && s.Responses[q.ResourceID].Workspace == ws &&
		(q.Method == http.MethodGet && q.Operation == "/v1/responses/{id}" ||
			q.Method == http.MethodPost && q.Operation == "/v1/responses/{id}/cancel")
	admission := func(c routing.Candidate, quote metering.Quote) ledger.Candidate {
		limits := append(slices.Clone(scopes), ledger.Scope{ID: ws + "/provider/" + c.Provider, Limits: cfg.Providers[c.Provider].Limits})
		if c.Key != "" {
			limits = append(limits, ledger.Scope{ID: ws + "/credential/" + c.Key, Limits: sp.Credentials[c.Key].Limits})
		}
		var upstream []string
		for _, scope := range limits[len(scopes):] {
			upstream = append(upstream, scope.ID)
		}
		return ledger.Candidate{Account: c.Account, Scopes: limits, Upstream: upstream, Cost: quote.Expected, Tokens: quote.Tokens(), UnknownPrice: !quote.Known, ReportOnly: responseReport}
	}
	// refusals asks the ledger with the same limits as the admission.
	refusals := func(candidates ...ledger.Candidate) []error {
		preview := d.Admission
		preview.Candidates = candidates
		return s.Ledger.Preview(preview, now)
	}
	var measurement metering.Measurement
	var measured bool
	var mock, unpriced bool
	for i, planned := range routes {
		r := planned.route
		c, price, reason := routeCandidate(s, ws, sp, r, access, q.Operation, now)
		c.Pooled = planned.Pooled
		if i == 0 {
			mock = c.Mock
		}
		if mock != c.Mock || len(skip) > 0 && skip[0].Mock != mock {
			return d, routing.ErrInvalidAlias
		}
		if excluded(skip, c) {
			continue
		}
		var quote metering.Quote
		switch {
		case responseReport:
			quote = metering.Quote{Known: true}
		case q.Workload != nil:
			// A pool can offer the file's model under another upstream name,
			// which the provider of the file would not run.
			if c.Model != q.Workload.Model {
				continue
			}
			quote = q.Workload.Quote(price)
		case q.BatchInput != nil:
			// The provider charges when a batch runs the file, not for the upload.
			quote = metering.Quote{Known: true}
		default:
			// Admission supplies the original body's measurement. The
			// management preview measures on its first ordinary quote.
			if !measured {
				if body == nil {
					measurement = measureRequest(q.Body)
				} else {
					measurement = body.measurement
				}
				if q.Method == http.MethodPost && q.Path == "/v1/responses" {
					d.shortCacheWrite = measurement.RequestsShortCacheWrite()
					d.longCacheWrite = measurement.RequestsLongCacheWrite()
				}
				measured = true
			}
			quote = measurement.Quote(d.Request.Output, price)
		}
		if price.Free && !quote.Known {
			quote.Known = true
		}
		// The reported usage of a batch needs a price, so an unpriced model is
		// refused even with AllowUnknownPrice. Routing reports a denied grant.
		if reason == "" && q.Workload != nil && !q.Workload.Priced(price) && c.WithinGrants(access.KeyID, access.Owner, permitted) {
			reason, unpriced = "unknown_price", true
		}
		// Tokenizers can disagree. Check each cap against its own input count
		// before ranking the survivors using the common request dimensions.
		// The context window holds one sequence, which is a single item of an
		// embedding batch; token quotas still reserve the whole batch.
		if reason == "" {
			remaining := s.Routing.Quota(c, now).Tokens
			// The provider counts batch tokens apart from this quota.
			if d.Request.TokenQuota == routing.SeparateTokenQuota {
				remaining = nil
			}
			switch {
			case quote.Input > math.MaxInt64-d.Request.Output || quote.ContextInput > c.Context-d.Request.Output:
				reason = "context_limit"
			case remaining != nil && *remaining < quote.Input+d.Request.Output:
				reason = "quota_exhausted"
			}
		}
		if reason != "" {
			denial := routing.Denial{Provider: r.Provider, Key: r.Key, Model: r.Model, Reasons: []string{reason}, Pool: c.Pool}
			if reason == "quota_exhausted" {
				// The policy check runs later only for the remaining routes.
				sized := d.Request
				sized.Input = quote.Input
				denial.RetryAt = s.Routing.RetryAt(sized, c, permitted, now)
			}
			denied = append(denied, denial)
			continue
		}
		c.Cost, c.UnknownCost = quote.Expected, !quote.Known
		// An alias can name an account directly and also through a pool. Only one
		// of these routes takes part: the first one that can serve the request.
		// The routes can have different limits and prices.
		same := slices.IndexFunc(alias.Candidates, func(prior routing.Candidate) bool { return indexOfRoute(prior) == indexOfRoute(c) })
		if same >= 0 {
			prior := &alias.Candidates[same]
			denial := s.Routing.Refusal(d.Request, *prior, permitted, now)
			// Both routes wait for the same slot, so only a price or a budget counts.
			refused := func(err error) bool { return err != nil && err != ledger.ErrCapacity }
			reasons := refusals(admission(*prior, quotes[indexOfRoute(c)]), admission(c, quote))
			if denial == nil && (!refused(reasons[0]) || refused(reasons[1])) {
				// A rule and a session can name the model as the pool does.
				prior.Requested = cmp.Or(prior.Requested, c.Requested)
				prior.IncludePoolMemberships(c)
				continue
			}
			if denial != nil {
				denied = append(denied, *denial)
			}
			c.Requested = cmp.Or(c.Requested, prior.Requested)
			c.IncludePoolMemberships(*prior)
			alias.Candidates = slices.Delete(alias.Candidates, same, same+1)
		}
		prices[indexOfRoute(c)] = price
		quotes[indexOfRoute(c)] = quote
		alias.Candidates = append(alias.Candidates, c)
	}
	if len(alias.Candidates) == 0 {
		d.Plan.Denied, d.Plan.Policy = denied, permitted
		if unpriced {
			return d, ledger.ErrUnknownPrice
		}
		return d, routing.ErrNoRoute
	}
	if len(choices) > 0 {
		var candidates []ledger.Candidate
		for _, c := range alias.Candidates {
			candidates = append(candidates, admission(c, quotes[indexOfRoute(c)]))
		}
		for i, err := range refusals(candidates...) {
			alias.Candidates[i].Refused = err != nil
		}
	}
	for _, rule := range a.Rules {
		if slices.ContainsFunc(alias.Candidates, func(c routing.Candidate) bool { return c.Model == rule.Model || c.Requested == rule.Model }) {
			alias.Rules = append(alias.Rules, rule)
		}
	}
	d.Plan, err = s.Routing.Plan(d.Request, alias, policies, now)
	d.Plan.Denied = append(d.Plan.Denied, denied...)
	if err != nil {
		return d, err
	}
	nameServing(d.Choices, d.Plan.Routes)
	for _, c := range d.Plan.Routes {
		qi := indexOfRoute(c)
		quote := quotes[qi]
		d.Admission.Candidates = append(d.Admission.Candidates, admission(c, quote))
		d.Prices = append(d.Prices, prices[qi])
		d.Quotes = append(d.Quotes, quote)
	}
	d.Request.Input = d.Quotes[0].Input
	return d, nil
}

// batchAlias plans a batch for the model that its input file names. The
// provider runs that model whatever the alias routes to, so each route keeps
// its account and takes the model, with the facts and rates that any alias
// configures for it. The catalog fills the rest, as for every route.
func batchAlias(cfg settings, a alias, model string) alias {
	a.Rules = nil // A rule selects another model.
	a.Routes = slices.Clone(a.Routes)
	for i, r := range a.Routes {
		if r.Model == model {
			continue
		}
		next := r
		next.Model, next.Version, next.Features, next.Context, next.Price = model, "", nil, 0, metering.Price{}
		if other, ok := configuredRoute(cfg, r.Provider, r.Key, model); ok {
			next.Version, next.Features, next.Context, next.Price = other.Version, other.Features, other.Context, other.Price
		}
		a.Routes[i] = next
	}
	return a
}

// configuredRoute finds a route to a model of a provider. It prefers the route
// with the same credential, and reads the aliases in name order.
func configuredRoute(cfg settings, provider, key, model string) (route, bool) {
	var found route
	var ok bool
	for _, name := range slices.Sorted(maps.Keys(cfg.Aliases)) {
		for _, r := range cfg.Aliases[name].Routes {
			if r.Provider != provider || r.Model != model {
				continue
			}
			if r.Key == key {
				return r, true
			}
			if !ok {
				found, ok = r, true
			}
		}
	}
	return found, ok
}

type routePreview struct {
	routing.Plan
	Quotes   []metering.Quote
	Prices   []metering.Price
	Denial   string
	Selected int
	// Choices explains the order of the accounts of each pool.
	Choices []choice `json:",omitempty"`
}

type simulateInput struct {
	Key, Model, Text, Run, IP, Task, Session, Customer, Priority string
	MaxTokens                                                    int64
	Body                                                         json.RawMessage
	Path                                                         string
}

func (g *gateway) simulate(s *state, actor, ws, action string, raw json.RawMessage, now time.Time) (any, error) {
	var in simulateInput
	if action != "estimate" && action != "simulate" {
		return nil, errInvalid
	}
	if err := decode(raw, &in); err != nil {
		return nil, err
	}
	if in.MaxTokens < 0 {
		return nil, invalid("/MaxTokens", "This number must not be negative.", "")
	}
	a, err := s.Keys.Inspect(ws, in.Key, in.Run, now)
	if err != nil || !s.Identity.Authorize(a.Owner, ws, identity.Use) {
		return nil, errDenied
	}
	if len(in.Body) == 0 {
		body := map[string]any{"model": in.Model, "messages": []map[string]string{{"role": "user", "content": in.Text}}}
		if in.MaxTokens > 0 {
			body["max_tokens"] = in.MaxTokens
		}
		in.Body, _ = json.Marshal(body)
	} else if in.Text != "" || in.MaxTokens != 0 {
		return nil, invalid("/Body", "Body cannot be used with Text or MaxTokens.", "Put the text and the output limit in Body.")
	}
	r, err := http.NewRequest("POST", cmp.Or(in.Path, "/v1/chat/completions"), nil)
	if err != nil {
		return nil, invalid("/Path", "The path is not valid.", "Use an inference path such as /v1/chat/completions.")
	}
	for k, v := range map[string]string{"Task": in.Task, "Session": in.Session, "Customer": in.Customer, "Priority": in.Priority} {
		r.Header.Set("X-Delino-Gateway-"+k, v)
	}
	q, err := native.Parse(r, in.Body)
	if err != nil {
		return nil, invalid("/Body", "The inference path does not accept this request body.", "Send the native request body for Path.")
	}
	if in.Model != "" && q.Model != in.Model {
		return nil, invalid("/Model", "The model does not match the model of the request.", "")
	}
	d, err := plan(s, a, q, r.Header, in.IP, newID(), "", nil, now)
	result := routePreview{Plan: d.Plan, Quotes: d.Quotes, Prices: d.Prices, Selected: -1, Choices: d.Choices}
	// The key's owner determines routing. The caller's person determines
	// whether the preview can show the pool's plan windows.
	person := s.Identity.Person(actor)
	for _, c := range result.Choices {
		if c.owner == person {
			continue
		}
		for i := range c.Accounts {
			a := &c.Accounts[i]
			a.ResetsAt, a.Spent = nil, false
			switch a.Reason {
			case chosenReset, chosenSpent:
				a.Reason = ""
			}
		}
	}
	if errors.Is(err, routing.ErrNoRoute) {
		result.Denial = "no_eligible_route"
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	for i := range result.Routes {
		c := &result.Routes[i]
		c.Keys, c.Users, c.Models = nil, nil, nil
	}
	if _, _, err := guardRequest(context.Background(), q, d.Guards); err != nil {
		result.Denial = "guard_denied"
		return result, nil
	}
	// Exercise the real priority, balance and concurrency checks on a detached
	// snapshot. Simulation may never reserve, queue or dispatch live work.
	b, err := json.Marshal(s.Ledger)
	if err != nil {
		return nil, err
	}
	var snapshot ledger.State
	if err := json.Unmarshal(b, &snapshot); err != nil {
		return nil, err
	}
	result.Selected, err = snapshot.Admit(d.Admission, now)
	if err != nil {
		result.Denial = err.Error()
	}
	return result, nil
}
