// SPDX-License-Identifier: Apache-2.0

// Package eventlog writes bridge events: each event except
// credential_update is appended to the guest event log `events.jsonl` as
// one line of protobuf JSON and then written to stdout as the same line.
// The owning contract is docs/cmds-sandcrew-bridge-foundation.md#event-log.
package eventlog

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// ErrWriteFailed is returned when an append fails after retries or its
// required sync fails. The log accepts no further events.
var ErrWriteFailed = errors.New("eventlog: event log write failed")

// ErrEncode is returned when an event cannot be encoded, for example because
// a string field holds invalid UTF-8. The log is unchanged and stays usable.
var ErrEncode = errors.New("eventlog: event could not be encoded")

// MaxLineBytes is the largest encoded event line, including its newline. It
// is the line limit of the collector in servers/sandcrew-api, so every line
// that the log holds is also a line that the collector reads on stdout and
// on replay. A line of exactly MaxLineBytes is valid.
const MaxLineBytes = 4 << 20

// ErrLineTooLong is returned when the encoded line of an event is longer than
// MaxLineBytes. The log is unchanged and stays usable: the event received no
// durable sequence, so the caller can bound the event (see BoundedClone) and
// append it again. Use errors.As with *LineTooLongError for the size.
var ErrLineTooLong = errors.New("eventlog: event line is longer than the line limit")

// LineTooLongError reports the size of an oversize line. It matches
// ErrLineTooLong and carries no event content.
type LineTooLongError struct {
	// Bytes is the length of the encoded line, including its newline.
	Bytes int
}

func (e *LineTooLongError) Error() string {
	return fmt.Sprintf("%v: %d bytes, limit %d bytes", ErrLineTooLong, e.Bytes, MaxLineBytes)
}

// Is makes errors.Is(err, ErrLineTooLong) true.
func (e *LineTooLongError) Is(target error) bool { return target == ErrLineTooLong }

// appendRetries is the number of retries of a failed append.
const appendRetries = 3

// SyncInterval is the interval of fsync while lines were written.
const SyncInterval = 5 * time.Second

// DefaultStdoutGrace is the default of Options.StdoutGrace: enough for a
// reader that is alive to take the last lines, short enough to keep a
// shutdown prompt when nobody reads stdout.
const DefaultStdoutGrace = 500 * time.Millisecond

// File is the append-only log file.
type File interface {
	io.Writer
	Sync() error
	Close() error
}

// Options configure a Log.
type Options struct {
	// Stdout receives every line. Write errors are logged and ignored:
	// the control plane recovers missed events from the log file.
	Stdout io.Writer
	// Context signals the shutdown of the bridge. A stdout write that is
	// still blocked StdoutGrace after Context ends is abandoned together
	// with every later stdout line, so a full pipe that nobody reads cannot
	// hold the shutdown. The log file keeps every event, and a blocked
	// stdout never holds Sync or Close. Defaults to a context that never
	// ends: a blocked stdout then holds the writer, as backpressure.
	Context context.Context
	// StdoutGrace is the time that a stdout write may take after Context
	// ended (or after Close) before it is abandoned. The diagnostic of a
	// failed append gets this time from its start, also while Context is
	// live. Defaults to DefaultStdoutGrace.
	StdoutGrace time.Duration
	Logger      *slog.Logger
	// Now returns the event time. Defaults to time.Now.
	Now func() time.Time
	// OpenFile opens the log for appending. Defaults to os.OpenFile with
	// O_APPEND.
	OpenFile func(path string) (File, error)
	// SyncParent syncs the directory containing the log file at path.
	// Defaults to SyncParentDirectory. Tests can record or fail this sync.
	SyncParent func(path string) error
	// RetryDelay is the delay between append retries. Defaults to 100ms.
	RetryDelay time.Duration
}

// stdoutWait selects how long writeStdout waits for a stdout write.
type stdoutWait int

const (
	// stdoutWaitUntilShutdown applies backpressure: the write may take as long
	// as the reader needs until the bridge shuts down (Options.Context ends)
	// or the log closes. The wait is then bounded by Options.StdoutGrace.
	stdoutWaitUntilShutdown stdoutWait = iota
	// stdoutWaitBounded applies Options.StdoutGrace from the start of the
	// write. It is used after the log failed: the bridge must not wait for a
	// stdout reader to start the shutdown that the failure requires.
	stdoutWaitBounded
)

