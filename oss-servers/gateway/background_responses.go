// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"bytes"
	"log/slog"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/delinoio/mono/oss-servers/gateway/resources"
)

func responseUsageKey(resource resources.Request, requestID string) string {
	if id := resource.ResponseID(); id != "" {
		return id
	}
	if resource.CreatesDeferredResponse() {
		// A request UUID cannot collide with a proxy response ID.
		return requestID
	}
	return ""
}

// Bind the usage to the create in the same transaction that grants the handle.
// Save final reports from creation, retrieval and cancellation before delivery.
// In a read transaction, report whether usage needs a write using the snapshot.
func (s *state) recordBackgroundResponseUsage(t *trace, d *dispatch, resource resources.Request, body []byte, write bool) (bool, error) {
	if t.Mock {
		return false, nil
	}
	create := resource.CreatesDeferredResponse()
	reports := resource.FinalResponseReports()
	id := responseUsageKey(resource, t.ID)
	rec, exists := s.Responses[id]
	if exists {
		if !rec.Estimated || len(reports) == 0 || create && rec.ID != t.ID {
			return false, nil
		}
	} else {
		a := s.Attribution[t.ID]
		// The resource claim also prevents a rollback from charging a read.
		if !create || a.Price.Free || id == t.ID && len(reports) == 0 || !s.Resources.ClaimUsage(resource, d.candidate.ResourceAccount()) {
			return false, nil
		}
		if !write {
			return true, nil
		}
		if previous, ok := s.Responses[t.ID]; ok {
			rec = previous
			delete(s.Responses, t.ID)
		} else {
			rec = requestUsage(s, t, d.access, d.candidate, a)
			rec.Usage, rec.Estimated = d.decision.Quotes[d.index].Usage, true
		}
		if bytes.HasPrefix(bytes.TrimSpace(body), []byte("{")) {
			// A unary result ends dispatch. An open stream keeps its
			// concurrency until the attempt ends.
			if err := s.Ledger.Uncertain(t.ID); err != nil {
				return false, err
			}
		}
		if s.Responses == nil {
			s.Responses = map[string]metering.Record{}
		}
		slog.Info("response usage pending", "request_id", t.ID, "response_id", id, "model", rec.Model)
	}
	for _, report := range reports {
		if usage, ok := metering.ParseResponseReport(report); ok {
			rec = responseUsageReport(id, rec, usage, report, s.Attribution[rec.ID])
			if !rec.Estimated {
				break
			}
		}
	}
	changed := !exists || !rec.Estimated
	if write && changed {
		s.Responses[id] = rec
	}
	return changed, nil
}

// responseUsageReport keeps the first report that can settle the original hold.
func responseUsageReport(id string, rec metering.Record, usage metering.Usage, body []byte, original attribution) metering.Record {
	if !rec.Estimated {
		return rec
	}
	if usage.ChargeUSD == "" && !metering.CoversResponseUsage(body, usage, rec.Usage, rec.Price, original.ShortCacheWrite, original.LongCacheWrite) {
		slog.Warn("response usage is incomplete or inconsistent", "request_id", rec.ID, "response_id", id)
		return rec
	}
	if _, known := metering.Cost(usage, rec.Price); !known {
		slog.Warn("response usage cannot be priced; reconcile the request", "request_id", rec.ID, "response_id", id)
		return rec
	}
	rec.Usage, rec.Estimated = usage, false
	return rec
}

// settleReportedResponse waits until the create has ended. Keep reports that
// arrive earlier so that either the create handler or deadline recovery can
// apply them in the same transaction that closes the hold.
func (g *gateway) settleReportedResponse(s *state, id string, rec metering.Record, now time.Time) error {
	if rec.Estimated {
		return nil
	}
	t := s.reconcilableRequest(rec.Workspace, rec.ID)
	if t == nil {
		return nil
	}
	if err := s.Usage.Record(rec); err != nil {
		return err
	}
	if err := g.debit(s, t, s.Usage.Records[rec.Workspace][rec.ID], true, now); err != nil {
		return err
	}
	delete(s.Responses, id)
	if err := s.Privacy.Recover(t.Workspace, t.ID, true, g.idempotencyTTL, now); err != nil {
		return err
	}
	if t.Status == "uncertain" {
		t.Status = "reconciled"
	}
	slog.Info("response usage settled", "request_id", rec.ID, "response_id", id)
	return nil
}

func (s *state) pendingResponse(request string) (string, metering.Record, bool) {
	for id, rec := range s.Responses {
		if rec.ID == request {
			return id, rec, true
		}
	}
	return "", metering.Record{}, false
}
