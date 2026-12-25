// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"bufio"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"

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
// cancel_turn dropped it from the queue. The file of an accepted prompt that
// is not consumed is delivered again by the next bridge process, without a
// second input_accepted.
//
// The ledger is the append-only file consumed.log of the state directory: one
// input ID per line, synced after each append. A line that is not a canonical
// UUID, for example the partial last line of a crash, is ignored.
type promptLedger struct {
	logger *slog.Logger
	path   string

	mu       sync.Mutex
	consumed map[string]struct{}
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

func openPromptLedger(path string, logger *slog.Logger) *promptLedger {
	l := &promptLedger{
		logger:   logger,
		path:     path,
		consumed: make(map[string]struct{}),
		inflight: make(map[string]struct{}),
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
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		id := strings.TrimSpace(scanner.Text())
		if parsed, err := uuidv7.Parse(id); err == nil && parsed.String() == id {
			l.consumed[id] = struct{}{}
		}
	}
	if err := scanner.Err(); err != nil {
		logger.Error("prompt ledger cannot be read; accepted prompts are not recovered", "error", err)
		l.unreadable = true
	}
	return l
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
	l.appendAndLogLocked(id)
}

func (l *promptLedger) appendAndLogLocked(line string) {
	if err := l.appendLocked(line); err != nil {
		if !l.writeFailed {
			l.logger.Error("prompt ledger append failed", "input_id", line, "error", err)
		}
		l.writeFailed = true
		return
	}
	l.writeFailed = false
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
	if l.file == nil {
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
	return l.file.Sync()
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
