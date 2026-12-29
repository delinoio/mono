// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"slices"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// sessionExecs tracks the commands admitted to one dev session. Server.mu
// serializes admission and cancellation.
type sessionExecs struct {
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	// groups holds the groups of the scope that are still registered, from
	// the process start until the exec finishes draining its output. guest.mu
	// guards it.
	groups map[*execGroup]struct{}
}

// stopSessionGroups kills the still-registered groups of the given scopes. A
// foreground process that already exited leaves no context watcher to do it
// while a descendant holds the output pipes open. Groups of finished execs are
// no longer registered and stay alone. Call it without holding guest.mu.
func (g *guest) stopSessionGroups(scopes ...*sessionExecs) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, execs := range scopes {
		for group := range execs.groups {
			group.close()
		}
	}
}

type guest struct {
	s                *Server
	ctx              context.Context
	cancel           context.CancelFunc
	mu               sync.Mutex
	closed           bool
	execs            map[string]*proc // nil after expiry; see lookupExecLocked
	activeExecGroups map[*execGroup]struct{}
	writes           map[writeKey]*pendingWrite
	requests         []*sandrunv1.ExecDevSessionRequest
	// snapshots holds the first snapshot bound to each read_id.
	snapshots map[string]readSnapshot
	reads     []*sandrunv1.ReadDevSessionFileRequest
	wg        sync.WaitGroup

	// afterExecAdmitted is a test hook called without locks before command setup.
	afterExecAdmitted func()
	// afterSnapshotMiss is a test hook called without locks after a read finds
	// no snapshot bound to its read_id and before the post-read recheck. Guard
	// it with mu. It is nil outside tests.
	afterSnapshotMiss func(id string)

	// armExecTimeout is a test seam for the request timeout. When it is set,
	// start calls it instead of time.AfterFunc, after the process started and
	// with the started command. It must return a stop function for the timer
	// and may call fire at any time, once or never, to deliver the deadline.
	// Tests use it to check that the timer arms after the process start and to
	// deliver the deadline only when the command reached the state under test.
	armExecTimeout func(cmd *exec.Cmd, timeout time.Duration, fire func()) (stop func() bool)

	// resolveExecAnchor is a test seam for the process group anchor lookup on
	// Linux and macOS. It is nil outside tests, which use it to simulate a
	// host without a usable anchor program.
	resolveExecAnchor func() (string, error)

	// execDrainDelay is a test seam for how long a command drains its output
	// after the direct process exits. When it is zero, the fake drains for
	// execOutputDrainDelay, the documented one second. Tests set it before they
	// start commands, to hold a drain pending until a deletion or Close stops
	// the process group. It is zero outside tests.
	execDrainDelay time.Duration
}

// execOutputDrainDelay is how long the fake drains the output of a command
// after its direct process exits, even if a descendant keeps a pipe open.
const execOutputDrainDelay = time.Second

// execRetention is how long the output and the result of an exec stay after
// the command ends, like execlog.Retention of the OwnSand agent.
const execRetention = 10 * time.Minute

func newGuest(s *Server) *guest {
	ctx, cancel := context.WithCancel(context.Background())
	return &guest{
		s: s, ctx: ctx, cancel: cancel,
		execs:            map[string]*proc{},
		activeExecGroups: map[*execGroup]struct{}{},
		writes:           map[writeKey]*pendingWrite{},
		snapshots:        map[string]readSnapshot{},
	}
}

func (g *guest) close() {
	g.mu.Lock()
	g.closed = true
	for group := range g.activeExecGroups {
		group.close()
	}
	g.cancel()
	g.mu.Unlock()
	g.wg.Wait()
}

// proc is one exec. Its output and result outlive every stream.
type proc struct {
	session string
	execID  string
	mu      sync.Mutex
	changed chan struct{}
	start   time.Time
	out     [2]outBuf // stdout, stderr
	final   *sandrunv1.DevSessionExecEvent
	end     time.Time // when final was set
	keep    int
}

type outBuf struct {
	base int64 // stream offset of data[0]
	data []byte
}

func (p *proc) notifyLocked() {
	close(p.changed)
	p.changed = make(chan struct{})
}

func (p *proc) append(i int, b []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	o := &p.out[i]
	o.data = append(o.data, b...)
	if p.keep > 0 && len(o.data) > p.keep {
		drop := len(o.data) - p.keep
		o.data = slices.Clone(o.data[drop:])
		o.base += int64(drop)
	}
	p.notifyLocked()
}

func (p *proc) finish(ev *sandrunv1.DevSessionExecEvent) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.final = ev
	p.end = time.Now()
	p.notifyLocked()
}

