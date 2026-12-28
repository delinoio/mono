// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"strconv"
	"sync"

	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	// maximumChunk divides long texts. JSON escapes one byte with at most six.
	maximumChunk = 256 << 10
	// maximumToolCall is the JSON size of a tool call, so that a message with
	// it stays below the line limit of the protocol.
	maximumToolCall = 3 << 20
	// maximumID limits each ID and name of an agent. The IDs of texts and tool
	// calls only group events, so a longer one is always cut in the same way.
	// The client sends a session or option ID back, so it is never cut.
	maximumID = 1 << 10
	// These limits keep a permission request with a tool call of
	// maximumToolCall below the line limit, also when JSON escapes each byte.
	maximumReason  = 64 << 10
	maximumOptions = 32
)

// MaximumPermissionOptionLabel is the byte limit of a permission option label.
const MaximumPermissionOptionLabel = 1 << 10

// Execution is one run. It numbers the events, answers or forwards the
// permission requests and keeps the size limits of the protocol.
type Execution struct {
	driver  Driver
	request RunRequest
	emit    func(*byoav1.RunEvent)

	mu       sync.Mutex
	sequence uint32
	ended    bool
	// closing rejects new permission requests after a cancellation.
	closing  bool
	requests uint32
	rejected bool
	open     map[string]*permission
}

type permission struct {
	options map[string]byoav1.PermissionOptionKind
	answer  func(string)
}

// NewExecution prepares a run. emit gets the events in their order, one at a
// time, and must not call the Execution.
func NewExecution(driver Driver, request RunRequest, emit func(*byoav1.RunEvent)) *Execution {
	return &Execution{driver: driver, request: request, emit: emit, open: map[string]*permission{}}
}

// Run completes the turn. No event follows its return.
func (e *Execution) Run(ctx context.Context) (byoav1.RunOutcome, error) {
	// A cancelled agent can wait for its open permission requests.
	stop := context.AfterFunc(ctx, e.closeRequests)
	defer stop()
	outcome, err := e.driver.Run(ctx, e.request, (*sink)(e))
	e.closeRequests()
	e.mu.Lock()
	e.ended = true
	rejected := e.rejected
	e.mu.Unlock()
	if ctx.Err() != nil {
		// The error of a stopped agent is a result of the cancellation.
		return byoav1.RunOutcome_RUN_OUTCOME_UNSPECIFIED, context.Canceled
	}
	if err == nil && outcome == byoav1.RunOutcome_RUN_OUTCOME_REJECTED && !rejected {
		return 0, Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "the agent ended the turn before it was complete")
	}
	return outcome, err
}

// Answer selects an option of an open permission request.
func (e *Execution) Answer(requestID, optionID string) error {
	e.mu.Lock()
	request, found := e.open[requestID]
	if !found {
		e.mu.Unlock()
		return Errorf(byoav1.ErrorCode_ERROR_CODE_NOT_FOUND, "the permission request does not exist")
	}
	kind, found := request.options[optionID]
	if !found {
		e.mu.Unlock()
		return Errorf(byoav1.ErrorCode_ERROR_CODE_NOT_FOUND, "the permission option does not exist")
	}
	if kind == byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE ||
		kind == byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ALWAYS {
		e.rejected = true
	}
	e.resolve(requestID, optionID)
	e.mu.Unlock()
	request.answer(optionID)
	return nil
}

func (e *Execution) closeRequests() {
	e.mu.Lock()
	e.closing = true
	answers := make([]func(string), 0, len(e.open))
	for id, request := range e.open {
		answers = append(answers, request.answer)
		e.resolve(id, "")
	}
	e.mu.Unlock()
	for _, answer := range answers {
		answer("")
	}
}

// resolve removes a request and reports it. The caller holds the lock.
func (e *Execution) resolve(requestID, optionID string) {
	delete(e.open, requestID)
	e.send(&byoav1.RunEvent{Event: &byoav1.RunEvent_PermissionResolved{PermissionResolved: &byoav1.PermissionResolved{
		PermissionRequestId: requestID, OptionId: optionID,
	}}})
}

// send numbers and emits an event. The caller holds the lock.
func (e *Execution) send(event *byoav1.RunEvent) {
	if e.ended {
		return
	}
	e.sequence++
	event.Sequence = e.sequence
	event.Time = timestamppb.Now()
	e.emit(event)
}

// sink is the Sink of an Execution.
type sink Execution

func (s *sink) report(event *byoav1.RunEvent) {
	e := (*Execution)(s)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.send(event)
}

func (s *sink) Started(sessionID, model string) {
	if len(sessionID) > maximumID {
		// Without an ID, no later run can continue the session.
		sessionID = ""
	}
	model = cut(model, maximumID)
	s.report(&byoav1.RunEvent{Event: &byoav1.RunEvent_Started{Started: &byoav1.RunStarted{SessionId: sessionID, Model: model}}})
}

func (s *sink) Message(textID, text string) {
	textID = cut(textID, maximumID)
	for text != "" {
		part := cut(text, maximumChunk)
		text = text[len(part):]
		s.report(&byoav1.RunEvent{Event: &byoav1.RunEvent_MessageChunk{MessageChunk: &byoav1.TextChunk{TextId: textID, Text: part}}})
	}
}

