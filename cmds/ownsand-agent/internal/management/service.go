// SPDX-License-Identifier: FSL-1.1-ALv2

package management

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/agent"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/cpclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/linuximage"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/runtimes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sysinfo"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/version"
	"github.com/delinoio/mono/go/ownsand"
	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/internal/backoff"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

type action string

const (
	status action = "status"
	impact action = "impact"
	enroll action = "enroll"
	pause  action = "pause"
	resume action = "resume"
	image  action = "image"
)

type failure string

const (
	invalid          failure = "invalid_request"
	unavailable      failure = "unavailable"
	conflict         failure = "organization_conflict"
	enrollmentFailed failure = "enrollment_failed"
	invalidToken     failure = "enrollment_token_invalid"
	billingRequired  failure = "billing_required"
	notEnrolled      failure = "not_enrolled"
	imageFailed      failure = "image_failed"
)

type request struct {
	Action         action `json:"action"`
	OrganizationID string `json:"organization_id"`
	Token          string `json:"token"`
}
type response struct {
	Inventory
	Error                 failure `json:"error"`
	Version               string  `json:"version"`
	DeviceID              string  `json:"device_id"`
	OrganizationID        string  `json:"organization_id"`
	PendingOrganizationID string  `json:"pending_organization_id"`
	EnrollmentPending     bool    `json:"enrollment_pending"`
	Connected             bool    `json:"connected"`
	NewWorkPaused         bool    `json:"new_work_paused"`
	LinuxReady            bool    `json:"linux_ready"`
	CPUCount              int32   `json:"cpu_count"`
	MemoryMiB             int64   `json:"memory_mib"`
	FreeDiskBytes         int64   `json:"free_disk_bytes"`
	Supported             bool    `json:"supported"`
}

// Service owns one machine-wide instance, including while waiting for the
// first enrollment. The CLI can still enroll the waiting service.
type Service struct {
	cfg       config.Config
	st        *store.Store
	logger    *slog.Logger
	running   atomic.Pointer[agent.Agent]
	supported bool
	owner     string
	listener  net.Listener
	cancel    context.CancelFunc
	workers   sync.WaitGroup
	install   sync.Mutex
	failed    chan error
}

const grantFile = "desktop-owner"

// Start reads the grant only from a store already secured by store.Open.
func Start(ctx context.Context, cfg config.Config, st *store.Store, logger *slog.Logger) (*Service, error) {
	s := &Service{cfg: cfg, st: st, logger: logger, failed: make(chan error, 1)}
	if cfg.Runtime != config.RuntimeKindVirtualization && cfg.Runtime != config.RuntimeKindHyperV {
		return s, nil
	}
	path := st.Path(grantFile)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 256 {
		return nil, errors.New("invalid desktop management grant")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	s.owner = strings.TrimSpace(string(b))
	if s.owner == "" {
		return nil, errors.New("empty desktop management grant")
	}
	run, stop := context.WithCancel(ctx)
	listener, err := listen(run, s.owner, info, logger)
	if err != nil {
		stop()
		return nil, err
	}
	s.listener = listener
	// Probe even before enrollment. An unsupported host should not consume
	// a token just to learn that Hyper-V or virtualization is unavailable.
	rt, err := runtimes.New(cfg, st, logger)
	if err != nil {
		stop()
		listener.Close()
		return nil, err
	}
	probe, cancel := context.WithTimeout(run, 10*time.Second)
	caps := rt.Capabilities(probe)
	cancel()
	rt.Close()
	s.supported = slices.Contains(caps.GuestOSes, ownsandv1.GuestOs_GUEST_OS_LINUX)
	s.cancel = stop
	s.workers.Go(func() { s.serve(run) })
	return s, nil
}

// Close cancels installation and waits for all requests before the service
// releases the machine-wide guard.
func (s *Service) Close() {
	if s.listener != nil {
		s.cancel()
		s.listener.Close()
		s.workers.Wait()
	}
}

// Attach publishes the running agent after reconciliation.
func (s *Service) Attach(a *agent.Agent) { s.running.Store(a) }

// Identity preserves the legacy not-enrolled exit when IPC is disabled.
func (s *Service) Identity(ctx context.Context) (*store.Identity, error) {
	for {
		id, err := s.st.LoadIdentity()
		if s.listener == nil || (err != nil && !errors.Is(err, store.ErrNotFound)) || (id != nil && id.DeviceID != "") {
			return id, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case err := <-s.failed:
			return nil, err
		case <-time.After(time.Second):
		}
	}
}

func (s *Service) serve(ctx context.Context) {
	slots := make(chan struct{}, 8)
	retry := backoff.Backoff{Min: 5 * time.Millisecond, Max: time.Second}
	var lastRetryLog time.Time
	for {
		c, err := s.listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, net.ErrClosed) {
				s.logger.Error("desktop_listener_stopped", "error", err)
				select {
				case s.failed <- err:
				default:
				}
				return
			}
			delay := retry.Next()
			if !retry.AtMax() || time.Since(lastRetryLog) >= time.Second {
				s.logger.Warn("desktop_listener_accept_retry", "error", err, "retry_after", delay)
				lastRetryLog = time.Now()
			}
			if backoff.Sleep(ctx, delay) != nil {
				return
			}
			continue
		}
		retry.Reset()
		if !authorized(c, s.owner) {
			c.Close()
			continue
		}
		select {
		case slots <- struct{}{}:
			s.workers.Go(func() {
				defer func() { <-slots }()
				defer c.Close()
				s.handle(ctx, c)
			})
		default:
			c.Close()
		}
	}
}