// expired reports whether the result of an ended exec is past execRetention.
func (p *proc) expired() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.final != nil && time.Since(p.end) >= execRetention
}

// lookupExecLocked returns the exec of id. used reports whether id was admitted
// before. An expired exec loses its output and its result, and p is then nil,
// but its id stays used so that the command cannot run again. Streams that
// already serve the exec keep it and finish. Call it with g.mu held.
func (g *guest) lookupExecLocked(id string) (p *proc, used bool) {
	p, used = g.execs[id]
	if p != nil && p.expired() {
		g.execs[id] = nil
		p = nil
	}
	return p, used
}

// admitExec registers the command before either deletion or Close can wait.
func (g *guest) admitExec(ds *sandrunv1.DevSession, req *sandrunv1.ExecDevSessionRequest, execID string) (*proc, *sessionExecs, error) {
	s := g.s
	s.mu.Lock()
	defer s.mu.Unlock()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return nil, nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the fake guest is closed"))
	}
	id := ds.GetDevSessionId()
	// BeforeExec runs outside the lock. Recheck the state at admission.
	if _, err := s.runningSessionLocked(ds.GetOrganizationId(), id); err != nil {
		return nil, nil, err
	}
	if p, used := g.lookupExecLocked(execID); p != nil {
		return nil, nil, connect.NewError(connect.CodeAlreadyExists, errors.New("the exec_id is in use"))
	} else if used {
		// Like the OwnSand agent for a retry after it dropped the result.
		return nil, nil, connect.NewError(connect.CodeNotFound, errors.New("the exec result is no longer kept; its outcome is unknown"))
	}
	execs := s.sessionExecs[id]
	if execs == nil {
		ctx, cancel := context.WithCancel(g.ctx)
		execs = &sessionExecs{ctx: ctx, cancel: cancel, groups: map[*execGroup]struct{}{}}
		s.sessionExecs[id] = execs
	} else if execs.ctx.Err() != nil {
		return nil, nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the dev session is stopping"))
	}
	p := &proc{session: id, execID: execID, changed: make(chan struct{}), start: time.Now(), keep: s.OutputKeepBytes}
	g.execs[execID] = p
	g.requests = append(g.requests, proto.CloneOf(req))
	execs.wg.Add(1)
	g.wg.Add(1)
	return p, execs, nil
}

// start starts a local process for the exec request.
func (g *guest) start(ds *sandrunv1.DevSession, req *sandrunv1.ExecDevSessionRequest, execID string) (*proc, error) {
	p, execs, err := g.admitExec(ds, req, execID)
	if err != nil {
		return nil, err
	}
	if g.afterExecAdmitted != nil {
		g.afterExecAdmitted()
	}
	done := func() {
		execs.wg.Done()
		g.wg.Done()
	}
	dir := ds.GetWorkspacePath()
	if wd := req.GetWorkingDirectory(); wd != "" {
		dir = guestPath(ds, wd)
	}
	failed := func(reason sandrunv1.ExecFailureReason, msg string) (*proc, error) {
		p.finish(&sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Failed{Failed: &sandrunv1.DevSessionExecFailed{Reason: reason, Message: msg}}})
		done()
		return p, nil
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return failed(sandrunv1.ExecFailureReason_EXEC_FAILURE_REASON_WORKING_DIRECTORY_INVALID, "the working directory does not exist")
	}
	// The request timeout limits how long the command runs, as in the
	// guest helper, so it starts after the process starts. A timeout that
	// is shorter than a slow process start then stops the command with a
	// timed-out exit and does not fail the start. The timeout cancels ctx
	// with the cause context.DeadlineExceeded.
	ctx, cancel := context.WithCancelCause(execs.ctx)
	cmd := newExecCommand(ctx, req.GetCommand(), req.GetEnv())
	group := new(execGroup)
	if g.resolveExecAnchor != nil {
		group.useAnchorResolver(g.resolveExecAnchor)
	}
	var timedOut bool
	cmd.Cancel = func() error {
		g.mu.Lock()
		defer g.mu.Unlock()
		deadline := errors.Is(context.Cause(ctx), context.DeadlineExceeded)
		err := group.cancel(deadline)
		timedOut = deadline && err == nil
		return err
	}
	cmd.Dir = dir
	cmd.Stdout = writerFunc(func(b []byte) (int, error) { p.append(0, b); return len(b), nil })
	cmd.Stderr = writerFunc(func(b []byte) (int, error) { p.append(1, b); return len(b), nil })
	cmd.WaitDelay = execOutputDrainDelay
	if g.execDrainDelay > 0 {
		cmd.WaitDelay = g.execDrainDelay
	}
	// Close and session deletion either see the started group or cancels its context before Start.
	g.mu.Lock()
	err = group.start(ctx, cmd)
	if err == nil {
		g.activeExecGroups[group] = struct{}{}
		execs.groups[group] = struct{}{}
	}
	g.mu.Unlock()
	if err != nil {
		group.release()
		cancel(nil)
		var anchorErr *execAnchorError
		switch {
		case errors.As(err, &anchorErr):
			// A fixture setup failure, not a problem with the requested program.
			return failed(sandrunv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER, err.Error())
		case errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist):
			return failed(sandrunv1.ExecFailureReason_EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND, "the program does not exist")
		case errors.Is(err, fs.ErrPermission):
			return failed(sandrunv1.ExecFailureReason_EXEC_FAILURE_REASON_PERMISSION_DENIED, "the program cannot run")
		}
		return failed(sandrunv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER, err.Error())
	}
	stopTimeout := func() bool { return false }
	if t := req.GetTimeout(); t != nil {
		fire := func() { cancel(context.DeadlineExceeded) }
		if g.armExecTimeout != nil {
			stopTimeout = g.armExecTimeout(cmd, t.AsDuration(), fire)
		} else {
			stopTimeout = time.AfterFunc(t.AsDuration(), fire).Stop
		}
	}
	go func() {
		defer done()
		defer cancel(nil)
		defer stopTimeout()
		// Wait joins Cmd.Cancel, but Close can still signal during output drain.
		_ = cmd.Wait()
		g.mu.Lock()
		delete(g.activeExecGroups, group)
		delete(execs.groups, group)
		g.mu.Unlock()
		group.release()
		p.finish(execWaitEvent(cmd.ProcessState, timedOut, time.Now()))
	}()
	return p, nil
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

