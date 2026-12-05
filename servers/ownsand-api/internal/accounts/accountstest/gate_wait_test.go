// SPDX-License-Identifier: FSL-1.1-ALv2

package accountstest

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// fatalRecorder records Fatalf calls from WaitForWorkerResult instead of
// failing the real test. Fatalf ends the calling goroutine, like testing.T.
type fatalRecorder struct {
	testing.TB
	message string
}

func (r *fatalRecorder) Helper() {}

func (r *fatalRecorder) Fatalf(format string, args ...any) {
	r.message = strings.TrimSpace(fmt.Sprintf(format, args...))
	panic(r)
}

// waitRecorded runs WaitForWorkerResult and reports whether it called Fatalf.
func waitRecorded(t *testing.T, done <-chan error) (err error, fatal string) {
	t.Helper()
	rec := &fatalRecorder{TB: t}
	defer func() {
		if r := recover(); r != nil {
			if r != rec {
				panic(r)
			}
			fatal = rec.message
		}
	}()
	err = WaitForWorkerResult(rec, "fixture", done)
	return err, ""
}

func TestWaitForWorkerResultReturnsExplicitNil(t *testing.T) {
	t.Parallel()
	done := make(chan error, 1)
	done <- nil
	err, fatal := waitRecorded(t, done)
	if fatal != "" || err != nil {
		t.Fatalf("explicit nil result: err = %v, fatal = %q; want nil success", err, fatal)
	}
}

func TestWaitForWorkerResultReturnsReportedError(t *testing.T) {
	t.Parallel()
	want := errors.New("worker failed")
	done := make(chan error, 1)
	done <- want
	err, fatal := waitRecorded(t, done)
	if fatal != "" || !errors.Is(err, want) {
		t.Fatalf("reported error: err = %v, fatal = %q; want %v", err, fatal, want)
	}
}

func TestWaitForWorkerResultRejectsClosedChannel(t *testing.T) {
	t.Parallel()
	done := make(chan error)
	close(done)
	_, fatal := waitRecorded(t, done)
	const want = "fixture worker closed its result channel without a result"
	if fatal != want {
		t.Fatalf("closed channel: fatal = %q, want %q", fatal, want)
	}
}
