// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"strings"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestFakeAgentSetupFailureInSubtestFailsOnlyTheSubtest proves that an agent
// built with the handle of a subtest reports a failed connect on that
// subtest: the parent handle records nothing and a sibling subtest still runs.
// A failure on the parent handle would abort the parent test and skip the
// remaining subtests.
func TestFakeAgentSetupFailureInSubtestFailsOnlyTheSubtest(t *testing.T) {
	t.Parallel()
	env := New(t)
	// The control event baseline never arrives, and the wait is short.
	env.baselineReady = func() bool { return false }
	env.admissionWait = 50 * time.Millisecond
	dev := &Device{ID: "device-1", OrgID: "org-1"}

	parent := &recordingTB{}
	env.T = parent
	failing, sibling := &recordingTB{}, &recordingTB{}

	// The first subtest fails its agent setup and ends on that failure.
	runOwned(func() { env.NewFakeAgentT(failing, dev).Connect() })
	// The sibling subtest runs after the failure and does its own work.
	siblingRan := false
	runOwned(func() {
		a := env.NewFakeAgentT(sibling, dev)
		a.T.Helper()
		siblingRan = true
	})

	if got := failing.failures(); len(got) != 1 || !strings.Contains(got[0], "control event baseline") {
		t.Fatalf("failures on the subtest = %v, want the baseline failure", got)
	}
	if got := parent.failures(); len(got) != 0 {
		t.Fatalf("the subtest failure reached the parent: %v", got)
	}
	if !siblingRan || len(sibling.failures()) != 0 {
		t.Fatalf("sibling ran = %v with failures %v, want it to run clean", siblingRan, sibling.failures())
	}
}

// TestEnrollDeviceTReportsOnTheSubtest proves that a failed enrollment in a
// subtest is reported on the subtest handle and not on the handle of Env.
func TestEnrollDeviceTReportsOnTheSubtest(t *testing.T) {
	t.Parallel()
	env := New(t)
	parent, child := &recordingTB{}, &recordingTB{}
	env.T = parent
	// A nil admin client panics before any report, so use an organization
	// whose admin client has no rights: enrollment token creation fails.
	runOwned(func() {
		env.EnrollDeviceT(child, "missing-org", env.Clients(""), ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	})
	if len(child.failures()) != 1 || len(parent.failures()) != 0 {
		t.Fatalf("subtest failures = %v, parent failures = %v, want one on the subtest only", child.failures(), parent.failures())
	}
}