// chunkLimit bounds one output event of the fake.
const chunkLimit = 32 << 10

// serve sends the events of p from the given offsets until the final
// event, the end of ctx, or the stream event limit.
func (g *guest) serve(ctx context.Context, p *proc, so, se int64, send func(*sandrunv1.DevSessionExecEvent) error) error {
	limit := g.s.ExecStreamEventLimit
	sent := 0
	sendEvent := func(ev *sandrunv1.DevSessionExecEvent) (stop bool, err error) {
		if err := send(ev); err != nil {
			return true, err
		}
		sent++
		return limit > 0 && sent >= limit, nil
	}
	if stop, err := sendEvent(&sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Started{Started: &sandrunv1.DevSessionExecStarted{ExecId: p.execID, StartTime: timestamppb.New(p.start)}}}); stop {
		return err
	}
	offs := [2]int64{so, se}
	p.mu.Lock()
	if offs[0] < p.out[0].base || offs[1] < p.out[1].base {
		offs[0] = max(offs[0], p.out[0].base)
		offs[1] = max(offs[1], p.out[1].base)
		p.mu.Unlock()
		if stop, err := sendEvent(&sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_OutputTruncated{OutputTruncated: &sandrunv1.DevSessionExecOutputTruncated{StdoutOffset: offs[0], StderrOffset: offs[1]}}}); stop {
			return err
		}
	} else {
		p.mu.Unlock()
	}
	for {
		p.mu.Lock()
		var ev *sandrunv1.DevSessionExecEvent
		for i := range 2 {
			o := &p.out[i]
			if offs[i] < o.base {
				// The kept output moved past this stream.
				offs[0] = max(offs[0], p.out[0].base)
				offs[1] = max(offs[1], p.out[1].base)
				ev = &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_OutputTruncated{OutputTruncated: &sandrunv1.DevSessionExecOutputTruncated{StdoutOffset: offs[0], StderrOffset: offs[1]}}}
				break
			}
			end := o.base + int64(len(o.data))
			if offs[i] < end {
				from := offs[i] - o.base
				to := min(int64(len(o.data)), from+chunkLimit)
				chunk := &sandrunv1.DevSessionExecOutput{Offset: offs[i], Data: slices.Clone(o.data[from:to])}
				offs[i] += to - from
				if i == 0 {
					ev = &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Stdout{Stdout: chunk}}
				} else {
					ev = &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Stderr{Stderr: chunk}}
				}
				break
			}
		}
		final := p.final
		wait := p.changed
		p.mu.Unlock()
		switch {
		case ev != nil:
		case final != nil:
			_, err := sendEvent(final)
			return err
		default:
			select {
			case <-ctx.Done():
				return nil
			case <-wait:
				continue
			}
		}
		if stop, err := sendEvent(ev); stop {
			return err
		}
	}
}
