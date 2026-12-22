// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt_test

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"testing"
)

type errorReporter interface {
	Helper()
	Errorf(format string, args ...any)
}

// closeRuntime closes the runtime of an integration fixture and reports the
// teardown error, so that a microVM which did not stop or was not removed fails
// the test. Errorf also records the error on a test that already failed.
func closeRuntime(t errorReporter, rt io.Closer) {
	t.Helper()
	if err := rt.Close(); err != nil {
		t.Errorf("close runtime: %v", err)
	}
}

type fakeCloser struct {
	err    error
	closed int
}

func (c *fakeCloser) Close() error {
	c.closed++
	return c.err
}

type recordingReporter struct{ errors []string }

func (*recordingReporter) Helper() {}

func (r *recordingReporter) Errorf(format string, args ...any) {
	r.errors = append(r.errors, fmt.Sprintf(format, args...))
}

// closeRuntime needs no microVM.
func TestCloseRuntime(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		want []string
	}{
		{name: "successful close"},
		{name: "teardown error", err: errors.New("delete microVM: busy"), want: []string{"close runtime: delete microVM: busy"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			closer, reporter := &fakeCloser{err: tc.err}, &recordingReporter{}
			closeRuntime(reporter, closer)
			if closer.closed != 1 {
				t.Fatalf("closed %d times", closer.closed)
			}
			if !slices.Equal(reporter.errors, tc.want) {
				t.Fatalf("reported %q, want %q", reporter.errors, tc.want)
			}
		})
	}
}
