// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"net/http"
	"strconv"
	"time"
)

// connectTimeoutHeader is the request header in which the Connect protocol
// advertises the remaining time of a call in whole milliseconds.
const connectTimeoutHeader = "Connect-Timeout-Ms"

// roundUpTimeoutKey marks the context of calls that advertise their timeout
// rounded up.
type roundUpTimeoutKey struct{}

// roundUpTimeoutTransport replaces the advertised timeout of marked requests.
// Connect rounds the remaining time down, so the server can end a call before
// the deadline of the caller. It offers no option for this, and it sets the
// header after all interceptors ran, so only the transport can change it.
// Remove this transport when Connect can round the timeout up.
type roundUpTimeoutTransport struct{ next http.RoundTripper }

func (t roundUpTimeoutTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	marked, _ := r.Context().Value(roundUpTimeoutKey{}).(bool)
	deadline, ok := r.Context().Deadline()
	// Connect omits the header for an effectively unbounded deadline.
	if !marked || !ok || r.Header.Get(connectTimeoutHeader) == "" {
		return t.next.RoundTrip(r)
	}
	ms := max((time.Until(deadline)+time.Millisecond-1)/time.Millisecond, 1)
	// A RoundTripper must not modify the request of its caller.
	r = r.Clone(r.Context())
	r.Header.Set(connectTimeoutHeader, strconv.FormatInt(int64(ms), 10))
	return t.next.RoundTrip(r)
}
