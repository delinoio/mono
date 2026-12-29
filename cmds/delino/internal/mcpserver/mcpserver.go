// SPDX-License-Identifier: Apache-2.0

// Package mcpserver implements the delino sandrun mcp MCP server: the dev session
// functions of the SandRun CLI as MCP tools for one coding agent, over
// standard input and output. The owning contract is the "MCP server"
// section of docs/cmds-sandrun-cli-foundation.md.
//
// The server never returns token, API key or --pass-env values in tool
// results, and its logs never contain them, command arguments,
// environment values, command output or file contents.
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/delinoio/mono/go/sandrun"
)

// Config configures a Server.
type Config struct {
	// Client returns the SDK client. It returns an error when no credential
	// is usable. Use the context when waiting to initialize a shared client.
	Client func(context.Context) (*sandrun.Client, error)
	// OrganizationID is the organization of every tool.
	OrganizationID string
	// PassEnv names local environment variables that every exec receives.
	PassEnv []string
	// LookupEnv reads the server's own environment at exec time.
	LookupEnv func(string) (string, bool)
	// WorkDir is the server's working directory, the default sync path and
	// the base of relative local paths.
	WorkDir string
	// Version is the server version.
	Version string
	// Logger receives the server logs (standard error).
	Logger *slog.Logger
	// maxWait overrides MaxWait in tests.
	maxWait time.Duration
	// drainTimeout overrides transferDrainTimeout in tests.
	drainTimeout time.Duration
	// afterTransferWait runs in awaitTransfer right after the wait ends and
	// before any other post-wait work. Tests use it to stage the registry
	// state that the waiter observes when it resumes; production leaves it nil.
	afterTransferWait func()
}

// Server is the MCP server.
type Server struct {
	cfg    Config
	mcp    *mcp.Server
	ctx    context.Context
	cancel context.CancelFunc

	// transferWorkers counts the running transfer workers. startTransfer adds
	// to it under mu until closed is set, so the drain in Run never races an
	// Add with Wait.
	transferWorkers sync.WaitGroup
	// handlers counts the tool handlers that run behind withToolDeadline,
	// including those that outlive their tool deadline. Tests join on it.
	handlers sync.WaitGroup

	mu               sync.Mutex
	closed           bool
	transfers        map[string]*transfer
	activeSyncs      map[string]string // dev session ID to running sync transfer ID
	completeIDs      [transferHistoryLimit]string
	nextCompleteSlot int
}

// New returns a server.
func New(cfg Config) *Server {
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.maxWait == 0 {
		cfg.maxWait = MaxWait
	}
	if cfg.drainTimeout == 0 {
		cfg.drainTimeout = transferDrainTimeout
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		cfg: cfg, ctx: ctx, cancel: cancel,
		transfers: make(map[string]*transfer), activeSyncs: make(map[string]string),
	}
	s.mcp = mcp.NewServer(&mcp.Implementation{Name: "sandrun", Title: "SandRun dev sessions", Version: cfg.Version}, &mcp.ServerOptions{
		Instructions: "Dev sessions are Linux or macOS sandboxes on the team's SandRun device pool. " +
			"Call list_profiles, create_session and wait_session until the state is RUNNING, then sync the local working tree, " +
			"run builds and tests with exec, read more output with exec_output, and copy results back with download. " +
			"Tool calls wait at most 50 seconds; call wait_session, exec_output or transfer_status again while work continues. " +
			"Delete the session with delete_session when you are done.",
		Logger: cfg.Logger,
	})
	s.mcp.AddReceivingMiddleware(validateToolArguments)
	s.register()
	return s
}

// Run serves MCP on t until the client disconnects or ctx ends. Background
// transfers are canceled on either event. After the transport ends, Run
// waits up to the drain timeout for the canceled transfer workers, so a sync
// releases its guest lock and a download removes its staging directory
// before the caller exits the process. The wait never forces termination:
// when a worker does not finish in time, Run logs it and returns.
func (s *Server) Run(ctx context.Context, t mcp.Transport) error {
	defer s.cancel()
	// The SDK waits for active handlers during graceful shutdown.
	stop := context.AfterFunc(ctx, s.cancel)
	defer stop()
	err := s.mcp.Run(ctx, t)
	s.drainTransfers()
	return err
}

// Connect connects the server to one transport without blocking (tests).
func (s *Server) Connect(ctx context.Context, t mcp.Transport) (*mcp.ServerSession, error) {
	return s.mcp.Connect(ctx, t, nil)
}

// Close stops the background transfers.
func (s *Server) Close() { s.cancel() }

// toolError formats an error for the agent: the Connect code and the
// message.
func toolError(err error) error {
	if err == nil {
		return nil
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		return fmt.Errorf("%s: %s", ce.Code(), ce.Message())
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%s: %s", connect.CodeDeadlineExceeded, err)
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("%s: %s", connect.CodeCanceled, err)
	default:
		return fmt.Errorf("%s: %s", connect.CodeUnknown, err)
	}
}

