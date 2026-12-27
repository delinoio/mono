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
	return &execRecords{dir: dir, bootID: strings.TrimSpace(string(bootID))}
}

// execRecord is the record of one running command. Its methods accept nil, do
// not wait for persist and can run in any order with it.
type execRecord struct {
	base   string
	data   execRecordData
	logger *slog.Logger

	mu        sync.Mutex
	phase     execPhase
	persisted bool
	removed   bool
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
		base:   filepath.Join(r.dir, rand.Text()),
		logger: logger,
		phase:  execPhaseArmed,
		data: execRecordData{
			Version: execRecordVersion, ExecID: execID, BootID: r.bootID,
			PID: pid, StartTicks: stat.startTicks, DeadlineNanos: deadline,
		},
	}
}

// persist writes the record. It does not sync: the record only has to survive
// the helper process, and a new boot ends the command anyway.
func (r *execRecord) persist() {
	if r == nil {
		return
	}
	data, err := json.Marshal(r.data)
	if err == nil {
		path := r.base + execPhaseArmed.suffix()
		err = writeStateFile(path, data, atomicfile.Options{Perm: 0o600, TempPath: path + ".tmp"})
	}
	if err != nil {
		r.logger.Warn("exec timeout is not recorded; a helper restart does not enforce it", "error", sanitizedError(pathFree(err)))
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.persisted = true
	// The timeout fired, or the command ended, during the write.
	if r.phase == execPhaseTerminating {
		r.rename()
	}
	if r.removed {
		r.unlink()
	}
}

// terminating records that the timeout fired.
func (r *execRecord) terminating() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.phase == execPhaseTerminating {
		return
	}
	r.phase = execPhaseTerminating
	if r.persisted {
		r.rename()
	}
}

// remove retires the record of a command that needs no enforcement.
func (r *execRecord) remove() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.removed = true
	if r.persisted {
		r.unlink()
	}
}

// rename and unlink run with r.mu held. The logger may block, so they report
// from another goroutine.
func (r *execRecord) rename() {
	if err := os.Rename(r.base+execPhaseArmed.suffix(), r.base+execPhaseTerminating.suffix()); err != nil {
		go r.logger.Warn("record exec timeout termination failed", "error", sanitizedError(pathFree(err)))
	}
}

func (r *execRecord) unlink() {
	if err := os.Remove(r.base + r.phase.suffix()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		go r.logger.Warn("remove exec timeout record failed", "error", sanitizedError(pathFree(err)))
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
		records = append(records, &execRecord{
			base: strings.TrimSuffix(path, phase.suffix()), data: data, phase: phase, persisted: true,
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
