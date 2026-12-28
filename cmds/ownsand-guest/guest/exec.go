// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/cmds/ownsand-guest/execlog"
	"github.com/delinoio/mono/internal/procgroup"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// KillGrace is the time between SIGTERM and SIGKILL when an exec timeout
// ends on Linux and macOS guests.
const KillGrace = 10 * time.Second

// groupPollInterval is how often the pending SIGKILL of a timed-out exec
// checks that the process group still has a member.
const groupPollInterval = 50 * time.Millisecond

// pipeWaitDelay bounds how long the helper waits for the output pipes after
// the command exits, because a background child may keep them open.
const pipeWaitDelay = 2 * time.Second

// errCommandResume is a command that started suspended and could not be
// resumed. Only Windows guests start commands this way.
var errCommandResume = errors.New("command could not be resumed")

// cleanupReport is the outcome of the timeout cleanup of a command tree. The
// zero value means that the primary cleanup succeeded.
type cleanupReport struct {
	// recovered is why the primary cleanup failed when the fallback then
	// ended the tree.
	recovered error
	// unresolved is set when processes of the command may still run.
	unresolved error
}

type execEntry struct {
	log *execlog.Log
}

// execManager runs commands independently of the stream that started them
// and keeps their output and result for AttachExec.
type execManager struct {
	mu        sync.Mutex
	execs     map[string]*execEntry
	now       func() time.Time
	retention time.Duration
	capacity  int
	killGrace time.Duration
	// groupPoll is how often a pending SIGKILL checks that its process group
	// still has a member.
	groupPoll time.Duration
	logger    *slog.Logger
	// records keeps the timeouts of running commands for a replacement
	// helper. Nil on guests without that recovery.
	records *execRecords
	// admissions keeps one file per started exec, so that a replacement
	// helper never starts the same exec_id again. Nil when the helper cannot
	// keep files (see exec_admission.go).
	admissions *execAdmissions
	// adopted holds the keys of the admissions of an earlier helper, with the
	// time at which the helper forgets each one. Guarded by mu.
	adopted map[string]time.Time
	wg      sync.WaitGroup
	// escalations tracks the pending SIGKILL goroutines, which outlive run.
	escalations sync.WaitGroup
	// escalationHooks are the clock and process-group operations of a
	// pending SIGKILL. Tests replace them to control timer and poll delivery
	// and to record signals.
	escalationHooks escalationHooks
	// timeoutAfterFunc lets tests deliver the first timeout after the child is ready.
	timeoutAfterFunc func(time.Duration, func()) func() bool
	// statWorkingDirectory inspects the working directory of a request. Nil
	// means os.Stat. Tests replace it to produce an inspection error that is
	// not an absent path.
	statWorkingDirectory func(string) (fs.FileInfo, error)
}

// escalationHooks is the seam between a pending SIGKILL and the clock and the
// process group. It exists only for tests.
type escalationHooks struct {
	// graceTimer starts the grace period and returns the channel that fires
	// when it ends, plus a function that releases the timer.
	graceTimer func(d time.Duration) (<-chan time.Time, func() bool)
	// pollTicker starts periodic group checks and returns the tick channel
	// and a function that stops the ticker.
	pollTicker func(d time.Duration) (<-chan time.Time, func())
	// groupAlive reports whether the process group of p has a member.
	groupAlive func(p *os.Process) bool
	// killGroup sends SIGKILL to the process group of p.
	killGroup func(p *os.Process)
}

func defaultEscalationHooks() escalationHooks {
	return escalationHooks{
		graceTimer: func(d time.Duration) (<-chan time.Time, func() bool) {
			t := time.NewTimer(d)
			return t.C, t.Stop
		},
		pollTicker: func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		},
		groupAlive: processGroupAlive,
		killGroup:  kill,
	}
}

func newExecManager(now func() time.Time, logger *slog.Logger) *execManager {
	return &execManager{
		execs:     map[string]*execEntry{},
		adopted:   map[string]time.Time{},
		now:       now,
		retention: execlog.Retention,
		capacity:  execlog.KeptOutputBytes,
		killGrace: KillGrace,
		groupPoll: groupPollInterval,
		logger:    logger,

		escalationHooks: defaultEscalationHooks(),
		timeoutAfterFunc: func(d time.Duration, fire func()) func() bool {
			return time.AfterFunc(d, fire).Stop
		},
	}
}

