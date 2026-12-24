// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/oss/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// toolCallInterval is the minimum time between two progress events of one tool
// call. Each event holds the complete output, so an event for each output line
// would send a long output many times.
const toolCallInterval = 200 * time.Millisecond

// StartRun runs one turn. The ID identifies the run for AnswerPermission. emit
// receives the events in their order and is not called after StartRun returned.
func (e *Engine) StartRun(ctx context.Context, id string, request *byoav1.StartRunRequest, emit func(*byoav1.RunEvent)) (*byoav1.RunResponse, error) {
	driver, err := e.driver(request.GetAgent())
	if err != nil {
		return nil, err
	}
	switch request.GetPermissionMode() {
	case byoav1.PermissionMode_PERMISSION_MODE_ASK:
	case byoav1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE:
		if !e.policy.AllowAutoApprove {
			return nil, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AUTO_APPROVE_NOT_ALLOWED, "the host application did not allow automatic approval")
		}
	default:
		return nil, invalid("the request has no known permission mode")
	}
	if request.GetPrompt() == "" {
		return nil, invalid("the prompt is empty")
	}
	directory, err := e.checkDirectory(request.GetWorkingDirectory())
	if err != nil {
		return nil, err
	}

	r := &run{
		engine:      e,
		agent:       request.GetAgent(),
		autoApprove: request.GetPermissionMode() == byoav1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE,
		emit:        emit,
		permissions: map[string]*permission{},
		toolCalls:   map[string]*toolCallState{},
	}
	if session := request.GetSessionId(); session != "" {
		if err := r.reserve(session); err != nil {
			return nil, err
		}
	}
	e.mu.Lock()
	e.runs[id] = r
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.runs, id)
		if r.session != "" {
			delete(e.sessions, sessionKey{r.agent, r.session})
		}
		e.mu.Unlock()
	}()

	outcome, err := driver.Run(ctx, agent.RunRequest{
		Prompt:           request.GetPrompt(),
		WorkingDirectory: directory,
		SessionID:        request.GetSessionId(),
		Model:            request.GetModel(),
		AutoApprove:      r.autoApprove,
	}, r)
	r.finish()
	if err != nil {
		return nil, orCancelled(ctx, err)
	}
	return &byoav1.RunResponse{Outcome: outcome}, nil
}

// AnswerPermission answers an open permission request.
func (e *Engine) AnswerPermission(request *byoav1.AnswerPermissionRequest) error {
	e.mu.Lock()
	r := e.runs[request.GetRunId()]
	e.mu.Unlock()
	if r != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		if open := r.permissions[request.GetPermissionRequestId()]; open != nil && open.accepts(request.GetOptionId()) {
			delete(r.permissions, request.GetPermissionRequestId())
			open.answer <- request.GetOptionId()
			return nil
		}
	}
	return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_NOT_FOUND, "the permission request or the option is not open")
}

// run is the agent.Sink of one run.
type run struct {
	engine      *Engine
	agent       byoav1.Agent
	autoApprove bool
	emit        func(*byoav1.RunEvent)

	mu             sync.Mutex
	session        string
	sequence       uint32
	nextPermission int
	permissions    map[string]*permission
	toolCalls      map[string]*toolCallState
	finished       bool
}

type permission struct {
	options []*byoav1.PermissionOption
	answer  chan string
}

func (p *permission) accepts(option string) bool {
	return slices.ContainsFunc(p.options, func(o *byoav1.PermissionOption) bool { return o.GetOptionId() == option })
}

type toolCallState struct {
	sent    time.Time
	pending *byoav1.ToolCall
	timer   *time.Timer
}

// reserve makes the session active for this run.
func (r *run) reserve(session string) error {
	r.engine.mu.Lock()
	defer r.engine.mu.Unlock()
	if r.session == session {
		return nil
	}
	key := sessionKey{r.agent, session}
	if r.engine.sessions[key] {
		return invalid("the session has an active run")
	}
	if r.session != "" {
		// The agent continued the conversation under another ID.
		delete(r.engine.sessions, sessionKey{r.agent, r.session})
	}
	r.engine.sessions[key] = true
	r.session = session
	return nil
}

func (r *run) Started(sessionID, model string) error {
	if sessionID == "" {
		return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "the agent reported no session")
	}
	if err := r.reserve(sessionID); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sendLocked(&byoav1.RunEvent{Event: &byoav1.RunEvent_Started{Started: &byoav1.RunStarted{SessionId: sessionID, Model: clip(model, maxShortText)}}})
	return nil
}

