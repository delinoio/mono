// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/eventlog"
	"github.com/delinoio/mono/go/uuidv7"
)

// promptLedger records which accepted prompts this bridge has finished with,
// so a restarted bridge can tell a prompt that was lost between its
// input_accepted event and its delivery from a prompt that was delivered.
//
// The event log cannot tell them apart: input_accepted is written before the
// effect. The inbox file of a prompt therefore stays until the prompt is
// consumed, and the ledger holds the IDs of the consumed prompts. A prompt is
// consumed when its session/prompt was written to the agent, or when
// an accepted cancel_turn covers it. The file of an accepted prompt that
// is not consumed is delivered again by the next bridge process, without a
// second input_accepted.
//
// The ledger is the append-only file consumed.log of the state directory,
// synced after each append. A line is one of:
//
//   - a canonical input ID: the prompt of that ID is consumed;
//   - "drop <cancel ID> <input ID>... end": the cancel_turn of the cancel ID
//     covers the active and queued prompts whose IDs follow. The bridge
//     writes it before the input_accepted of the cancel, so a crash after the
//     acceptance cannot cause recovery to deliver any of those prompts.
//     The record counts only when the event log holds the acceptance of the
//     cancel (see ApplyDrops).
//
// Any other line, for example the partial last line of a crash, is ignored.
// The "end" token makes a record without its full ID list count for nothing.
type promptLedger struct {
	logger     *slog.Logger
	path       string
	syncParent func(path string) error

	mu       sync.Mutex
	consumed map[string]struct{}
	// drops holds the drop records of the file that are not applied yet.
	drops []dropRecord
	// inflight holds the prompts that this process accepted or recovered and
	// has not consumed: a queued prompt, or a prompt whose write is pending.
	// The inbox scan leaves their files alone.
	inflight map[string]struct{}
	// unreadable is set when the file exists but cannot be read. Every input
	// then counts as consumed, which is the behavior without recovery: the
	// bridge never delivers a prompt twice because of a ledger it cannot read.
	unreadable bool
	file       *os.File
	// writeFailed stops the repeated warning of a failing append.
	writeFailed bool
}

// dropRecord is the "drop" line of a cancel_turn.
type dropRecord struct {
	cancelID string
	ids      []string
}

func canonicalID(id string) bool {
	parsed, err := uuidv7.Parse(id)
	return err == nil && parsed.String() == id
}

func parseDropRecord(fields []string) (dropRecord, bool) {
	// "drop", the cancel ID, at least one input ID and "end".
	if len(fields) < 4 || fields[0] != dropKeyword || fields[len(fields)-1] != dropEnd {
		return dropRecord{}, false
	}
	record := dropRecord{cancelID: fields[1], ids: fields[2 : len(fields)-1]}
	if !canonicalID(record.cancelID) {
		return dropRecord{}, false
	}
	for _, id := range record.ids {
		if !canonicalID(id) {
			return dropRecord{}, false
		}
	}
	return record, true
}

const (
	dropKeyword = "drop"
	dropEnd     = "end"
)

func openPromptLedger(path string, logger *slog.Logger) *promptLedger {
	l := &promptLedger{
		logger:     logger,
		path:       path,
		syncParent: eventlog.SyncParentDirectory,
		consumed:   make(map[string]struct{}),
		inflight:   make(map[string]struct{}),
	}
	f, err := os.Open(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return l
	case err != nil:
		logger.Error("prompt ledger cannot be read; accepted prompts are not recovered", "error", err)
		l.unreadable = true
		return l
	}
	defer f.Close()
	// A bufio.Scanner would stop at its token limit (64 KiB by default), and
	// a drop record of a cancel_turn with a long queue is longer: the queue
	// has no size limit. A Reader reads a line of any length, so a record
	// that the bridge wrote is always readable.
	reader := bufio.NewReader(f)
	for {
		line, err := reader.ReadString('\n')
		if line != "" {
			l.readLine(line)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			logger.Error("prompt ledger cannot be read; accepted prompts are not recovered", "error", err)
			l.unreadable = true
			break
		}
	}
	return l
}

