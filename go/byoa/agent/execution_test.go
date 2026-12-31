// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
	"google.golang.org/protobuf/encoding/protojson"
)

// scripted is a Driver whose Run is a function.
type scripted struct {
	Driver
	run func(ctx context.Context, request RunRequest, sink Sink) (byoav1.RunOutcome, error)
}

func (s scripted) Run(ctx context.Context, request RunRequest, sink Sink) (byoav1.RunOutcome, error) {
	return s.run(ctx, request, sink)
}

const completed = byoav1.RunOutcome_RUN_OUTCOME_COMPLETED

func permissionRequest() *byoav1.PermissionRequest {
	return &byoav1.PermissionRequest{ToolCall: &byoav1.ToolCall{ToolCallId: "t"}, Options: []*byoav1.PermissionOption{
		{OptionId: "always", Kind: byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS},
		{OptionId: "once", Kind: byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE},
		{OptionId: "no", Kind: byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE},
	}}
}

// execute runs a driver and calls onRequest for each permission request.
func execute(ctx context.Context, request RunRequest, run func(context.Context, RunRequest, Sink) (byoav1.RunOutcome, error),
	onRequest func(*Execution, *byoav1.PermissionRequest),
) ([]*byoav1.RunEvent, byoav1.RunOutcome, error) {
	var events []*byoav1.RunEvent
	var execution *Execution
	execution = NewExecution(scripted{run: run}, request, func(event *byoav1.RunEvent) {
		events = append(events, event)
		if request := event.GetPermissionRequest(); request != nil && onRequest != nil {
			go onRequest(execution, request)
		}
	})
	outcome, err := execution.Run(ctx)
	return events, outcome, err
}

func codeOf(err error) byoav1.ErrorCode { return ProtoError(err).GetCode() }

func TestExecutionForwardsPermissionRequests(t *testing.T) {
	t.Parallel()
	events, outcome, err := execute(t.Context(), RunRequest{}, func(_ context.Context, _ RunRequest, sink Sink) (byoav1.RunOutcome, error) {
		sink.Started("s", "m")
		answer := make(chan string, 1)
		withdraw := sink.Permission(permissionRequest(), func(option string) { answer <- option })
		if option := <-answer; option != "no" {
			t.Errorf("answer = %q", option)
		}
		// The request is closed, so this has no effect.
		withdraw()
		sink.Message("1", "bye")
		return byoav1.RunOutcome_RUN_OUTCOME_REJECTED, nil
	}, func(execution *Execution, request *byoav1.PermissionRequest) {
		id := request.GetPermissionRequestId()
		if err := execution.Answer("unknown", "no"); codeOf(err) != byoav1.ErrorCode_ERROR_CODE_NOT_FOUND {
			t.Errorf("unknown request: %v", err)
		}
		if err := execution.Answer(id, "unknown"); codeOf(err) != byoav1.ErrorCode_ERROR_CODE_NOT_FOUND {
			t.Errorf("unknown option: %v", err)
		}
		if err := execution.Answer(id, "no"); err != nil {
			t.Error(err)
		}
	})
	if err != nil || outcome != byoav1.RunOutcome_RUN_OUTCOME_REJECTED {
		t.Fatalf("outcome = %v, %v", outcome, err)
	}
	if len(events) != 4 || events[1].GetPermissionRequest() == nil ||
		events[2].GetPermissionResolved().GetOptionId() != "no" || events[3].GetMessageChunk() == nil {
		t.Fatalf("events = %v", events)
	}
	for i, event := range events {
		if event.GetSequence() != uint32(i+1) || event.GetTime() == nil {
			t.Errorf("event %d has sequence %d", i, event.GetSequence())
		}
	}
}

func TestExecutionRejectedOutcomeNeedsRejection(t *testing.T) {
	t.Parallel()
	_, _, err := execute(t.Context(), RunRequest{}, func(context.Context, RunRequest, Sink) (byoav1.RunOutcome, error) {
		return byoav1.RunOutcome_RUN_OUTCOME_REJECTED, nil
	}, nil)
	if codeOf(err) != byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED {
		t.Fatalf("error = %v", err)
	}
}

func TestExecutionAutoApproveSelectsSmallestPermission(t *testing.T) {
	t.Parallel()
	events, _, err := execute(t.Context(), RunRequest{AutoApprove: true}, func(_ context.Context, _ RunRequest, sink Sink) (byoav1.RunOutcome, error) {
		answered := ""
		sink.Permission(permissionRequest(), func(option string) { answered = option })
		if answered != "once" {
			t.Errorf("answer = %q", answered)
		}
		return completed, nil
	}, nil)
	if err != nil || len(events) != 0 {
		t.Fatalf("events = %v, error = %v", events, err)
	}
}

