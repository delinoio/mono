// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt_test

import (
	"io"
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
