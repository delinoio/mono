// SPDX-License-Identifier: Apache-2.0

// Package inbox reads the input files that the control plane writes into
// the bridge inbox directory. The owning contract is
// docs/cmds-sandcrew-bridge-foundation.md#inbox.
package inbox

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/delinoio/mono/go/uuidv7"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// MaxFileSize limits one inbox file.
const MaxFileSize = 1 << 20

// PollInterval is the interval at which the bridge looks for new files
// when file system notifications are not available.
const PollInterval = 250 * time.Millisecond

// FallbackPollInterval is the interval at which the bridge looks for new
// files while file system notifications work. It finds a file whose
// notification was lost, for example after a full notification queue.
const FallbackPollInterval = 2 * time.Second

// watchCheckInterval is the interval at which a notifier checks that the
// platform still holds its watch. See Notifier.run.
const watchCheckInterval = 250 * time.Millisecond

const fileSuffix = ".json"

// ErrMalformed marks content that was read and failed validation.
var ErrMalformed = errors.New("malformed inbox file")

// ErrUnauthenticated marks a control input without a valid signature.
var ErrUnauthenticated = errors.New("unauthenticated inbox file")

// ErrNotRegular marks an entry that was not a regular file when it was opened.
var ErrNotRegular = errors.New("inbox entry is not a regular file")

// Item is one inbox file.
type Item struct {
	InputID   string
	Path      string
	Signature string
}

// Inbox is the inbox directory.
type Inbox struct {
	dir string
}

// New returns the inbox at dir and creates the directory.
func New(dir string) (*Inbox, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("inbox: create: %w", err)
	}
	return &Inbox{dir: dir}, nil
}

// Dir returns the inbox directory.
func (i *Inbox) Dir() string { return i.dir }

// Notifier reports possible new files in the inbox directory.
type Notifier struct {
	watcher *fsnotify.Watcher
	dir     string
	c       chan struct{}
	lost    chan struct{}
	done    chan struct{}
}

// Notify starts file system notifications for the inbox directory. The
// caller closes the notifier. An error means that the platform or the file
// system gives no notifications; the caller then polls with PollInterval.
func (i *Inbox) Notify() (*Notifier, error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, fmt.Errorf("inbox: notifications: %w", err)
	}
	if err := watcher.Add(i.dir); err != nil {
		watcher.Close()
		return nil, fmt.Errorf("inbox: notifications: %w", err)
	}
	n := &Notifier{
		watcher: watcher,
		dir:     filepath.Clean(i.dir),
		c:       make(chan struct{}, 1),
		lost:    make(chan struct{}),
		done:    make(chan struct{}),
	}
	go n.run()
	return n, nil
}

// C receives a value after a file was created or written in the inbox.
// Values are merged: one value can stand for several files.
func (n *Notifier) C() <-chan struct{} { return n.c }

// Lost is closed when the notifier can no longer report files: the watched
// directory was removed or renamed, or the watcher ended. The platform drops
// the watch then, so the caller polls the directory and may start a new
// notifier with Inbox.Notify. Windows reports a removal, but a rename keeps
// the watch on the moved directory and gives no event; the caller's regular
// scan finds files in a recreated directory there.
func (n *Notifier) Lost() <-chan struct{} { return n.lost }

// Close stops the notifications.
func (n *Notifier) Close() error {
	err := n.watcher.Close()
	<-n.done
	return err
}

