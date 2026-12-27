// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux

package guest

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/internal/atomicfile"
	"github.com/delinoio/mono/internal/procgroup"
)

// Timeout records of running commands.
//
// The helper keeps the timer of an exec in memory, and the command keeps
// running when the helper exits. The helper therefore records the process
// group and the deadline of each timed command in <state-dir>/exec-timeouts/.
// The replacement helper, which the init process of a Linux guest starts,
// enforces the records that it finds. It only signals processes and never
// starts a command.
//
// The file name carries the phase. A timeout that fires renames its record, so
// that a full disk does not stop the change. The command of a terminating
// record can have ended while other members of its group still run.
//
// The disk never delays the timeout, the escalation or the result of a
// command. A record method only notes the change that it wants (a phase
// change or a retirement) and one worker goroutine per record applies the
// changes to the files in order, so a stalled rename, unlink or write delays
// nothing but the record itself. A helper that exits before a phase change
// reached the disk leaves the armed file of a timeout that already fired. The
// replacement helper treats it as unfired: it sends SIGTERM again when the
// command still runs, records the phase and schedules the SIGKILL from the
// original deadline, so the grace period does not start again.

// execPhase is the state of the timeout of a recorded command.
type execPhase int

const (
	// execPhaseArmed is a timeout that did not fire.
	execPhaseArmed execPhase = iota + 1
	// execPhaseTerminating is a timeout that sent SIGTERM, or was about to.
	execPhaseTerminating
)

func (p execPhase) suffix() string {
	if p == execPhaseTerminating {
		return ".terminating"
	}
	return ".armed"
}

const (
	execRecordDir     = "exec-timeouts"
	execRecordVersion = 1
	bootIDPath        = "/proc/sys/kernel/random/boot_id"
)

// execRecordData is the JSON content of a record file.
type execRecordData struct {
	Version int    `json:"version"`
	ExecID  string `json:"exec_id"`
	// BootID limits a record to the boot that created its process.
	BootID string `json:"boot_id"`
	// PID is the command process, which is also its process group ID.
	PID int `json:"pid"`
	// StartTicks is the start time of the command process, which tells it
	// apart from a later process with the same ID.
	StartTicks uint64 `json:"start_ticks"`
	// DeadlineNanos is the deadline on CLOCK_MONOTONIC, which SetClock does
	// not move.
	DeadlineNanos int64 `json:"deadline_monotonic_nanos"`
}

type execRecords struct {
	dir    string
	bootID string
	// fs holds the file operations of the records. Tests replace them to stall
	// a rename or a removal.
	fs recordFS
}

// recordFS is the set of file operations that change a record.
type recordFS struct {
	write  func(path string, data []byte) error
	rename func(oldPath, newPath string) error
	remove func(path string) error
}

func defaultRecordFS() recordFS {
	return recordFS{
		write: func(path string, data []byte) error {
			return writeStateFile(path, data, atomicfile.Options{Perm: 0o600, TempPath: path + ".tmp"})
		},
		rename: os.Rename,
		remove: os.Remove,
	}
}

// openExecRecords returns nil when the helper cannot keep records. That does
// not stop the helper: a sandbox with a full disk must stay reachable.
func openExecRecords(stateDir string, logger *slog.Logger) *execRecords {
	dir := filepath.Join(stateDir, execRecordDir)
	err := mkdirPrivateAll(dir)
	var bootID []byte
	if err == nil {
		bootID, err = os.ReadFile(bootIDPath)
	}
	if err != nil {
		logger.Warn("exec timeouts are not recorded; a helper restart does not enforce them", "error", sanitizedError(pathFree(err)))
		return nil
	}
	return &execRecords{dir: dir, bootID: strings.TrimSpace(string(bootID)), fs: defaultRecordFS()}
}

// execRecord is the record of one running command. Its methods accept nil, do
// not wait for the disk (except persist) and can run in any order.
type execRecord struct {
	base   string
	data   execRecordData
	logger *slog.Logger
	fs     recordFS

	// mu guards the fields below. It is never held across a file operation.
	mu sync.Mutex
	// phase and removed are the state that the record wants on disk.
	phase   execPhase
	removed bool
	// writeWanted is set by persist. written is set once the write was
	// attempted, skipped or failed, and writtenCh closes with it.
	writeWanted bool
	written     bool
	writtenCh   chan struct{}
	// onDisk is the phase of the file that exists, or zero.
	onDisk execPhase
	// failed means that the write failed, so no file exists and none is
	// changed. renameFailed means that the phase change failed once: the
	// armed file stays and is not renamed again.
	failed       bool
	renameFailed bool
	// working is true while a worker goroutine applies changes.
	working bool
}