// start runs req, or returns the log of the exec with the same exec_id when
// it is known. The device agent guarantees that a repeated exec_id carries
// the same request. It returns a nil log, and runs nothing, when an earlier
// helper admitted the exec_id: that helper may have started the command, and
// its output is gone.
func (m *execManager) start(req *ownsandv1.ExecRequest) (*execlog.Log, bool) {
	m.mu.Lock()
	if e, ok := m.execs[req.GetExecId()]; ok {
		m.mu.Unlock()
		return e.log, false
	}
	if _, ok := m.adopted[execAdmissionKey(req.GetExecId())]; ok {
		m.mu.Unlock()
		return nil, false
	}
	l := execlog.New(req.GetExecId(), m.capacity)
	m.execs[req.GetExecId()] = &execEntry{log: l}
	m.mu.Unlock()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		// The admission reaches the disk before the command can start. A
		// repeated start request attaches to the entry above meanwhile.
		m.admissions.record(req.GetExecId())
		m.run(req, l)
	}()
	return l, true
}

func (m *execManager) lookup(execID string) (*execlog.Log, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.execs[execID]
	if !ok {
		return nil, false
	}
	return e.log, true
}

// sweep forgets execs that ended more than the retention time ago.
func (m *execManager) sweep(now time.Time) {
	m.mu.Lock()
	var forgotten []string
	for id, e := range m.execs {
		if end := e.log.EndTime(); !end.IsZero() && now.Sub(end) >= m.retention {
			delete(m.execs, id)
			forgotten = append(forgotten, execAdmissionKey(id))
		}
	}
	forgotten = append(forgotten, m.expireAdopted(now)...)
	m.mu.Unlock()
	// The files go after the lock, so that a stalled disk never blocks a
	// request.
	for _, key := range forgotten {
		m.admissions.forget(key)
	}
}

type outputWriter func([]byte)

func (w outputWriter) Write(p []byte) (int, error) {
	w(p)
	return len(p), nil
}

func failedEvent(reason ownsandv1.ExecFailureReason, msg string) *ownsandv1.ExecEvent {
	return &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Failed{Failed: &ownsandv1.ExecFailed{Reason: reason, Message: msg}}}
}

// commandEnv returns the helper's own environment with the request
// variables on top, sorted for a stable order.
func commandEnv(env map[string]string) []string {
	return mergeEnv(os.Environ(), env, envKeyFold)
}

