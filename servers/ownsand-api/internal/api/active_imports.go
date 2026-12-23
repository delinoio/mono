// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"sync"

	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
)

// activeImportKey identifies one import command that the server sent on one
// agent channel for one snapshot.
type activeImportKey struct {
	// conn is the channel generation that received the command. A
	// replacement channel of the same device is a different pointer, so it
	// needs its own assignment.
	conn       *hub.Conn
	snapshotID string
	commandID  string
}

// activeImports tracks the snapshot imports that startSnapshotImport has
// assigned and finishSnapshotImport still waits for. It is in memory only: an import never
// outlives the channel it runs on, because the wait ends with the channel.
// Each assignment is bound to the context that bounds the import wait, so an
// assignment whose wait expired authorizes nothing even while the compensation
// of the expired wait still runs before the waiter clears the entry. The zero
// value is ready to use.
type activeImports struct {
	mu      sync.Mutex
	pending map[activeImportKey]context.Context
	// registering counts, by snapshot ID, the successful import results
	// that the server accepted and whose copy it still records.
	registering map[string]int
}

// register records an import assignment before its command is sent and
// returns the function that clears it. waitCtx is the context that bounds the
// import wait: the assignment stops counting as soon as waitCtx ends. The
// function is idempotent; the caller invokes it on completion, send failure,
// timeout and channel close.
func (a *activeImports) register(waitCtx context.Context, conn *hub.Conn, snapshotID, commandID string) (release func()) {
	key := activeImportKey{conn: conn, snapshotID: snapshotID, commandID: commandID}
	a.mu.Lock()
	if a.pending == nil {
		a.pending = map[activeImportKey]context.Context{}
	}
	a.pending[key] = waitCtx
	a.mu.Unlock()
	return func() { a.end(conn, snapshotID, commandID) }
}

// end clears one import assignment. It is idempotent, so the terminal-result
// acceptance, the waiter's cleanup and the release function of register may
// all call it for the same assignment.
func (a *activeImports) end(conn *hub.Conn, snapshotID, commandID string) {
	a.mu.Lock()
	delete(a.pending, activeImportKey{conn: conn, snapshotID: snapshotID, commandID: commandID})
	a.mu.Unlock()
}

// holdRegistration keeps snapshotID counting as a running import while the
// server records the copy of an accepted successful result, and returns the
// function that ends the hold, which the caller invokes once. The caller takes
// the hold before it ends the assignment, so retention sees no gap between the
// assignment and the copy row. The hold authorizes no download URL and does
// not depend on the channel or the import wait: the copy is still to be
// recorded after either ends.
func (a *activeImports) holdRegistration(snapshotID string) (release func()) {
	a.mu.Lock()
	if a.registering == nil {
		a.registering = map[string]int{}
	}
	a.registering[snapshotID]++
	a.mu.Unlock()
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.registering[snapshotID]--; a.registering[snapshotID] == 0 {
			delete(a.registering, snapshotID)
		}
	}
}

// assigned reports whether conn runs an assigned import of snapshotID. A
// closed channel and an assignment whose wait context ended never count,
// even before the waiter cleared the entry.
func (a *activeImports) assigned(conn *hub.Conn, snapshotID string) bool {
	if conn.Context().Err() != nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for key, waitCtx := range a.pending {
		if key.conn == conn && key.snapshotID == snapshotID && waitCtx.Err() == nil {
			return true
		}
	}
	return false
}

// running reports whether any open channel runs an assigned import of
// snapshotID whose wait context is still active, or the copy of an accepted
// result of snapshotID is still being recorded.
func (a *activeImports) running(snapshotID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.registering[snapshotID] > 0 {
		return true
	}
	for key, waitCtx := range a.pending {
		if key.snapshotID == snapshotID && key.conn.Context().Err() == nil && waitCtx.Err() == nil {
			return true
		}
	}
	return false
}
