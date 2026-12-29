// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/cmds/delino-gateway/internal/connect"
	"github.com/delinoio/mono/oss-servers/gateway/ledger"
)

type severity string

const (
	severe  severity = "problem"
	warning severity = "warning"
	notice  severity = "info"
)

func (severity) EnumValues() []string {
	return []string{string(severe), string(warning), string(notice)}
}

type findingCode string

const (
	findAccount     findingCode = "account_not_available"
	findCredential  findingCode = "credential_blocked"
	findPool        findingCode = "pool_not_available"
	findIncident    findingCode = "provider_incident"
	findAlert       findingCode = "alert"
	findBudget      findingCode = "budget_threshold"
	findOverage     findingCode = "budget_overage"
	findUnpriced    findingCode = "unknown_price"
	findUnverified  findingCode = "unverified"
	findRequests    findingCode = "failed_requests"
	findDenial      findingCode = "route_denied"
	findSetup       findingCode = "setup_incomplete"
	findNotReadable findingCode = "not_readable"
)

func (findingCode) EnumValues() []string {
	return []string{
		string(findAccount), string(findCredential), string(findPool), string(findIncident), string(findAlert),
		string(findBudget), string(findOverage), string(findUnpriced), string(findUnverified),
		string(findRequests), string(findDenial), string(findSetup), string(findNotReadable),
	}
}

type finding struct {
	Severity severity
	Code     findingCode
	// Subject identifies the affected item, when available.
	Subject   string `json:",omitempty"`
	Text      string
	Until     *time.Time     `json:",omitempty"`
	Count     int            `json:",omitempty"`
	RequestID string         `json:",omitempty"`
	NextSteps []connect.Step `json:",omitempty"`
}

// reasons explains the codes of simulate and request.get. An unknown code stays
// visible as it is.
var reasons = map[string]string{
	ledger.ErrUnknownPrice.Error(): "The model has no price. Set it with model.set.",
	ledger.ErrVerification.Error(): "The gateway could not verify or reserve the budget. Check the ledger and try again.",
	ledger.ErrBudget.Error():       "A budget is exhausted. Check the applicable key, account or workspace budget.",
	ledger.ErrLimit.Error():        "A request or token allowance is exhausted. Check the applicable limits.",
	ledger.ErrRate.Error():         "A request rate limit is reached. Wait for the limit to reset.",
	ledger.ErrCapacity.Error():     "No execution slot is available. Retry when capacity is free.",
	ledger.ErrPriority.Error():     "The requested queue priority is not granted. Use a granted priority.",
	ledger.ErrQueued.Error():       "The request is waiting for capacity.",
	ledger.ErrFull.Error():         "The queue is full. Retry when a queue slot is available.",
	"account_owner_denied":         "The virtual key belongs to a different person than the account. Use a key of the account's owner.",
	"account_owner_unavailable":    "The owner lost access to the workspace, or their password was reset. The owner must confirm the account again.",
	"key_holder_denied":            "Another person received the token of this virtual key. The owner must rotate the key.",
	"pool_owner_denied":            "The virtual key belongs to a different person than the pool.",
	"pool_without_accounts":        "The pool is empty. Connect an account.",
	"model_not_offered":            "The provider does not list the model. Check list_models, or map the model name in Models of the pool.",
	"cooldown":                     "The account is in a cooldown after the provider refused a request.",
	"throttled":                    "The provider limited the request rate. The gateway tries again by itself.",
	"unauthorized":                 "The provider refused the key. The account needs a new key.",
	"exhausted":                    "The plan or the credit of the account is used up until the next reset.",
	"key_unavailable":              "The key is blocked because the provider refused a request.",
	"quota_exhausted":              "The rate limit of the provider is used up for now.",
	"credential_unavailable":       "The gateway cannot read the key of the provider.",
	"credential_grant_denied":      "The credential is restricted to other users or virtual keys.",
	"account_mismatch":             "The route needs a different upstream account.",
	"provider_unavailable":         "The provider is missing or its connection is not usable.",
	"provider_unhealthy":           "The gateway avoids this provider model after repeated failures.",
	"provider_denied":              "The policy does not permit this provider.",
	"model_denied":                 "The policy does not permit this model.",
	"region_denied":                "The policy does not permit the region of this route.",
	"retention_denied":             "The policy does not permit the data retention of this route.",
	"local_only":                   "The alias permits only self-hosted providers.",
	"ip_denied":                    "The policy does not permit the address of the client.",
	"context_limit":                "The request is larger than the context of the model.",
	"stale_model":                  "The model is no longer in the index of the provider. Run model.sync.",
	"retired_model":                "The provider retired the model. Change the route.",
	"unknown_price":                "The model has no price. Set it with model.set.",
	"price_unknown":                "The model has no price. Set it with model.set.",
	"no_eligible_route":            "No route of the alias can serve the request.",
	"budget_exhausted":             "A budget or limit of the key or the workspace is used up.",
	"guard_denied":                 "A content rule blocked the request.",
	"policy_denied":                "A content rule blocked the answer.",
	"rate_limit":                   "A rate limit refused the request.",
	"timeout":                      "The provider did not answer in time.",
	"upstream_failure":             "The provider failed.",
}

