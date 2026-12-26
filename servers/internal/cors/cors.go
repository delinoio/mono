// SPDX-License-Identifier: FSL-1.1-ALv2

// Package cors answers the browser requests of a console to a Connect API.
package cors

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// allowedHeaders are the request headers that Connect and gRPC-Web need.
var allowedHeaders = []string{
	"Authorization", "Content-Type", "Connect-Protocol-Version", "Connect-Timeout-Ms",
	"Connect-Content-Encoding", "Connect-Accept-Encoding", "Grpc-Timeout", "X-Grpc-Web",
	"X-User-Agent",
}

// exposedHeaders are the response headers that browser clients read.
var exposedHeaders = []string{
	"Grpc-Status", "Grpc-Message", "Grpc-Status-Details-Bin", "Connect-Content-Encoding",
	"Connect-Accept-Encoding",
}

// maxAge is how long a browser may cache a preflight answer.
const maxAge = 2 * time.Hour

// Handler answers preflight requests and adds the CORS headers for the allowed
// origins. Requests from other origins get no CORS headers, so browsers block
// them, and their OPTIONS requests get 403. An origin matches only when the
// Origin header is equal to one of origins. extraAllowedHeaders are request
// headers that a service accepts in addition to the Connect and gRPC-Web ones.
func Handler(origins []string, next http.Handler, extraAllowedHeaders ...string) http.Handler {
	allowHeaders := strings.Join(slices.Concat(allowedHeaders, extraAllowedHeaders), ", ")
	exposeHeaders := strings.Join(exposedHeaders, ", ")
	maxAgeSeconds := strconv.Itoa(int(maxAge / time.Second))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The response depends on Origin for every request, so caches must key on it
		// even when this request gets no CORS headers. Add keeps handler Vary tokens.
		w.Header().Add("Vary", "Origin")
		origin := r.Header.Get("Origin")
		if origin == "" || !slices.Contains(origins, origin) {
			if r.Method == http.MethodOptions && origin != "" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Access-Control-Expose-Headers", exposeHeaders)
		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			h.Set("Access-Control-Allow-Methods", "GET, POST")
			h.Set("Access-Control-Allow-Headers", allowHeaders)
			h.Set("Access-Control-Max-Age", maxAgeSeconds)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
