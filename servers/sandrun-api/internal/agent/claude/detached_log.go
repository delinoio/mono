// SPDX-License-Identifier: FSL-1.1-ALv2

package claude

import (
	"context"
	"log/slog"
	"sync"
)

// logQueueRecords bounds the restart path records that wait for a slow sink.
const logQueueRecords = 256

// detachedLog logs records from its own goroutine, so that the caller does not
// wait for the log sink. The sink is outside SandRun's control and can block (a
// synchronous stdout handler on a full pipe), which must not hold the restart
// of an orchestrator.
//
// The goroutine runs only while records wait, and logs them in order. A full
// queue drops the newest record and counts it; the count is logged as
// claude_restart_logs_dropped once the sink accepts logs again. A sink that
// never recovers keeps that goroutine and at most logQueueRecords records
// until the process ends.
type detachedLog struct {
	// report logs the number of dropped records.
	report *slog.Logger

	mu       sync.Mutex
	records  []detachedRecord
	draining bool
	dropped  int64
}

type detachedRecord struct {
	ctx     context.Context
	handler slog.Handler
	record  slog.Record
}

// logger returns a logger that writes to the handler of log through the queue.
func (d *detachedLog) logger(log *slog.Logger) *slog.Logger {
	return slog.New(detachedHandler{next: log.Handler(), log: d})
}

func (d *detachedLog) add(r detachedRecord) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.records) >= logQueueRecords {
		d.dropped++
		return
	}
	d.records = append(d.records, r)
	if !d.draining {
		d.draining = true
		go d.drain()
	}
}

func (d *detachedLog) drain() {
	for {
		d.mu.Lock()
		switch {
		case len(d.records) > 0:
			r := d.records[0]
			d.records[0] = detachedRecord{}
			d.records = d.records[1:]
			d.mu.Unlock()
			// As with slog.Logger, a handler error has no other sink.
			_ = r.handler.Handle(r.ctx, r.record)
		case d.dropped > 0:
			n := d.dropped
			d.dropped = 0
			d.mu.Unlock()
			d.report.Warn("claude_restart_logs_dropped", slog.Int64("records", n))
		default:
			d.draining = false
			d.mu.Unlock()
			return
		}
	}
}

// detachedHandler queues each record for the next handler. The record keeps
// the time of the log call.
type detachedHandler struct {
	next slog.Handler
	log  *detachedLog
}

func (h detachedHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h detachedHandler) Handle(ctx context.Context, r slog.Record) error {
	h.log.add(detachedRecord{ctx: context.WithoutCancel(ctx), handler: h.next, record: r.Clone()})
	return nil
}

func (h detachedHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	h.next = h.next.WithAttrs(attrs)
	return h
}

func (h detachedHandler) WithGroup(name string) slog.Handler {
	h.next = h.next.WithGroup(name)
	return h
}