func denialSeverity(denial string) severity {
	if denial == ledger.ErrQueued.Error() {
		return notice
	}
	return severe
}

func explain(code string) string {
	if text := reasons[code]; text != "" {
		return text
	}
	if missing, ok := strings.CutPrefix(code, "unsupported:"); ok {
		return "The route does not support " + missing + "."
	}
	return "Code " + code + "."
}

type requestTrace struct {
	ID, Key, Alias, Model, Provider, Status string
	At                                      time.Time
	Attempts                                []struct {
		Provider, Key, Model, Reason, Code, Next, Pool string
		Status                                         int
		DurationMS                                     int64
	}
	MicroUSD, Tokens, DurationMS int64
	Shadow, Unsettled            bool
}

func (t requestTrace) reason() string {
	if n := len(t.Attempts); n > 0 {
		last := t.Attempts[n-1]
		if last.Code != "" {
			return last.Code
		}
		if last.Status >= 300 {
			return fmt.Sprintf("http_%d", last.Status)
		}
	}
	return t.Status
}

type diagnoseInput struct {
	RequestID string `json:"request_id,omitempty" jsonschema:"X-Request-ID of one failed request. Without it, the tool checks the whole workspace"`
	Hours     int    `json:"hours,omitempty" jsonschema:"period of the failed requests, from 1 to 168. Default: 24"`
}

type diagnosis struct {
	Healthy  bool
	Summary  string
	Findings []finding
	// Attempts are the tries of one request.
	Attempts  []string `json:",omitempty"`
	Truncated bool     `json:",omitempty"`
}

func (d *diagnosis) add(f finding) { d.Findings = append(d.Findings, f) }

func (d *diagnosis) finish() {
	order := []severity{severe, warning, notice}
	slices.SortStableFunc(d.Findings, func(a, b finding) int {
		return cmp.Compare(slices.Index(order, a.Severity), slices.Index(order, b.Severity))
	})
	problems, warnings := 0, 0
	for _, f := range d.Findings {
		switch f.Severity {
		case severe:
			problems++
		case warning:
			warnings++
		}
	}
	d.Healthy = problems == 0 && !slices.ContainsFunc(d.Findings, func(f finding) bool { return f.Code == findNotReadable })
	d.Summary = fmt.Sprintf("Problems: %d. Warnings: %d.", problems, warnings)
	if len(d.Findings) > maxFindings {
		d.Findings, d.Truncated = d.Findings[:maxFindings], true
	}
	if d.Findings == nil {
		d.Findings = []finding{}
	}
}

const (
	maxFindings = 60
	maxGroups   = 12
)

