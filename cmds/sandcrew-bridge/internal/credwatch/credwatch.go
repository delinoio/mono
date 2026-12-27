// SPDX-License-Identifier: Apache-2.0

// Package credwatch detects changes of a credential file (the Codex
// `auth.json`), which the agent rewrites when it refreshes its token. It
// compares the SHA-256 of the content and never exposes the content. It
// checks the file after notifications settle and at a fixed interval.
// The owning contract is
// docs/cmds-sandcrew-bridge-foundation.md#credential-updates.
package credwatch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Interval is the check interval. The interval check also finds changes
// whose notification was lost or that the file system does not report.
const Interval = 10 * time.Second

// ErrIncomplete reports changed content that is not a complete JSON object.
var ErrIncomplete = errors.New("credwatch: the credential content is not a complete JSON object")

// Debounce is the quiet time after the last notification before the
// check. The agent writes the file with a truncation and one or more
// writes; a check between them would see a partial content.
const Debounce = 200 * time.Millisecond

type state struct {
	exists bool
	digest [sha256.Size]byte
}

// Watcher watches one file.
type Watcher struct {
	path     string
	interval time.Duration
	debounce time.Duration
	// mu guards last and revision and orders every read with the update that
	// follows it, so Check can run while Run is active without a stale read
	// replacing a newer recorded state. The Change handler runs outside mu.
	mu       sync.Mutex
	last     state
	revision uint64
	// failing is true from the first failed check of an uninterrupted
	// failing period until a check succeeds. Run reports only the first
	// failure of the period to Handlers.Error, and CheckFinal tells its caller
	// whether the period was reported already.
	failing bool
	// started is a test hook. It is called once, after the first check
	// finished and the notification watch is registered (or unavailable).
	// Production code leaves it nil.
	started func()
	// open opens the file after the type check. It is openFile; tests replace
	// or wrap it to inject a failure or a changed path between the stat and
	// the open.
	open func(string) (*os.File, error)
}

// New returns a watcher of path and records its current state, so only
// later changes count.
func New(path string, interval time.Duration) (*Watcher, error) {
	return newWatcher(path, interval, nil)
}

// newWatcher is New with the open hook, which tests use to act on the
// initial check. A nil open selects openFile.
func newWatcher(path string, interval time.Duration, open func(string) (*os.File, error)) (*Watcher, error) {
	if interval <= 0 {
		interval = Interval
	}
	if open == nil {
		open = openFile
	}
	w := &Watcher{path: path, interval: interval, debounce: Debounce, open: open}
	current, err := w.read()
	if err != nil {
		return nil, err
	}
	w.last = current
	return w, nil
}

// Check reads the file and reports whether its content changed since the
// last check, with the new revision. A changed modification time with the
// same content is not a change. A deleted file is not a change either; its
// next content is compared with the last content.
//
// Check is safe to call while Run is active. A caller that must publish the
// result in order with the Change handler stops Run first (cancels its
// context and waits for it to return), then calls Check. Run discards a
// change that it finds after its context ended without recording it, so
// the next Check reports that change.
func (w *Watcher) Check() (changed bool, revision uint64, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	current, err := w.read()
	if err != nil {
		return false, w.revision, err
	}
	w.failing = false
	changed = w.record(current)
	return changed, w.revision, nil
}

// ReadFailure is the error that CheckFinal returns when it cannot read the
// file. It carries no file content.
type ReadFailure struct {
	// Err is the read error.
	Err error
	// Reported is true when the failing period that this check belongs to was
	// reported already, by Run through Handlers.Error or by an earlier
	// CheckFinal. The caller reports the failure only when it is false.
	Reported bool
}

func (e *ReadFailure) Error() string { return e.Err.Error() }

func (e *ReadFailure) Unwrap() error { return e.Err }

// CheckFinal is Check for the last check, after the writer of the file ended.
// Nothing completes an interrupted write then, so changed content that is not
// a complete JSON object is no change: CheckFinal records nothing and returns
// ErrIncomplete. It validates the same bytes that it compares. Callers stop
// Run first, as for Check.
//
// A read failure returns a *ReadFailure. CheckFinal reports no failure to
// Handlers.Error: the caller does it when ReadFailure.Reported is false, so an
// uninterrupted failing period produces one report in total. A successful
// read, also of a missing or incomplete file, ends the failing period.
func (w *Watcher) CheckFinal() (changed bool, revision uint64, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var content bytes.Buffer
	current, err := w.readInto(&content)
	if err != nil {
		failure := &ReadFailure{Err: err, Reported: w.failing}
		w.failing = true
		return false, w.revision, failure
	}
	w.failing = false
	if w.hasChange(current) && !completeObject(content.Bytes()) {
		return false, w.revision, ErrIncomplete
	}
	changed = w.record(current)
	return changed, w.revision, nil
}

// completeObject reports whether data is one whole JSON object.
func completeObject(data []byte) bool {
	start := bytes.TrimLeft(data, " \t\r\n")
	return len(start) > 0 && start[0] == '{' && json.Valid(data)
}

func (w *Watcher) hasChange(current state) bool {
	return current.exists && (!w.last.exists || current.digest != w.last.digest)
}

func (w *Watcher) record(current state) bool {
	if !w.hasChange(current) {
		return false
	}
	w.last = current
	w.revision++
	return true
}