// stdoutLine is one line for stdout, prepared while mu was held.
type stdoutLine struct {
	data []byte
	wait stdoutWait
	// logEndOffset is the log end offset at the time of the line, for logs.
	logEndOffset uint64
}

// Log is the event writer of one bridge process.
//
// Two locks keep file durability independent of stdout backpressure. Lock
// order: outMu, then mu. A method that holds only mu never waits for stdout.
//
//   - outMu orders stdout output. Append and WriteStdoutOnly hold it from the
//     start of the log write until the stdout write is done or abandoned, so
//     stdout lines keep the order of the log and a line reaches stdout after
//     it reached the log file.
//   - mu guards the file, the sequence, the offset and the state flags. Append
//     releases it before stdout. Sync and Close take mu alone, so the
//     periodic sync is never held by a stdout reader.
type Log struct {
	opts Options
	path string

	outMu sync.Mutex
	// stdoutAbandoned is guarded by outMu.
	stdoutAbandoned bool

	mu       sync.Mutex
	file     File
	sequence uint64
	offset   uint64
	inputs   map[string]struct{}
	accepted map[string]struct{}
	dirty    bool
	// parentSynced tracks the directory entry across file syncs. An
	// existing pathname could have survived an earlier failed parent sync.
	parentSynced bool
	failed       bool
	sealed       bool // local to this bridge process
	closed       bool // the file is closed
	closeErr     error

	// stdoutLines hands lines to the goroutine that writes stdout, so a write
	// that never returns can be abandoned at shutdown. At most one line is in
	// flight: writeStdout waits for stdoutDone, or abandons the writer.
	// stdoutQuit ends the goroutine when Close closes it.
	stdoutLines chan []byte
	stdoutDone  chan error
	stdoutQuit  chan struct{}
}

// Open opens or creates the log at path. It reads the existing lines to
// continue the sequence and to find the input IDs that the log already
// holds, so a restarted bridge never rewrites the log or repeats an input.
func Open(path string, opts Options) (*Log, error) {
	if opts.Stdout == nil {
		opts.Stdout = io.Discard
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Context == nil {
		opts.Context = context.Background()
	}
	if opts.StdoutGrace <= 0 {
		opts.StdoutGrace = DefaultStdoutGrace
	}
	if opts.OpenFile == nil {
		opts.OpenFile = func(path string) (File, error) {
			return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		}
	}
	if opts.SyncParent == nil {
		opts.SyncParent = SyncParentDirectory
	}
	if opts.RetryDelay == 0 {
		opts.RetryDelay = 100 * time.Millisecond
	}
	l := &Log{opts: opts, path: path, inputs: make(map[string]struct{}), accepted: make(map[string]struct{})}
	terminated, err := l.recover(path)
	if err != nil {
		return nil, err
	}
	file, err := opts.OpenFile(path)
	if err != nil {
		return nil, fmt.Errorf("eventlog: open: %w", err)
	}
	l.file = file
	if !terminated {
		// A crash left a last line without a newline: a partial event, or
		// a complete one whose newline is missing. Terminate it, so the next
		// event starts on its own line; the line stays as it is.
		opts.Logger.Warn("event log ends with a partial line", "log_end_offset", l.offset)
		if _, err := file.Write([]byte("\n")); err != nil {
			file.Close()
			return nil, fmt.Errorf("eventlog: terminate partial line: %w", err)
		}
		l.offset++
	}
	// The stdout writer starts after the last step that can fail: only Close
	// ends it, and a failed Open returns no Log to close.
	l.stdoutLines = make(chan []byte, 1)
	l.stdoutDone = make(chan error, 1)
	l.stdoutQuit = make(chan struct{})
	go l.writeStdoutLines(opts.Stdout, l.stdoutLines, l.stdoutDone, l.stdoutQuit)
	return l, nil
}

// recover reads the existing log. It reports whether the log is empty or
// ends with a newline.
func (l *Log) recover(path string) (bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("eventlog: read: %w", err)
	}
	defer f.Close()
	reader := bufio.NewReaderSize(f, 64<<10)
	unmarshal := protojson.UnmarshalOptions{DiscardUnknown: true}
	for {
		line, err := reader.ReadBytes('\n')
		l.offset += uint64(len(line))
		// The last line can lack its newline. When it still holds a
		// complete event, that event counts: Open adds the newline, so the
		// event stays in the log, and the next event must not reuse its
		// sequence or apply its input again.
		// err is nil only for a line that ends with a newline. Such a line
		// is a record even when it holds only whitespace, which does not
		// parse. The empty read at the end of the log is not a record.
		if len(bytes.TrimSpace(line)) > 0 || err == nil {
			var event sandcrewv1.BridgeEvent
			if unmarshal.Unmarshal(bytes.TrimSpace(line), &event) != nil {
				l.opts.Logger.Warn("event log line does not parse", "log_end_offset", l.offset)
			} else {
				l.sequence = max(l.sequence, event.GetSequence())
				l.rememberInput(&event)
			}
		}
		if errors.Is(err, io.EOF) {
			return len(line) == 0, nil
		}
		if err != nil {
			return false, fmt.Errorf("eventlog: read: %w", err)
		}
	}
}