// optional reads one part of the picture. A missing permission hides only that
// part.
func (s *Server) optional(ctx context.Context, d *diagnosis, action string, result any) error {
	err := s.cfg.Call(ctx, action, none{}, result)
	var p *connect.Problem
	if errors.As(err, &p) && p.Code == "permission_denied" {
		d.add(finding{Severity: notice, Code: findNotReadable, Subject: action, Text: "This login cannot read " + action + ", so the result is not complete."})
		return nil
	}
	return err
}

func (s *Server) diagnose(ctx context.Context, in diagnoseInput) (diagnosis, error) {
	var d diagnosis
	if in.RequestID != "" {
		err := s.diagnoseRequest(ctx, &d, in.RequestID)
		d.finish()
		return d, err
	}
	reports, err := s.reports(ctx, "")
	if err != nil {
		return d, err
	}
	for _, r := range reports {
		f := finding{Severity: severe, Code: findAccount, Subject: r.Name, Until: r.Until, NextSteps: r.NextSteps}
		switch r.Status {
		case "reconnect_needed":
			f.Text = "The account needs a person: the provider refused its key, the key expired, or the owner must confirm the account again."
		case "exhausted":
			f.Text = "The account has no allowance, and the provider named no time. The gateway tries again at Until."
		case "waiting_for_reset":
			f.Severity, f.Text = warning, "The account waits for the reset at Until."
		default:
			if len(r.NextSteps) == 0 {
				continue
			}
			f.Severity, f.Code, f.Text = notice, findSetup, "The account has no known problem, but its setup is not complete."
		}
		d.add(f)
	}
	now := s.cfg.now()
	hours := cmp.Or(in.Hours, 24)
	since := now.Add(-time.Duration(min(max(hours, 1), 168)) * time.Hour)

	var pools []poolRow
	if err := s.optional(ctx, &d, "pool.list", &pools); err != nil {
		return d, err
	}
	for _, p := range pools {
		if p.Available == p.Total && p.Total > 0 {
			continue
		}
		f := finding{Severity: warning, Code: findPool, Subject: p.Name, Until: p.RetryAt}
		if p.Available == 0 {
			f.Severity = severe
		}
		f.Text = fmt.Sprintf("%d of %d accounts in the pool can serve requests.", p.Available, p.Total)
		for _, a := range p.Accounts {
			if !a.Available && len(f.Text) < 1000 {
				f.Text += " " + a.Key + ": " + explain(a.Reason)
			}
		}
		d.add(f)
	}
	var credentials []struct {
		Name, Owner string
		Block       *struct {
			Reason string
			Until  time.Time
		}
	}
	if err := s.optional(ctx, &d, "credential.list", &credentials); err != nil {
		return d, err
	}
	for _, c := range credentials {
		if c.Owner == "" && c.Block != nil {
			d.add(finding{Severity: severe, Code: findCredential, Subject: c.Name, Until: &c.Block.Until, Text: explain(c.Block.Reason)})
		}
	}
	var services []struct {
		Provider, Model string
		Incidents       []struct {
			Started   time.Time
			Recovered *time.Time
		}
	}
	if err := s.optional(ctx, &d, "status.get", &services); err != nil {
		return d, err
	}
	for _, v := range services {
		for _, incident := range v.Incidents {
			if incident.Recovered == nil {
				d.add(finding{Severity: severe, Code: findIncident, Subject: v.Provider + "/" + v.Model, Text: "The provider model has been failing since " + incident.Started.Format(time.RFC3339) + ". Requests use other routes of the alias if any are available."})
			}
		}
	}
	var monitoring struct {
		Alerts []struct {
			Recorded time.Time
			Event    struct {
				Scope string
				Rule  struct{ Name, Kind string }
			}
		}
	}
	if err := s.optional(ctx, &d, "monitor.get", &monitoring); err != nil {
		return d, err
	}
	for _, a := range slices.Backward(monitoring.Alerts) {
		if a.Recorded.After(since) {
			d.add(finding{Severity: warning, Code: findAlert, Subject: a.Event.Rule.Name, Text: "Alert of the kind " + a.Event.Rule.Kind + " for " + cmp.Or(a.Event.Scope, "the workspace") + " at " + a.Recorded.Format(time.RFC3339) + "."})
		}
	}
	if err := s.diagnoseBudgetAlerts(ctx, &d, since); err != nil {
		return d, err
	}
	var requests []requestTrace
	if err := s.optional(ctx, &d, "request.list", &requests); err != nil {
		return d, err
	}
	d.groupRequests(requests, since)
	d.finish()
	if s.cfg.Level == Read && slices.ContainsFunc(d.Findings, func(f finding) bool { return f.Severity != notice }) {
		d.Summary += " This server only reads. Use the commands in NextSteps, or start it with --allow configure or --allow manage."
	}
	return d, nil
}

