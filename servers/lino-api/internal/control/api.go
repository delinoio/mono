// SPDX-License-Identifier: FSL-1.1-ALv2

package control

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/go/uuidv7"
	v1 "github.com/delinoio/mono/protos/delino/lino/v1"
	"github.com/delinoio/mono/protos/delino/lino/v1/linov1connect"
	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/internal/prototime"
	"github.com/delinoio/mono/servers/internal/ratelimit"
	"github.com/delinoio/mono/servers/lino-api/internal/assistant"
	"github.com/delinoio/mono/servers/lino-api/internal/memory"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type validator interface {
	Validate(context.Context, string) (logtojwt.Token, error)
}

type requestKey struct{}
type principal struct {
	subject   string
	shareOnly bool
}

type requestState struct {
	principal
	releaseDownload func()
}

func caller(ctx context.Context) *requestState { return ctx.Value(requestKey{}).(*requestState) }

func owner(ctx context.Context) string { return caller(ctx).subject }

type service struct {
	store     store
	memories  *memory.Store
	downloads transferSlots
}

// Handler authorizes the request before decoding an uploaded attachment.
func Handler(pool *pgxpool.Pool, v validator, shareAppID string) http.Handler {
	return handler(pool, v, shareAppID, nil)
}

func handler(pool *pgxpool.Pool, v validator, shareAppID string, now func() time.Time) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if pool.Ping(ctx) != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	s := &service{store: store{pool}, memories: memory.New(pool)}
	requests := ratelimit.New(2, 60, now)
	var uploads transferSlots
	path, h := linov1connect.NewLinoServiceHandler(s,
		connect.WithReadMaxBytes(24<<20), // Includes base64 overhead for Connect JSON.
		connect.WithInterceptors(connect.UnaryInterceptorFunc(mapErrors)))
	ew := connect.NewErrorWriter()
	mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		user, err := authenticate(r.Context(), v, r.Header, shareAppID, r.URL.Path)
		if err != nil {
			_ = ew.Write(w, r, err)
			return
		}
		if ok, _ := requests.Allow(user.subject, 1); !ok {
			writeLimitError(ew, w, r, requestLimit)
			return
		}
		if largeUpload(r) {
			release := uploads.take(user.subject)
			if release == nil {
				writeLimitError(ew, w, r, uploadLimit)
				return
			}
			defer release()
		}
		state := &requestState{principal: user}
		// The RPC may acquire a download slot. Release it after Connect writes
		// the response, including when the lookup fails or the client cancels.
		defer func() {
			if state.releaseDownload != nil {
				state.releaseDownload()
			}
		}()
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestKey{}, state)))
	})
	return mux
}

func authenticate(ctx context.Context, v validator, h http.Header, shareAppID, procedure string) (principal, error) {
	invalid := connect.NewError(connect.CodeUnauthenticated, errors.New("a Lino user token is required"))
	forbidden := connect.NewError(connect.CodePermissionDenied, errors.New("this credential cannot use Lino"))
	reject := func(reason logtojwt.RejectReason, userID string, response *connect.Error) (principal, error) {
		logAuthRejection(ctx, procedure, reason, userID)
		return principal{}, response
	}
	scheme, raw, ok := strings.Cut(h.Get("Authorization"), " ")
	if len(h.Values("Authorization")) != 1 || !ok || !strings.EqualFold(scheme, "Bearer") || raw == "" {
		return reject(rejectMissingToken, "", invalid)
	}
	t, err := v.Validate(ctx, raw)
	if err != nil {
		return reject(tokenRejectionReason(err), "", invalid)
	}
	if t.Subject == "" || len(t.Subject) > 512 || strings.ContainsAny(t.Subject, "\r\n\x00") || strings.TrimSpace(t.Subject) != t.Subject {
		return reject(rejectInvalidSubject, "", invalid)
	}
	if t.MachineToMachine() {
		return reject(rejectMachineToken, "", forbidden)
	}
	if len(h.Values("Delino-Acting-User")) > 0 {
		return reject(rejectActingUserHeader, t.Subject, forbidden)
	}
	if t.HasScope("lino:share") || (shareAppID != "" && t.ClientID == shareAppID) {
		// The public capture app has no desktop access, even if a role also
		// grants the broader scope. New procedures remain denied by default.
		if shareAppID == "" || t.ClientID != shareAppID || !t.HasScope("lino:share") {
			return reject(rejectShareRestriction, t.Subject, forbidden)
		}
		if procedure != linov1connect.LinoServiceGetHomeProcedure && procedure != linov1connect.LinoServiceSaveMemoryProcedure {
			return reject(rejectShareRestriction, t.Subject, forbidden)
		}
		return principal{subject: t.Subject, shareOnly: true}, nil
	}
	if !t.HasScope("lino:use") {
		return reject(rejectMissingScope, t.Subject, forbidden)
	}
	return principal{subject: t.Subject}, nil
}

