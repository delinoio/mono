// SPDX-License-Identifier: Apache-2.0

package connect

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/delinoio/mono/oss/gateway/plans"
)

// The scheduler of the gateway reads the usage report and the model index of a
// new key by itself, within about ten seconds. Wait for these results. A manual
// model.sync with a wrong key would mark the shared index of the provider as
// stale and stop the other accounts. Each call adds an audit entry, so poll only
// a few times.
var checkPauses = []time.Duration{2 * time.Second, 3 * time.Second, 4 * time.Second, 5 * time.Second, 6 * time.Second, 8 * time.Second}

// publicIndex lists the services that show their models without a valid key.
// See https://openrouter.ai/docs/api/api-reference/models/get-models.
var publicIndex = []string{OpenRouterService}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Check waits for the free checks of the saved accounts and completes the
// results with an overview and the next steps. wait is false to read the
// present state only.
func (k *Connector) Check(ctx context.Context, results []Result, wait bool) {
	pause := k.pause
	if pause == nil {
		pause = sleep
	}
	open := func(r Result) bool { return r.Status == Unverified }
	if wait {
		for i, d := range checkPauses {
			if !slices.ContainsFunc(results, open) || pause(ctx, d) != nil {
				break
			}
			if k.observe(ctx, results, i == len(checkPauses)-1) != nil {
				break
			}
		}
	}
	if !slices.ContainsFunc(results, func(r Result) bool { return r.Status != Failed }) {
		return
	}
	w, err := k.load(ctx)
	if err != nil {
		// The accounts are saved. Only their status is not readable.
		for i := range results {
			if results[i].Status != Failed {
				results[i].step(StepRetry, "The account is saved. The gateway did not return its status.", k.Commands.account("status", quote(results[i].Name)))
			}
		}
		return
	}
	for i := range results {
		r := &results[i]
		if r.Status == Failed {
			continue
		}
		r.Overview = w.find(r.Name)
		if r.Status == Unverified && r.Overview != nil && r.Overview.Status == reconnectNeeded {
			r.reject()
		}
		if r.Status == Unverified {
			r.step(StepVerify, "Nothing shows yet that the provider accepts the key. Check the status again later. Add --test to send one test request, which can cost money.", k.Commands.account("status", quote(r.Name)))
		}
		if r.Overview != nil {
			r.NextSteps = append(r.NextSteps, k.steps(w, *r.Overview)...)
		}
	}
}

// observe looks for new evidence. A usage report proves more than a model list,
// so accept the list of a plan with a report only at the end.
func (k *Connector) observe(ctx context.Context, results []Result, last bool) error {
	rows, err := k.usage(ctx)
	if err != nil {
		return err
	}
	for i := range results {
		r := &results[i]
		if r.Status != Unverified {
			continue
		}
		j := slices.IndexFunc(rows, func(row usageRow) bool { return row.Key == r.Name })
		if j < 0 {
			continue
		}
		if rows[j].Status == reconnectNeeded {
			r.reject()
			continue
		}
		if d := rows[j].Details; d != nil && slices.ContainsFunc(d.Windows, func(w plans.Reading) bool { return w.Source == plans.Official && w.ObservedAt.After(r.at) }) {
			r.Status, r.CheckedBy = Connected, ByUsageReport
			continue
		}
		if r.service.Reports && !last || slices.Contains(publicIndex, r.service.ID) {
			continue
		}
		for _, provider := range r.Providers {
			// The scheduler uses the newest key of a provider. Older accounts
			// of a batch get no evidence from its index.
			if slices.ContainsFunc(results[i+1:], func(later Result) bool { return slices.Contains(later.Providers, provider) }) {
				continue
			}
			var status struct {
				LastSuccess time.Time
				Failed      bool
			}
			var refused *Problem
			if err := k.Caller.Call(ctx, "model.status", map[string]string{"Provider": provider}, &status); errors.As(err, &refused) {
				continue // The provider has no index yet.
			} else if err != nil {
				return err
			}
			if !status.Failed && status.LastSuccess.After(r.at) {
				r.Status, r.CheckedBy = Connected, ByModelList
				break
			}
		}
	}
	return nil
}

func (r *Result) reject() {
	r.Status = Rejected
	if r.service.Reports {
		r.CheckedBy = ByUsageReport
	}
}