func (r *run) Message(textID, text string) {
	r.text(text, func(part string) *byoav1.RunEvent {
		return &byoav1.RunEvent{Event: &byoav1.RunEvent_MessageChunk{MessageChunk: &byoav1.TextChunk{TextId: textID, Text: part}}}
	})
}

func (r *run) Reasoning(textID, text string) {
	r.text(text, func(part string) *byoav1.RunEvent {
		return &byoav1.RunEvent{Event: &byoav1.RunEvent_ReasoningChunk{ReasoningChunk: &byoav1.TextChunk{TextId: textID, Text: part}}}
	})
}

func (r *run) text(text string, event func(string) *byoav1.RunEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for part := range splitText(text) {
		r.sendLocked(event(part))
	}
}

func (r *run) ToolCall(call *byoav1.ToolCall) {
	call = fitToolCall(call)
	r.mu.Lock()
	defer r.mu.Unlock()
	state := r.toolCalls[call.GetToolCallId()]
	if state == nil {
		state = &toolCallState{}
		r.toolCalls[call.GetToolCallId()] = state
	}
	wait := toolCallInterval - time.Since(state.sent)
	if call.GetStatus() != byoav1.ToolCallStatus_TOOL_CALL_STATUS_IN_PROGRESS || state.sent.IsZero() || wait <= 0 {
		r.sendToolCallLocked(state, call)
		return
	}
	state.pending = call
	if state.timer == nil {
		state.timer = time.AfterFunc(wait, func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			if state.pending != nil {
				r.sendToolCallLocked(state, state.pending)
			}
		})
	}
}

func (r *run) sendToolCallLocked(state *toolCallState, call *byoav1.ToolCall) {
	if state.timer != nil {
		state.timer.Stop()
		state.timer = nil
	}
	state.pending = nil
	state.sent = time.Now()
	r.sendLocked(&byoav1.RunEvent{Event: &byoav1.RunEvent_ToolCall{ToolCall: call}})
}

func (r *run) Permission(ctx context.Context, request *byoav1.PermissionRequest) (string, bool) {
	if r.autoApprove {
		for _, option := range request.GetOptions() {
			if option.GetKind() == byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE {
				return option.GetOptionId(), true
			}
		}
		return "", false
	}
	if ctx.Err() != nil || len(request.GetOptions()) == 0 {
		return "", false
	}

	open := &permission{options: request.GetOptions(), answer: make(chan string, 1)}
	r.mu.Lock()
	if r.finished {
		r.mu.Unlock()
		return "", false
	}
	// The ID of byoa is unique in the run. An agent can use an ID twice.
	r.nextPermission++
	id := strconv.Itoa(r.nextPermission)
	r.permissions[id] = open
	sent := proto.CloneOf(request)
	sent.PermissionRequestId = id
	sent.ToolCall = fitToolCall(request.GetToolCall())
	sent.Reason = clip(request.GetReason(), maxShortText)
	// The kinds are in the order that a user expects: once before always and
	// allow before reject. The agents use different orders.
	slices.SortStableFunc(sent.Options, func(a, b *byoav1.PermissionOption) int { return cmp.Compare(a.GetKind(), b.GetKind()) })
	for _, option := range sent.GetOptions() {
		option.Label = clip(option.GetLabel(), maxShortText)
	}
	r.sendLocked(&byoav1.RunEvent{Event: &byoav1.RunEvent_PermissionRequest{PermissionRequest: sent}})
	r.mu.Unlock()

	option, answered := "", false
	select {
	case option = <-open.answer:
		answered = true
	case <-ctx.Done():
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !answered {
		delete(r.permissions, id)
		// The answer can arrive together with the end of ctx. The client got a
		// success for it, so it counts.
		select {
		case option = <-open.answer:
			answered = true
		default:
		}
	}
	r.sendLocked(&byoav1.RunEvent{Event: &byoav1.RunEvent_PermissionResolved{PermissionResolved: &byoav1.PermissionResolved{PermissionRequestId: id, OptionId: option}}})
	return option, answered
}

func (r *run) sendLocked(event *byoav1.RunEvent) {
	if r.finished {
		return
	}
	r.sequence++
	event.Sequence = r.sequence
	event.Time = timestamppb.Now()
	r.emit(event)
}

// finish drops every later event of the driver.
func (r *run) finish() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, state := range r.toolCalls {
		if state.pending != nil {
			r.sendToolCallLocked(state, state.pending)
		}
	}
	r.finished = true
}
