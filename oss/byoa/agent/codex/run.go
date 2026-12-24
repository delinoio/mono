// SPDX-License-Identifier: Apache-2.0

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/delinoio/mono/oss/byoa/agent"
	"github.com/delinoio/mono/oss/byoa/internal/process"
	"github.com/delinoio/mono/oss/byoa/internal/rpc"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// The permission settings of every turn. Codex asks for each command that is
// not known to be safe and for each file change, the user (not a review model)
// gets the question, and commands run in the sandbox of Codex.
const (
	approvalPolicy = "untrusted"
	reviewer       = "user"
	sandboxMode    = "workspace-write"
)

// turn is the active run of a thread.
type turn struct {
	thread string
	sink   agent.Sink
	// ctx ends when the run returns or its cancellation starts.
	ctx         context.Context
	permissions sync.WaitGroup

	mu sync.Mutex
	// closed is true when the run waits for its last permission requests.
	closed bool
	id     string
	items  map[string]*itemState
	// open holds the function that closes each open permission request, by the
	// ID of the request of Codex.
	open  map[string]context.CancelFunc
	ended chan completion
}

type completion struct {
	Status string `json:"status"`
	Error  *struct {
		Info json.RawMessage `json:"codexErrorInfo"`
	} `json:"error"`
}

// Run implements agent.Driver.
func (d *Driver) Run(ctx context.Context, request agent.RunRequest, sink agent.Sink) (byoav1.RunOutcome, error) {
	lease, err := d.pool.Acquire(ctx, false)
	if err != nil {
		return 0, err
	}
	defer lease.Release()
	c := lease.Client

	runCtx, stop := context.WithCancel(ctx)
	t := &turn{sink: sink, ctx: runCtx, items: map[string]*itemState{}, open: map[string]context.CancelFunc{}, ended: make(chan completion, 1)}
	defer func() {
		c.unfollow(t)
		stop()
		t.close()
	}()

	model := request.Model
	params := map[string]any{
		"cwd":               request.WorkingDirectory,
		"approvalPolicy":    approvalPolicy,
		"approvalsReviewer": reviewer,
		"sandbox":           sandboxMode,
	}
	method := "thread/start"
	if request.SessionID != "" {
		method = "thread/resume"
		params["threadId"] = request.SessionID
		params["excludeTurns"] = true
		if model == "" {
			// A resumed thread keeps its model unless the request names one.
			if model, err = c.defaultModel(ctx, request.WorkingDirectory); err != nil {
				return 0, runError(ctx, err)
			}
		}
	}
	if model != "" {
		params["model"] = model
	}
	var thread struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		Model string `json:"model"`
	}
	err = c.conn.CallThen(ctx, method, params, func(raw json.RawMessage) error {
		if err := json.Unmarshal(raw, &thread); err != nil {
			return err
		}
		t.thread = thread.Thread.ID
		c.follow(t.thread, t)
		return nil
	})
	if err != nil {
		var refused *rpc.Error
		if request.SessionID != "" && errors.As(err, &refused) {
			return 0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_NOT_FOUND, "codex cannot continue the session")
		}
		return 0, runError(ctx, err)
	}
	if err := sink.Started(thread.Thread.ID, thread.Model); err != nil {
		return 0, err
	}

	input := map[string]any{
		"threadId":          t.thread,
		"input":             []any{map[string]any{"type": "text", "text": request.Prompt, "text_elements": []any{}}},
		"cwd":               request.WorkingDirectory,
		"approvalPolicy":    approvalPolicy,
		"approvalsReviewer": reviewer,
	}
	if model != "" {
		input["model"] = model
	}
	// The cancellation needs the ID of the turn, so the end of ctx does not end
	// this call. Codex answers it before the model starts.
	started, cancelStart := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelStart()
	accepted := make(chan error, 1)
	go func() {
		accepted <- c.conn.CallThen(started, "turn/start", input, func(raw json.RawMessage) error {
			var response struct {
				Turn struct {
					ID string `json:"id"`
				} `json:"turn"`
			}
			if err := json.Unmarshal(raw, &response); err != nil {
				return err
			}
			t.mu.Lock()
			t.id = response.Turn.ID
			t.mu.Unlock()
			return nil
		})
	}()

	cancelled := ctx.Done()
	var deadline <-chan time.Time
	interrupt := func() {
		t.mu.Lock()
		id := t.id
		t.mu.Unlock()
		if id != "" {
			go func() {
				_ = c.conn.Call(started, "turn/interrupt", map[string]any{"threadId": t.thread, "turnId": id}, nil)
			}()
		}
	}
	for {
		select {
		case err := <-accepted:
			accepted = nil
			if err != nil {
				return 0, runError(ctx, err)
			}
			if cancelled == nil {
				interrupt()
			}
		case end := <-t.ended:
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			return c.outcome(ctx, end)
		case <-cancelled:
			cancelled = nil
			timer := time.NewTimer(agent.CancelTimeout)
			defer timer.Stop()
			deadline = timer.C
			stop()
			interrupt()
		case <-deadline:
			lease.Abandon(process.StopCancelTimeout)
			return 0, ctx.Err()
		case <-c.conn.Done():
			// The end of the turn can be the last message of the process.
			select {
			case end := <-t.ended:
				if ctx.Err() == nil {
					return c.outcome(ctx, end)
				}
			default:
			}
			return 0, runError(ctx, rpc.ErrClosed)
		}
	}
}

