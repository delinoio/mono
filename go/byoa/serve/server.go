// SPDX-License-Identifier: Apache-2.0

// Package serve implements the server of the BYOA protocol on a pair of
// streams. The owning contracts are docs/protos-byoa-contract.md and
// docs/cmds-byoa-foundation.md.
package serve

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/delinoio/mono/go/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
	"google.golang.org/protobuf/encoding/protojson"
)

// The protocol version of the server.
const (
	ProtocolMajor = 1
	ProtocolMinor = 1
)

const (
	// inputQueue is the number of lines that wait for their handler.
	inputQueue = 256
)

// limits are the times that the server waits for a client that does not read
// its answers. A test uses shorter ones.
type limits struct {
	// input is the time that a full input queue can wait.
	input time.Duration
	// abandon is the time until the requests lose their output after a stop.
	// They end in this time, unless their output waits.
	abandon time.Duration
	// flush is the time to write the last lines after a stop.
	flush time.Duration
}

var defaultLimits = limits{
	input: 30 * time.Second, abandon: agent.CancelTimeout + agent.StopTimeout, flush: 2 * time.Second,
}

const (
	// maximumLine is the largest line of the protocol without its line feed.
	maximumLine = 4 << 20
	// maximumID is the largest request ID. Each answer repeats the ID, so it
	// must leave space for the largest event of a run.
	maximumID = 128
)

// Options configures Serve.
type Options struct {
	Drivers []agent.Driver
	Policy  Policy
	Log     *slog.Logger
	Input   io.Reader
	Output  io.Writer
	// Overdue is called when the stop takes longer than StopLimit. The caller
	// then ends the program. It must not wait for the log, whose reader can be
	// the reason for the delay. Nil has no effect.
	Overdue func()

	// limits is zero for defaultLimits.
	limits limits
}

// StopLimit is longer than all time limits of an orderly stop together.
const StopLimit = 25 * time.Second

type server struct {
	Options
	ctx     context.Context
	stop    context.CancelFunc
	pending sync.WaitGroup

	output *output
	lines  chan inputLine
	// handled is closed when handle ended.
	handled chan struct{}

	mu       sync.Mutex
	greeted  bool
	stopping bool
	requests map[string]*activeRequest
	logins   map[byoav1.Agent]struct{}
	sessions map[sessionKey]struct{}
}

type activeRequest struct {
	cancel context.CancelFunc
	// cancelable is false for a request that `cancel` cannot name.
	cancelable bool
	execution  *agent.Execution
}

type sessionKey struct {
	agent byoav1.Agent
	id    string
}

// Serve answers requests until the input ends, the output fails or ctx ends.
// Then it cancels its runs and logins and closes the drivers. It returns the
// error of the caller's ctx when that ended first. The end of the input and a
// client that no longer reads are not errors.
func Serve(caller context.Context, options Options) error {
	ctx, stop := context.WithCancel(caller)
	defer stop()
	if options.limits == (limits{}) {
		options.limits = defaultLimits
	}
	s := &server{
		Options: options, ctx: ctx, stop: stop,
		lines: make(chan inputLine, inputQueue), handled: make(chan struct{}),
		requests: map[string]*activeRequest{}, logins: map[byoav1.Agent]struct{}{}, sessions: map[sessionKey]struct{}{},
	}
	s.output = newOutput(options.Output, func() {
		stop()
		s.Log.Error("output_failed")
	})
	ended := make(chan error, 1)
	go func() { ended <- s.read() }()
	go s.handle()
	var err error
	select {
	case err = <-ended:
		// Answer the last lines, unless the client does not read the answers.
		timer := time.NewTimer(options.limits.flush)
		defer timer.Stop()
		select {
		case <-s.handled:
		case <-timer.C:
		case <-ctx.Done():
		}
	case <-ctx.Done():
		err = caller.Err()
	}
	// Start the limit and the stop before the log, which can block.
	if options.Overdue != nil {
		overdue := time.AfterFunc(StopLimit, options.Overdue)
		defer overdue.Stop()
	}
	stop()
	if errors.Is(err, errInputBlocked) {
		err = nil
		s.Log.Error("input_blocked")
	}
	s.Log.Info("server_stopping")
	// After this point, line adds no work.
	s.mu.Lock()
	s.stopping = true
	s.mu.Unlock()
	// A client that does not read must not keep the agents alive.
	blocked := time.AfterFunc(options.limits.abandon, s.output.abandon)
	s.pending.Wait()
	<-s.handled
	blocked.Stop()
	var closing sync.WaitGroup
	for _, driver := range s.Drivers {
		closing.Go(driver.Close)
	}
	closing.Wait()
	s.output.flush(options.limits.flush)
	return err
}

