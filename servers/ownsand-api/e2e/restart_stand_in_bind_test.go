// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"net"
	"path/filepath"
	"testing"
	"time"
)

// TestRestartStandInReportsAddressInUse requires that the serve stand-in logs
// the structured address_in_use reason like ownsand-api does when its address
// is taken. startAPI retries on new ports only on that record: without it, a
// port that another process takes between freeTCPPort and the bind fails the
// test that uses the stand-in.
func TestRestartStandInReportsAddressInUse(t *testing.T) {
	t.Parallel()
	bins := t.TempDir()
	copyRestartStandIn(t, bins, "ownsand-api")
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	logs := &logSink{}
	p := startProcess(t, logs, "api", []string{
		envRestartStandIn + "=serve",
		"ADDR=" + held.Addr().String(),
	}, filepath.Join(bins, "ownsand-api"))
	select {
	case <-p.done:
	case <-time.After(30 * time.Second):
		t.Fatal("the stand-in did not exit although its address is taken")
	}
	if !logs.hasStartupFailure("api", startupFailureReasonAddressInUse) {
		t.Fatalf("the stand-in did not log startup_failure_reason=%s; log: %q", startupFailureReasonAddressInUse, logs.lines)
	}
	if !shouldRetryAPIStart(errExitedBeforeHealthy, 1, logs, "api") {
		t.Fatal("startAPI would not start the stand-in again on new ports")
	}
}