// Handlers receive the results of Run.
type Handlers struct {
	// Change is called for each content change with the new revision.
	Change func(revision uint64)
	// Error is called once for the first failed check. Later errors are
	// ignored until a check succeeds again.
	Error func(error)
	// PollingOnly, when set, is called when file system notifications are
	// not available. Run then checks only at the interval.
	PollingOnly func(error)
}

// Run checks the file at once, then after notifications and at the
// interval until ctx ends. The first check finds a change since New.
func (w *Watcher) Run(ctx context.Context, handlers Handlers) {
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	var events <-chan fsnotify.Event
	var notifyErrors <-chan error
	if watcher, err := w.notify(); err != nil {
		if handlers.PollingOnly != nil {
			handlers.PollingOnly(err)
		}
	} else {
		defer watcher.Close()
		events, notifyErrors = watcher.Events, watcher.Errors
	}

	w.run(ctx, handlers, ticker.C, events, notifyErrors, w.read)
}

func (w *Watcher) run(ctx context.Context, handlers Handlers, ticks <-chan time.Time, events <-chan fsnotify.Event, notifyErrors <-chan error, read func() (state, error)) {
	settle := time.NewTimer(w.debounce)
	settle.Stop()
	defer settle.Stop()
	var settling <-chan time.Time
	restartSettling := func() {
		settle.Reset(w.debounce)
		settling = settle.C
	}

	name := filepath.Base(w.path)
	matches := func(event fsnotify.Event, ok bool) bool {
		if !ok {
			events = nil
		}
		return ok && filepath.Base(event.Name) == name
	}
	notificationLost := func(ok bool) bool {
		if !ok {
			notifyErrors = nil
		}
		// An error (for example a full queue) can hide a change.
		return ok
	}
	notificationPending := func() bool {
		for {
			select {
			case <-ctx.Done():
				return false
			case event, ok := <-events:
				if matches(event, ok) {
					return true
				}
			case _, ok := <-notifyErrors:
				if notificationLost(ok) {
					return true
				}
			default:
				return false
			}
		}
	}

	// evaluate reads and records under mu and returns the handler call to
	// make after mu is released, or nil.
	evaluate := func(settled bool) func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		current, err := read()
		// A notification can arrive while the file is being read. Discard
		// the candidate before it can change the recorded digest or revision.
		if notificationPending() {
			restartSettling()
			return nil
		}
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			if !w.failing {
				w.failing = true
				return func() { handlers.Error(err) }
			}
			return nil
		}
		w.failing = false
		// A scan can see a write before its notification arrives. Confirm
		// the change after the quiet period when notifications are active.
		if !settled && events != nil && w.hasChange(current) {
			restartSettling()
			return nil
		}
		if w.record(current) {
			revision := w.revision
			return func() { handlers.Change(revision) }
		}
		return nil
	}
	check := func(settled bool) {
		if call := evaluate(settled); call != nil {
			call()
		}
	}
	check(false)
	if w.started != nil {
		w.started()
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			if settling == nil {
				check(false)
			}
		case <-settling:
			settling = nil
			check(true)
		case event, ok := <-events:
			if matches(event, ok) {
				restartSettling()
			}
		case _, ok := <-notifyErrors:
			if notificationLost(ok) {
				restartSettling()
			}
		}
	}
}

// notify watches the directory of the file, so a file that the agent
// replaces with a rename stays watched.
func (w *Watcher) notify() (*fsnotify.Watcher, error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	if err := watcher.Add(filepath.Dir(w.path)); err != nil {
		watcher.Close()
		return nil, err
	}
	return watcher, nil
}

var errNotRegular = errors.New("credwatch: the credential path is not a regular file")

// read returns the state of the file. It hashes the content at every
// check: the file is small, and the modification time can stay the same
// after a quick rewrite with the same size (on Windows, for example), so
// the time and the size cannot show a change.
func (w *Watcher) read() (state, error) { return w.readInto(io.Discard) }

// readInto is read that also copies the hashed content to content.
func (w *Watcher) readInto(content io.Writer) (state, error) {
	info, err := os.Stat(w.path)
	if errors.Is(err, os.ErrNotExist) {
		return state{}, nil
	}
	if err != nil {
		return state{}, err
	}
	// A named pipe or a device would block the open or io.Copy without a
	// context, which holds the start path or the stop of the bridge. Stat
	// follows symlinks, so a link to a regular file stays valid.
	if !info.Mode().IsRegular() {
		return state{}, errNotRegular
	}
	current := state{exists: true}
	f, err := w.open(w.path)
	if errors.Is(err, os.ErrNotExist) {
		// The file was deleted between the stat and the open. This is the
		// absent state, as when the stat reports it.
		return state{}, nil
	}
	if err != nil {
		return state{}, err
	}
	defer f.Close()
	// The path can change between the stat and the open, so check the type
	// of the opened file before reading it.
	info, err = f.Stat()
	if err != nil {
		return state{}, err
	}
	if !info.Mode().IsRegular() {
		return state{}, errNotRegular
	}
	hash := sha256.New()
	if _, err := io.Copy(io.MultiWriter(hash, content), f); err != nil {
		return state{}, err
	}
	copy(current.digest[:], hash.Sum(nil))
	return current, nil
}