// prepare describes the command with process ID pid. It must run before the
// process is reaped. It does no disk write.
func (r *execRecords) prepare(execID string, pid int, timeout time.Duration, logger *slog.Logger) *execRecord {
	if r == nil {
		return nil
	}
	stat, err := readProcessStat(pid)
	now, clockErr := monotonicNanos()
	if err := errors.Join(err, clockErr); err != nil {
		go logger.Warn("exec timeout is not recorded; a helper restart does not enforce it", "error", sanitizedError(err))
		return nil
	}
	deadline := int64(math.MaxInt64)
	if int64(timeout) < math.MaxInt64-now {
		deadline = now + int64(timeout)
	}
	return &execRecord{
		base:      filepath.Join(r.dir, rand.Text()),
		logger:    logger,
		fs:        r.fs,
		phase:     execPhaseArmed,
		writtenCh: make(chan struct{}),
		data: execRecordData{
			Version: execRecordVersion, ExecID: execID, BootID: r.bootID,
			PID: pid, StartTicks: stat.startTicks, DeadlineNanos: deadline,
		},
	}
}

// recordAction is the next file operation of a record.
type recordAction int

const (
	recordIdle recordAction = iota
	recordWrite
	recordRename
	recordUnlink
)

// next returns the next file operation, with r.mu held. The write goes to the
// file of the phase that the record wants now, so a timeout that fired before
// the write leaves a terminating record at once. A retired record is never
// written, and a removal that follows a write that was in flight removes it.
func (r *execRecord) next() recordAction {
	switch {
	case r.failed:
		return recordIdle
	case r.removed:
		if r.onDisk != 0 {
			return recordUnlink
		}
		r.markWritten()
		return recordIdle
	case r.writeWanted && !r.written:
		return recordWrite
	case r.onDisk == execPhaseArmed && r.phase == execPhaseTerminating && !r.renameFailed:
		return recordRename
	}
	return recordIdle
}

// markWritten records that the write will not happen later, with r.mu held.
func (r *execRecord) markWritten() {
	if !r.written {
		r.written = true
		close(r.writtenCh)
	}
}

// work applies the wanted changes in order until the record is as wanted. The
// caller set r.working.
func (r *execRecord) work() {
	for {
		r.mu.Lock()
		action := r.next()
		phase, onDisk := r.phase, r.onDisk
		if action == recordIdle {
			r.working = false
			r.mu.Unlock()
			return
		}
		r.mu.Unlock()

		switch action {
		case recordWrite:
			err := r.writeFile(phase)
			r.mu.Lock()
			if err != nil {
				r.failed = true
			} else {
				r.onDisk = phase
			}
			r.markWritten()
			r.mu.Unlock()
		case recordRename:
			err := r.fs.rename(r.base+execPhaseArmed.suffix(), r.base+execPhaseTerminating.suffix())
			r.mu.Lock()
			if err != nil {
				// The armed file stays. A replacement helper treats it as an
				// unfired timeout (see the header comment).
				r.renameFailed = true
			} else {
				r.onDisk = execPhaseTerminating
			}
			r.mu.Unlock()
			if err != nil {
				go r.logger.Warn("record exec timeout termination failed", "error", sanitizedError(pathFree(err)))
			}
		case recordUnlink:
			err := r.fs.remove(r.base + onDisk.suffix())
			r.mu.Lock()
			r.onDisk = 0
			r.mu.Unlock()
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				go r.logger.Warn("remove exec timeout record failed", "error", sanitizedError(pathFree(err)))
			}
		}
	}
}

// writeFile writes the file of the record in phase.
func (r *execRecord) writeFile(phase execPhase) error {
	data, err := json.Marshal(r.data)
	if err == nil {
		err = r.fs.write(r.base+phase.suffix(), data)
	}
	if err != nil {
		go r.logger.Warn("exec timeout is not recorded; a helper restart does not enforce it", "error", sanitizedError(pathFree(err)))
	}
	return err
}

// kick starts the worker unless one runs. It returns whether it started one.
func (r *execRecord) kick() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.working {
		return false
	}
	r.working = true
	return true
}

// persist writes the record and returns when the write was attempted,
// skipped because the record was retired, or failed. It does not sync: the
// record only has to survive the helper process, and a new boot ends the
// command anyway. A stalled disk blocks only this call, which its caller runs
// aside.
func (r *execRecord) persist() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.writeWanted = true
	r.mu.Unlock()
	if r.kick() {
		r.work()
	}
	<-r.writtenCh
}

// terminating records that the timeout fired. It does no file operation.
func (r *execRecord) terminating() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.phase = execPhaseTerminating
	r.mu.Unlock()
	r.apply()
}

// remove retires the record of a command that needs no enforcement. It does
// no file operation.
func (r *execRecord) remove() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.removed = true
	r.mu.Unlock()
	r.apply()
}

// apply starts a worker for a change that was just noted. The worker runs on
// its own goroutine, so the caller never waits for the disk.
func (r *execRecord) apply() {
	if r.kick() {
		go r.work()
	}
}

