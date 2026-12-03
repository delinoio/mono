// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"errors"
	"testing"

	"connectrpc.com/connect"
)

// resourceExhaustedStatus is the status that the control plane forwards when
// the agent answers an offer with ERROR_CODE_RESOURCE_EXHAUSTED because its
// peer-to-peer session capacity is reached.
func resourceExhaustedStatus() error {
	return connect.NewError(connect.CodeResourceExhausted, errors.New("agent peer-to-peer session capacity reached"))
}

// setupStageReached reports an error unless the fake control plane received
// the request of stage, and for OpenSession also the GetIceServers request
// that precedes it. A failure scripted for a stage is consumed only when that
// request arrives; an earlier setup failure can reach the relay without it.
func setupStageReached(cp *fakeCP, stage stalledStage) error {
	if cp.iceCallCount() == 0 {
		return errors.New("GetIceServers was not called")
	}
	if stage == stageOpenSession && cp.openSessionCount() == 0 {
		return errors.New("OpenSession was not called")
	}
	return nil
}

// TestSetupResourceExhaustedMovesToRelay checks that a resource_exhausted
// status from GetIceServers or OpenSession is a setup failure like any other:
// with the automatic transport the operation succeeds on the relay with the
// exit code of the command and the handle moves to the relay.
func TestSetupResourceExhaustedMovesToRelay(t *testing.T) {
	t.Parallel()
	for _, stage := range []stalledStage{stageGetIceServers, stageOpenSession} {
		t.Run(string(stage), func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(3, 0)
			failSetupStage(cp, stage, resourceExhaustedStatus())
			s := cp.handle(t, cp.client(t, TransportAuto))

			res, err := execOnce(t, s)
			if err != nil {
				t.Fatalf("exec: %v", err)
			}
			if res.Kind != ExecResultExited {
				t.Fatalf("result kind %v, want exited", res.Kind)
			}
			if res.ExitCode == nil || *res.ExitCode != 3 {
				t.Fatalf("exit code %v, want 3", res.ExitCode)
			}
			if res.Transport != relayTransport {
				t.Fatalf("transport %v, want relay", res.Transport)
			}
			if err := setupStageReached(cp, stage); err != nil {
				t.Fatalf("the scripted resource_exhausted status was not consumed: %v", err)
			}
			if !s.usesRelay() {
				t.Fatal("the handle did not move to the relay")
			}
			if n := len(cp.authRequests()); n == 0 {
				t.Fatal("the relay was not used")
			}
		})
	}
}

// TestSetupStageReachedDetectsEarlierSetupFailure is the control for
// TestSetupResourceExhaustedMovesToRelay: when setup stops at GetIceServers
// with another status, the operation still ends on the relay, but the
// observation reports that OpenSession never received its scripted result.
func TestSetupStageReachedDetectsEarlierSetupFailure(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(3, 0)
	failSetupStage(cp, stageGetIceServers, connect.NewError(connect.CodeUnavailable, errors.New("ice unavailable")))
	failSetupStage(cp, stageOpenSession, resourceExhaustedStatus())
	s := cp.handle(t, cp.client(t, TransportAuto))

	res, err := execOnce(t, s)
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	if res.Transport != relayTransport {
		t.Fatalf("transport %v, want relay", res.Transport)
	}
	if err := setupStageReached(cp, stageGetIceServers); err != nil {
		t.Fatalf("GetIceServers observation: %v", err)
	}
	if err := setupStageReached(cp, stageOpenSession); err == nil {
		t.Fatal("the observation accepted a setup that stopped before OpenSession")
	}
}

// TestForcedPeerToPeerSetupResourceExhaustedReturnsTheError checks that a
// forced peer-to-peer handle returns the resource_exhausted status with its
// code and asks for no relay grant.
func TestForcedPeerToPeerSetupResourceExhaustedReturnsTheError(t *testing.T) {
	t.Parallel()
	for _, stage := range []stalledStage{stageGetIceServers, stageOpenSession} {
		t.Run(string(stage), func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(3, 0)
			failSetupStage(cp, stage, resourceExhaustedStatus())
			s := cp.handle(t, cp.client(t, TransportPeerToPeer))

			_, err := execOnce(t, s)
			if got := connect.CodeOf(err); got != connect.CodeResourceExhausted {
				t.Fatalf("code %v, want resource_exhausted (err %v)", got, err)
			}
			if n := len(cp.authRequests()); n != 0 {
				t.Fatalf("%d AuthorizeRelay calls, want 0", n)
			}
		})
	}
}
