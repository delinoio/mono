// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/hybrid"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/ledger"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/delinoio/mono/oss-servers/gateway/monitor"
	"github.com/delinoio/mono/oss-servers/gateway/secrets"
)

// Each worker runs serially. A slow peer cannot delay lease renewal or
// recovery, and a blocked destination cannot create unbounded goroutines.
func (g *gateway) workers(ctx context.Context) {
	var wg sync.WaitGroup
	start := func(name string, work func(context.Context) error) {
		wg.Go(func() {
			tick := time.NewTicker(time.Second)
			defer tick.Stop()
			for ctx.Err() == nil {
				if err := work(ctx); err != nil && ctx.Err() == nil {
					slog.Warn("background operation failed", "operation", name)
				}
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
				}
			}
		})
	}
	start("maintenance", g.maintain)
	if len(g.billing) > 0 {
		start("billing.sync", g.syncBilling)
	}
	start("provider.probe", g.probe)
	start("models.dev.sync", every(time.Minute, func(ctx context.Context) (bool, error) { return false, g.syncReference(ctx) }))
	start("model.sync", every(10*time.Second, g.syncProviderModels))
	start("plan.usage", every(10*time.Second, g.syncPlanUsage))
	start("key.rotation", g.rotate)
	start("alert.delivery", g.deliver)
	if g.cloud != nil {
		start("hybrid.fetch", g.fetchPolicy)
		start("hybrid.flush", func(ctx context.Context) error {
			return g.cloud.Flush(ctx, func(update func(*hybrid.State) error) error {
				return g.db.Update(ctx, func(s *state) error { return update(&s.Hybrid) })
			})
		})
	}
	wg.Wait()
}

func (g *gateway) maintain(ctx context.Context) error {
	return g.db.Update(ctx, func(s *state) error {
		return g.sweep(s, time.Now().UTC())
	})
}

func (g *gateway) sweep(s *state, now time.Time) error {
	s.Ledger.Prune(now)
	for id, t := range s.Requests {
		if t.Deadline.IsZero() || now.Before(t.Deadline) || t.Status != "queued" && t.Status != "running" {
			continue
		}
		t.DurationMS = now.Sub(t.At).Milliseconds()
		switch t.Status {
		case "queued":
			s.Ledger.Cancel(id)
			t.Status = "expired"
		case "running":
			if s.Attribution[id].ResponseReport {
				t.Status = "failed"
				if _, ok := s.Ledger.Active[id]; ok {
					if err := g.debit(s, t, metering.Record{}, false, now); err != nil {
						return err
					}
				}
				break
			}
			// Dispatch may have reached the provider before the replica died.
			// Retain the reservation and the claim until reconciliation.
			if _, ok := s.Ledger.Active[id]; ok {
				if err := s.Ledger.Uncertain(id); err != nil {
					return err
				}
			}
			t.Status = "uncertain"
			t.Unsettled = true
		}
		if err := s.Privacy.Recover(t.Workspace, id, !t.Unsettled, g.idempotencyTTL, now); err != nil {
			return err
		}
		slog.Warn("request deadline recovered", "request_id", id, "status", t.Status)
	}
	for id, rec := range s.Responses {
		if err := g.settleReportedResponse(s, id, rec, now); err != nil {
			return err
		}
	}
	protected := func(id string) bool {
		if _, ok := s.Ledger.Active[id]; ok {
			return true
		}
		t := s.Requests[id]
		return t != nil && (t.Unsettled || t.Status == "running" || t.Status == "queued" || t.Status == "uncertain")
	}
	before := now.Add(-g.requestTTL)
	for id, t := range s.Requests {
		if t.At.Before(before) && !protected(id) {
			delete(s.Requests, id)
			delete(s.Attribution, id)
		}
	}
	s.Keys.PurgeBefore(before, protected)
	s.Routing.Prune(before)
	s.Routing.PruneSessions(now)
	s.Identity.Purge(now)
	s.Privacy.Purge(now)
	s.Resources.Purge(now)
	s.Usage.Purge(now.Add(-g.usageTTL))
	s.Ledger.Alerts = slices.DeleteFunc(s.Ledger.Alerts, func(a ledger.Alert) bool {
		return a.At.Before(now.Add(-g.usageTTL)) && !protected(a.ID)
	})
	s.expireAudit(now.Add(-g.auditTTL), g.auditBound())
	s.pruneSchedules()
	for ws, sp := range s.Spaces {
		g.adoptModels(s, ws)
		s.refreshEstimates(ws, sp, now)
		s.notifyAccounts(ws, sp, now)
		for _, a := range sp.Config.Aliases {
			for _, r := range s.resolvedRoutes(ws, sp, a.Routes, now) {
				m, ok := s.Catalog.Lookup(ws, r.Provider, r.Model)
				if !ok || m.Stale || m.RetiresAt == nil {
					continue
				}
				s.Monitor.Notify(ws, monitor.Retirement, r.Provider+"/"+r.Model, m.RetiresAt.Sub(now).Hours()/24, now)
			}
		}
	}
	return nil
}

func (g *gateway) deliver(ctx context.Context) error {
	var j monitor.Job
	var due bool
	err := g.db.Update(ctx, func(s *state) error {
		j, due = s.Monitor.Claim(time.Now().UTC())
		return nil
	})
	if err != nil || !due {
		return err
	}
	sent := j.Send(ctx)
	return g.db.Update(ctx, func(s *state) error {
		s.Monitor.Finish(j, sent, time.Now().UTC())
		return nil
	})
}

func (g *gateway) rotate(ctx context.Context) error {
	var d keys.Delivery
	var due bool
	err := g.db.Update(ctx, func(s *state) error {
		now := time.Now().UTC()
		d, due = s.Keys.BeginDelivery(now)
		if !due {
			return nil
		}
		owner := s.Keys.Keys[d.KeyID].Owner
		if !s.Identity.Authorize(owner, d.Workspace, identity.Use) {
			due = false
			return finishRotation(s, d, false, now)
		}
		return nil
	})
	if err != nil || !due {
		return err
	}
	// The pending digest has committed. Never retry the disclosure, even if
	// cancellation prevents a successful acknowledgement from being stored.
	send, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ok := secrets.Deliver(send, d.Workspace, d.Destination, d.Token) == nil
	return g.db.Update(ctx, func(s *state) error { return finishRotation(s, d, ok, time.Now().UTC()) })
}

func finishRotation(s *state, d keys.Delivery, ok bool, now time.Time) error {
	if err := s.Keys.FinishDelivery(d.ID, ok, now); err != nil {
		return err
	}
	result := s.Keys.Keys[d.KeyID].Rotation.Status
	s.Audit = append(s.Audit, audit{At: now, Actor: "scheduler", ID: d.ID, Workspace: d.Workspace, Action: "key.rotate", Target: d.KeyID, Outcome: string(result)})
	if result != keys.Delivered {
		slog.Warn("scheduled rotation inactive", "operation_id", d.ID, "status", result)
	}
	return nil
}