func mapErrors(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, r connect.AnyRequest) (connect.AnyResponse, error) {
		res, err := next(ctx, r)
		var limit limitKind
		switch {
		case err == nil:
			return res, nil
		case errors.As(err, &limit):
			return nil, limit.connectError(ctx)
		case errors.Is(err, assistant.ErrInvalid), errors.Is(err, memory.ErrInvalid):
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid request"))
		case errors.Is(err, assistant.ErrNotFound), errors.Is(err, memory.ErrNotFound):
			return nil, connect.NewError(connect.CodeNotFound, errors.New("item not found"))
		case errors.Is(err, assistant.ErrBusy):
			return nil, connect.NewError(connect.CodeResourceExhausted, errors.New("assistant request queue is full"))
		case errors.Is(err, assistant.ErrState):
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("action is disallowed in the current task state"))
		case errors.Is(err, assistant.ErrConflict), errors.Is(err, memory.ErrConflict):
			return nil, connect.NewError(connect.CodeAlreadyExists, errors.New("request conflicts with current state"))
		case errors.Is(err, context.Canceled):
			return nil, connect.NewError(connect.CodeCanceled, context.Canceled)
		case errors.Is(err, context.DeadlineExceeded):
			logRPCFailure(ctx, r.Spec().Procedure, err)
			return nil, connect.NewError(connect.CodeDeadlineExceeded, context.DeadlineExceeded)
		default:
			logRPCFailure(ctx, r.Spec().Procedure, err)
			return nil, connect.NewError(connect.CodeInternal, errors.New("could not access your assistant"))
		}
	}
}

func (s *service) GetHome(ctx context.Context, _ *connect.Request[v1.GetHomeRequest]) (*connect.Response[v1.GetHomeResponse], error) {
	if caller(ctx).shareOnly {
		return connect.NewResponse(&v1.GetHomeResponse{UserId: owner(ctx)}), nil
	}
	state, err := s.store.read(ctx, owner(ctx))
	if err != nil {
		return nil, err
	}
	out := &v1.GetHomeResponse{UserId: owner(ctx), Settings: settingsView(state.Settings), Execution: executionView(state.Execution)}
	out.PendingCount = int32(len(state.Turns))
	for _, turn := range state.Turns {
		if turn.SessionID != "" {
			out.RunningCount++
		}
		if out.BlockedReason == "" {
			out.BlockedReason = turn.LastProblem
		}
	}
	if state.BudgetDay >= time.Now().UTC().Format(time.DateOnly) {
		out.ModelTurns = int32(state.ModelTurns)
		out.ResearchTurns = int32(state.ResearchTurns)
	}
	for _, m := range state.Messages {
		out.Messages = append(out.Messages, messageView(m))
	}
	for _, t := range state.Tasks {
		out.Tasks = append(out.Tasks, taskView(t))
	}
	for _, b := range state.Briefings {
		out.Briefings = append(out.Briefings, &v1.Briefing{BriefingId: b.ID, TaskId: b.TaskID, Text: b.Text, Evidence: b.Evidence,
			Urgent: b.Urgent, Read: b.Read, CreatedAt: prototime.Timestamp(b.CreatedAt), MemoryIds: b.MemoryIDs})
	}
	return connect.NewResponse(out), nil
}

func (s *service) SendMessage(ctx context.Context, r *connect.Request[v1.SendMessageRequest]) (*connect.Response[v1.SendMessageResponse], error) {
	req := r.Msg
	m, err := s.store.send(ctx, owner(ctx), req.RequestId, req.Text, req.MemoryIds)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.SendMessageResponse{Message: messageView(m)}), nil
}

func (s *service) UpdateTask(ctx context.Context, r *connect.Request[v1.UpdateTaskRequest]) (*connect.Response[v1.UpdateTaskResponse], error) {
	var action string
	switch r.Msg.Action {
	case v1.TaskAction_TASK_ACTION_PAUSE:
		action = "pause"
	case v1.TaskAction_TASK_ACTION_RESUME:
		action = "resume"
	case v1.TaskAction_TASK_ACTION_EDIT:
		action = "edit"
	case v1.TaskAction_TASK_ACTION_STOP:
		action = "stop"
	default:
		return nil, assistant.ErrInvalid
	}
	var task assistant.Task
	err := s.store.update(ctx, owner(ctx), func(state *assistant.State) error {
		var err error
		task, err = state.UpdateTask(r.Msg.TaskId, action, r.Msg.Condition)
		return err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.UpdateTaskResponse{Task: taskView(task)}), nil
}

func (s *service) MarkRead(ctx context.Context, r *connect.Request[v1.MarkReadRequest]) (*connect.Response[v1.MarkReadResponse], error) {
	err := s.store.update(ctx, owner(ctx), func(state *assistant.State) error { return state.MarkRead(r.Msg.BriefingId) })
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.MarkReadResponse{}), nil
}

