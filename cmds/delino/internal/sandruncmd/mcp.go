// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/delinoio/mono/cmds/delino-gateway/operator"
	"github.com/delinoio/mono/cmds/delino/internal/codemode"
	"github.com/delinoio/mono/cmds/delino/internal/mcpserver"
	"github.com/delinoio/mono/cmds/delino/internal/sandapi"
	"github.com/delinoio/mono/cmds/delino/internal/sandmcp"
	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/cmds/delino/internal/term"
	"github.com/delinoio/mono/cmds/delino/internal/version"
	"github.com/delinoio/mono/go/sandrun"
)

// envName is the form of a --pass-env name.
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// mcpTransport returns the transport of delino mcp; tests replace it.
//
// It speaks over env.Stdin and env.Stdout instead of mcp.StdioTransport,
// which writes to descriptor 1. Go raises SIGPIPE when a write to descriptor
// 1 or 2 fails with EPIPE, which would kill the process before the deferred
// transfer cancellation and cleanup run. On unix, env.Stdout is a duplicate
// above descriptor 2, so a disconnected reader makes the write return an
// error that ends the server normally.
var mcpTransport = func(env Env) mcp.Transport {
	var reader io.ReadCloser
	switch f, isFile := env.Stdin.(*os.File); {
	case isFile:
		// Closing the file unblocks the read loop at shutdown, like the SDK's
		// stdio transport does.
		reader = f
	case env.StdinCloser != nil:
		// The embedder declared that closing releases a blocked read.
		reader = readCloser{Reader: env.Stdin, Closer: env.StdinCloser}
	default:
		// An ordinary caller-managed stream stays open: the CLI never closes
		// a reader that the embedder did not offer for closing.
		reader = io.NopCloser(env.Stdin)
	}
	return &stdioTransport{reader: reader, stdout: env.Stdout}
}

// readCloser pairs an injected input with the closer that the embedder
// offered for it in Env.StdinCloser.
type readCloser struct {
	io.Reader
	io.Closer
}

// stdioTransport is an mcp.IOTransport whose writer the context of Connect,
// which Run passes through, can abandon when a client that keeps stdout open
// has stopped reading it and blocked a response write. The end of standard
// input also abandons a response write that then makes no progress.
type stdioTransport struct {
	reader io.ReadCloser
	// stdout is owned by the caller, which closes it after cli.Run.
	stdout io.Writer
}

func (t *stdioTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	w := newAbandonableWriter(ctx, t.stdout)
	return (&mcp.IOTransport{Reader: &inputEndReader{ReadCloser: t.reader, onEnd: w.InputEnded}, Writer: w}).Connect(ctx)
}

// inputEndReader reports the end of the MCP input to the writer. The SDK
// finishes in-flight replies after input EOF, so without the report a reply
// whose write is blocked on an unread stdout would keep the server alive and
// leave its transfers running.
type inputEndReader struct {
	io.ReadCloser
	onEnd func()
}

func (r *inputEndReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if err != nil {
		r.onEnd()
	}
	return n, err
}

