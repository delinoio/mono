// SPDX-License-Identifier: FSL-1.1-ALv2

package claude

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
)

// blockedWriter holds every write until release closes.
type blockedWriter struct {
	release chan struct{}
	mu      sync.Mutex
	logs    strings.Builder
}

func (w *blockedWriter) Write(p []byte) (int, error) {
	<-w.release
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.logs.Write(p)
}

// TestDetachedLogBlockedSink checks that the calls return while the sink is
// blocked, that the oldest records are logged in order with their attributes,
// and that the newest records of a full queue are dropped and counted.
func TestDetachedLogBlockedSink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sink := &blockedWriter{release: make(chan struct{})}
		base := slog.New(slog.NewJSONHandler(sink, nil))
		queue := &detachedLog{report: base}
		log := queue.logger(base.With("agent_integration_id", "fixture"))

		log.Info("event", slog.Int("n", 0))
		// The drain goroutine takes the first record and blocks in the sink.
		synctest.Wait()
		const extra = 3
		for n := 1; n <= logQueueRecords+extra; n++ {
			log.Info("event", slog.Int("n", n))
		}
		close(sink.release)
		synctest.Wait()

		var got []string
		for raw := range strings.SplitSeq(strings.TrimSpace(sink.logs.String()), "\n") {
			var rec struct {
				Message     string `json:"msg"`
				N           int    `json:"n"`
				Records     int    `json:"records"`
				Integration string `json:"agent_integration_id"`
			}
			if err := json.Unmarshal([]byte(raw), &rec); err != nil {
				t.Fatal(err)
			}
			got = append(got, fmt.Sprintf("%s %d %d %s", rec.Message, rec.N, rec.Records, rec.Integration))
		}
		if len(got) != logQueueRecords+2 {
			t.Fatalf("%d records, want %d", len(got), logQueueRecords+2)
		}
		for n, line := range got[:logQueueRecords+1] {
			if want := fmt.Sprintf("event %d 0 fixture", n); line != want {
				t.Fatalf("record %d = %q, want %q", n, line, want)
			}
		}
		if want := fmt.Sprintf("claude_restart_logs_dropped 0 %d ", extra); got[logQueueRecords+1] != want {
			t.Fatalf("last record = %q, want %q", got[logQueueRecords+1], want)
		}
	})
}
