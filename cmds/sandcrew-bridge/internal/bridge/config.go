// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/credwatch"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/eventlog"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/inbox"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/install"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/pins"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/vendor"
	acp "github.com/delinoio/mono/go/byoa/acp/wire"
	"github.com/delinoio/mono/go/uuidv7"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// Launch describes the agent process to start.
type Launch struct {
	Name         string
	Args         []string
	Dir          string
	Env          []string
	AuthMethodID string
	SessionMeta  map[string]any
	Handler      agent.Handler
	Logger       *slog.Logger
	ClientInfo   acp.Implementation
	Stderr       io.Writer
}

// Config configures Run.
type Config struct {
	// StateDir is `<workspace>/.sandcrew`.
	StateDir string
	// Workspace is the working directory of the agent. Defaults to the
	// parent of StateDir.
	Workspace string
	// Environ is the bridge environment. Defaults to os.Environ.
	Environ []string
	Stdout  io.Writer
	// AgentStderr receives the stderr of the agent process. Defaults to
	// io.Discard, because it can contain agent output.
	AgentStderr io.Writer
	Logger      *slog.Logger
	// BridgeVersion is the version of this bridge build.
	BridgeVersion string
	GuestOS       sandcrewv1.GuestOs
	Target        pins.Target
	Pins          *pins.Pins
	// Install installs the agent components. Defaults to an
	// install.Installer in `<state>/agents`.
	Install func(ctx context.Context, vendor sandcrewv1.AgentVendor) (install.Result, error)
	// StartAgent starts the agent process. Defaults to a child process
	// with the ACP implementation.
	StartAgent func(ctx context.Context, launch Launch) (agent.Agent, error)
	// PollInterval is the inbox poll interval when file system
	// notifications are not available. Defaults to inbox.PollInterval.
	PollInterval time.Duration
	// FallbackPollInterval is the inbox poll interval while file system
	// notifications work. Defaults to inbox.FallbackPollInterval.
	FallbackPollInterval time.Duration
	// NotifyInbox starts the inbox file system notifications. Defaults to
	// the Notify method of the inbox. Tests replace it to run the bridge
	// without notifications.
	NotifyInbox func(*inbox.Inbox) (*inbox.Notifier, error)
	// ReadInput reads one listed inbox file. Defaults to inbox.Read. Tests
	// replace it to change an entry between the listing and the read.
	ReadInput func(inbox.Item) (*sandcrewv1.BridgeInput, error)
	// CredentialInterval is the credential file check interval. Defaults
	// to credwatch.Interval.
	CredentialInterval time.Duration
	// RunCredentialWatcher runs the credential file watcher until ctx ends.
	// Defaults to the Run method of the watcher. Tests replace it to stop
	// the watcher before a change that only the exit check must publish.
	RunCredentialWatcher func(ctx context.Context, w *credwatch.Watcher, handlers credwatch.Handlers)
	// Now returns the event time. Defaults to time.Now.
	Now func() time.Time
	// NewID returns a new UUID v7 for permission requests. Defaults to
	// uuidv7.NewString.
	NewID func() string
	// StopTimer starts the timer that bounds the wait for the adapter exit
	// after a stop request. Defaults to time.After. Tests replace it to run
	// the wait on virtual time.
	StopTimer func(d time.Duration) <-chan time.Time
	// PromptSentTimeout bounds how long cancel_turn blocks the inbox scan
	// while it waits for the write of the session/prompt of the turn. After
	// it, the cancel is still sent once the prompt was written. Defaults to
	// one minute (callTimeout). Tests shorten it.
	PromptSentTimeout time.Duration
	// OpenEventLog opens the event log file for appending. Defaults to the
	// eventlog default (tests inject failures).
	OpenEventLog func(path string) (eventlog.File, error)
	// syncLogParent lets tests track or fail the sync of a log file's parent.
	syncLogParent func(path string) error
	controlKey    ed25519.PublicKey
}

func (c *Config) defaults() error {
	if c.Logger == nil {
		c.Logger = slog.New(slog.DiscardHandler)
	}
	if c.StateDir == "" {
		return errors.New("bridge: no state directory")
	}
	if c.Workspace == "" {
		c.Workspace = filepath.Dir(c.StateDir)
	}
	if c.Environ == nil {
		c.Environ = os.Environ()
	}
	key, err := base64.RawURLEncoding.DecodeString(envValue(c.Environ, sandcrewv1.BridgeControlKeyEnv, c.GuestOS))
	if err == nil && len(key) == ed25519.PublicKeySize {
		c.controlKey = key
	}
	if c.Stdout == nil {
		c.Stdout = os.Stdout
	}
	if c.AgentStderr == nil {
		c.AgentStderr = io.Discard
	}
	if c.Pins == nil {
		p, err := pins.Load()
		if err != nil {
			return err
		}
		c.Pins = p
	}
	if c.Install == nil {
		environ := c.Environ
		installer := &install.Installer{
			AgentsDir: filepath.Join(c.StateDir, AgentsDirName),
			Target:    c.Target,
			Pins:      c.Pins,
			Logger:    c.Logger,
			Environ:   func() []string { return vendor.FilterEnv(environ) },
		}
		c.Install = installer.Install
	}
	if c.StartAgent == nil {
		c.StartAgent = startProcessAgent
	}
	if c.PollInterval == 0 {
		c.PollInterval = inbox.PollInterval
	}
	if c.FallbackPollInterval == 0 {
		c.FallbackPollInterval = inbox.FallbackPollInterval
	}
	if c.ReadInput == nil {
		c.ReadInput = func(item inbox.Item) (*sandcrewv1.BridgeInput, error) {
			return inbox.Read(item, c.controlKey)
		}
	}
	if c.CredentialInterval == 0 {
		c.CredentialInterval = credwatch.Interval
	}
	if c.RunCredentialWatcher == nil {
		c.RunCredentialWatcher = func(ctx context.Context, w *credwatch.Watcher, handlers credwatch.Handlers) {
			w.Run(ctx, handlers)
		}
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.StopTimer == nil {
		c.StopTimer = time.After
	}
	if c.PromptSentTimeout == 0 {
		c.PromptSentTimeout = callTimeout
	}
	if c.NewID == nil {
		c.NewID = func() string {
			id, err := uuidv7.NewString()
			if err != nil {
				panic(err)
			}
			return id
		}
	}
	return nil
}

func startProcessAgent(ctx context.Context, launch Launch) (agent.Agent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	process, err := agent.ExecProcess(launch.Name, launch.Args, launch.Dir, launch.Env, launch.Stderr)
	if err != nil {
		return nil, err
	}
	return agent.NewACPAgent(process, agent.ACPOptions{
		Handler:      launch.Handler,
		Logger:       launch.Logger,
		ClientInfo:   launch.ClientInfo,
		AuthMethodID: launch.AuthMethodID,
		SessionMeta:  launch.SessionMeta,
	}), nil
}

// envValue returns the last value of name in environ, like os/exec. As
// os/exec does, it ignores the case of the name in a Windows guest.
func envValue(environ []string, name string, guestOS sandcrewv1.GuestOs) string {
	ignoreCase := guestOS == sandcrewv1.GuestOs_GUEST_OS_WINDOWS
	value := ""
	for _, entry := range environ {
		if key, v, ok := strings.Cut(entry, "="); ok && (key == name || ignoreCase && strings.EqualFold(key, name)) {
			value = v
		}
	}
	return value
}
