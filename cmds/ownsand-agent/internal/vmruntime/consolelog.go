// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// ConsoleLogLimit is the cap of a console log file in bytes: the
// first 1 MiB of the guest console output is kept and the rest is discarded.
// The guest controls this output, so a file without a cap would let a guest
// fill the host disk for the life of its sandbox.
const ConsoleLogLimit int64 = 1 << 20

// logWriteCancelTimeout is how long Close waits for a canceled file write to
// return. Only Windows cancels writes.
const logWriteCancelTimeout = time.Second

// errLogWriteStalled is returned by Close when a canceled file write did not
// end, so the file stays open until the file system returns that write.
var errLogWriteStalled = errors.New("vmruntime: the log write did not end; the file closes when it returns")

// ConsoleLogKind names the file that a CappedLog writes. It selects the
// wording of the structured log events, so each runtime keeps its own
// stable messages.
type ConsoleLogKind int

const (
	// ConsoleLogKindUnspecified is the zero value; OpenCappedLog rejects it.
	ConsoleLogKindUnspecified ConsoleLogKind = iota
	// ConsoleLogKindFirecracker is firecracker.log: the stdout and stderr of
	// a firecracker process, which include the guest serial console.
	ConsoleLogKindFirecracker
	// ConsoleLogKindConsole is console.log: the COM1 output of a Hyper-V
	// guest, or the virtio console of a Virtualization.framework Linux
	// guest.
	ConsoleLogKindConsole
)

// subject is the noun that the log events of the kind use.
func (k ConsoleLogKind) subject() string {
	switch k {
	case ConsoleLogKindFirecracker:
		return "firecracker log"
	default:
		return "console log"
	}
}

// valid reports whether k is a defined, specified kind.
func (k ConsoleLogKind) valid() bool {
	return k == ConsoleLogKindFirecracker || k == ConsoleLogKindConsole
}

// capWarnedPaths records the log files whose writer already logged the cap
// event. A memory-state restore that falls back to a cold boot (and each
// re-dial of the Hyper-V console pipe) opens the same file again with a new
// CappedLog, which would otherwise log the cap event a second time for one
// file. The state is process-wide because the runtimes open the log from
// separate launches without a shared per-sandbox owner. An entry only holds
// while the file stays at the cap: OpenCappedLog drops it when it finds the
// file below the cap (for example a recreated VM directory), so a stale
// entry never hides the event of a new file. A restart of the agent process
// forgets the entries and may log the event once more.
var capWarnedPaths = struct {
	sync.Mutex
	paths map[string]struct{}
}{paths: map[string]struct{}{}}

// capWarnedKey returns the registry key of the log file at path.
func capWarnedKey(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return filepath.Clean(path)
}

// ForgetCappedLog drops the cap-event entry of the log file at path. A caller
// uses it after the file was permanently removed (the sandbox was deleted, or
// a failed create removed its directory) and after every writer of the file
// was closed, so that a retired path does not keep an entry for the life of
// the process. A writer that is closed never adds its entry again. Call it
// only when the removal succeeded: a file that stays in place keeps its entry,
// so a later opening of it does not log the cap event a second time. A log
// recreated at the same path can then log its own cap event. Forgetting a path
// without an entry does nothing, and other paths keep their entries.
func ForgetCappedLog(path string) {
	key := capWarnedKey(path)
	capWarnedPaths.Lock()
	delete(capWarnedPaths.paths, key)
	capWarnedPaths.Unlock()
	logBudgets.Lock()
	delete(logBudgets.byPath, key)
	logBudgets.Unlock()
}

// fileWriter is the part of logFileWriter that a CappedLog uses. It is an
// interface only so that tests can stall a regular-file write.
type fileWriter interface {
	write(f *os.File, p []byte) (int, error)
	stop(wait time.Duration) (canceled, ended bool)
}

// logBudget is the byte budget that every opening of one log file shares. A
// writer reserves the bytes it is about to write here before the file write,
// so a write that is still in flight when its writer closes (a stalled disk
// or file system lets it complete later, even after the file descriptor was
// closed) stays counted for the next opening. Without the shared reservation
// the next opening would count only the bytes that the file already shows and
// could spend the same headroom again.
type logBudget struct {
	mu sync.Mutex
	// reserved is the number of bytes that the writers of this process put in
	// the file or that their in-flight writes may still put in it, plus the
	// bytes that the file held when it was opened.
	reserved int64
	// inflight is the number of file writes that were reserved and did not
	// return yet.
	inflight int
}

// logBudgets holds the budget of each log file that was opened, by registry
// key. The state is process-wide for the same reason as capWarnedPaths: the
// runtimes open the log from separate launches without a shared per-sandbox
// owner. An entry is dropped by ForgetCappedLog.
var logBudgets = struct {
	sync.Mutex
	byPath map[string]*logBudget
}{byPath: map[string]*logBudget{}}