// readLine reads one line of the file. Any line that is not a canonical input
// ID or a complete drop record is ignored.
func (l *promptLedger) readLine(line string) {
	fields := strings.Fields(line)
	switch {
	case len(fields) == 1 && canonicalID(fields[0]):
		l.consumed[fields[0]] = struct{}{}
	case len(fields) > 1:
		if record, ok := parseDropRecord(fields); ok {
			l.drops = append(l.drops, record)
		}
	}
}

// Consumed reports whether the prompt of id needs no delivery.
func (l *promptLedger) Consumed(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.unreadable {
		return true
	}
	_, ok := l.consumed[id]
	return ok
}

// Track marks the prompt of id as accepted and not consumed in this process.
func (l *promptLedger) Track(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.inflight[id] = struct{}{}
}

// Inflight reports whether this process holds the prompt of id.
func (l *promptLedger) Inflight(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, ok := l.inflight[id]
	return ok
}

// ApplyDrops marks the prompts of every drop record whose cancel_turn the
// event log accepted as consumed. A record of a cancel that the log does not
// hold is ignored: that cancel is handled again, and it drops nothing now.
func (l *promptLedger) ApplyDrops(accepted func(cancelID string) bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, record := range l.drops {
		if !accepted(record.cancelID) {
			continue
		}
		for _, id := range record.ids {
			l.consumed[id] = struct{}{}
		}
	}
	l.drops = nil
}

// RecordDrop reports whether it stored the prompts of cancelID in one synced
// append. The bridge can accept the cancel only after this succeeds.
func (l *promptLedger) RecordDrop(cancelID string, ids []string) bool {
	if len(ids) == 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.unreadable {
		return false
	}
	line := dropKeyword + " " + cancelID + " " + strings.Join(ids, " ") + " " + dropEnd
	return l.appendAndLogLocked(line, "cancel_id", cancelID)
}

// Consume records that the prompt of id needs no delivery and releases it.
// A failed append is logged: the process still treats the prompt as
// consumed, and only a restart of the bridge can then repeat the prompt, when
// the control plane writes its file again.
func (l *promptLedger) Consume(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.inflight, id)
	if _, ok := l.consumed[id]; ok || l.unreadable {
		return
	}
	l.consumed[id] = struct{}{}
	l.appendAndLogLocked(id, "input_id", id)
}

func (l *promptLedger) appendAndLogLocked(line, key, value string) bool {
	if err := l.appendLocked(line); err != nil {
		if !l.writeFailed {
			l.logger.Error("prompt ledger append failed", key, value, "error", err)
		}
		l.writeFailed = true
		return false
	}
	l.writeFailed = false
	return true
}

// appendLocked appends one line and syncs it. After a failure it closes the
// file, so that the next append opens it again and ends a partial line that
// the failed write left: the next record then starts on its own line instead
// of joining the fragment.
func (l *promptLedger) appendLocked(line string) (err error) {
	defer func() {
		if err != nil && l.file != nil {
			l.file.Close()
			l.file = nil
		}
	}()
	opening := l.file == nil
	if opening {
		f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		l.file = f
		// A crash or a failed write can leave a last line without its
		// newline. End it, so the next record starts on its own line.
		if info, err := f.Stat(); err == nil && info.Size() > 0 {
			if last, err := readLastByte(l.path, info.Size()); err == nil && last != '\n' {
				if _, err := f.WriteString("\n"); err != nil {
					return err
				}
			}
		}
	}
	if _, err := l.file.WriteString(line + "\n"); err != nil {
		return err
	}
	if err := l.file.Sync(); err != nil {
		return err
	}
	if opening {
		// An existing pathname is insufficient after a failed sync.
		// Sync it on the first append after each open.
		if err := l.syncParent(l.path); err != nil {
			return fmt.Errorf("sync prompt ledger parent directory: %w", err)
		}
	}
	return nil
}

func readLastByte(path string, size int64) (byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var b [1]byte
	if _, err := f.ReadAt(b[:], size-1); err != nil {
		return 0, err
	}
	return b[0], nil
}

// Close closes the ledger file.
func (l *promptLedger) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		l.file.Close()
		l.file = nil
	}
}
