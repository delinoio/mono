// SPDX-License-Identifier: FSL-1.1-ALv2

package control

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	v1 "github.com/delinoio/mono/protos/delino/lino/v1"
)

const (
	largeTransferBytes  = 1 << 20
	transfersPerSubject = 2
	transfersTotal      = 8
)

type limitKind string

const (
	requestLimit  limitKind = "requests"
	uploadLimit   limitKind = "uploads"
	downloadLimit limitKind = "downloads"
)

func (limitKind) Error() string { return "too many requests" }

func (kind limitKind) connectError(ctx context.Context) *connect.Error {
	slog.WarnContext(ctx, "lino_rate_limited", "kind", string(kind))
	err := connect.NewError(connect.CodeResourceExhausted, kind)
	if detail, detailErr := connect.NewErrorDetail(&v1.RateLimitDetail{}); detailErr == nil {
		err.AddDetail(detail)
	}
	return err
}

func writeLimitError(ew *connect.ErrorWriter, w http.ResponseWriter, r *http.Request, kind limitKind) {
	if r.ProtoMajor == 1 && r.ContentLength != 0 {
		// Work around net/http draining unread HTTP/1 bodies. Close this
		// rejected request's connection and prevent further socket reads
		// during cleanup. Remove when net/http can discard a body undrained.
		w.Header().Set("Connection", "close")
		_ = http.NewResponseController(w).SetReadDeadline(time.Now())
	}
	_ = ew.Write(w, r, kind.connectError(r.Context()))
}

func largeUpload(r *http.Request) bool {
	if r.ContentLength < 0 || r.ContentLength > largeTransferBytes {
		return true
	}
	for _, header := range []string{"Content-Encoding", "Grpc-Encoding"} {
		for _, encoding := range r.Header.Values(header) {
			encoding = strings.TrimSpace(encoding)
			if encoding != "" && !strings.EqualFold(encoding, "identity") {
				return true
			}
		}
	}
	return false
}

type transferSlots struct {
	mu        sync.Mutex
	total     int
	bySubject map[string]int
}

// take reserves a slot or returns nil immediately. Call the returned function
// once after the request finishes.
func (s *transferSlots) take(subject string) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.total >= transfersTotal || s.bySubject[subject] >= transfersPerSubject {
		return nil
	}
	if s.bySubject == nil {
		s.bySubject = make(map[string]int)
	}
	s.total++
	s.bySubject[subject]++
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.total--
		s.bySubject[subject]--
		if s.bySubject[subject] == 0 {
			delete(s.bySubject, subject)
		}
	}
}
