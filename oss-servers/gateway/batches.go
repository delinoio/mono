// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/delinoio/mono/oss-servers/gateway/resources"
)

// A batch runs for up to a day after its create request. The create keeps its
// reservation, and the first read that reports the end of the batch settles it
// with the reported usage. state.Batches holds the attribution until then, by
// the proxy batch ID. There is no background poll: an operator can also close
// the request with usage.reconcile.

type batchStatus string

// The other statuses of a batch are not final and can still add usage.
const (
	batchCompleted batchStatus = "completed"
	batchFailed    batchStatus = "failed"
	batchExpired   batchStatus = "expired"
	batchCancelled batchStatus = "cancelled"
)

// createdBatch returns the proxy ID of the batch that a create response of the
// request's own key names.
func createdBatch(s *state, t *trace, body []byte) string {
	var out struct{ ID string }
	if json.Unmarshal(body, &out) != nil || !ownsResource(s, t, out.ID, resources.Batch) {
		return ""
	}
	return out.ID
}

func ownsResource(s *state, t *trace, id string, kind resources.Kind) bool {
	item, ok := s.Resources.Records[id]
	return ok && item.Workspace == t.Workspace && (item.Key == t.Key || t.Child != "" && item.Key == t.Child) && item.Kind == kind
}

// pendingBatch finds the batch whose usage the request still awaits.
func (s *state) pendingBatch(request string) (string, metering.Record, bool) {
	for id, rec := range s.Batches {
		if rec.ID == request {
			return id, rec, true
		}
	}
	return "", metering.Record{}, false
}

type batchReport struct {
	ID     string
	Status batchStatus
	Counts *struct{ Total, Completed *int64 } `json:"request_counts"`
	body   []byte
}

// ranAll reports whether the provider says that every request of the batch
// completed.
func (r batchReport) ranAll() bool {
	c := r.Counts
	return c != nil && c.Total != nil && c.Completed != nil && *c.Total > 0 && *c.Completed >= *c.Total
}

// endedBatches reads the finished batches of one batch object or list.
func endedBatches(body []byte) []batchReport {
	var page struct{ Data []json.RawMessage }
	if json.Unmarshal(body, &page) != nil {
		return nil
	}
	if page.Data == nil {
		page.Data = []json.RawMessage{body}
	}
	var out []batchReport
	for _, item := range page.Data {
		var report batchReport
		if json.Unmarshal(item, &report) != nil {
			continue
		}
		switch report.Status {
		case batchCompleted, batchFailed, batchExpired, batchCancelled:
			report.body = item
			out = append(out, report)
		}
	}
	return out
}

// settleBatches records the usage that a batch response reports, once for each
// batch. The response already passed the resource grants of the caller. A
// failure keeps the reservation, so that a later read retries.
func (g *gateway) settleBatches(ctx context.Context, ws string, body []byte) {
	reports := endedBatches(body)
	if len(reports) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	// Most reads list batches that are already settled. Do not write for them.
	if err := g.db.View(ctx, func(s *state) error {
		reports = slices.DeleteFunc(reports, func(r batchReport) bool { _, pending := s.Batches[r.ID]; return !pending })
		return nil
	}); err != nil {
		slog.Warn("batch settlement pending", "error", err)
		return
	}
	for _, report := range reports {
		usage, reported := metering.Parse(report.body)
		// A batch that ran no request has no charge.
		idle := !reported && report.Counts != nil && report.Counts.Completed != nil && *report.Counts.Completed == 0
		var settled string
		err := g.db.Update(ctx, func(s *state) error {
			var err error
			settled, err = g.settleBatch(s, ws, report, usage, reported, idle, time.Now().UTC())
			return err
		})
		if err != nil {
			slog.Warn("batch settlement pending", "batch", report.ID, "error", err)
		} else if settled != "" {
			slog.Info("batch settled", "batch", report.ID, "request_id", settled, "status", report.Status, "usage_reported", reported)
		}
	}
}

// settleBatch returns the request that it settled, if any.
func (g *gateway) settleBatch(s *state, ws string, report batchReport, usage metering.Usage, reported, idle bool, now time.Time) (string, error) {
	id := report.ID
	rec, pending := s.Batches[id]
	if !pending || rec.Workspace != ws {
		return "", nil
	}
	hold, active := s.Ledger.Active[rec.ID]
	t := s.Requests[rec.ID]
	if !active {
		// An operator already reconciled the request.
		delete(s.Batches, id)
		return "", nil
	}
	if t == nil || !t.Unsettled || !hold.Uncertain {
		return "", nil
	}
	billable := reported
	switch {
	case reported:
		if usage.ChargeUSD == "" {
			// A token summary can omit separately priced input media. The
			// quantities of the file replace them only when every request ran.
			// Otherwise nothing tells which media the provider processed.
			images, audio := metering.ReportsMedia(report.body)
			missing := !images && rec.Usage.Images > 0 || !audio && rec.Usage.AudioMS > 0
			if missing && !rec.Price.Free && !report.ranAll() {
				slog.Warn("partial batch usage omits input media; reconcile the request", "batch", id, "request_id", rec.ID)
				return "", nil
			}
			if !images && report.ranAll() {
				usage.Images = rec.Usage.Images
			}
			if !audio && report.ranAll() {
				usage.AudioMS = rec.Usage.AudioMS
			}
		}
		rec.Usage, rec.Estimated = usage, false
		if _, known := metering.Cost(rec.Usage, rec.Price); !known {
			slog.Warn("batch usage cannot be priced; reconcile the request", "batch", id, "request_id", rec.ID)
			return "", nil
		}
		if err := s.Usage.Record(rec); err != nil {
			return "", err
		}
		rec = s.Usage.Records[ws][rec.ID]
	case idle:
		rec = metering.Record{}
	default:
		slog.Info("batch ended without usage; reconcile the request", "batch", id, "request_id", rec.ID)
		return "", nil
	}
	if err := g.debit(s, t, rec, billable, now); err != nil {
		return "", err
	}
	delete(s.Batches, id)
	if t.Status == "uncertain" {
		if err := s.Privacy.Recover(ws, t.ID, true, g.idempotencyTTL, now); err != nil {
			return "", err
		}
		t.Status = "reconciled"
	}
	return t.ID, nil
}