// mergeEnv layers the request variables over the inherited KEY=VALUE entries.
// fold maps a key to its comparison form: the identity where the operating
// system treats keys case-sensitively, strings.ToLower on Windows, where the
// environment is case-insensitive and os/exec keeps the last of several
// spellings after sorting. An inherited entry whose folded key matches a
// request key is dropped, so the request value wins and keeps its spelling.
func mergeEnv(inherited []string, req map[string]string, fold func(string) string) []string {
	requested := make(map[string]struct{}, len(req))
	for k := range req {
		requested[fold(k)] = struct{}{}
	}
	merged := map[string]string{}
	for _, kv := range inherited {
		// Start at index 1 so Windows drive keys such as "=C:" parse.
		for i := 1; i < len(kv); i++ {
			if kv[i] == '=' {
				if _, overridden := requested[fold(kv[:i])]; !overridden {
					merged[kv[:i]] = kv[i+1:]
				}
				break
			}
		}
	}
	for k, v := range req {
		merged[k] = v
	}
	out := make([]string, 0, len(merged))
	for k, v := range merged {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// envValue returns the value of key in KEY=VALUE entries. Keys compare
// through fold, and the last matching entry wins, as in os/exec.
func envValue(env []string, key string, fold func(string) string) (string, bool) {
	want := fold(key)
	value, found := "", false
	for _, kv := range env {
		// Start at index 1 so Windows drive keys such as "=C:" parse.
		for i := 1; i < len(kv); i++ {
			if kv[i] == '=' {
				if fold(kv[:i]) == want {
					value, found = kv[i+1:], true
				}
				break
			}
		}
	}
	return value, found
}

// newCommand returns the command for argv with env as its environment, where
// env is commandEnv(reqEnv). os/exec resolves a bare name before applying the
// request environment. If the request sets PATH or, on Windows, PATHEXT,
// resolve the bare name with the merged environment. Empty names and explicit
// paths use os/exec lookup. The command runs directly and keeps the requested
// name as argv[0].
func newCommand(argv []string, reqEnv map[string]string, env []string) *exec.Cmd {
	name := argv[0]
	if name == "" || hasPathSeparator(name) || !requestOverridesLookup(reqEnv) {
		return exec.Command(name, argv[1:]...)
	}
	// Like exec.Command, keep a lookup error in Err so that Start reports it.
	path, err := lookPathIn(name, env)
	if path == "" {
		path = name
	} else if err == nil {
		path = literalStartPath(path, runtime.GOOS == "windows")
	}
	return &exec.Cmd{Path: path, Args: argv, Err: err}
}

// literalStartPath returns the Cmd.Path that starts exactly the file that the
// request lookup selected.
//
// Workaround: os/exec on Windows runs its own extension lookup in Start for a
// Cmd that was not built by exec.Command. That lookup uses the PATHEXT of
// the helper process, not of the request. A selected file without an extension
// (possible when the request PATHEXT lists no extension) matches none of the
// helper extensions, so Start fails with a not-found error. If a sibling such
// as "tool.exe" exists, Start would run that file instead. The lookup returns
// a path that ends in a dot as it is, because the dot makes the empty
// extension explicit; the Win32 path normalization that CreateProcess applies
// drops the final dot, so the process starts from the selected file.
//
// The workaround applies to absolute selections without an extension. Names
// with an extension, which os/exec accepts as they are, stay unchanged. Remove
// it when os/exec offers a public way to start a resolved path without a second
// lookup. The caller passes only a successful lookup result.
func literalStartPath(path string, windows bool) string {
	if !windows || filepath.Ext(path) != "" || !filepath.IsAbs(path) {
		return path
	}
	return path + "."
}

// requestOverridesLookup reports whether the request sets a lookup variable.
func requestOverridesLookup(reqEnv map[string]string) bool {
	path := envKeyFold(pathEnvKey)
	pathExt := envKeyFold(pathExtEnvKey)
	for k := range reqEnv {
		key := envKeyFold(k)
		if key == path || (runtime.GOOS == "windows" && key == pathExt) {
			return true
		}
	}
	return false
}

const (
	pathEnvKey    = "PATH"
	pathExtEnvKey = "PATHEXT"
)

func startFailure(err error) *ownsandv1.ExecEvent {
	return startFailureIn(err, "")
}

// startFailureIn maps a start error of a command that runs in dir. An existing
// program whose interpreter is missing is not a missing program, and the
// message names no path.
func startFailureIn(err error, dir string) *ownsandv1.ExecEvent {
	switch {
	case errors.Is(err, fs.ErrNotExist) && !errors.Is(err, exec.ErrNotFound) && isMissingInterpreter(err, dir):
		return failedEvent(ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER, "program interpreter is not available")
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, fs.ErrNotExist):
		return failedEvent(ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND, "program not found")
	case errors.Is(err, fs.ErrPermission), isNotExecutable(err):
		return failedEvent(ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_PERMISSION_DENIED, "program cannot be executed")
	case isOutOfMemory(err):
		return failedEvent(ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_RESOURCE_EXHAUSTED, "guest does not have enough resources to start the process")
	}
	return failedEvent(ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER, "process could not start")
}

func (m *execManager) run(req *ownsandv1.ExecRequest, l *execlog.Log) {
	logger := m.logger.With("exec_id", req.GetExecId())
	now := m.now()
	if wd := req.GetWorkingDirectory(); wd != "" {
		m.mu.Lock()
		stat := m.statWorkingDirectory
		m.mu.Unlock()
		if stat == nil {
			stat = os.Stat
		}
		st, err := stat(wd)
		switch {
		case err == nil && st.IsDir():
		case err == nil || isAbsentError(err):
			l.Start(now)
			l.Finish(failedEvent(ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_WORKING_DIRECTORY_INVALID, "working directory does not exist or is not a directory"), m.now())
			logger.Info("exec failed to start", "reason", "working_directory_invalid")
			return
		default:
			// The directory may exist: a permission or I/O error does not
			// show that it is missing or not a directory. The message and
			// the log name no path, because guest paths are sandbox content.
			l.Start(now)
			l.Finish(failedEvent(ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER, "working directory could not be inspected"), m.now())
			logger.Info("exec failed to start", "reason", "working_directory_unreadable", "error", sanitizedError(err))
			return
		}
	}
	env := commandEnv(req.GetEnv())
	cmd := newCommand(req.GetCommand(), req.GetEnv(), env)
	cmd.Dir = req.GetWorkingDirectory()
	cmd.Env = env
	cmd.Stdout = outputWriter(l.WriteStdout)
	cmd.Stderr = outputWriter(l.WriteStderr)
	cmd.WaitDelay = pipeWaitDelay
	procgroup.Set(cmd)
	m.mu.Lock()
	grace := m.killGrace
	poll := m.groupPoll
	hooks := m.escalationHooks
	afterTimeout := m.timeoutAfterFunc
	m.mu.Unlock()
	timeout := req.GetTimeout()
	timed := timeout != nil && timeout.AsDuration() > 0
	tree, err := startCommandTree(cmd, timed)
	if err != nil {
		ev := startFailureIn(err, cmd.Dir)
		l.Start(now)
		l.Finish(ev, m.now())
		logger.Info("exec failed to start", "reason", ev.GetFailed().GetReason().String())
		if errors.Is(err, errCommandResume) {
			logger.Warn("exec could not resume the command", "error", err)
		}
		return
	}
	defer tree.release()
	uncontained := tree.containment()
	// The logger may block. The queue holds both records that can follow
	// startup, so a blocked writer cannot delay signaling or reaping.
	diagnostics := make(chan func(), 2)
	defer close(diagnostics)

	// The record lets a replacement helper enforce the timeout. It must
	// describe the process before cmd.Wait reaps it.
	var record *execRecord
	if timed {
		record = m.records.prepare(req.GetExecId(), cmd.Process.Pid, timeout.AsDuration(), logger)
	}

	var timedOut bool
	var stopTimeout func() bool
	var timersMu sync.Mutex
	// waited is set under timersMu once cmd.Wait returned; a timeout that
	// fires later belongs to a command that already ended and does nothing.
	waited := false
	if timed {
		stopTimeout = afterTimeout(timeout.AsDuration(), func() {
			timersMu.Lock()
			defer timersMu.Unlock()
			// Wait reaps the direct child before draining output pipes. If the
			// child has already ended, leave its descendants alone.
			if waited || processExited(cmd.Process) {
				return
			}
			timedOut = true
			// Recorded first, so that a helper that exits after SIGTERM
			// leaves the pending SIGKILL to its replacement.
			record.terminating()
			report := tree.terminate()
			if forceAfterTerminate {
				m.escalate(cmd.Process, grace, poll, hooks, logger, record.remove)
			}
			diagnostics <- func() {
				logger.Info("exec timeout reached; terminating")
				switch {
				case report.unresolved != nil:
					logger.Warn("exec timeout cleanup unresolved; processes of the command may still run", "error", report.unresolved)
				case report.recovered != nil:
					logger.Warn("exec timeout cleanup used the fallback", "error", report.recovered)
				}
			}
		})
	}
	if record != nil {
		// Written aside, so that a slow disk delays neither the timeout
		// nor the events of the command.
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			record.persist()
		}()
	}
	go func() {
		logger.Info("exec started", "pid", cmd.Process.Pid)
		if uncontained != nil {
			logger.Warn("exec command is not in a job; a timeout finds its processes by parent process ID only", "error", uncontained)
		}
		for report := range diagnostics {
			report()
		}
	}()
	l.Start(now)
	waitErr := cmd.Wait()
	timersMu.Lock()
	waited = true
	// A command that ended before its timeout leaves no timer behind. After a
	// timeout on Linux and macOS the escalation started by the timeout keeps
	// running on its own, without delaying the exited event.
	if stopTimeout != nil {
		stopTimeout()
	}
	ended := !timedOut
	timersMu.Unlock()
	// After a timeout the pending SIGKILL retires the record instead.
	if ended {
		record.remove()
	}
	exited := &ownsandv1.ExecExited{TimedOut: timedOut, EndTime: timestamppb.New(m.now())}
	if cmd.ProcessState == nil {
		l.Finish(failedEvent(ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER, "process state unavailable"), m.now())
		diagnostics <- func() { logger.Warn("exec wait failed", "error", waitErr) }
		return
	}
	code, signal, signaled := exitStatus(cmd.ProcessState)
	if signaled {
		exited.Status = &ownsandv1.ExecExited_Signal{Signal: signal}
	} else {
		exited.Status = &ownsandv1.ExecExited_ExitCode{ExitCode: code}
	}
	l.Finish(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: exited}}, m.now())
	diagnostics <- func() {
		logger.Info("exec exited", "exit_code", code, "signal", signal, "timed_out", exited.GetTimedOut())
	}
}