func (s *service) UpdateSettings(ctx context.Context, r *connect.Request[v1.UpdateSettingsRequest]) (*connect.Response[v1.UpdateSettingsResponse], error) {
	req := r.Msg.Settings
	if req == nil {
		return nil, assistant.ErrInvalid
	}
	settings := assistant.Settings{Proactive: req.Proactive, Topics: req.Topics, MaxConcurrent: int(req.MaxConcurrent),
		DailyModelTurns: int(req.DailyModelTurns), DailyResearchTurns: int(req.DailyResearchTurns),
		QuietStart: int(req.QuietStart), QuietEnd: int(req.QuietEnd), TimeZone: req.TimeZone}
	err := s.store.update(ctx, owner(ctx), func(state *assistant.State) error {
		if err := state.Configure(settings, state.Execution); err != nil {
			return err
		}
		settings = state.Settings
		return nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.UpdateSettingsResponse{Settings: settingsView(settings)}), nil
}

func (s *service) ConfigureExecution(ctx context.Context, r *connect.Request[v1.ConfigureExecutionRequest]) (*connect.Response[v1.ConfigureExecutionResponse], error) {
	exec := assistant.Execution{OrganizationID: r.Msg.OrganizationId, RunnerProfileID: r.Msg.RunnerProfileId}
	switch r.Msg.Vendor {
	case v1.Vendor_VENDOR_CODEX:
		exec.Vendor = "CODEX"
	case v1.Vendor_VENDOR_CLAUDE:
		exec.Vendor = "CLAUDE"
	default:
		return nil, assistant.ErrInvalid
	}
	err := s.store.update(ctx, owner(ctx), func(state *assistant.State) error { return state.Configure(state.Settings, exec) })
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.ConfigureExecutionResponse{Execution: executionView(exec)}), nil
}

func (s *service) SaveMemory(ctx context.Context, r *connect.Request[v1.SaveMemoryRequest]) (*connect.Response[v1.SaveMemoryResponse], error) {
	req := r.Msg
	if !uuidv7.Valid(req.RequestId) {
		return nil, memory.ErrInvalid
	}
	m, err := s.memories.Save(ctx, owner(ctx), memory.Input{RequestID: strings.ToLower(req.RequestId), Title: req.Title,
		Text: req.Text, URL: req.Url, Name: req.Name, MIME: req.MimeType, Content: req.Content, ExtractedText: req.ExtractedText})
	if err != nil {
		return nil, err
	}
	if caller(ctx).shareOnly {
		// A replay may refer to a record the desktop has edited since the save.
		return connect.NewResponse(&v1.SaveMemoryResponse{Memory: &v1.Memory{MemoryId: m.ID}}), nil
	}
	return connect.NewResponse(&v1.SaveMemoryResponse{Memory: memoryView(m)}), nil
}

func (s *service) GetMemory(ctx context.Context, r *connect.Request[v1.GetMemoryRequest]) (*connect.Response[v1.GetMemoryResponse], error) {
	state := caller(ctx)
	size, err := s.memories.ContentSize(ctx, state.subject, r.Msg.MemoryId)
	if err != nil {
		return nil, err
	}
	if size > largeTransferBytes {
		state.releaseDownload = s.downloads.take(state.subject)
		if state.releaseDownload == nil {
			return nil, downloadLimit
		}
	}
	m, content, err := s.memories.Get(ctx, state.subject, r.Msg.MemoryId)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.GetMemoryResponse{Memory: memoryView(m), Content: content}), nil
}

func (s *service) ListMemories(ctx context.Context, r *connect.Request[v1.ListMemoriesRequest]) (*connect.Response[v1.ListMemoriesResponse], error) {
	items, err := s.memories.Search(ctx, owner(ctx), r.Msg.Query, 100)
	if err != nil {
		return nil, err
	}
	out := &v1.ListMemoriesResponse{}
	for _, m := range items {
		out.Memories = append(out.Memories, memoryView(m))
	}
	return connect.NewResponse(out), nil
}

func (s *service) UpdateMemory(ctx context.Context, r *connect.Request[v1.UpdateMemoryRequest]) (*connect.Response[v1.UpdateMemoryResponse], error) {
	var m memory.Evidence
	err := s.store.change(ctx, owner(ctx), func(tx pgx.Tx, state *assistant.State) error {
		var err error
		m, err = memory.InTx(tx).Update(ctx, owner(ctx), r.Msg.MemoryId, r.Msg.Title, r.Msg.Text, r.Msg.RelatedIds)
		if err == nil {
			state.MemoryChanged(m.ID)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.UpdateMemoryResponse{Memory: memoryView(m)}), nil
}

func (s *service) DeleteMemory(ctx context.Context, r *connect.Request[v1.DeleteMemoryRequest]) (*connect.Response[v1.DeleteMemoryResponse], error) {
	err := s.store.change(ctx, owner(ctx), func(tx pgx.Tx, state *assistant.State) error {
		if err := memory.InTx(tx).Delete(ctx, owner(ctx), r.Msg.MemoryId); err != nil {
			return err
		}
		state.MemoryDeleted(strings.ToLower(r.Msg.MemoryId))
		return nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.DeleteMemoryResponse{}), nil
}