// errInputBlocked ends the input of a client that does not read its answers.
var errInputBlocked = errors.New("the input queue is full")

// inputLine is one line, or the note that a line was too long.
type inputLine struct {
	text    []byte
	tooLong bool
}

// read reads the input to its end. Another goroutine handles the lines in
// their order, so that a client that does not read its answers cannot hide the
// end of the input. When such a client also fills the queue, read gives up.
func (s *server) read() error {
	defer close(s.lines)
	reader := bufio.NewReaderSize(s.Input, 64<<10)
	for {
		text, tooLong, err := readLine(reader)
		if tooLong || len(text) > 0 {
			full := time.NewTimer(s.limits.input)
			select {
			case s.lines <- inputLine{text: text, tooLong: tooLong}:
				full.Stop()
			case <-full.C:
				// The end of the input can be behind this line, so the server
				// must not wait any longer.
				return errInputBlocked
			case <-s.ctx.Done():
				return nil
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// handle handles the lines until the end of the input or of the server.
func (s *server) handle() {
	defer close(s.handled)
	for {
		select {
		case line, open := <-s.lines:
			switch {
			case !open:
				return
			case line.tooLong:
				s.fail("", agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "the line is longer than 4 MiB"))
			default:
				s.line(line.text)
			}
		case <-s.ctx.Done():
			return
		}
	}
}

// readLine reads one line without its line ending. It consumes a line above
// the limit but does not keep it.
func readLine(reader *bufio.Reader) (line []byte, tooLong bool, err error) {
	for {
		part, err := reader.ReadSlice('\n')
		if !tooLong {
			line = append(line, part...)
			if len(line) > maximumLine+2 {
				line, tooLong = nil, true
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		for len(line) > 0 && (line[len(line)-1] == '\n' || line[len(line)-1] == '\r') {
			line = line[:len(line)-1]
		}
		if len(line) > maximumLine {
			line, tooLong = nil, true
		}
		return line, tooLong, err
	}
}

func (s *server) line(line []byte) {
	message := &byoav1.ClientMessage{}
	malformed := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(line, message) != nil
	id := message.GetId()
	if malformed {
		// The client waits for an answer to this ID.
		id = readID(line)
	}
	if id == "" && malformed {
		s.fail("", agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "the line is not a valid message"))
		return
	}
	if id == "" {
		s.fail("", agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "the request has no ID"))
		return
	}
	if len(id) > maximumID {
		s.fail("", agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "the request ID is longer than %d bytes", maximumID))
		return
	}
	if s.isActive(id) {
		// An answer with this ID would end the active request for the client.
		s.fail("", agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "the request ID is in use"))
		return
	}
	if malformed {
		s.fail(id, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "the request is not a valid message"))
		return
	}
	if hello, ok := message.GetRequest().(*byoav1.ClientMessage_Hello); ok {
		s.hello(id, hello.Hello)
		return
	}
	s.mu.Lock()
	greeted := s.greeted
	s.mu.Unlock()
	if !greeted {
		s.fail(id, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "the first request must be hello"))
		return
	}
	// These two requests must keep their order with the request that they name.
	switch request := message.GetRequest().(type) {
	case *byoav1.ClientMessage_Cancel:
		s.finish(id, "cancel", nil, s.cancel(request.Cancel), &byoav1.ServerMessage{
			Message: &byoav1.ServerMessage_Cancel{Cancel: &byoav1.CancelResponse{}},
		})
		return
	case *byoav1.ClientMessage_AnswerPermission:
		s.finish(id, "answer_permission", nil, s.answer(request.AnswerPermission), &byoav1.ServerMessage{
			Message: &byoav1.ServerMessage_AnswerPermission{AnswerPermission: &byoav1.AnswerPermissionResponse{}},
		})
		return
	}

	var name string
	var work func(ctx context.Context, active *activeRequest) (*byoav1.ServerMessage, error)
	cancelable := false
	var details []any
	switch request := message.GetRequest().(type) {
	case *byoav1.ClientMessage_ListAgents:
		name = "list_agents"
		work = func(ctx context.Context, _ *activeRequest) (*byoav1.ServerMessage, error) {
			return &byoav1.ServerMessage{Message: &byoav1.ServerMessage_ListAgents{ListAgents: ListAgents(ctx, s.Drivers)}}, nil
		}
	case *byoav1.ClientMessage_Login:
		name, cancelable = "login", true
		details = []any{"agent", request.Login.GetAgent().String()}
		work = func(ctx context.Context, _ *activeRequest) (*byoav1.ServerMessage, error) {
			return s.login(ctx, id, request.Login)
		}
	case *byoav1.ClientMessage_Logout:
		name = "logout"
		details = []any{"agent", request.Logout.GetAgent().String()}
		work = func(ctx context.Context, _ *activeRequest) (*byoav1.ServerMessage, error) {
			return s.logout(ctx, request.Logout)
		}
	case *byoav1.ClientMessage_StartRun:
		name, cancelable = "start_run", true
		details = []any{"agent", request.StartRun.GetAgent().String()}
		work = func(ctx context.Context, active *activeRequest) (*byoav1.ServerMessage, error) {
			return s.run(ctx, id, active, request.StartRun)
		}
	default:
		s.fail(id, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_REQUEST, "this version does not know the request"))
		return
	}

	ctx, cancel := context.WithCancel(s.ctx)
	active := &activeRequest{cancel: cancel, cancelable: cancelable}
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		cancel()
		return
	}
	s.requests[id] = active
	s.pending.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.pending.Done()
		defer cancel()
		started := time.Now()
		s.Log.Info("request_started", append([]any{"request_id", id, "request", name}, details...)...)
		response, err := work(ctx, active)
		s.mu.Lock()
		// cancel holds the same lock, so a target that it accepted always ends
		// as cancelled, also when the work ended at the same time.
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		// The work is finished, but the ID stays reserved until the final line
		// is queued. Cancel and answer must stop targeting the work now.
		active.cancelable = false
		active.execution = nil
		s.mu.Unlock()
		s.finish(id, name, func() {
			s.mu.Lock()
			delete(s.requests, id)
			s.mu.Unlock()
		}, err, response, append(details, "duration_ms", time.Since(started).Milliseconds())...)
	}()
}