// budgetOf returns the budget of the file at key, creating it when the file
// has none yet.
func budgetOf(key string) *logBudget {
	logBudgets.Lock()
	defer logBudgets.Unlock()
	b := logBudgets.byPath[key]
	if b == nil {
		b = &logBudget{}
		logBudgets.byPath[key] = b
	}
	return b
}

// align aligns the budget with the file that was just opened and returns the
// resulting reservation. It samples the size of f under the budget lock. A
// write holds the lock when it settles its reservation, and its bytes are in
// the file before that, so with no write in flight the sampled size contains
// every write that returned: it is exact, and it also drops a stale
// reservation of a file that was removed and recreated without
// ForgetCappedLog. A sample taken before the lock could miss a write that
// settled in between and would erase its reservation. With a write in flight,
// the reservation is kept, because the bytes of that write are not in the size
// yet.
func (b *logBudget) align(f *os.File) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if size := st.Size(); b.inflight == 0 || size > b.reserved {
		b.reserved = size
	}
	return b.reserved, nil
}

// CappedLog is a writer that keeps the first limit bytes that a log file
// receives over all of its openings (a memory-state restore that falls back
// to a cold boot starts a second Firecracker process or a second VM, and the
// Hyper-V runtime re-dials the console pipe) and consumes and discards everything
// after that, so the producer never blocks on a full pipe and never sees a
// write error. It is safe for concurrent writers. It never logs the console
// content.
//
// The openings of one file share one byte budget that counts the bytes of
// writes that are still in flight (see logBudget), so a stalled write of an
// earlier opening that returns after a later opening wrote cannot take the
// file above the cap.
//
// A write to the file itself can stall (for example on a failing disk or a
// hung network file system), and only that write blocks: Close never waits
// for it without a bound, so a caller that stopped its producer can close the
// log and go on. Close does not wait for a stalled log sink of a Write either.
// On Windows, Close also cancels the stalled write, so the
// writer returns and the file handle is released.
type CappedLog struct {
	logger    *slog.Logger
	sandboxID string
	subject   string
	key       string // registry key of the file in capWarnedPaths

	// writeMu orders the writers: a Write holds it across its file write, so
	// the bytes of two Writes never interleave. Close never takes it, which
	// is why a stalled file write cannot block Close.
	writeMu sync.Mutex
	// file performs the writes to f, so that Close can end a stalled one.
	file fileWriter

	// mu guards the fields below and is never held across a file write or a
	// log call.
	mu     sync.Mutex
	f      *os.File
	limit  int64
	budget *logBudget // bytes of the file, shared with every opening of it
	capped bool       // the cap event was logged, by this writer or an earlier one for the file
	failed bool       // a write failure was logged; the file is not written again
	closed bool
}

// OpenCappedLog opens (creating it when needed) the log file at path for
// appending and sets its mode to 0600, also when the file already existed
// with wider permissions (for example one that an older agent version
// created). A file that is already larger than limit, for
// example written by an agent version without a cap, is truncated to limit.
// kind selects the wording of the log events.
func OpenCappedLog(path string, limit int64, logger *slog.Logger, sandboxID string, kind ConsoleLogKind) (*CappedLog, error) {
	if !kind.valid() {
		return nil, fmt.Errorf("vmruntime: unsupported console log kind %d", int(kind))
	}
	subject := kind.subject()
	// Trim an oversized file before opening it for append. On Windows, Go opens
	// O_APPEND handles with append-only access, which cannot truncate the
	// file, so the trim must not go through the handle that is kept for
	// writing.
	trimmedFrom := int64(-1)
	if st, err := os.Stat(path); err == nil && st.Size() > limit {
		if err := os.Truncate(path, limit); err != nil {
			return nil, fmt.Errorf("vmruntime: trim %s: %w", filepath.Base(path), err)
		}
		trimmedFrom = st.Size()
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	// The mode argument of OpenFile applies only when the call creates the
	// file, so an existing log keeps its bits. Set the mode on the open handle,
	// not on the path, so a path that was swapped for another file is not
	// followed. Windows has no owner-only mode bits: Chmod there only toggles
	// the read-only attribute, and the append-only handle may lack the right
	// to set attributes, so the call is skipped there.
	if runtime.GOOS != "windows" {
		if err := f.Chmod(0o600); err != nil {
			f.Close()
			return nil, fmt.Errorf("vmruntime: set the mode of %s: %w", filepath.Base(path), err)
		}
	}
	// The cap event is logged once per file over all openings: an earlier
	// writer that reached the cap leaves the file at the limit and its entry
	// in the registry. A file below the cap cannot have reached it, so a stale
	// entry is dropped.
	key := capWarnedKey(path)
	budget := budgetOf(key)
	reserved, err := budget.align(f)
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("vmruntime: stat %s: %w", filepath.Base(path), err)
	}
	if trimmedFrom >= 0 {
		logger.Warn("oversized "+subject+" trimmed to the cap", "sandbox_id", sandboxID, "size_bytes", trimmedFrom, "limit_bytes", limit)
	}
	capped := false
	capWarnedPaths.Lock()
	if reserved < limit {
		delete(capWarnedPaths.paths, key)
	} else {
		_, capped = capWarnedPaths.paths[key]
	}
	capWarnedPaths.Unlock()
	return &CappedLog{logger: logger, sandboxID: sandboxID, subject: subject, key: key, f: f, file: &logFileWriter{}, limit: limit, budget: budget, capped: capped}, nil
}