func (l *Log) rememberInput(event *sandcrewv1.BridgeEvent) {
	switch e := event.GetEvent().(type) {
	case *sandcrewv1.BridgeEvent_InputAccepted:
		l.inputs[e.InputAccepted.GetInputId()] = struct{}{}
		l.accepted[e.InputAccepted.GetInputId()] = struct{}{}
	case *sandcrewv1.BridgeEvent_InputRejected:
		l.inputs[e.InputRejected.GetInputId()] = struct{}{}
	}
}

// HasInput reports whether the log holds an input_accepted or
// input_rejected event of id.
func (l *Log) HasInput(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, ok := l.inputs[id]
	return ok
}

// HasAcceptedInput reports whether the log holds an input_accepted event of
// id. A rejected input is not accepted.
func (l *Log) HasAcceptedInput(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, ok := l.accepted[id]
	return ok
}

// LastSequence returns the sequence of the last logged event.
func (l *Log) LastSequence() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sequence
}

// Append sets the sequence, the log end offset and the time of event,
// appends it to the log and writes it to stdout. A turn_ended event is
// synced to disk. After a failed append and its retries, Append writes a
// bridge_error EVENT_LOG_WRITE_FAILED to stdout, waits for it at most
// Options.StdoutGrace, also while Options.Context is live, and returns
// ErrWriteFailed. An event that cannot be encoded returns ErrEncode, and an
// event whose encoded line is longer than MaxLineBytes returns ErrLineTooLong
// (a *LineTooLongError). Both change no state of the log: the event gets no
// durable sequence and writes nothing.
// After agent_exited or Close, Append discards later events.
func (l *Log) Append(event *sandcrewv1.BridgeEvent) error {
	return l.append(event, false)
}

// AppendSynced works like Append and syncs the log, including its directory
// entry on the first sync, before writing event to stdout. A failed sync
// reports EVENT_LOG_WRITE_FAILED in place of event and returns ErrWriteFailed.
func (l *Log) AppendSynced(event *sandcrewv1.BridgeEvent) error {
	return l.append(event, true)
}

func (l *Log) append(event *sandcrewv1.BridgeEvent, syncBeforeStdout bool) error {
	l.outMu.Lock()
	defer l.outMu.Unlock()
	out, err := l.appendToFile(event, syncBeforeStdout)
	// The stdout write runs without mu, so a stdout reader that does not read
	// cannot hold Sync or Close. A failure diagnostic is in out, too.
	l.writeStdout(out)
	return err
}