// readID returns the ID of a request that has another invalid field, or an
// empty string.
func readID(line []byte) string {
	var request struct {
		ID string `json:"id"`
	}
	// encoding/json accepts invalid UTF-8 and would change the ID.
	if !utf8.Valid(line) || json.Unmarshal(line, &request) != nil {
		return ""
	}
	return request.ID
}

// isActive reports whether a request with this ID has no final message yet.
// Only the goroutine of handle adds requests.
func (s *server) isActive(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests[id] != nil
}

// finish sends the final message of a request.
func (s *server) finish(id, name string, queued func(), err error, response *byoav1.ServerMessage, attributes ...any) {
	attributes = append(attributes, "request_id", id, "request", name)
	if err != nil {
		message := agent.ProtoError(err)
		attributes = append(attributes, "code", message.GetCode().String())
		if message.GetCode() == byoav1.ErrorCode_ERROR_CODE_INTERNAL {
			// The text of an unknown error can hold a path or agent output.
			s.Log.Error("request_failed", append(attributes, "error_type", fmt.Sprintf("%T", err))...)
		} else {
			s.Log.Info("request_failed", attributes...)
		}
		response = &byoav1.ServerMessage{Message: &byoav1.ServerMessage_Error{Error: message}}
	} else {
		s.Log.Info("request_completed", attributes...)
	}
	response.RequestId = id
	s.send(response, queued)
}

func (s *server) fail(id string, err error) { s.finish(id, "invalid", nil, err, nil) }

func (s *server) send(message *byoav1.ServerMessage, queued func()) {
	line, err := protojson.Marshal(message)
	if err != nil {
		s.Log.Error("message_encode_failed", "request_id", message.GetRequestId())
		if message.GetRunEvent() == nil && message.GetLoginProgress() == nil {
			// The client waits for the final message of the request.
			s.send(&byoav1.ServerMessage{RequestId: message.GetRequestId(), Message: &byoav1.ServerMessage_Error{Error: &byoav1.Error{
				Code: byoav1.ErrorCode_ERROR_CODE_INTERNAL, Message: "internal error",
			}}}, queued)
		}
		return
	}
	s.output.send(append(line, '\n'), queued)
}

func (s *server) hello(id string, request *byoav1.HelloRequest) {
	if major := request.GetProtocolVersion().GetMajor(); major != ProtocolMajor {
		s.finish(id, "hello", nil, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_PROTOCOL, "protocol version %d is not supported", major), nil)
		return
	}
	s.mu.Lock()
	s.greeted = true
	s.mu.Unlock()
	s.Log.Info("client_connected", "client", shortText(request.GetClientName()), "client_version", shortText(request.GetClientVersion()),
		"protocol_minor", request.GetProtocolVersion().GetMinor())
	s.finish(id, "hello", nil, nil, &byoav1.ServerMessage{Message: &byoav1.ServerMessage_Hello{Hello: &byoav1.HelloResponse{
		ProtocolVersion: &byoav1.ProtocolVersion{Major: ProtocolMajor, Minor: ProtocolMinor}, ByoaVersion: agent.Version,
	}}})
}