func (s *Server) diagnoseBudgetAlerts(ctx context.Context, d *diagnosis, since time.Time) error {
	var alerts []struct {
		Kind    ledger.AlertKind
		ScopeID string
		Period  ledger.Period
		At      time.Time
		Percent int
	}
	if err := s.optional(ctx, d, "budget.alerts", &alerts); err != nil {
		return err
	}
	unpriced, unverified := 0, 0
	for _, alert := range slices.Backward(alerts) {
		if !alert.At.After(since) {
			continue
		}
		switch alert.Kind {
		case ledger.Threshold:
			f := finding{Severity: warning, Code: findBudget, Subject: alert.ScopeID}
			f.Text = fmt.Sprintf("Usage reached %d%% of a %s budget at %s.", alert.Percent, cmp.Or(alert.Period, ledger.Lifetime), alert.At.Format(time.RFC3339))
			if alert.Percent >= 100 {
				f.Severity = severe
			}
			d.add(f)
		case ledger.Overage:
			d.add(finding{Severity: severe, Code: findOverage, Subject: alert.ScopeID,
				Text: fmt.Sprintf("A budget is exceeded (%s) as of %s.", cmp.Or(alert.Period, ledger.Lifetime), alert.At.Format(time.RFC3339))})
		case ledger.Unpriced:
			unpriced++
		case ledger.Unchecked:
			unverified++
		}
	}
	if unpriced > 0 {
		d.add(finding{Severity: notice, Code: findUnpriced, Count: unpriced, Text: "The gateway dispatched requests without a known price."})
	}
	if unverified > 0 {
		d.add(finding{Severity: notice, Code: findUnverified, Count: unverified, Text: "The gateway dispatched requests without verification."})
	}
	return nil
}

// groupRequests joins the failures with the same cause. The newest one is the
// example.
func (d *diagnosis) groupRequests(requests []requestTrace, since time.Time) {
	groups := map[string]*finding{}
	for _, t := range requests {
		if t.At.Before(since) || t.Shadow || !slices.Contains([]string{"denied", "failed", "uncertain"}, t.Status) {
			continue
		}
		key := t.Status + "\x00" + t.Alias + "\x00" + t.Provider + "\x00" + t.reason()
		if g := groups[key]; g != nil {
			g.Count++
			continue
		}
		text := "Requests were " + t.Status
		if t.Alias != "" {
			text += " for the alias " + t.Alias
		}
		if t.Provider != "" {
			text += " at " + t.Provider
		}
		if reason := t.reason(); reason != t.Status {
			text += ". " + explain(reason)
		} else {
			text += "."
		}
		groups[key] = &finding{Severity: warning, Code: findRequests, Subject: cmp.Or(t.Alias, t.Provider), Text: text, Count: 1, RequestID: t.ID, NextSteps: []connect.Step{{Code: connect.StepVerify, Text: "Read the attempts and the denied routes of this request.", Tool: "diagnose_gateway"}}}
	}
	list := slices.Collect(maps.Values(groups))
	slices.SortFunc(list, func(a, b *finding) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.RequestID, b.RequestID))
	})
	if len(list) > maxGroups {
		list, d.Truncated = list[:maxGroups], true
	}
	for _, g := range list {
		d.add(*g)
	}
}