// mcp serves the MCP server on standard input and output. Standard output
// carries only MCP messages; logs go to standard error.
func (a *app) mcp(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	// The MCP server owns standard output for protocol messages, so JSON
	// output does not apply. Keep the shared flag for its text spellings and
	// say so in the help instead of offering json.
	fs.Lookup("output").Usage = "output format: text (json is not supported because standard output carries MCP messages)"
	// The shared flag records the root --output value as its default, so help
	// would print (default "json") after a root --output json. Report the text
	// default instead. This changes the help only: the effective format is
	// validated below.
	fs.Lookup("output").DefValue = "text"
	var passEnv multiFlag
	fs.Var(&passEnv, "pass-env", "name of a local environment variable that every SandRun exec receives (repeatable)")
	var gateway operator.MCPOptions
	gateway.Flags(fs)
	fs.Lookup("org").Usage = "organization ID for every selected Sand service (default: service environment or saved organization)"
	fs.Lookup("api-url").Usage = "SandRun API origin (env SANDRUN_API_URL)"
	service := fs.String("service", "all", "enabled operations: all, gateway, ownsand, sandrun, sandcrew or sandflow")
	var suites []sandapi.Config
	for _, svc := range []signin.Service{signin.OwnSand, signin.SandCrew, signin.SandFlow} {
		suites = append(suites, sandapi.Config{Service: svc, LookupEnv: a.env.LookupEnv, HTTPClient: a.env.HTTPClient})
	}
	for i := range suites {
		cfg := &suites[i]
		fs.StringVar(&cfg.Origin, cfg.Service.Name+"-api-url", "", "API origin (env "+cfg.Variable("API_URL")+")")
	}
	words, err := a.parse(fs, args)
	if err != nil {
		return err
	}
	if err := gateway.Validate(words, fs); err != nil {
		return usageErr("%v", err)
	}
	if !slices.Contains([]string{"all", "gateway", "ownsand", "sandrun", "sandcrew", "sandflow"}, *service) {
		return usageErr("--service must be all, gateway, ownsand, sandrun, sandcrew or sandflow")
	}
	enabled := func(name string) bool { return *service == "all" || *service == name }
	for _, cfg := range suites {
		if cfg.Origin != "" && !sandapi.ValidOrigin(cfg.Origin) {
			return usageErr("invalid base URL for %s", cfg.Service.Name)
		}
	}
	if a.g.orgSet && a.g.org == "" {
		return usageErr("--org requires a nonempty organization ID")
	}
	for _, n := range passEnv {
		if !envName.MatchString(n) {
			return usageErr("--pass-env %q is not an environment variable name", n)
		}
	}
	if len(words) > 0 {
		var extra []string
		if *service != "all" {
			extra = append(extra, "--service", *service)
		}
		if a.g.orgSet {
			extra = append(extra, "--org", a.g.org)
		}
		if a.g.apiURLSet {
			// Validate with the SDK before persisting a URL in client config.
			// A valid origin reaches credential selection without doing I/O.
			if _, err := sandrun.New(sandrun.Options{BaseURL: a.g.apiURL}); err != nil && !errors.Is(err, sandrun.ErrNoCredential) {
				return usageErr("%v", err)
			}
			extra = append(extra, "--api-url", a.g.apiURL)
		}
		for _, cfg := range suites {
			if cfg.Origin != "" {
				extra = append(extra, "--"+cfg.Service.Name+"-api-url", cfg.Origin)
			}
		}
		for _, n := range passEnv {
			extra = append(extra, "--pass-env", n)
		}
		return gateway.Install(a.env.Stdout, a.fmt == FormatJSON, extra)
	}
	if a.fmt == FormatJSON {
		return usageErr("delino mcp does not support --output json: standard output carries only MCP messages")
	}
	var org, wd, instructions string
	if enabled("sandrun") {
		org, err = a.orgID()
		if err != nil {
			return err
		}
		if org == "" && (*service == "sandrun" || len(passEnv) > 0) {
			return usageErr("SandRun needs an organization: pass --org, set SANDRUN_ORG or run 'delino sandrun org use <organization-id>'")
		}
		if org != "" {
			wd, err = a.env.Getwd()
			if err != nil {
				return err
			}
			instructions = mcpserver.Instructions
		}
	}
	if enabled("gateway") {
		instructions += "\n" + operator.MCPInstructions
	}
	level := slog.LevelInfo
	if a.g.verbose {
		level = slog.LevelDebug
	}
	logger := slog.New(term.NewLogHandler(a.env.Stderr, a.color, level))
	// The SDK client logs through the same handler.
	a.logger = logger
	var selected []sandapi.Config
	for _, cfg := range suites {
		if !enabled(cfg.Service.Name) {
			continue
		}
		cfg.Org = a.g.org
		if err := cfg.Resolve(true); err != nil {
			return usageErr("%v", err)
		}
		if cfg.Org == "" {
			if *service != "all" {
				return usageErr("%s needs an organization: pass --org or set %s", cfg.Service.Name, cfg.Variable("ORG"))
			}
			continue
		}
		cfg.Logger = logger
		cfg.Login = a.signIn()
		selected = append(selected, cfg)
		instructions += "\nUse " + cfg.Service.Name + "_* for " + cfg.Service.Name + "."
	}
	server := codemode.New(version.Version, instructions, logger)
	for _, cfg := range selected {
		sandmcp.Register(server, cfg)
	}
	var closeGateway func() os.Signal
	if enabled("gateway") {
		closeGateway = gateway.Register(server, version.Version, logger)
	}
	serve := server.Run
	if org != "" {
		srv := mcpserver.Register(server, mcpserver.Config{
			Client:         a.mcpClientFactory(),
			OrganizationID: org,
			PassEnv:        passEnv,
			LookupEnv:      a.env.LookupEnv,
			WorkDir:        wd,
			Logger:         logger,
		})
		serve = srv.Run
	}
	server.AddReceivingMiddleware(codemode.Wrap)
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM)
	defer stop()
	logger.Info("delino mcp serves on standard input and output", "organization_id", org, "pass_env_count", len(passEnv))
	err = serve(ctx, mcpTransport(a.env))
	if closeGateway != nil {
		if sig := closeGateway(); sig != nil {
			// The Gateway login finished saving a rotated token. Restore the
			// deferred signal after closing the protocol and account pages.
			slog.New(slog.NewJSONHandler(a.env.Stderr, nil)).Error("command failed", "reason", context.Canceled.Error())
			stop()
			signal.Reset(sig)
			if self, e := os.FindProcess(os.Getpid()); e == nil && !signal.Ignored(sig) && self.Signal(sig) == nil {
				time.Sleep(time.Second)
			}
			return context.Canceled
		}
	}
	// A client that closed the input and stopped reading the output has
	// disconnected, so abandoning its response ends the server normally.
	if errors.Is(err, errStalledWrite) {
		logger.Warn("delino mcp abandoned a response that the client stopped reading", "grace", inputEndStallGrace)
		return nil
	}
	if ctx.Err() != nil || err == nil || err == io.EOF {
		return nil
	}
	return err
}