func (s *server) cancel(request *byoav1.CancelRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	target := s.requests[request.GetTargetId()]
	if target == nil || !target.cancelable {
		return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_NOT_FOUND, "no active login or run has this ID")
	}
	target.cancel()
	return nil
}

func (s *server) answer(request *byoav1.AnswerPermissionRequest) error {
	s.mu.Lock()
	target := s.requests[request.GetRunId()]
	var execution *agent.Execution
	if target != nil {
		execution = target.execution
	}
	s.mu.Unlock()
	if execution == nil {
		return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_NOT_FOUND, "no active run has this ID")
	}
	return execution.Answer(request.GetPermissionRequestId(), request.GetOptionId())
}

func (s *server) driver(name byoav1.Agent) (agent.Driver, error) {
	for _, driver := range s.Drivers {
		if driver.Agent() == name {
			return driver, nil
		}
	}
	return nil, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE, "this version does not support the agent")
}

// claimLogin reserves the login of an agent. A login and a logout exclude each
// other.
func (s *server) claimLogin(name byoav1.Agent) (release func(), err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, active := s.logins[name]; active {
		return nil, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_LOGIN_IN_PROGRESS, "a login of this agent is in progress")
	}
	s.logins[name] = struct{}{}
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.logins, name)
	}, nil
}

func (s *server) login(ctx context.Context, id string, request *byoav1.LoginRequest) (*byoav1.ServerMessage, error) {
	driver, err := s.driver(request.GetAgent())
	if err != nil {
		return nil, err
	}
	release, err := s.claimLogin(request.GetAgent())
	if err != nil {
		return nil, err
	}
	defer release()
	err = login(ctx, driver, request.GetMethod(), func(progress *byoav1.LoginProgress) {
		s.send(&byoav1.ServerMessage{RequestId: id, Message: &byoav1.ServerMessage_LoginProgress{LoginProgress: progress}}, nil)
	})
	if err != nil {
		return nil, err
	}
	return &byoav1.ServerMessage{Message: &byoav1.ServerMessage_Login{
		Login: &byoav1.LoginResponse{Status: readStatus(ctx, driver)},
	}}, nil
}

func (s *server) logout(ctx context.Context, request *byoav1.LogoutRequest) (*byoav1.ServerMessage, error) {
	driver, err := s.driver(request.GetAgent())
	if err != nil {
		return nil, err
	}
	release, err := s.claimLogin(request.GetAgent())
	if err != nil {
		return nil, err
	}
	defer release()
	if err := driver.Logout(ctx); err != nil {
		return nil, err
	}
	return &byoav1.ServerMessage{Message: &byoav1.ServerMessage_Logout{
		Logout: &byoav1.LogoutResponse{Status: readStatus(ctx, driver)},
	}}, nil
}

func (s *server) run(ctx context.Context, id string, active *activeRequest, message *byoav1.StartRunRequest) (*byoav1.ServerMessage, error) {
	driver, err := s.driver(message.GetAgent())
	if err != nil {
		return nil, err
	}
	request, err := s.Policy.request(message)
	if err != nil {
		return nil, err
	}
	var held *sessionKey
	hold := func(sessionID string) bool {
		key := sessionKey{agent: message.GetAgent(), id: sessionID}
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, busy := s.sessions[key]; busy {
			return false
		}
		s.sessions[key] = struct{}{}
		held = &key
		return true
	}
	defer func() {
		if held != nil {
			s.mu.Lock()
			defer s.mu.Unlock()
			delete(s.sessions, *held)
		}
	}()
	if request.SessionID != "" && !hold(request.SessionID) {
		return nil, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "the session has an active run")
	}
	execution := agent.NewExecution(driver, request, func(event *byoav1.RunEvent) {
		if started := event.GetStarted(); started != nil && held == nil {
			hold(started.GetSessionId())
		}
		s.send(&byoav1.ServerMessage{RequestId: id, Message: &byoav1.ServerMessage_RunEvent{RunEvent: event}}, nil)
	})
	s.mu.Lock()
	active.execution = execution
	s.mu.Unlock()
	outcome, err := execution.Run(ctx)
	if err != nil {
		return nil, err
	}
	return &byoav1.ServerMessage{Message: &byoav1.ServerMessage_Run{Run: &byoav1.RunResponse{Outcome: outcome}}}, nil
}
