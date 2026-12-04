// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"
)

type watchDeadlineRecorder struct {
	*httptest.ResponseRecorder
	deadlines []time.Time
}

func (r *watchDeadlineRecorder) SetWriteDeadline(at time.Time) error {
	r.deadlines = append(r.deadlines, at)
	return nil
}

func TestWatchQueueWriteDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &Handler{watch: WatchQueueTiming{Lifetime: watchLifetime, WriteGrace: watchWriteGrace}}
		start := time.Now()
		// Literal expectations keep the test independent of the production
		// constants, so a zero grace or a changed rotation fails here.
		const (
			wantRotation      = 13*time.Minute + 30*time.Second
			wantWriteDeadline = 13*time.Minute + 45*time.Second
		)
		writer := &watchDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		check := func() {
			t.Helper()
			if len(writer.deadlines) != 1 || !writer.deadlines[0].Equal(start.Add(wantWriteDeadline)) {
				t.Fatalf("write deadlines = %v, want one absolute deadline", writer.deadlines)
			}
			if !writer.deadlines[0].Before(start.Add(14 * time.Minute)) {
				t.Fatalf("write deadline %s exceeds the documented limit", writer.deadlines[0].Sub(start))
			}
		}
		handlerCalls := 0
		handler := h.withWatchQueueDeadline(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			check()
			rotateAt, ok := req.Context().Value(watchQueueRotationKey{}).(time.Time)
			if !ok || !rotateAt.Equal(start.Add(wantRotation)) {
				t.Fatalf("rotation deadline = %v, want %v", rotateAt, start.Add(wantRotation))
			}
			handlerCalls++
			w.WriteHeader(http.StatusNoContent)
		}), nil)
		handler.ServeHTTP(writer, httptest.NewRequest(http.MethodPost, "/", nil))
		check()
		if handlerCalls != 1 {
			t.Errorf("downstream handler calls = %d, want 1", handlerCalls)
		}
		if writer.Code != http.StatusNoContent {
			t.Errorf("response status = %d, want %d", writer.Code, http.StatusNoContent)
		}
	})
}
