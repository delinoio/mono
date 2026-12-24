// SPDX-License-Identifier: Apache-2.0

// Package serve implements the protocol of `byoa serve --stdio`. The owning
// contract is docs/protos-byoa-contract.md.
package serve

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/oss/byoa/agent"
	"github.com/delinoio/mono/oss/byoa/engine"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// The protocol version of this package.
const (
	ProtocolMajor = 1
	ProtocolMinor = 0
)

// MaxLineSize is the maximum length of a line without its line feed.
const MaxLineSize = 4 << 20

// Config describes a connection.
type Config struct {
	Engine *engine.Engine
	// Version is the version of the byoa command.
	Version string
	Logger  *slog.Logger
}

// Serve answers the requests from r until r ends or ctx ends. It then cancels
// the active requests and stops the agent processes. It does not wait for a
// blocked write to w, because a client that ended does not read any more.
func Serve(ctx context.Context, config Config, r io.Reader, w io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	s := &server{config: config, w: w, ctx: ctx, active: map[string]*request{}}
	ended := make(chan error, 1)
	go func() { ended <- s.read(r) }()
	var err error
	select {
	case err = <-ended:
	case <-ctx.Done():
	}
	cancel()
	config.Engine.Close()
	return err
}

type server struct {
	config Config
	ctx    context.Context

	writeMu sync.Mutex
	w       io.Writer

	mu     sync.Mutex
	hello  bool
	active map[string]*request
}

type request struct {
	name       string
	agent      byoav1.Agent
	started    time.Time
	cancel     context.CancelFunc
	cancelable bool
}

func (s *server) read(r io.Reader) error {
	reader := bufio.NewReaderSize(r, 64<<10)
	for {
		line, tooLong, err := readLine(reader)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		switch {
		case tooLong:
			s.fail("", agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "the line is longer than %d bytes", MaxLineSize))
		case len(bytes.TrimSpace(line)) > 0:
			s.handle(line)
		}
		if s.ctx.Err() != nil {
			return nil
		}
	}
}

// readLine returns the next line. It discards a line that is too long. An
// unfinished line at the end of the input is not a message.
func readLine(reader *bufio.Reader) (line []byte, tooLong bool, err error) {
	for {
		part, err := reader.ReadSlice('\n')
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return nil, false, err
		}
		complete := err == nil
		if complete {
			part = part[:len(part)-1]
		}
		if len(line)+len(part) > MaxLineSize {
			tooLong = true
			line = nil
		}
		if !tooLong {
			line = append(line, part...)
		}
		if complete {
			return line, tooLong, nil
		}
	}
}

func (s *server) handle(line []byte) {
	message := &byoav1.ClientMessage{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(line, message); err != nil {
		// The ID can be readable when another field is wrong.
		var partial struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(line, &partial)
		if s.isActive(partial.ID) {
			partial.ID = ""
		}
		s.fail(partial.ID, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "the line is not a valid ClientMessage"))
		return
	}
	id := message.GetId()
	if id == "" {
		s.fail("", agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "the message has no ID"))
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	active := &request{started: time.Now(), cancel: cancel}
	describe(active, message)

	s.mu.Lock()
	if s.active[id] != nil {
		s.mu.Unlock()
		cancel()
		// An error with this ID would look like the end of the active request.
		s.fail("", agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "an active request has the same ID"))
		return
	}
	s.active[id] = active
	greeted := s.hello
	s.mu.Unlock()

	if hello := message.GetHello(); hello != nil {
		// The reader answers it, so that the next line finds the greeting.
		response, err := s.greet(hello)
		s.finish(id, active, response, err)
		return
	}
	if !greeted {
		s.finish(id, active, nil, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "hello must be the first request"))
		return
	}
	go func() {
		response, err := s.dispatch(ctx, id, message)
		s.finish(id, active, response, err)
	}()
}

func (s *server) isActive(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active[id] != nil
}

// describe sets the values for the log and for a cancellation.
func describe(r *request, message *byoav1.ClientMessage) {
	switch request := message.GetRequest().(type) {
	case *byoav1.ClientMessage_Hello:
		r.name = "hello"
	case *byoav1.ClientMessage_ListAgents:
		r.name = "list_agents"
	case *byoav1.ClientMessage_Login:
		r.name, r.agent, r.cancelable = "login", request.Login.GetAgent(), true
	case *byoav1.ClientMessage_Logout:
		r.name, r.agent = "logout", request.Logout.GetAgent()
	case *byoav1.ClientMessage_StartRun:
		r.name, r.agent, r.cancelable = "start_run", request.StartRun.GetAgent(), true
	case *byoav1.ClientMessage_AnswerPermission:
		r.name = "answer_permission"
	case *byoav1.ClientMessage_Cancel:
		r.name = "cancel"
	default:
		r.name = "unknown"
	}
}