type simulation struct {
	Routes []struct{ Provider, Key, Model string }
	Denied []struct {
		Provider, Key, Model, Pool string
		Reasons                    []string
		RetryAt                    time.Time
	}
	Denial string
}

// diagnoseRequest shows the attempts of a request. For a denied one, it asks the
// planner what the same key would get now. The simulation sends nothing.
func (s *Server) diagnoseRequest(ctx context.Context, d *diagnosis, id string) error {
	var t requestTrace
	if err := s.cfg.Call(ctx, "request.get", map[string]string{"ID": id}, &t); err != nil {
		return err
	}
	for i, a := range t.Attempts {
		text := fmt.Sprintf("%d. %s, account %s, model %s: ", i+1, a.Provider, cmp.Or(a.Key, "none"), a.Model)
		switch {
		case a.Code != "":
			text += fmt.Sprintf("HTTP %d. %s", a.Status, explain(a.Code))
		case a.Status >= 300:
			text += fmt.Sprintf("HTTP %d.", a.Status)
		default:
			text += "served."
		}
		if len(d.Attempts) < maxFindings {
			d.Attempts = append(d.Attempts, text)
		}
	}
	if t.Status != "completed" {
		level := warning
		if t.Status == "denied" || t.Status == "failed" {
			level = severe
		}
		d.add(finding{Severity: level, Code: findRequests, Subject: t.Alias, RequestID: t.ID, Text: "The request has the status " + t.Status + ". " + explain(t.reason())})
	} else {
		d.add(finding{Severity: notice, Code: findRequests, Subject: t.Alias, RequestID: t.ID, Text: "The request succeeded."})
		return nil
	}
	if t.Key == "" {
		return nil
	}
	aliases := []string{t.Alias}
	if t.Alias == "" {
		// The gateway does not store the model name of a denied request.
		var known []struct{ Name string }
		if err := s.optional(ctx, d, "alias.list", &known); err != nil {
			return err
		}
		aliases = nil
		for _, a := range known {
			if len(aliases) < 5 {
				aliases = append(aliases, a.Name)
			}
		}
	}
	for _, alias := range aliases {
		var plan simulation
		err := s.cfg.Call(ctx, "simulate", map[string]string{"Key": t.Key, "Model": alias, "Text": "Hello"}, &plan)
		var refused *connect.Problem
		if errors.As(err, &refused) {
			d.add(finding{Severity: notice, Code: findNotReadable, Subject: alias, Text: "The gateway could not simulate the request: " + refused.Error()})
			continue
		}
		if err != nil {
			return err
		}
		if len(plan.Routes) > 0 && plan.Denial == "" {
			d.add(finding{Severity: notice, Code: findDenial, Subject: alias, Text: fmt.Sprintf("Routes that can serve this alias with the same key now: %d. The first is %s with the account %s. A denial of the request can come from its size, its features, the client address or a limit.", len(plan.Routes), plan.Routes[0].Provider, cmp.Or(plan.Routes[0].Key, "none"))})
		} else if plan.Denial != "" {
			d.add(finding{Severity: denialSeverity(plan.Denial), Code: findDenial, Subject: alias, Text: explain(plan.Denial)})
		}
		for i, denied := range plan.Denied {
			if i == 10 {
				d.Truncated = true
				break
			}
			var why []string
			for _, reason := range denied.Reasons {
				why = append(why, explain(reason))
			}
			f := finding{Severity: warning, Code: findDenial, Subject: alias, Text: strings.TrimSpace(strings.Join([]string{denied.Provider, denied.Key, denied.Model, denied.Pool}, " ")) + ": " + strings.Join(why, " ")}
			if !denied.RetryAt.IsZero() {
				f.Until = &denied.RetryAt
			}
			d.add(f)
		}
	}
	return nil
}
