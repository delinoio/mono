// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"errors"
	"strings"
	"testing"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// fakeExecStream replays prepared exec events. A receive after the last event
// fails the test: the RPC stays open after the command ends, so the helper
// must not wait for more once it has a terminal event or the PIDs.
type fakeExecStream struct {
	t      *testing.T
	events []*ownsandv1.ExecEvent
}

func (s *fakeExecStream) receive() (*ownsandv1.ServeResponse, error) {
	s.t.Helper()
	if len(s.events) == 0 {
		s.t.Error("receive called after the last prepared event")
		return nil, errors.New("fake stream drained")
	}
	ev := s.events[0]
	s.events = s.events[1:]
	return &ownsandv1.ServeResponse{Frame: datapath.MustNewFrame(1, "sandbox", ev)}, nil
}

func stdoutEvent(data string) *ownsandv1.ExecEvent {
	return &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: []byte(data)}}}
}

func stderrEvent(data string) *ownsandv1.ExecEvent {
	return &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stderr{Stderr: &ownsandv1.ExecOutput{Data: []byte(data)}}}
}

func exitedEvent(code int64) *ownsandv1.ExecEvent {
	return &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{
		Status: &ownsandv1.ExecExited_ExitCode{ExitCode: code},
	}}}
}

func TestAwaitWorkerPIDsReportsAnExitBeforeThePIDLine(t *testing.T) {
	t.Parallel()
	stream := &fakeExecStream{t: t, events: []*ownsandv1.ExecEvent{
		{Event: &ownsandv1.ExecEvent_Started{Started: &ownsandv1.ExecStarted{}}},
		stderrEvent("fixture exited before publishing PIDs\n"),
		exitedEvent(7),
	}}
	_, _, err := awaitWorkerPIDs(stream.receive)
	if err == nil {
		t.Fatal("awaitWorkerPIDs succeeded after the worker exited")
	}
	for _, want := range []string{"exit code 7", "fixture exited before publishing PIDs"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
	if len(stream.events) != 0 {
		t.Errorf("%d prepared events were not consumed", len(stream.events))
	}
}

func TestAwaitWorkerPIDsReportsAZeroExitWithPartialStdout(t *testing.T) {
	t.Parallel()
	stream := &fakeExecStream{t: t, events: []*ownsandv1.ExecEvent{
		stdoutEvent("4242\n"),
		exitedEvent(0),
	}}
	_, _, err := awaitWorkerPIDs(stream.receive)
	if err == nil {
		t.Fatal("awaitWorkerPIDs succeeded after the worker exited")
	}
	for _, want := range []string{"exited before it printed its PIDs", "exit code 0", `"4242\n"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}

func TestAwaitWorkerPIDsReportsASignalAndTimeout(t *testing.T) {
	t.Parallel()
	stream := &fakeExecStream{t: t, events: []*ownsandv1.ExecEvent{
		{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{
			Status:   &ownsandv1.ExecExited_Signal{Signal: 9},
			TimedOut: true,
		}}},
	}}
	_, _, err := awaitWorkerPIDs(stream.receive)
	if err == nil || !strings.Contains(err.Error(), "signal 9 (exec timeout)") {
		t.Fatalf("awaitWorkerPIDs error = %v; want the signal and the timeout", err)
	}
}

func TestAwaitWorkerPIDsReportsATransportError(t *testing.T) {
	t.Parallel()
	_, _, err := awaitWorkerPIDs(func() (*ownsandv1.ServeResponse, error) {
		return nil, errors.New("deadline_exceeded")
	})
	if err == nil || !strings.Contains(err.Error(), "deadline_exceeded") {
		t.Fatalf("awaitWorkerPIDs error = %v; want the transport error", err)
	}
}

func TestAwaitWorkerPIDsJoinsAPIDLineAcrossFrames(t *testing.T) {
	t.Parallel()
	stream := &fakeExecStream{t: t, events: []*ownsandv1.ExecEvent{
		stdoutEvent("123"),
		stdoutEvent("4 5678\n"),
	}}
	shell, child, err := awaitWorkerPIDs(stream.receive)
	if err != nil {
		t.Fatal(err)
	}
	// The script prints "<child> <shell>".
	if shell != 5678 || child != 1234 {
		t.Fatalf("awaitWorkerPIDs = shell %d, child %d; want shell 5678, child 1234", shell, child)
	}
}