func TestExecutionCancellationClosesRequests(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	events, _, err := execute(ctx, RunRequest{}, func(ctx context.Context, _ RunRequest, sink Sink) (byoav1.RunOutcome, error) {
		answer := make(chan string, 2)
		sink.Permission(permissionRequest(), func(option string) { answer <- option })
		if option := <-answer; option != "" {
			t.Errorf("open request: answer = %q", option)
		}
		// A request after the cancellation closes at once.
		sink.Permission(permissionRequest(), func(option string) { answer <- option })
		if option := <-answer; option != "" {
			t.Errorf("late request: answer = %q", option)
		}
		return 0, errors.New("the agent stopped")
	}, func(*Execution, *byoav1.PermissionRequest) { cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
	if len(events) != 2 || events[1].GetPermissionResolved() == nil || events[1].GetPermissionResolved().GetOptionId() != "" {
		t.Fatalf("events = %v", events)
	}
}

func TestExecutionWithdrawnRequest(t *testing.T) {
	t.Parallel()
	events, _, err := execute(t.Context(), RunRequest{}, func(_ context.Context, _ RunRequest, sink Sink) (byoav1.RunOutcome, error) {
		answers := 0
		sink.Permission(permissionRequest(), func(string) { answers++ })()
		if answers != 1 {
			t.Errorf("answers = %d", answers)
		}
		return completed, nil
	}, nil)
	if err != nil || len(events) != 2 || events[1].GetPermissionResolved() == nil {
		t.Fatalf("events = %v, error = %v", events, err)
	}
}

func TestExecutionKeepsSizeLimits(t *testing.T) {
	t.Parallel()
	text := strings.Repeat("\x01가", maximumChunk/2)
	events, _, _ := execute(t.Context(), RunRequest{}, func(_ context.Context, _ RunRequest, sink Sink) (byoav1.RunOutcome, error) {
		sink.Message("m", text)
		sink.ToolCall(&byoav1.ToolCall{
			ToolCallId: "t", Output: text + text, Command: text,
			Diffs: []*byoav1.FileDiff{{Path: "a", UnifiedDiff: text}, {Path: "b", UnifiedDiff: text}},
		})
		sink.ToolCall(&byoav1.ToolCall{ToolCallId: "small", Output: "ok"})
		return completed, nil
	}, nil)
	var joined strings.Builder
	for _, event := range events[:len(events)-2] {
		joined.WriteString(event.GetMessageChunk().GetText())
	}
	if len(events) < 4 || joined.String() != text {
		t.Fatalf("the chunks of %d events do not give the text", len(events))
	}
	large := events[len(events)-2].GetToolCall()
	if !large.GetTruncated() || toolCallSize(large) > maximumToolCall || large.GetOutput() == "" {
		t.Errorf("truncated = %v, size = %d", large.GetTruncated(), toolCallSize(large))
	}
	if small := events[len(events)-1].GetToolCall(); small.GetTruncated() || small.GetOutput() != "ok" {
		t.Errorf("small tool call = %v", small)
	}
}

func TestFitToolCallLimitsEveryField(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("\x01", 2500)
	diffs := make([]*byoav1.FileDiff, 2000)
	paths := make([]string, 2000)
	for i := range diffs {
		diffs[i], paths[i] = &byoav1.FileDiff{Path: long}, long
	}
	for name, call := range map[string]*byoav1.ToolCall{
		"diffs without text": {Diffs: diffs},
		"paths":              {Paths: paths},
		"one long path":      {Paths: []string{strings.Repeat("a", 5<<20)}, Diffs: []*byoav1.FileDiff{{Path: strings.Repeat("a", 5<<20)}}},
		"ID":                 {ToolCallId: strings.Repeat("a", 5<<20)},
	} {
		if size := toolCallSize(fitToolCall(call)); size > maximumToolCall {
			t.Errorf("%s: %d bytes", name, size)
		}
	}
}

// Each byte of the texts needs six bytes in JSON, the worst case.
func TestExecutionKeepsLineLimitForAllEvents(t *testing.T) {
	t.Parallel()
	huge := strings.Repeat("\x01", 5<<20)
	request := func(options int, id string) *byoav1.PermissionRequest {
		request := &byoav1.PermissionRequest{Reason: huge, ToolCall: &byoav1.ToolCall{ToolCallId: huge, Title: huge, Output: huge}}
		for range options {
			request.Options = append(request.Options, &byoav1.PermissionOption{OptionId: id, Label: huge})
		}
		return request
	}
	closed := 0
	events, _, err := execute(t.Context(), RunRequest{}, func(_ context.Context, _ RunRequest, sink Sink) (byoav1.RunOutcome, error) {
		sink.Started(huge, huge)
		sink.Message(huge, strings.Repeat("\x01", maximumChunk))
		sink.Reasoning(huge, strings.Repeat("\x01", maximumChunk))
		sink.Permission(request(maximumOptions, strings.Repeat("\x01", maximumID)), func(string) {})
		// The client could not answer these requests, so they close at once.
		sink.Permission(request(1, huge), func(string) { closed++ })
		sink.Permission(request(maximumOptions+1, "id"), func(string) { closed++ })
		return completed, nil
	}, nil)
	if err != nil || closed != 2 || len(events) != 5 {
		t.Fatalf("closed = %d, events = %d, error = %v", closed, len(events), err)
	}
	for i, event := range events {
		// Leave room for the message around the event.
		if line, err := protojson.Marshal(event); err != nil || len(line) > 4<<20-1<<10 {
			t.Errorf("event %d has %d bytes, %v", i, len(line), err)
		}
	}
	if id := events[0].GetStarted().GetSessionId(); id != "" {
		t.Errorf("a part of a session ID is not a session ID: %d bytes", len(id))
	}
	if got := events[3].GetPermissionRequest().GetOptions(); len(got) != maximumOptions || len(got[0].GetOptionId()) != maximumID {
		t.Errorf("options = %d", len(got))
	}
}

func TestProtoErrorKeepsUnknownErrorsPrivate(t *testing.T) {
	t.Parallel()
	got := ProtoError(errors.New("secret path"))
	if got.GetCode() != byoav1.ErrorCode_ERROR_CODE_INTERNAL || strings.Contains(got.GetMessage(), "secret") {
		t.Fatalf("error = %v", got)
	}
}
