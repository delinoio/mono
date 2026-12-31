// SPDX-License-Identifier: FSL-1.1-ALv2

package statusrecorder

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRecorderWroteHeader(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		do   func(*Recorder)
		want bool
	}{
		{"untouched", func(*Recorder) {}, false},
		{"informational", func(r *Recorder) { r.WriteHeader(http.StatusEarlyHints) }, false},
		{"switching protocols", func(r *Recorder) { r.WriteHeader(http.StatusSwitchingProtocols) }, true},
		{"final", func(r *Recorder) { r.WriteHeader(http.StatusNoContent) }, true},
		{"implicit write", func(r *Recorder) { _, _ = r.Write([]byte("x")) }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := New(httptest.NewRecorder())
			tc.do(r)
			if r.wroteHeader != tc.want {
				t.Errorf("wroteHeader = %v, want %v", r.wroteHeader, tc.want)
			}
		})
	}
}

// TestRecorderInvalidStatusCodes checks that a status code that net/http
// rejects with a panic is never recorded as committed, while valid codes keep
// their recorded status. The inner writer is plainWriter because
// httptest.ResponseRecorder also panics on an invalid code, which would hide
// the recorder state under test.
func TestRecorderInvalidStatusCodes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		code       int
		wantWrote  bool
		wantStatus int
	}{
		{0, false, http.StatusOK},
		{99, false, http.StatusOK},
		{-1, false, http.StatusOK},
		{1000, false, http.StatusOK},
		{99999, false, http.StatusOK},
		{http.StatusContinue, false, http.StatusOK},
		{199, false, http.StatusOK},
		{http.StatusSwitchingProtocols, true, http.StatusSwitchingProtocols},
		{http.StatusOK, true, http.StatusOK},
		{600, true, 600},
		{999, true, 999},
	} {
		t.Run(fmt.Sprint(tc.code), func(t *testing.T) {
			r := New(plainWriter{header: http.Header{}})
			r.WriteHeader(tc.code)
			if r.wroteHeader != tc.wantWrote || r.status != tc.wantStatus {
				t.Errorf("status = %d, wroteHeader = %v, want %d, %v", r.status, r.wroteHeader, tc.wantStatus, tc.wantWrote)
			}
		})
	}
}

// hijackWriter is a response writer whose Hijack succeeds without a real
// connection, so the recorder state after a takeover can be checked directly.
// The embedded recorder keeps Flush available so a flush after the hijack
// reaches the commitStatus guard instead of failing with http.ErrNotSupported.
type hijackWriter struct{ *httptest.ResponseRecorder }

func (hijackWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) { return nil, nil, nil }

func TestRecorderHijackState(t *testing.T) {
	t.Parallel()
	noop := func(*Recorder) {}
	for _, tc := range []struct {
		name       string
		before     func(*Recorder) // runs before the hijack
		after      func(*Recorder) // runs after the hijack
		wantStatus int
		wantWrote  bool
	}{
		{"hijack commits no status", noop, noop, http.StatusOK, false},
		{"status committed before the hijack is kept", func(r *Recorder) {
			r.WriteHeader(http.StatusNoContent)
		}, noop, http.StatusNoContent, true},
		{"WriteHeader after the hijack is ignored", noop, func(r *Recorder) {
			r.WriteHeader(http.StatusInternalServerError)
		}, http.StatusOK, false},
		{"Write after the hijack commits nothing", noop, func(r *Recorder) {
			_, _ = r.Write([]byte("raw"))
		}, http.StatusOK, false},
		{"flush after the hijack commits nothing", noop, func(r *Recorder) {
			_ = r.FlushError()
		}, http.StatusOK, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := New(hijackWriter{httptest.NewRecorder()})
			tc.before(r)
			if _, _, err := r.Hijack(); err != nil {
				t.Fatalf("Hijack error = %v", err)
			}
			if !r.hijacked {
				t.Errorf("hijacked = false, want true")
			}
			tc.after(r)
			if r.status != tc.wantStatus || r.wroteHeader != tc.wantWrote {
				t.Errorf("status = %d, wroteHeader = %v, want %d, %v", r.status, r.wroteHeader, tc.wantStatus, tc.wantWrote)
			}
		})
	}
}

// plainWriter implements only http.ResponseWriter, so neither flushing nor
// hijacking is supported through it.
type plainWriter struct{ header http.Header }

func (w plainWriter) Header() http.Header          { return w.header }
func (plainWriter) Write(body []byte) (int, error) { return len(body), nil }
func (plainWriter) WriteHeader(int)                {}

func TestRecorderFlushAndHijackState(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		inner      http.ResponseWriter
		do         func(*Recorder) error
		wantErr    bool
		wantStatus int
		wantWrote  bool
	}{
		{"flush", httptest.NewRecorder(), func(r *Recorder) error { return r.FlushError() }, false, http.StatusOK, true},
		{"flush after explicit status", httptest.NewRecorder(), func(r *Recorder) error {
			r.WriteHeader(http.StatusNoContent)
			return r.FlushError()
		}, false, http.StatusNoContent, true},
		{"flush after informational", httptest.NewRecorder(), func(r *Recorder) error {
			r.WriteHeader(http.StatusEarlyHints)
			return r.FlushError()
		}, false, http.StatusOK, true},
		{"legacy flush", httptest.NewRecorder(), func(r *Recorder) error { r.Flush(); return nil }, false, http.StatusOK, true},
		{"flush on a writer that cannot flush", plainWriter{header: http.Header{}}, func(r *Recorder) error { return r.FlushError() }, true, http.StatusOK, false},
		{"hijack on a writer that cannot hijack", httptest.NewRecorder(), func(r *Recorder) error {
			_, _, err := r.Hijack()
			return err
		}, true, http.StatusOK, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := New(tc.inner)
			err := tc.do(r)
			if tc.wantErr != (err != nil) {
				t.Errorf("error = %v, want error %v", err, tc.wantErr)
			}
			if tc.wantErr && !errors.Is(err, http.ErrNotSupported) {
				t.Errorf("error = %v, want http.ErrNotSupported", err)
			}
			if r.status != tc.wantStatus || r.wroteHeader != tc.wantWrote {
				t.Errorf("status = %d, wroteHeader = %v, want %d, %v", r.status, r.wroteHeader, tc.wantStatus, tc.wantWrote)
			}
		})
	}
}

func TestRecorderBytes(t *testing.T) {
	t.Parallel()
	r := New(httptest.NewRecorder())
	for _, body := range []string{"ab", "", "cde"} {
		if _, err := r.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if r.Bytes() != 5 || r.Status() != http.StatusOK || !r.WroteHeader() || r.Hijacked() {
		t.Errorf("bytes = %d, status = %d, wroteHeader = %v, hijacked = %v", r.Bytes(), r.Status(), r.WroteHeader(), r.Hijacked())
	}
}
