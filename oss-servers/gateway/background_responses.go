// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"log/slog"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
)

// Bind the usage to the create in the same transaction that grants the handle.
// The client can use the handle as soon as the gateway sends the response body.
// The existing resource claim also prevents a rollback from charging a read.
func (s *state) deferResponseUsage(t *trace, d *dispatch, body []byte) error {
	id := d.resource.ResponseID()
	a := s.Attribution[t.ID]
	if t.Mock || a.Price.Free {
		return nil
	}
	if _, reported := metering.Parse(body); reported || !s.Resources.ClaimUsage(d.resource, d.candidate.ResourceAccount()) {
		return nil
	}
	if err := s.Ledger.Uncertain(t.ID); err != nil {
		return err
	}
	rec := requestUsage(s, t, d.access, d.candidate, a)
	rec.Usage, rec.Estimated = d.decision.Quotes[d.index].Usage, true
	if s.Responses == nil {
		s.Responses = map[string]metering.Record{}
	}
	s.Responses[id] = rec
	slog.Info("response usage pending", "request_id", t.ID, "response_id", id, "model", rec.Model)
	return nil
}

// reportResponseUsage uses the first report that can settle the original hold.
// If the create handler is still finishing, leave the report for that handler.
func (g *gateway) reportResponseUsage(s *state, id string, rec metering.Record, usage metering.Usage, now time.Time) error {
	if rec.Estimated {
		rec.Usage = withEstimatedMedia(usage, rec.Usage)
		if _, known := metering.Cost(rec.Usage, rec.Price); !known {
			slog.Warn("response usage cannot be priced; reconcile the request", "request_id", rec.ID, "response_id", id)
			return nil
		}
		rec.Estimated = false
	}
	if t := s.Requests[rec.ID]; t != nil && t.Status == "running" {
		s.Responses[id] = rec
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
	if t.Status == "uncertain" {
		if err := s.Privacy.Recover(t.Workspace, t.ID, true, g.idempotencyTTL, now); err != nil {
			return err
		}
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
