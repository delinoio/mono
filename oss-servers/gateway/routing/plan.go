// SPDX-License-Identifier: Apache-2.0

package routing

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

type Strategy string

const (
	ByPriority     Strategy = "priority"
	ByCost         Strategy = "cost"
	ByLatency      Strategy = "latency"
	ByAvailability Strategy = "availability"
)

func (Strategy) EnumValues() []string {
	return schema.Names(ByPriority, ByCost, ByLatency, ByAvailability)
}

// Candidate carries identifiers and verified metadata, never key material.
// Namespace is the provider's owning scope. Shared provider quota uses the
// same Namespace, Provider and QuotaGroup across the authorized workspaces.
type Candidate struct {
	Namespace, Provider, Key, Account  string
	Model, Region, Version, QuotaGroup string
	Features                           []string
	Context, Cost                      int64 // tokens and estimated micro-USD, respectively
	UnknownCost                        bool
	Priority, KeyPriority, Weight      int
	Timeout                            time.Duration
	RetentionDays                      *int
	Local, Mock, Disabled, Unverified  bool
	Users, Keys, Models                []string // credential grants
	// Home replaces Provider in the identity of the credential's quota, cooldown
	// and session affinity. It is empty for a credential with one provider.
	Home string `json:"-"`
	// Refused means that a limit, a budget or a full execution slot of the gateway
	// excludes the candidate now. It stays in the plan, because the admission
	// decides again and can let the request wait.
	Refused bool `json:"-"`
	// Binding replaces Account for upstream resources, such as files. It is empty
	// when the credential has one provider.
	Binding string `json:"-"`
	Pooled
	// Merged memberships apply only to tier availability in this plan.
	mergedPoolMemberships []poolMembership
}

type Alias struct {
	Workspace, Name string
	Candidates      []Candidate
	LocalOnly       bool
	Strategy        Strategy
	Rules           []Rule
}

// A rule prefers the specified model when all specified criteria match.
// Any keyword suffices. Other eligible routes remain available for failover.
type Rule struct {
	Name, Task, Model string
	Keywords          []string
	MinComplexity     int
}

// Text is transient input used only for rule matching.
// TokenQuota says which provider quota counts the tokens of a request.
type TokenQuota uint8

const (
	// SharedTokenQuota is the token counter that the rate limit headers report.
	SharedTokenQuota TokenQuota = iota
	// SeparateTokenQuota is for work such as a batch, whose tokens the
	// provider counts apart from that counter. Its request counter still
	// applies.
	SeparateTokenQuota
)

type Request struct {
	Workspace, Key, User, Session string
	Model, IP, Task, ID, Account  string
	Text                          string `json:"-"`
	Features                      []string
	Input, Output                 int64
	Complexity                    int
	TokenQuota                    TokenQuota
}

type Denial struct {
	Provider, Key, Model string
	Reasons              []string
	// RetryAt is set when only a cooldown or an empty quota counter excludes
	// the candidate.
	RetryAt time.Time `json:",omitzero"`
	Pool    string    `json:",omitempty"`
}

const (
	reasonKeyBlocked = "key_unavailable"
	reasonQuota      = "quota_exhausted"
	reasonUnhealthy  = "provider_unhealthy"
)

type Plan struct {
	Routes   []Candidate
	Denied   []Denial
	Rule     string
	Policy   Policy
	Affinity bool
}

var (
	ErrNoRoute      = errors.New("no eligible route")
	ErrInvalidAlias = errors.New("invalid alias configuration")
)

