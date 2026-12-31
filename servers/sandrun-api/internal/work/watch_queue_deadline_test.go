// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"errors"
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
	t.Parallel()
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

// The contexts here carry no rotation timer, so the cases at and after the
// cutoff model a timer notification that is still pending.
func TestWatchQueueSendErr(t *testing.T) {
	t.Parallel()
	rotateAt := time.Now()
	live := context.Background()
	canceled, cancel := context.WithCancel(live)
	cancel()
	rotated, cancelRotated := context.WithCancelCause(live)
	cancelRotated(errWatchQueueRotation)
	for _, tc := range []struct {
		name   string
		ctx    context.Context
		offset time.Duration
		want   error
	}{
		{name: "before the cutoff", ctx: live, offset: -time.Nanosecond},
		{name: "at the cutoff", ctx: live, want: errWatchQueueRotation},
		{name: "after the cutoff", ctx: live, offset: time.Second, want: errWatchQueueRotation},
		{name: "rotation delivered", ctx: rotated, offset: -time.Nanosecond, want: errWatchQueueRotation},
		{name: "caller canceled before the cutoff", ctx: canceled, offset: -time.Nanosecond},
		{name: "caller canceled at the cutoff", ctx: canceled, want: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := watchQueueSendErr(tc.ctx, rotateAt, rotateAt.Add(tc.offset)); !errors.Is(err, tc.want) || (tc.want == nil && err != nil) {
				t.Fatalf("send error = %v, want %v", err, tc.want)
			}
		})
	}
}
