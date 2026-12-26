// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"slices"
	"strings"

	"github.com/delinoio/mono/oss-servers/gateway/plans"
)

// The following facts come from the vendor's documentation. Leave out a value
// that the vendor does not document, such as an allowance in USD.

// https://opencode.ai/docs/console/go#usage-limits
var (
	openCodeGoWindows = []plans.Window{
		{Kind: plans.FiveHour, Anchor: plans.FirstUse},
		{Kind: plans.Weekly, Anchor: plans.Calendar},
		{Kind: plans.Monthly, Anchor: plans.Cycle},
	}
	openCodeGoPlans = []plans.Plan{{Name: "Go", FeeUSD: "10"}, {Name: "Go Plus", FeeUSD: "40"}, {Name: "Go Teams", FeeUSD: "20"}}
)

// https://platform.minimax.io/docs/m-plan/usage-rules. Scale has no five-hour
// window. The documentation shows no fee.
var (
	miniMaxWeekly   = plans.Window{Kind: plans.Weekly, Anchor: plans.FirstUse}
	miniMaxFiveHour = plans.Window{Kind: plans.FiveHour, Anchor: plans.FirstUse}
	miniMaxPlans    = []plans.Plan{
		{Name: "Go", Windows: []plans.Window{miniMaxFiveHour, miniMaxWeekly}},
		{Name: "Explore", Windows: []plans.Window{miniMaxFiveHour, miniMaxWeekly}},
		{Name: "Build", Windows: []plans.Window{miniMaxFiveHour, miniMaxWeekly}},
		{Name: "Scale"},
	}
)

// https://synthetic.new/pricing. Its quota regenerates and has no fixed window.
var syntheticPlans = []plans.Plan{{Name: "Go", FeeUSD: "9"}, {Name: "Standard", FeeUSD: "30"}, {Name: "Big", FeeUSD: "90"}, {Name: "Bigger", FeeUSD: "300"}}

// https://platform.stepfun.ai/docs/en/step-plan/overview. The vendor issues
// credits each month and converts them only approximately to USD.
var (
	monthlyCycle = []plans.Window{{Kind: plans.Monthly, Anchor: plans.Cycle}}
	stepFunPlans = []plans.Plan{{Name: "Flash Plus", FeeUSD: "13.99"}, {Name: "Flash Pro", FeeUSD: "29"}, {Name: "Flash Max", FeeUSD: "59"}}
)

// tiers returns the plans with the windows that all tiers have.
func (s setup) tiers() []plans.Plan {
	out := slices.Clone(s.plans)
	for i := range out {
		if out[i].Windows == nil {
			out[i].Windows = slices.Clone(s.windows)
		}
	}
	return out
}

func presetByBase(baseURL string) (setup, bool) {
	for _, s := range setups {
		if s.requiresKey && s.kind == Subscription && SameBase(s.baseURL, baseURL) {
			return s, true
		}
	}
	return setup{}, false
}

// CompletePlan adds the documented facts that a person left out. The fee of a
// named tier applies to one month, so a longer term keeps its fee unknown.
func CompletePlan(baseURL string, p plans.Plan) plans.Plan {
	s, ok := presetByBase(baseURL)
	if !ok {
		return p
	}
	windows := s.windows
	for _, tier := range s.tiers() {
		if !strings.EqualFold(tier.Name, p.Name) {
			continue
		}
		windows = tier.Windows
		if p.FeeUSD == "" && p.CycleMonths <= 1 {
			p.FeeUSD = tier.FeeUSD
		}
	}
	if p.Windows == nil {
		p.Windows = slices.Clone(windows)
	}
	return p
}

// UsageReporter returns the documented usage API for the plan that owns a base
// URL.
func UsageReporter(baseURL string) (plans.Reporter, bool) {
	s, ok := presetByBase(baseURL)
	if !ok || s.usage == nil {
		return plans.Reporter{}, false
	}
	return *s.usage, true
}