// escalate sends SIGKILL to the process group of p after grace, unless the
// group has no member left by then. The direct child may exit on SIGTERM while
// another member of its group ignores it, so the escalation outlives
// cmd.Wait. The group id stays reserved only while a member lives: once the
// group is empty the id can name an unrelated process group. The escalation
// therefore polls the group and ends as soon as it is empty, so that the
// SIGKILL is never sent to a reused id after the original group is gone. A
// pid reuse inside one poll interval remains theoretically possible, but a
// reuse needs a full pid wrap-around. done runs when the escalation ends.
func (m *execManager) escalate(p *os.Process, grace, poll time.Duration, hooks escalationHooks, logger *slog.Logger, done func()) {
	if poll <= 0 || poll > grace {
		poll = grace
	}
	if poll <= 0 {
		poll = time.Millisecond
	}
	m.escalations.Add(1)
	go func() {
		defer m.escalations.Done()
		defer done()
		deadline, stopDeadline := hooks.graceTimer(grace)
		defer stopDeadline()
		tick, stopPoll := hooks.pollTicker(poll)
		defer stopPoll()
		for {
			select {
			case <-tick:
				if !hooks.groupAlive(p) {
					return
				}
			case <-deadline:
				if hooks.groupAlive(p) {
					hooks.killGroup(p)
					go logger.Info("exec process group did not stop after SIGTERM; killing")
				}
				return
			}
		}
	}()
}
