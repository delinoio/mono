// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"bytes"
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
	if !s.Resources.ClaimUsage(d.resource, d.candidate.ResourceAccount()) {
		return nil
	}
	rec := requestUsage(s, t, d.access, d.candidate, a)
	rec.Usage, rec.Estimated = d.decision.Quotes[d.index].Usage, true
	if bytes.HasPrefix(bytes.TrimSpace(body), []byte("{")) {
		// Unary responses can report usage before the handle is sent. An
		// open stream still holds its concurrency until the attempt ends.
		if err := s.Ledger.Uncertain(t.ID); err != nil {
			return err
		}
		if usage, ok := metering.Parse(body); ok {
			rec = responseUsageReport(id, rec, usage, body)
		}
	}
	if s.Responses == nil {
		s.Responses = map[string]metering.Record{}
	}
	s.Responses[id] = rec
	slog.Info("response usage pending", "request_id", t.ID, "response_id", id, "model", rec.Model)
	return nil
}

// responseUsageReport keeps the first report that can settle the original hold.
func responseUsageReport(id string, rec metering.Record, usage metering.Usage, body []byte) metering.Record {
	if !rec.Estimated {
		return rec
	}
	if usage.ChargeUSD == "" && !metering.CoversResponseMedia(body, rec.Usage, rec.Price) {
		slog.Warn("response usage omits billable media; reconcile the request", "request_id", rec.ID, "response_id", id)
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
