// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"regexp"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/delinoio/mono/cmds/delino/internal/mcpserver"
	"github.com/delinoio/mono/cmds/delino/internal/term"
	"github.com/delinoio/mono/cmds/delino/internal/version"
	"github.com/delinoio/mono/go/sandrun"
)

// envName is the form of a --pass-env name.
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// mcpTransport returns the transport of delino sandrun mcp; tests replace it.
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
	fs.Var(&passEnv, "pass-env", "name of a local environment variable that every exec receives (repeatable)")
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	for _, n := range passEnv {
		if !envName.MatchString(n) {
			return usageErr("--pass-env %q is not an environment variable name", n)
		}
	}
	if a.fmt == FormatJSON {
		return usageErr("delino sandrun mcp does not support --output json: standard output carries only MCP messages")
	}
	org, err := a.requireOrg()
	if err != nil {
		return err
	}
	wd, err := a.env.Getwd()
	if err != nil {
		return err
	}
	level := slog.LevelInfo
	if a.g.verbose {
		level = slog.LevelDebug
	}
	logger := slog.New(term.NewLogHandler(a.env.Stderr, a.color, level))
	// The SDK client logs through the same handler.
	a.logger = logger
	srv := mcpserver.New(mcpserver.Config{
		Client:         a.mcpClientFactory(),
		OrganizationID: org,
		PassEnv:        passEnv,
		LookupEnv:      a.env.LookupEnv,
		WorkDir:        wd,
		Version:        version.Version,
		Logger:         logger,
	})
	logger.Info("delino sandrun mcp serves on standard input and output", "organization_id", org, "pass_env_count", len(passEnv))
	err = srv.Run(ctx, mcpTransport(a.env))
	// A client that closed the input and stopped reading the output has
	// disconnected, so abandoning its response ends the server normally.
	if errors.Is(err, errStalledWrite) {
		logger.Warn("delino sandrun mcp abandoned a response that the client stopped reading", "grace", inputEndStallGrace)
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