func (s *Service) handle(ctx context.Context, c net.Conn) {
	closeOnCancel := context.AfterFunc(ctx, func() { c.Close() })
	defer closeOnCancel()
	if err := c.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return
	}
	line, err := bufio.NewReaderSize(c, 8192).ReadSlice('\n')
	var req request
	out := response{Error: invalid}
	if err == nil {
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		if dec.Decode(&req) == nil && dec.Decode(new(any)) == io.EOF {
			out = s.execute(ctx, req)
		}
	}
	// Unvalidated action strings and transport errors can contain arbitrary
	// text. Report only the enumerated result, never a request or its token.
	if out.Error != "" {
		s.logger.Warn("desktop_request_failed", "result", string(out.Error))
	}
	if out.SandboxIDs == nil {
		out.SandboxIDs = []string{}
	}
	if err := c.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return
	}
	if err := json.NewEncoder(c).Encode(out); err != nil {
		s.logger.Warn("desktop_reply_interrupted")
	}
}

func (s *Service) execute(ctx context.Context, req request) response {
	switch req.Action {
	case status, impact, enroll, pause, resume, image:
	default:
		return response{Error: invalid}
	}
	if req.Action != enroll && req.Token != "" {
		return response{Error: invalid}
	}
	id, err := s.st.LoadIdentity()
	if errors.Is(err, store.ErrNotFound) {
		id = &store.Identity{}
	} else if err != nil {
		return response{Error: unavailable}
	}
	if req.Action != status && req.Action != impact {
		org, err := uuidv7.Parse(req.OrganizationID)
		if err != nil {
			return response{Error: invalid}
		}
		if (id.DeviceID != "" && !strings.EqualFold(id.OrganizationID, org.String())) || (id.PendingOrganizationID != "" && !strings.EqualFold(id.PendingOrganizationID, org.String())) {
			return response{Error: conflict}
		}
		if id.DeviceID == "" && req.Action != enroll {
			return response{Error: notEnrolled}
		}
	}
	a := s.running.Load()
	switch req.Action {
	case enroll:
		if id.DeviceID == "" {
			return s.enroll(ctx, req)
		}
	case pause, resume:
		if a == nil || a.DeviceID() != id.DeviceID || a.SetNewWorkPaused(req.Action == pause) != nil {
			return response{Error: unavailable}
		}
	case image:
		if !s.supported || !s.install.TryLock() {
			return response{Error: unavailable}
		}
		defer s.install.Unlock()
		install, cancel := context.WithTimeout(ctx, 30*time.Minute)
		defer cancel()
		if err := linuximage.EnsureForDevice(install, s.cfg, s.logger, id.DeviceID); err != nil {
			return response{Error: imageFailed}
		}
	}
	return s.describe(id, req.Action == impact)
}

func (s *Service) enroll(ctx context.Context, req request) response {
	if s.running.Load() != nil || !s.supported {
		return response{Error: unavailable}
	}
	if strings.TrimSpace(req.Token) == "" {
		return response{Error: invalid}
	}
	cp, err := cpclient.New(firstOrigin(s.cfg), nil)
	if err != nil {
		return response{Error: unavailable}
	}
	name, err := os.Hostname()
	if err != nil {
		return response{Error: unavailable}
	}
	id, err := agent.EnrollForOrganization(ctx, s.st, cp, req.Token, name, req.OrganizationID, s.logger)
	if errors.Is(err, agent.ErrAlreadyEnrolled) {
		id, err = s.st.LoadIdentity()
	}
	if errors.Is(err, agent.ErrPendingOrganization) {
		return response{Error: conflict}
	}
	if connect.CodeOf(err) == connect.CodeUnauthenticated {
		return response{Error: invalidToken}
	}
	if ownsand.IsBillingError(err) {
		return response{Error: billingRequired}
	}
	if err != nil {
		return response{Error: enrollmentFailed}
	}
	if !strings.EqualFold(id.OrganizationID, req.OrganizationID) {
		return response{Error: conflict}
	}
	return s.describe(id, false)
}

func (s *Service) describe(id *store.Identity, details bool) response {
	a := s.running.Load()
	inv, err := Impact(s.st)
	if err != nil {
		return response{Error: unavailable}
	}
	if !details {
		inv.SandboxIDs = []string{}
	}
	disk, err := sysinfo.FreeDiskBytes(s.st.Dir())
	if err != nil {
		return response{Error: unavailable}
	}
	out := response{
		Inventory:             inv,
		Version:               version.Version,
		DeviceID:              id.DeviceID,
		OrganizationID:        id.OrganizationID,
		PendingOrganizationID: id.PendingOrganizationID,
		EnrollmentPending:     id.DeviceID == "" && len(id.PrivateKeySeed) > 0,
		CPUCount:              sysinfo.LogicalCPUs(),
		MemoryMiB:             sysinfo.MemoryMiB(),
		FreeDiskBytes:         disk,
		Supported:             s.supported,
		LinuxReady:            linuximage.Ready(s.cfg),
	}
	if a != nil {
		out.Connected = a.Connected()
		out.NewWorkPaused = a.NewWorkPaused()
	} else if id.DeviceID != "" {
		st, err := s.st.LoadAgent()
		if err != nil {
			return response{Error: unavailable}
		}
		out.NewWorkPaused = st.NewWorkPaused
	}
	return out
}

func firstOrigin(cfg config.Config) string {
	if cfg.APIURLOverride != "" {
		return cfg.APIURLOverride
	}
	return config.DefaultAPIURL
}