// Validate locates a problem under the management names of the alias fields,
// where Candidates are the Routes in the same order.
func (a Alias) Validate() error {
	switch a.Strategy {
	case "", ByPriority, ByCost, ByLatency, ByAvailability:
	default:
		return schema.OneOf(ErrInvalidAlias, "/Strategy", a.Strategy)
	}
	if a.Workspace == "" || a.Name == "" {
		return schema.New(ErrInvalidAlias, "/Name", "An alias needs a name.", "")
	}
	if len(a.Candidates) == 0 {
		return schema.New(ErrInvalidAlias, "/Routes", "An alias needs at least one route.", "")
	}
	seen := map[string]bool{}
	for i, c := range a.Candidates {
		path := schema.Path("Routes", i)
		switch {
		case c.Provider == "":
			return schema.New(ErrInvalidAlias, path+"/Provider", "A route needs a provider.", "")
		case c.Model == "":
			return schema.New(ErrInvalidAlias, path+"/Model", "A route needs an upstream model.", "")
		case c.Mock != a.Candidates[0].Mock:
			return schema.New(ErrInvalidAlias, path+"/Provider", "An alias cannot mix Mock and real providers.", "Use a separate alias for the Mock provider.")
		}
		for _, limit := range []struct {
			name  string
			value int64
		}{{"Priority", int64(c.Priority)}, {"KeyPriority", int64(c.KeyPriority)}, {"Weight", int64(c.Weight)}, {"TimeoutSeconds", int64(c.Timeout)}, {"Context", c.Context}, {"Cost", c.Cost}} {
			if limit.value < 0 {
				return schema.New(ErrInvalidAlias, path+schema.Path(limit.name), "This number must not be negative.", "")
			}
		}
		if c.RetentionDays != nil && *c.RetentionDays < 0 {
			return schema.New(ErrInvalidAlias, path+"/RetentionDays", "This number must not be negative.", "")
		}
		id := c.routeID()
		if seen[id] {
			return schema.New(ErrInvalidAlias, path, "Another route has the same provider, credential, model and version.", "Remove the repeated route.")
		}
		seen[id] = true
	}
	names := map[string]bool{}
	for i, rule := range a.Rules {
		path := schema.Path("Rules", i)
		switch {
		case rule.Name == "" || names[rule.Name]:
			return schema.New(ErrInvalidAlias, path+"/Name", "Each rule needs a different name.", "")
		case rule.MinComplexity < 0:
			return schema.New(ErrInvalidAlias, path+"/MinComplexity", "This number must not be negative.", "")
		case !slices.ContainsFunc(a.Candidates, func(c Candidate) bool { return c.named(rule.Model) }):
			return schema.New(ErrInvalidAlias, path+"/Model", "No route of this alias uses this model.", "Use the Model of one of the routes.")
		}
		names[rule.Name] = true
		for j, word := range rule.Keywords {
			if strings.TrimSpace(word) == "" {
				return schema.New(ErrInvalidAlias, path+schema.Path("Keywords", j), "A keyword must not be blank.", "")
			}
		}
	}
	return nil
}

func (r Rule) matches(req Request) bool {
	if (r.Task != "" && r.Task != req.Task) || req.Complexity < r.MinComplexity {
		return false
	}
	if len(r.Keywords) == 0 {
		return true
	}
	text := strings.ToLower(req.Text)
	return slices.ContainsFunc(r.Keywords, func(word string) bool { return strings.Contains(text, strings.ToLower(word)) })
}

// Length-prefix identifiers to separate tuples even when names contain delimiters.
// Session identifiers never enter the persistent state in plaintext.
func digest(fields ...string) [32]byte {
	h := sha256.New()
	for _, s := range fields {
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(s))))
		h.Write([]byte(s))
	}
	return [32]byte(h.Sum(nil))
}

func id(fields ...string) string {
	sum := digest(fields...)
	return hex.EncodeToString(sum[:])
}

func (c Candidate) routeID() string {
	return id(c.Namespace, c.Provider, c.Account, c.Key, c.Model, c.Version)
}
func (r Request) sessionID() string { return id(r.Workspace, r.Key, r.Session, r.Model) }

// Weighted sampling without replacement uses independent exponential clocks.
// The request ID makes the same simulation reproducible across replicas.
func weightScore(req Request, c Candidate) float64 {
	h := digest(req.Workspace, req.Key, req.ID, c.routeID())
	u := (float64(binary.BigEndian.Uint64(h[:])>>12) + 0.5) / (1 << 52)
	return -math.Log(u) / float64(max(1, c.Weight))
}