// mcpClientFactory shares one client per sign-in session. Each tool keeps
// the client it acquired, including when a later tool loads a new session.
func (a *app) mcpClientFactory() func(context.Context) (*sandrun.Client, error) {
	key := a.getenv(EnvAPIKey)
	clientLock := make(chan struct{}, 1)
	var client *sandrun.Client
	var sessionID string
	return func(ctx context.Context) (*sandrun.Client, error) {
		select {
		case clientLock <- struct{}{}:
			defer func() { <-clientLock }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if key != "" {
			if client == nil {
				c, err := a.newSDK(key, nil)
				if err != nil {
					return nil, describeCredentialError(err)
				}
				client = c
			}
			return client, nil
		}

		source, err := a.signInSource(ctx)
		if errors.Is(err, errNoCredential) {
			client = nil
		}
		if err != nil {
			return nil, err
		}
		if client != nil && source.SessionID() == sessionID {
			return client, nil
		}
		c, err := a.newSDK("", source.Token)
		if err != nil {
			return nil, describeCredentialError(err)
		}
		client, sessionID = c, source.SessionID()
		return client, nil
	}
}

// describeCredentialError keeps a credential error readable for the agent.
func describeCredentialError(err error) error {
	var ee *exitError
	if asExit(err, &ee) {
		return errString(ee.msg)
	}
	return err
}

type errString string

func (e errString) Error() string { return string(e) }

func asExit(err error, target **exitError) bool {
	e, ok := err.(*exitError)
	if ok {
		*target = e
	}
	return ok
}