// load returns the records of commands of this boot and removes every other
// entry of the record directory.
func (r *execRecords) load(logger *slog.Logger) []*execRecord {
	if r == nil {
		return nil
	}
	items, err := os.ReadDir(r.dir)
	if err != nil {
		go logger.Warn("list exec timeout records failed", "error", sanitizedError(pathFree(err)))
		return nil
	}
	var records []*execRecord
	for _, item := range items {
		name := item.Name()
		path := filepath.Join(r.dir, name)
		var phase execPhase
		for _, candidate := range []execPhase{execPhaseArmed, execPhaseTerminating} {
			if strings.HasSuffix(name, candidate.suffix()) {
				phase = candidate
			}
		}
		var data execRecordData
		if phase != 0 {
			content, err := os.ReadFile(path)
			if err != nil {
				// A later helper can still read it.
				go logger.Warn("read exec timeout record failed", "error", sanitizedError(pathFree(err)))
				continue
			}
			// A process group ID of 1 or less would signal unrelated processes.
			if err := json.Unmarshal(content, &data); err != nil || data.Version != execRecordVersion || data.PID <= 1 {
				go logger.Warn("drop invalid exec timeout record")
				phase = 0
			}
		}
		if phase == 0 || data.BootID != r.bootID {
			if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				go logger.Warn("remove exec timeout record failed", "error", sanitizedError(pathFree(err)))
			}
			continue
		}
		written := make(chan struct{})
		close(written)
		records = append(records, &execRecord{
			base: strings.TrimSuffix(path, phase.suffix()), data: data, phase: phase, fs: r.fs,
			onDisk: phase, written: true, writtenCh: written,
			logger: logger.With("exec_id", data.ExecID),
		})
	}
	return records
}

// recoverTimeouts enforces the timeouts of commands that an earlier helper
// process started. New calls it before the server admits requests. It
// schedules every timeout before it logs anything, and no log call waits
// inside it: a logger that blocks must not keep a recovered command running.
func (m *execManager) recoverTimeouts() {
	for _, r := range m.records.load(m.logger) {
		if r.phase == execPhaseTerminating {
			go m.finishTimeout(r)
		} else {
			time.AfterFunc(untilMonotonic(r.data.DeadlineNanos), func() { m.fireRecovered(r) })
		}
		go r.logger.Info("exec timeout recovered after restart", "pid", r.data.PID)
	}
}

// fireRecovered is the timeout of a recovered command. Like the timer of a
// live helper, it leaves the descendants of a command that already ended alone.
// It schedules the escalation before it logs.
func (m *execManager) fireRecovered(r *execRecord) {
	stat, err := readProcessStat(r.data.PID)
	if err != nil || stat.startTicks != r.data.StartTicks || stat.exited() {
		r.remove()
		return
	}
	r.terminating()
	p, err := os.FindProcess(r.data.PID)
	if err != nil {
		go r.logger.Warn("exec timeout cleanup unresolved; processes of the command may still run", "error", err)
		return
	}
	_ = procgroup.Signal(p, syscall.SIGTERM)
	m.finishTimeout(r)
	go r.logger.Info("exec timeout reached; terminating")
}

// finishTimeout schedules the SIGKILL that is due killGrace after the deadline
// of a command whose timeout fired.
func (m *execManager) finishTimeout(r *execRecord) {
	// Another process has the ID only after the whole group ended.
	stat, err := readProcessStat(r.data.PID)
	if err == nil && stat.startTicks != r.data.StartTicks {
		r.remove()
		return
	}
	p, err := os.FindProcess(r.data.PID)
	if err != nil {
		go r.logger.Warn("exec timeout cleanup unresolved; processes of the command may still run", "error", err)
		return
	}
	m.mu.Lock()
	grace, poll, hooks := m.killGrace, m.groupPoll, m.escalationHooks
	m.mu.Unlock()
	remaining := grace
	if r.data.DeadlineNanos < math.MaxInt64-int64(grace) {
		remaining = min(grace, untilMonotonic(r.data.DeadlineNanos+int64(grace)))
	}
	m.escalate(p, remaining, poll, hooks, r.logger, r.remove)
}

func monotonicNanos() (int64, error) {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts); err != nil {
		return 0, err
	}
	return ts.Nano(), nil
}

// untilMonotonic returns the time until deadline, or zero when it passed or the
// clock cannot be read, so that a timeout is not lost.
func untilMonotonic(deadline int64) time.Duration {
	now, err := monotonicNanos()
	if err != nil || deadline <= now {
		return 0
	}
	return time.Duration(deadline - now)
}

// processStat holds the fields of /proc/<pid>/stat that identify a process.
type processStat struct {
	state      byte
	startTicks uint64
}

// exited reports whether the process ended and only waits to be reaped.
func (s processStat) exited() bool { return s.state == 'Z' || s.state == 'X' }

func readProcessStat(pid int) (processStat, error) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return processStat{}, err
	}
	// The command name, in parentheses, can contain spaces and parentheses.
	// The state is the first field after it, and the start time the twentieth.
	fields := bytes.Fields(data[bytes.LastIndexByte(data, ')')+1:])
	if len(fields) < 20 {
		return processStat{}, errors.New("unexpected process stat format")
	}
	ticks, err := strconv.ParseUint(string(fields[19]), 10, 64)
	if err != nil {
		return processStat{}, err
	}
	return processStat{state: fields[0][0], startTicks: ticks}, nil
}
