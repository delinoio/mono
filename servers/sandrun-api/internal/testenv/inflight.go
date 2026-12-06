// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"net/http"
	"strings"
	"sync"
)

// RequestTracker counts the requests that the wrapped handler is still serving.
// A request counts from the moment the wrapper receives it until the handler
// returns, so a test can observe that the server finished a request that the
// client abandoned.
type RequestTracker struct {
	mu       sync.Mutex
	inFlight map[string]int
}

// Wrap returns a handler that records every request of next while next runs.
func (t *RequestTracker) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		t.mu.Lock()
		if t.inFlight == nil {
			t.inFlight = map[string]int{}
		}
		t.inFlight[path]++
		t.mu.Unlock()
		defer func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.inFlight[path]--; t.inFlight[path] == 0 {
				delete(t.inFlight, path)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// InFlight returns the number of running requests whose path ends with suffix.
func (t *RequestTracker) InFlight(suffix string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for path, count := range t.inFlight {
		if strings.HasSuffix(path, suffix) {
			n += count
		}
	}
	return n
}

// InFlightRequests returns the number of requests to the SandRun server whose
// path ends with suffix (for example "/CreateRunnerProfile") that its handler
// is still serving.
func (e *Env) InFlightRequests(suffix string) int { return e.requests.InFlight(suffix) }