func (n *Notifier) run() {
	defer close(n.done)
	// A watcher that ends without a Close call has lost its watch. The
	// channel closes after Close too; the caller no longer reads it then.
	defer close(n.lost)
	// Workaround scope: macOS and the BSDs, where fsnotify uses kqueue.
	// When the watched directory is renamed while a write event of the same
	// directory is still unread, kqueue reports both in one event, and
	// fsnotify handles it as a write: it drops the watch and sends no
	// Rename or Remove event (fsnotify v1.10.1, backend_kqueue.go). No event
	// reports that loss, so the watch list is checked on a timer. Remove
	// this check when fsnotify reports the rename in that case.
	check := time.NewTicker(watchCheckInterval)
	defer check.Stop()
	for {
		select {
		case <-check.C:
			// Notify adds exactly one watch, so an empty list means that
			// the platform dropped it.
			if len(n.watcher.WatchList()) == 0 {
				n.signal()
				return
			}
		case event, ok := <-n.watcher.Events:
			if !ok {
				return
			}
			// The platform drops the watch of a removed or renamed
			// directory, so no later file in it is reported. Files can
			// already wait in the moved or recreated directory.
			if event.Has(fsnotify.Remove|fsnotify.Rename) && filepath.Clean(event.Name) == n.dir {
				n.signal()
				return
			}
			// WriteDevSessionFile renames the finished file into the
			// inbox, which is a create event. Removals are the bridge's
			// own deletions.
			if event.Has(fsnotify.Create) || event.Has(fsnotify.Write) {
				n.signal()
			}
		case _, ok := <-n.watcher.Errors:
			if !ok {
				return
			}
			// An error (for example a full queue) can hide a new file, so
			// the bridge reads the directory again.
			n.signal()
		}
	}
}

func (n *Notifier) signal() {
	select {
	case n.c <- struct{}{}:
	default:
	}
}

// Ensure creates the inbox directory when it is missing, for example after
// it was removed while the bridge ran.
func (i *Inbox) Ensure() error {
	if err := os.MkdirAll(i.dir, 0o700); err != nil {
		return fmt.Errorf("inbox: create: %w", err)
	}
	return nil
}

// List returns the inbox files in input_id order (UUID v7 time order).
// Entries that are not regular files and files whose names are not
// `<uuid v7>.json` or `<uuid v7>.<signature>.json` are ignored.
func (i *Inbox) List() ([]Item, error) {
	entries, err := os.ReadDir(i.dir)
	if err != nil {
		return nil, fmt.Errorf("inbox: list: %w", err)
	}
	var items []Item
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || !strings.HasSuffix(name, fileSuffix) {
			continue
		}
		id, signature, signed := strings.Cut(strings.TrimSuffix(name, fileSuffix), ".")
		if signed && signature == "" {
			continue
		}
		parsed, err := uuidv7.Parse(id)
		// The canonical text form keeps the lexical order equal to the
		// time order.
		if err != nil || parsed.String() != id {
			continue
		}
		items = append(items, Item{InputID: id, Path: filepath.Join(i.dir, name), Signature: signature})
	}
	slices.SortFunc(items, func(a, b Item) int { return strings.Compare(a.InputID, b.InputID) })
	return items, nil
}

// Item returns the inbox file of inputID, which can be missing.
func (i *Inbox) Item(inputID string) Item {
	return Item{InputID: inputID, Path: filepath.Join(i.dir, inputID+fileSuffix)}
}

// Read parses the file of item. Validation errors wrap ErrMalformed. An entry
// that is not a regular file returns ErrNotRegular without a read.
func Read(item Item, key ed25519.PublicKey) (*sandcrewv1.BridgeInput, error) {
	f, err := openEntry(item.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// The listing can be stale, so the type check uses the opened file.
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrNotRegular
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileSize+1))
	if err != nil {
		return nil, err
	}
	if item.Signature != "" && (len(data) > MaxFileSize || !sandcrewv1.VerifyBridgeControlSignature(key, data, item.Signature)) {
		return nil, ErrUnauthenticated
	}
	if len(data) > MaxFileSize {
		return nil, fmt.Errorf("%w: file is larger than %d bytes", ErrMalformed, MaxFileSize)
	}
	var input sandcrewv1.BridgeInput
	// Unknown fields are discarded, so an input case of a later protocol
	// minor version parses without a case and is rejected as UNSUPPORTED.
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(data, &input); err != nil {
		// The parser error can contain text from the file.
		return nil, fmt.Errorf("%w: invalid protobuf JSON", ErrMalformed)
	}
	if input.RequiresControlSignature() && item.Signature == "" {
		return nil, ErrUnauthenticated
	}
	if input.GetInputId() != item.InputID {
		return nil, fmt.Errorf("%w: input_id differs from the file name", ErrMalformed)
	}
	return &input, nil
}

// Remove deletes the file of item. A missing file is not an error.
func Remove(item Item) error {
	if err := os.Remove(item.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