type preference struct {
	Route string
	At    time.Time
	// Account and Model keep the session on its account when the exact route
	// cannot serve a request. Requested is the name of the model in the route to a
	// pool. Older entries do not have them.
	Account, Model, Requested string `json:",omitempty"`
}

// Success records affinity only after a successful response. Dispatch and
// simulation never modify it. Prune before persisting long-lived state.
func (s *State) Success(req Request, c Candidate, now time.Time) {
	if req.Session == "" {
		return
	}
	if s.Sessions == nil {
		s.Sessions = map[string]preference{}
	}
	key := req.sessionID()
	if !now.Before(s.Sessions[key].At) {
		s.Sessions[key] = preference{Route: c.routeID(), At: now, Account: c.accountID(), Model: c.Model, Requested: c.Requested}
	}
}

func (s *State) Prune(before time.Time) {
	for k, v := range s.Sessions {
		if v.At.Before(before) {
			delete(s.Sessions, k)
		}
	}
	for k, v := range s.KeyBlocks {
		if v.At.Before(before) && s.KeyBlockedUntil[k].Before(before) {
			delete(s.KeyBlocks, k)
			delete(s.KeyBlockedUntil, k)
		}
	}
}

// WithinGrants checks static resource grants for impact reporting. It does
// not authorize dispatch or evaluate per-request limits, IP or health.
func (c Candidate) WithinGrants(key, user string, p Policy) bool {
	return len(c.grantDenials(key, user, p)) == 0
}

func (c Candidate) grantDenials(key, user string, p Policy) []string {
	var reasons []string
	if !allows(p.Providers, c.Provider) {
		reasons = append(reasons, "provider_denied")
	}
	if !allows(p.Models, c.Model) {
		reasons = append(reasons, "model_denied")
	}
	if !allows(p.Regions, c.Region) {
		reasons = append(reasons, "region_denied")
	}
	if !allows(c.Users, user) || !allows(c.Keys, key) || !allows(c.Models, c.Model) {
		reasons = append(reasons, "credential_grant_denied")
	}
	if p.LocalOnly && !c.Local {
		reasons = append(reasons, "local_only")
	}
	if p.MaxRetentionDays != nil && (c.RetentionDays == nil || *c.RetentionDays > *p.MaxRetentionDays) {
		reasons = append(reasons, "retention_denied")
	}
	return reasons
}

// Refusal explains why Plan would not keep the candidate for the request. It is
// nil for an eligible candidate.
func (s *State) Refusal(req Request, c Candidate, p Policy, now time.Time) *Denial {
	reasons := s.reasons(req, c, p, now)
	if len(reasons) == 0 {
		return nil
	}
	return &Denial{c.Provider, c.Key, c.Model, reasons, s.RetryAt(req, c, p, now), c.Pool}
}

func (s *State) reasons(req Request, c Candidate, p Policy, now time.Time) []string {
	var reasons []string
	if c.Disabled || c.Unverified {
		reasons = append(reasons, "credential_unavailable")
	}
	reasons = append(reasons, c.grantDenials(req.Key, req.User, p)...)
	if req.Account != "" && req.Account != c.ResourceAccount() {
		reasons = append(reasons, "account_mismatch")
	}
	if req.Input > c.Context || req.Output > c.Context-req.Input {
		reasons = append(reasons, "context_limit")
	}
	for _, f := range req.Features {
		if f == "" || !slices.Contains(c.Features, f) {
			reasons = append(reasons, "unsupported:"+f)
		}
	}
	if s.Health(c).excluded(now) {
		reasons = append(reasons, reasonUnhealthy)
	}
	if now.Before(s.KeyBlockedUntil[c.keyID()]) {
		reasons = append(reasons, reasonKeyBlocked)
	}
	if s.quotaFor(c, req.TokenQuota, now).exhausted(req.Input + req.Output) {
		reasons = append(reasons, reasonQuota)
	}
	return reasons
}