// NewCappedLog returns a CappedLog over f, which the log owns and closes. It
// counts the cap from zero and, unlike OpenCappedLog, neither trims nor
// inspects f. Tests use it to supply a destination whose write stalls.
func NewCappedLog(f *os.File, limit int64, logger *slog.Logger, sandboxID string, kind ConsoleLogKind) (*CappedLog, error) {
	if !kind.valid() {
		return nil, fmt.Errorf("vmruntime: unsupported console log kind %d", int(kind))
	}
	return &CappedLog{logger: logger, sandboxID: sandboxID, subject: kind.subject(), key: capWarnedKey(f.Name()), f: f, file: &logFileWriter{}, limit: limit, budget: &logBudget{}}, nil
}

// Write keeps the part of p that fits below the cap and drops the rest. It
// always reports len(p) consumed bytes and no error, also after Close. The
// file write runs outside the state lock, so Close can end the log while a
// write is stalled; that write then ends with the file's closed error, which
// is not a failure of the file and is not logged.
func (c *CappedLog) Write(p []byte) (int, error) {
	return c.WriteUnless(p, nil)
}

// WriteUnless is Write with a gate that cannot be raced. canceled runs after
// the write holds its place in the write order and before the write counts or
// writes any byte. When canceled reports true, WriteUnless consumes p, writes
// nothing and leaves the cap unchanged. A nil canceled never cancels.
//
// A producer that gives up its output (for example a console drain that was
// detached) uses it so that a write which is still waiting behind another
// write cannot reach the file later, after the producer detached, and cannot
// use up the cap of a later producer. canceled must not block or call into
// the log: it runs while the write order is held. A write that already passed
// the gate is not canceled.
func (c *CappedLog) WriteUnless(p []byte, canceled func() bool) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if canceled != nil && canceled() {
		return len(p), nil
	}

	c.mu.Lock()
	skip := c.failed || c.closed
	c.mu.Unlock()

	// Reserve the bytes before the file write and give back what the write did
	// not put in the file. The reservation, not the file size, is the count:
	// a write of an earlier opening that did not return yet is still in it.
	c.budget.mu.Lock()
	keep := c.limit - c.budget.reserved
	if keep < 0 {
		keep = 0
	}
	if keep > int64(len(p)) {
		keep = int64(len(p))
	}
	writeFile := keep > 0 && !skip
	if writeFile {
		c.budget.reserved += keep
		c.budget.inflight++
	}
	c.budget.mu.Unlock()

	var n int
	var err error
	if writeFile {
		n, err = c.file.write(c.f, p[:keep])
		c.budget.mu.Lock()
		c.budget.reserved -= keep - int64(n)
		c.budget.inflight--
		c.budget.mu.Unlock()
	}

	// Decide what to log under the lock and log after it. A log sink can
	// stall, and Close must not wait for one.
	c.mu.Lock()
	writeFailed := err != nil && !c.closed
	if writeFailed {
		c.failed = true
	}
	capReached := !c.failed && !c.closed && int64(len(p)) > keep && !c.capped
	if capReached {
		c.capped = true
		capWarnedPaths.Lock()
		capWarnedPaths.paths[c.key] = struct{}{}
		capWarnedPaths.Unlock()
	}
	c.mu.Unlock()
	if writeFailed {
		c.logger.Warn(c.subject+" write failed; discarding further output", "sandbox_id", c.sandboxID, "error", err)
	}
	if capReached {
		c.logger.Warn(c.subject+" reached the cap; discarding further output", "sandbox_id", c.sandboxID, "limit_bytes", c.limit)
	}
	return len(p), nil
}

// Close closes the file. Call it after the producer ended, so the copy of
// its output ended, or to end a copy that is stuck in a stalled file write.
// Close does not wait for such a write without a bound:
//   - on Windows it cancels the write, which then returns, and closes the file;
//     when the canceled write does not return within logWriteCancelTimeout,
//     Close returns an error and the file closes when the write returns;
//   - elsewhere it returns at once and the stalled write ends when the file
//     system returns it.
//
// A later Write still consumes its bytes and discards them.
func (c *CappedLog) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	// Set before the cancel, so the canceled write is not logged as a failure.
	c.closed = true
	c.mu.Unlock()

	canceled, ended := c.file.stop(logWriteCancelTimeout)
	if !ended {
		// On Windows, closing the file waits for the write, so it must not run
		// on the caller.
		go func() { _ = c.f.Close() }()
		return errLogWriteStalled
	}
	if canceled {
		c.logger.Warn(c.subject+" write canceled to close the log", "sandbox_id", c.sandboxID)
	}
	return c.f.Close()
}