// appendToFile writes event to the log file. It returns the line for stdout
// (the event line, or the failure diagnostic) and the error of Append.
func (l *Log) appendToFile(event *sandcrewv1.BridgeEvent, syncBeforeStdout bool) (stdoutLine, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.sealed {
		return stdoutLine{}, nil
	}
	if l.failed {
		return stdoutLine{}, ErrWriteFailed
	}
	event.Sequence = l.sequence + 1
	event.Time = timestamppb.New(l.opts.Now())
	// The offset depends on the line length, which depends on the offset.
	// Iterate until the encoded length is stable (at most a few rounds,
	// because the digits of the offset change rarely).
	var line []byte
	offset := l.offset
	for range 4 {
		event.LogEndOffset = offset
		var err error
		if line, err = encode(event); err != nil {
			return stdoutLine{}, fmt.Errorf("%w: %w", ErrEncode, err)
		}
		next := l.offset + uint64(len(line))
		if next == offset {
			break
		}
		offset = next
	}
	if event.LogEndOffset != l.offset+uint64(len(line)) {
		return stdoutLine{}, errors.New("eventlog: log end offset does not converge")
	}
	if len(line) > MaxLineBytes {
		return stdoutLine{}, &LineTooLongError{Bytes: len(line)}
	}
	if err := l.writeWithRetries(line); err != nil {
		l.opts.Logger.Error("event log write failed", "sequence", event.Sequence, "error", err)
		return l.failAppend()
	}
	l.dirty = true
	if syncBeforeStdout {
		if err := l.syncLocked(); err != nil {
			return l.failAppend()
		}
	}
	l.sequence = event.Sequence
	l.offset = event.LogEndOffset
	l.rememberInput(event)
	switch event.GetEvent().(type) {
	case *sandcrewv1.BridgeEvent_AgentExited:
		l.sealed = true
	case *sandcrewv1.BridgeEvent_TurnEnded:
		_ = l.syncLocked()
	}
	return stdoutLine{data: line, logEndOffset: l.offset}, nil
}

// failAppend stops appends and reports the previous log position on stdout.
// The caller holds mu.
func (l *Log) failAppend() (stdoutLine, error) {
	l.failed = true
	return stdoutLine{data: l.failureEvent(), wait: stdoutWaitBounded, logEndOffset: l.offset}, ErrWriteFailed
}

// WriteStdoutOnly writes event to stdout only, with the sequence and the
// log end offset of the last logged event. It is used for
// credential_update, which never enters the log. After agent_exited or
// Close, it discards later events. After a failed append, the write waits at
// most Options.StdoutGrace, so it cannot delay the shutdown that the failure
// starts.
func (l *Log) WriteStdoutOnly(event *sandcrewv1.BridgeEvent) error {
	l.outMu.Lock()
	defer l.outMu.Unlock()
	out, err := l.prepareStdoutOnly(event)
	if err != nil {
		return err
	}
	l.writeStdout(out)
	return nil
}

func (l *Log) prepareStdoutOnly(event *sandcrewv1.BridgeEvent) (stdoutLine, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.sealed {
		return stdoutLine{}, nil
	}
	event.Sequence = l.sequence
	event.LogEndOffset = l.offset
	event.Time = timestamppb.New(l.opts.Now())
	line, err := encode(event)
	if err != nil {
		return stdoutLine{}, fmt.Errorf("%w: %w", ErrEncode, err)
	}
	out := stdoutLine{data: line, logEndOffset: l.offset}
	if l.failed {
		out.wait = stdoutWaitBounded
	}
	return out, nil
}

// Sync flushes the log file to disk when lines were written since the last
// sync.
func (l *Log) Sync() {
	l.mu.Lock()
	defer l.mu.Unlock()
	_ = l.syncLocked()
}

// RunSyncer syncs the log every SyncInterval until ctx ends.
func (l *Log) RunSyncer(ctx context.Context) {
	ticker := time.NewTicker(SyncInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			l.Sync()
		}
	}
}

// Close syncs and closes the log file. It does not wait for stdout: a stdout
// write that is still waiting is bounded by Options.StdoutGrace from now on.
// A second Close returns the result of the first.
func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sealed = true
	if l.closed {
		return l.closeErr
	}
	_ = l.syncLocked()
	l.closed = true
	close(l.stdoutQuit)
	l.closeErr = l.file.Close()
	return l.closeErr
}

// syncLocked flushes lines that were written before. It also runs after a
// failed append: failed only stops new appends, and the earlier lines still
// need a best-effort flush. The caller holds mu, so every byte that the sync
// marks clean was written before it, and a closed file is never touched.
func (l *Log) syncLocked() error {
	if l.closed || !l.dirty {
		return nil
	}
	if err := l.file.Sync(); err != nil {
		l.opts.Logger.Warn("event log sync failed", "error", err)
		return err
	}
	if !l.parentSynced {
		if err := l.opts.SyncParent(l.path); err != nil {
			l.opts.Logger.Warn("event log parent directory sync failed", "error", err)
			return err
		}
		l.parentSynced = true
	}
	l.dirty = false
	return nil
}