func (s *server) greet(hello *byoav1.HelloRequest) (*byoav1.ServerMessage, error) {
	if major := hello.GetProtocolVersion().GetMajor(); major != ProtocolMajor {
		return nil, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_PROTOCOL, "protocol %d is not supported; byoa supports %d", major, ProtocolMajor)
	}
	s.mu.Lock()
	s.hello = true
	s.mu.Unlock()
	s.config.Logger.Info("client_connected", "client", hello.GetClientName(), "client_version", hello.GetClientVersion(), "protocol_minor", hello.GetProtocolVersion().GetMinor())
	return &byoav1.ServerMessage{Message: &byoav1.ServerMessage_Hello{Hello: &byoav1.HelloResponse{
		ProtocolVersion: &byoav1.ProtocolVersion{Major: ProtocolMajor, Minor: ProtocolMinor},
		ByoaVersion:     s.config.Version,
	}}}, nil
}

func (s *server) dispatch(ctx context.Context, id string, message *byoav1.ClientMessage) (*byoav1.ServerMessage, error) {
	e := s.config.Engine
	switch request := message.GetRequest().(type) {
	case *byoav1.ClientMessage_ListAgents:
		response, err := e.ListAgents(ctx)
		return &byoav1.ServerMessage{Message: &byoav1.ServerMessage_ListAgents{ListAgents: response}}, err
	case *byoav1.ClientMessage_Login:
		response, err := e.Login(ctx, request.Login, func(progress *byoav1.LoginProgress) {
			s.write(&byoav1.ServerMessage{RequestId: id, Message: &byoav1.ServerMessage_LoginProgress{LoginProgress: progress}})
		})
		return &byoav1.ServerMessage{Message: &byoav1.ServerMessage_Login{Login: response}}, err
	case *byoav1.ClientMessage_Logout:
		response, err := e.Logout(ctx, request.Logout)
		return &byoav1.ServerMessage{Message: &byoav1.ServerMessage_Logout{Logout: response}}, err
	case *byoav1.ClientMessage_StartRun:
		response, err := e.StartRun(ctx, id, request.StartRun, func(event *byoav1.RunEvent) {
			s.write(&byoav1.ServerMessage{RequestId: id, Message: &byoav1.ServerMessage_RunEvent{RunEvent: event}})
		})
		return &byoav1.ServerMessage{Message: &byoav1.ServerMessage_Run{Run: response}}, err
	case *byoav1.ClientMessage_AnswerPermission:
		err := e.AnswerPermission(request.AnswerPermission)
		return &byoav1.ServerMessage{Message: &byoav1.ServerMessage_AnswerPermission{AnswerPermission: &byoav1.AnswerPermissionResponse{}}}, err
	case *byoav1.ClientMessage_Cancel:
		err := s.cancel(request.Cancel.GetTargetId())
		return &byoav1.ServerMessage{Message: &byoav1.ServerMessage_Cancel{Cancel: &byoav1.CancelResponse{}}}, err
	default:
		return nil, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_REQUEST, "this byoa version does not know the request")
	}
}

func (s *server) cancel(target string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	active := s.active[target]
	if active == nil || !active.cancelable {
		return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_NOT_FOUND, "no active login or run has this ID")
	}
	active.cancel()
	return nil
}

// finish writes the final message of a request.
func (s *server) finish(id string, active *request, response *byoav1.ServerMessage, err error) {
	active.cancel()
	code := byoav1.ErrorCode_ERROR_CODE_UNSPECIFIED
	if err != nil {
		known := agent.AsError(err)
		code = known.Code
		response = errorMessage(known)
	}
	response.RequestId = id
	s.mu.Lock()
	delete(s.active, id)
	s.mu.Unlock()
	s.write(response)
	attributes := []any{"request_id", id, "request", active.name, "duration_ms", time.Since(active.started).Milliseconds()}
	if active.agent != byoav1.Agent_AGENT_UNSPECIFIED {
		attributes = append(attributes, "agent", agent.Name(active.agent))
	}
	if err != nil {
		attributes = append(attributes, "error_code", code.String())
	}
	s.config.Logger.Info("request_finished", attributes...)
}

func (s *server) fail(id string, err *agent.Error) {
	message := errorMessage(err)
	message.RequestId = id
	s.write(message)
	s.config.Logger.Warn("request_rejected", "request_id", id, "error_code", err.Code.String())
}

func errorMessage(err *agent.Error) *byoav1.ServerMessage {
	body := &byoav1.Error{Code: err.Code, Message: err.Message}
	if !err.RetryTime.IsZero() {
		body.RetryTime = timestamppb.New(err.RetryTime)
	}
	return &byoav1.ServerMessage{Message: &byoav1.ServerMessage_Error{Error: body}}
}

func (s *server) write(message *byoav1.ServerMessage) {
	line, err := protojson.Marshal(message)
	if err != nil || len(line) > MaxLineSize {
		// The engine limits each text, so this is a defect.
		s.config.Logger.Error("message_dropped", "request_id", message.GetRequestId(), "size", len(line))
		return
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	// After a failed write the client is gone. The end of stdin follows.
	_, _ = s.w.Write(append(line, '\n'))
}