// Plan performs no writes and neither reserves quota nor authorizes dispatch.
// Run it again against current grants and metadata immediately before each
// attempt. The caller must exclude previously tried routes and enforce timeouts.
func (s *State) Plan(req Request, a Alias, policies []Policy, now time.Time) (Plan, error) {
	var plan Plan
	if req.Workspace != a.Workspace || req.Model != a.Name || req.Key == "" {
		return plan, ErrNoRoute
	}
	if req.Input < 0 || req.Output < 0 || req.Input > math.MaxInt64-req.Output || req.Complexity < 0 {
		return plan, errors.New("invalid request size")
	}
	if err := a.Validate(); err != nil {
		return plan, err
	}
	p, err := Intersect(policies...)
	if err != nil {
		return plan, err
	}
	p.LocalOnly = p.LocalOnly || a.LocalOnly
	plan.Policy = p
	if !p.permitsIP(req.IP) {
		plan.Denied = []Denial{{Reasons: []string{"ip_denied"}}}
		return plan, ErrNoRoute
	}
	var preferred preference
	if req.Session != "" {
		preferred = s.session(req, now)
	}
	var options []rank
	type tier struct{ provider, key int }
	weighted := map[tier]bool{}
	for _, c := range a.Candidates {
		if denial := s.Refusal(req, c, p, now); denial != nil {
			plan.Denied = append(plan.Denied, *denial)
			continue
		}
		if c.Weight > 0 {
			weighted[tier{c.Priority, c.KeyPriority}] = true
		}
		options = append(options, rank{c: c, health: s.Health(c), quota: s.quotaFor(c, req.TokenQuota, now)})
	}
	if len(options) == 0 {
		return plan, ErrNoRoute
	}
	for i, option := range options {
		c := option.c
		if weighted[tier{c.Priority, c.KeyPriority}] {
			options[i].score = weightScore(req, c)
		}
	}
	var model string
	for _, rule := range a.Rules {
		if rule.matches(req) && slices.ContainsFunc(options, func(r rank) bool { return r.c.named(rule.Model) }) {
			plan.Rule = rule.Name
			model = rule.Model
			break
		}
	}
	for i := range options {
		options[i].affinity = preferred.affinity(options[i].c, model)
	}
	releaseHigherTiers(options)
	slices.SortStableFunc(options, func(l, r rank) int { return compare(l, r, a.Strategy, model) })
	for _, option := range options {
		plan.Routes = append(plan.Routes, option.c)
	}
	plan.Affinity = options[0].affinity != noAffinity
	return plan, nil
}

type rank struct {
	c        Candidate
	affinity affinity
	health   Health
	quota    Quota
	score    float64
}

func prefer(a, b bool) int {
	if a == b {
		return 0
	}
	if a {
		return -1
	}
	return 1
}

// Explicit candidate order breaks ties. A positive weight opts the priority tier into
// weighted selection, with unspecified candidates receiving unit weight.
func compare(l, r rank, strategy Strategy, model string) int {
	if v := cmp.Or(prefer(l.c.named(model), r.c.named(model)), cmp.Compare(r.affinity, l.affinity),
		cmp.Compare(l.c.Priority, r.c.Priority), cmp.Compare(l.c.KeyPriority, r.c.KeyPriority), l.c.Pooled.compare(r.c.Pooled)); v != 0 {
		return v
	}
	var metric int
	switch strategy {
	case ByCost:
		metric = cmp.Or(prefer(!l.c.UnknownCost, !r.c.UnknownCost), cmp.Compare(l.c.Cost, r.c.Cost))
	case ByLatency:
		metric = cmp.Or(prefer(l.health.Attempts > 0, r.health.Attempts > 0), cmp.Compare(l.health.Latency, r.health.Latency))
	case ByAvailability:
		metric = cmp.Compare(r.health.SuccessRate(), l.health.SuccessRate())
	}
	if metric != 0 {
		return metric
	}
	if v := compareQuota(l.quota, r.quota); v != 0 {
		return v
	}
	return cmp.Compare(l.score, r.score)
}