func invalid(format string, args ...any) error {
	return toolError(connect.NewError(connect.CodeInvalidArgument, fmt.Errorf(format, args...)))
}

func (s *Server) client(ctx context.Context) (*sandrun.Client, error) {
	c, err := s.cfg.Client(ctx)
	if err := ctx.Err(); err != nil {
		return nil, toolError(err)
	}
	if err != nil {
		// Client setup can return a context error before ctx.Err reports it,
		// for example a credential store lock wait that ends at the deadline.
		// Keep that error's code; only other errors are authentication errors.
		if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			err = connect.NewError(connect.CodeUnauthenticated, err)
		}
		return nil, toolError(err)
	}
	return c, nil
}

func enumText(e interface{ String() string }, prefix string) string {
	return strings.ToLower(strings.TrimPrefix(e.String(), prefix))
}

type noArgs struct{}

func (s *Server) register() {
	addTool(s.mcp, &mcp.Tool{Name: "list_profiles", Description: "List the dev session profiles: name, guest OS, resources, workspace path, TTLs (without max_ttl, a session has no maximum lifetime) and maximum queue wait."}, withToolDeadline(s.cfg.maxWait, trackHandler(&s.handlers, s.listProfiles)))
	addTool(s.mcp, &mcp.Tool{Name: "create_session", Description: "Create a dev session from a profile. Returns at once with the session ID and state; a session without free capacity is QUEUED. Call wait_session until it is RUNNING."}, withToolDeadline(s.cfg.maxWait, trackHandler(&s.handlers, s.createSession)))
	addTool(s.mcp, &mcp.Tool{Name: "wait_session", Description: "Wait until a dev session is RUNNING or ended, or until the wait expires, and return its state. Call it again while the state is QUEUED, STARTING, RESUME_QUEUED or RESUMING. The owner resumes a PAUSED session with 'delino sandrun session resume'."}, s.waitSession)
	addTool(s.mcp, &mcp.Tool{Name: "list_sessions", Description: "List your own dev sessions with ID, profile, guest OS, state, label and times."}, withToolDeadline(s.cfg.maxWait, trackHandler(&s.handlers, s.listSessions)))
	addTool(s.mcp, &mcp.Tool{Name: "get_session", Description: "Read one dev session."}, withToolDeadline(s.cfg.maxWait, trackHandler(&s.handlers, s.getSession)))
	addTool(s.mcp, &mcp.Tool{Name: "delete_session", Description: "Delete a dev session (a queued session is canceled) and return its final state."}, withToolDeadline(s.cfg.maxWait, trackHandler(&s.handlers, s.deleteSession)))
	addTool(s.mcp, &mcp.Tool{Name: "exec", Description: "Run a command (an argument array, no shell unless you call one) in a running dev session. " +
		"When it ends within the wait: the exit code or signal, timed_out and the output. Otherwise: the exec_id, running true, the output so far and the next offsets for exec_output; the command keeps running. " +
		"Each stream returns at most the first 8 KiB and the last 24 KiB of new output, with the omitted byte range. Standard input is not supported."}, withToolDeadline(s.cfg.maxWait, trackHandler(&s.handlers, s.exec)))
	addTool(s.mcp, &mcp.Tool{Name: "exec_output", Description: "Read the output of an exec from the given offsets, plus its result if it ends within the wait. The guest keeps the last 8 MiB of each stream until 10 minutes after the command ends."}, withToolDeadline(s.cfg.maxWait, trackHandler(&s.handlers, s.execOutput)))
	addTool(s.mcp, &mcp.Tool{Name: "sync", Description: "Copy the local Git working tree (tracked and untracked files that are not ignored) into the workspace of a running dev session, incrementally. " +
		"When it ends within the wait: the uploaded, deleted and skipped file counts, the bytes sent and the warnings. Otherwise: a transfer_id for transfer_status."}, withToolDeadline(s.cfg.maxWait, trackHandler(&s.handlers, s.sync)))
	addTool(s.mcp, &mcp.Tool{Name: "download", Description: "Copy a guest file or directory to a local path; an existing local path is replaced. " +
		"When it ends within the wait: the local path, the file count and the bytes. Otherwise: a transfer_id for transfer_status."}, withToolDeadline(s.cfg.maxWait, trackHandler(&s.handlers, s.download)))
	addTool(s.mcp, &mcp.Tool{Name: "transfer_status", Description: fmt.Sprintf("Return the progress or outcome of a sync or download in this server process. The process keeps all active transfers and the %d most recent outcomes, including failures. Older IDs return not_found. Active transfers stop when the process exits.", transferHistoryLimit)}, s.transferStatus)
}