// ask runs fn on a goroutine that the end of the run waits for. It returns
// false after the end.
func (t *turn) ask(fn func()) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false
	}
	t.permissions.Go(fn)
	return true
}

func (t *turn) close() {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	t.permissions.Wait()
}

func runError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, rpc.ErrClosed) {
		return errEnded()
	}
	return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "codex rejected the run")
}

// defaultModel returns the model of the configuration of the user, or the
// default of the model catalog.
func (c *client) defaultModel(ctx context.Context, directory string) (string, error) {
	var settings struct {
		Config struct {
			Model string `json:"model"`
		} `json:"config"`
	}
	if err := c.conn.Call(ctx, "config/read", map[string]any{"includeLayers": false, "cwd": directory}, &settings); err != nil {
		return "", err
	}
	if settings.Config.Model != "" {
		return settings.Config.Model, nil
	}
	var catalog struct {
		Data []struct {
			Model     string `json:"model"`
			IsDefault bool   `json:"isDefault"`
		} `json:"data"`
	}
	if err := c.conn.Call(ctx, "model/list", map[string]any{}, &catalog); err != nil {
		return "", err
	}
	for _, model := range catalog.Data {
		if model.IsDefault {
			return model.Model, nil
		}
	}
	return "", nil
}

// outcome converts the end of a turn.
func (c *client) outcome(ctx context.Context, end completion) (byoav1.RunOutcome, error) {
	if end.Status == "completed" {
		return byoav1.RunOutcome_RUN_OUTCOME_COMPLETED, nil
	}
	if end.Status == "interrupted" {
		return 0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "codex interrupted the turn")
	}
	// The value is a text or an object with one key.
	var kind string
	if end.Error != nil && json.Unmarshal(end.Error.Info, &kind) != nil {
		var object map[string]json.RawMessage
		_ = json.Unmarshal(end.Error.Info, &object)
		for key := range object {
			kind = key
		}
	}
	switch kind {
	case "contextWindowExceeded", "sessionBudgetExceeded":
		return byoav1.RunOutcome_RUN_OUTCOME_LIMIT_REACHED, nil
	case "cyberPolicy", "bioPolicy", "misalignmentPolicyViolation":
		return byoav1.RunOutcome_RUN_OUTCOME_REFUSED, nil
	case "usageLimitExceeded", "rateLimitExceeded", "apiKeySpendLimitExceeded", "projectSpendLimitExceeded", "organizationSpendLimitExceeded", "gatewaySpendLimitExceeded":
		limit := agent.Errorf(byoav1.ErrorCode_ERROR_CODE_USAGE_LIMIT_REACHED, "the usage limit is reached")
		if kind == "usageLimitExceeded" {
			limit.RetryTime = c.resetTime(ctx)
		}
		return 0, limit
	case "unauthorized":
		return 0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_LOGIN_REQUIRED, "codex needs a login")
	case "modelNotFound":
		return 0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "codex does not know the model")
	default:
		return 0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "the turn of codex failed")
	}
}

// resetTime returns the time when the last exhausted window resets. It is zero
// when Codex does not report one.
func (c *client) resetTime(ctx context.Context) time.Time {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	type window struct {
		UsedPercent float64 `json:"usedPercent"`
		ResetsAt    int64   `json:"resetsAt"`
	}
	var response struct {
		RateLimits struct {
			Primary   *window `json:"primary"`
			Secondary *window `json:"secondary"`
		} `json:"rateLimits"`
	}
	if c.conn.Call(ctx, "account/rateLimits/read", nil, &response) != nil {
		return time.Time{}
	}
	var reset int64
	for _, w := range []*window{response.RateLimits.Primary, response.RateLimits.Secondary} {
		if w != nil && w.UsedPercent >= 100 {
			reset = max(reset, w.ResetsAt)
		}
	}
	if reset == 0 {
		return time.Time{}
	}
	return time.Unix(reset, 0)
}