func (l *Log) writeWithRetries(line []byte) error {
	var err error
	rest := line
	for attempt := 0; attempt <= appendRetries; attempt++ {
		if attempt > 0 {
			time.Sleep(l.opts.RetryDelay)
		}
		var n int
		n, err = l.file.Write(rest)
		// A partial write is continued, so the line is never repeated.
		rest = rest[n:]
		if err == nil && len(rest) == 0 {
			return nil
		}
		if err == nil {
			err = io.ErrShortWrite
		}
		l.opts.Logger.Warn("event log append failed", "attempt", attempt+1, "error", err)
	}
	return err
}

func (l *Log) failureEvent() []byte {
	event := &sandcrewv1.BridgeEvent{
		Sequence:     l.sequence,
		LogEndOffset: l.offset,
		Time:         timestamppb.New(l.opts.Now()),
		Event: &sandcrewv1.BridgeEvent_BridgeError{BridgeError: &sandcrewv1.BridgeError{
			Kind:    sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_EVENT_LOG_WRITE_FAILED,
			Message: fmt.Sprintf("the event log could not be appended after sequence %d", l.sequence),
		}},
	}
	line, err := encode(event)
	if err != nil {
		return nil
	}
	return line
}

// writeStdout writes out to stdout and waits for the write. It waits
// according to out.wait. With stdoutWaitUntilShutdown it waits without a
// limit while the bridge runs (backpressure); after the shutdown
// (Options.Context) or Close it waits at most Options.StdoutGrace. With
// stdoutWaitBounded it waits at most Options.StdoutGrace from the start. A
// write that is not done by then is abandoned together with every later
// stdout line. The caller holds outMu, so lines keep their order, and not mu.
func (l *Log) writeStdout(out stdoutLine) {
	if len(out.data) == 0 || l.stdoutAbandoned {
		return
	}
	select {
	case <-l.stdoutQuit:
		return
	default:
	}
	// The writer is idle here: an earlier line is either done or abandoned,
	// and an abandoned writer ends this method above.
	l.stdoutLines <- out.data
	if out.wait == stdoutWaitUntilShutdown {
		select {
		case err := <-l.stdoutDone:
			l.logStdoutError(err)
			return
		case <-l.opts.Context.Done():
		case <-l.stdoutQuit:
		}
	}
	timer := time.NewTimer(l.opts.StdoutGrace)
	defer timer.Stop()
	select {
	case err := <-l.stdoutDone:
		l.logStdoutError(err)
	case <-timer.C:
		l.stdoutAbandoned = true
		l.opts.Logger.Warn("stdout write is blocked; abandoning stdout",
			"grace", l.opts.StdoutGrace.String(), "log_end_offset", out.logEndOffset,
			"bounded_from_start", out.wait == stdoutWaitBounded)
	}
}

func (l *Log) logStdoutError(err error) {
	if err != nil {
		l.opts.Logger.Warn("stdout write failed", "error", err)
	}
}

// writeStdoutLines is the stdout writer goroutine. It ends when Close closes
// quit, after it wrote a line that is already queued. A write that never
// returns keeps it, and only it, until the process exits.
func (l *Log) writeStdoutLines(w io.Writer, lines <-chan []byte, done chan<- error, quit <-chan struct{}) {
	for {
		select {
		case line := <-lines:
			_, err := w.Write(line)
			done <- err
		case <-quit:
			for {
				select {
				case line := <-lines:
					_, err := w.Write(line)
					done <- err
				default:
					return
				}
			}
		}
	}
}

// encode returns event as one compact line of protobuf JSON with a newline.
// protojson adds random whitespace on purpose; Compact removes it, so the
// line is stable.
func encode(event *sandcrewv1.BridgeEvent) ([]byte, error) {
	data, err := protojson.Marshal(event)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, data); err != nil {
		return nil, err
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

// Decode parses one event line.
func Decode(line []byte) (*sandcrewv1.BridgeEvent, error) {
	var event sandcrewv1.BridgeEvent
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(bytes.TrimSpace(line), &event); err != nil {
		return nil, err
	}
	return &event, nil
}