func (s *sink) Reasoning(textID, text string) {
	textID = cut(textID, maximumID)
	for text != "" {
		part := cut(text, maximumChunk)
		text = text[len(part):]
		s.report(&byoav1.RunEvent{Event: &byoav1.RunEvent_ReasoningChunk{ReasoningChunk: &byoav1.TextChunk{TextId: textID, Text: part}}})
	}
}

func (s *sink) ToolCall(call *byoav1.ToolCall) {
	s.report(&byoav1.RunEvent{Event: &byoav1.RunEvent_ToolCall{ToolCall: fitToolCall(call)}})
}

func (s *sink) Permission(request *byoav1.PermissionRequest, answer func(string)) func() {
	e := (*Execution)(s)
	options := make(map[string]byoav1.PermissionOptionKind, len(request.GetOptions()))
	for _, option := range request.GetOptions() {
		options[option.GetOptionId()] = option.GetKind()
	}
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		answer("")
		return func() {}
	}
	if e.request.AutoApprove {
		if option := Approval(request.GetOptions()).GetOptionId(); option != "" {
			e.mu.Unlock()
			answer(option)
			return func() {}
		}
	}
	if !fitPermission(request) {
		e.mu.Unlock()
		answer("")
		return func() {}
	}
	e.requests++
	id := strconv.FormatUint(uint64(e.requests), 10)
	request.PermissionRequestId = id
	e.open[id] = &permission{options: options, answer: answer}
	e.send(&byoav1.RunEvent{Event: &byoav1.RunEvent_PermissionRequest{PermissionRequest: request}})
	e.mu.Unlock()
	return func() {
		e.mu.Lock()
		open, found := e.open[id]
		if found {
			e.resolve(id, "")
		}
		e.mu.Unlock()
		if found {
			open.answer("")
		}
	}
}

// fitPermission shortens the texts of a request. It fails when the client could
// not get every option with its complete ID. A shorter list could hide the
// option that the user needs.
func fitPermission(request *byoav1.PermissionRequest) bool {
	if len(request.GetOptions()) > maximumOptions {
		return false
	}
	for _, option := range request.GetOptions() {
		if len(option.GetOptionId()) > maximumID {
			return false
		}
		option.Label = cut(option.GetLabel(), MaximumPermissionOptionLabel)
	}
	request.Reason = cut(request.GetReason(), maximumReason)
	request.ToolCall = fitToolCall(request.GetToolCall())
	return true
}

// Approval returns the first one-time grant, then the first persistent
// grant, or nil if the agent offers no grant. The caller owns the fallback.
func Approval(options []*byoav1.PermissionOption) *byoav1.PermissionOption {
	for _, kind := range []byoav1.PermissionOptionKind{
		byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE,
		byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS,
	} {
		for _, option := range options {
			if option.GetKind() == kind {
				return option
			}
		}
	}
	return nil
}

// maximumPaths limits the paths of a tool call that is too large.
const maximumPaths = 1000

// diffOverhead is the size of the JSON names around one diff.
const diffOverhead = 32

// fitToolCall shortens the texts of a tool call that is too large. It first
// shortens the output and the diffs, and then the other texts.
func fitToolCall(call *byoav1.ToolCall) *byoav1.ToolCall {
	if call == nil {
		return nil
	}
	if len(call.GetToolCallId()) > maximumID {
		call = proto.Clone(call).(*byoav1.ToolCall)
		call.ToolCallId = cut(call.GetToolCallId(), maximumID)
	}
	if toolCallSize(call) <= maximumToolCall {
		return call
	}
	call = proto.Clone(call).(*byoav1.ToolCall)
	call.Truncated = true
	for limit := maximumChunk * 4; limit >= 1; limit /= 2 {
		call.Output = cut(call.GetOutput(), limit)
		remaining := limit
		for i, diff := range call.GetDiffs() {
			// A path is not cut, because a part of it names another file.
			remaining -= len(diff.GetPath()) + diffOverhead
			if remaining <= 0 {
				call.Diffs = call.GetDiffs()[:i]
				break
			}
			diff.UnifiedDiff = cut(diff.GetUnifiedDiff(), remaining)
			remaining -= len(diff.GetUnifiedDiff())
		}
		if toolCallSize(call) <= maximumToolCall {
			return call
		}
		if limit <= maximumChunk {
			call.Title = cut(call.GetTitle(), limit)
			call.Command = cut(call.GetCommand(), limit)
			remaining := limit
			for i, path := range call.GetPaths() {
				remaining -= len(path)
				if remaining < 0 || i == maximumPaths {
					call.Paths = call.GetPaths()[:i]
					break
				}
			}
		}
	}
	return call
}

func toolCallSize(call *byoav1.ToolCall) int {
	encoded, err := protojson.Marshal(call)
	if err != nil {
		// Invalid UTF-8 cannot come from JSON input. Report the smallest size, so
		// the encoder of the message reports the defect.
		return 0
	}
	return len(encoded)
}
