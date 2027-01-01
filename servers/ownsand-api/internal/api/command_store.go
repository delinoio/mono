// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"sync"
	"time"

	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
)

// DefaultCommandGrace is how long the server keeps the record of a command
// whose channel closed before it answered (2 minutes). A late result can
// arrive on a replacement channel of the same device, so the window covers
// the heartbeat timeout of the agent (45 seconds) plus the maximum agent
// reconnect backoff (30 seconds) with margin.
const DefaultCommandGrace = 2 * time.Minute

// pendingCommand is the record of a sent command that has no result yet.
type pendingCommand struct {
	info commandInfo
	// closedAt is when the channel that carried the command closed, or the
	// zero time while that channel is open. The record expires
	// DefaultCommandGrace (Timing.CommandGrace) after closedAt. Every time
	// that commandStore receives is a Service.commandRetentionNow reading
	// (elapsed time on a fixed origin), never a wall-clock time.
	closedAt time.Time
}

// deleteCommandKey identifies in-flight deletes on one channel generation.
type deleteCommandKey struct {
	generation uint64
	sandboxID  string
}

// commandStore holds the pending commands by command ID and coalesces
// outstanding deletes on each channel. Its mutex serializes add with
// markClosed, so a command sent on a channel that is closing is either
// seen as closed by add or marked by markClosed. The zero value is ready
// to use.
type commandStore struct {
	mu      sync.Mutex
	m       map[string]pendingCommand
	deletes map[deleteCommandKey]string
	// Keep ambiguous expiry commits even when a late result consumes the command.
	exportExpiries map[string]unconfirmedExportExpiry
}

// add remembers the command, or returns the ID of an outstanding delete
// for the same sandbox on conn. When conn is already closed (its close
// precedes markClosed), the new record starts expiring at once.
func (c *commandStore) add(id string, info commandInfo, conn *hub.Conn, now time.Time) string {
	p := pendingCommand{info: info}
	c.mu.Lock()
	defer c.mu.Unlock()
	if conn.Context().Err() != nil {
		p.closedAt = now
	} else if info.kind == cmdDeleteSandbox {
		key := deleteCommandKey{generation: info.generation, sandboxID: info.sandboxID}
		if existingID := c.deletes[key]; existingID != "" {
			return existingID
		}
		if c.deletes == nil {
			c.deletes = make(map[deleteCommandKey]string)
		}
		c.deletes[key] = id
	}
	if c.m == nil {
		c.m = map[string]pendingCommand{}
	}
	c.m[id] = p
	return ""
}

// remove forgets a command at once (its enqueue failed).
func (c *commandStore) remove(id string) {
	c.mu.Lock()
	c.releaseDelete(id, c.m[id].info)
	delete(c.m, id)
	c.mu.Unlock()
}

// removeExpiredExport forgets the command for the specified inactive export.
// A missing record may already have been consumed by the result handler.
func (c *commandStore) removeExpiredExport(id, orgID, snapshotID, channelID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.m[id]
	if !ok || !p.matchesExport(orgID, snapshotID, channelID) {
		return false
	}
	delete(c.m, id)
	return true
}

func (p pendingCommand) matchesExport(orgID, snapshotID, channelID string) bool {
	return p.info.kind == cmdExportSnapshot && p.info.orgID == orgID && p.info.snapshotID == snapshotID && p.info.channelID == channelID
}

func (c *commandStore) deferExportExpiry(id, orgID, snapshotID, channelID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.exportExpiries == nil {
		c.exportExpiries = make(map[string]unconfirmedExportExpiry)
	}
	c.exportExpiries[id] = unconfirmedExportExpiry{id, orgID, snapshotID, channelID}
}

type unconfirmedExportExpiry struct {
	commandID, orgID, snapshotID, channelID string
}

func (c *commandStore) unconfirmedExportExpiries() []unconfirmedExportExpiry {
	c.mu.Lock()
	defer c.mu.Unlock()
	outstanding := make([]unconfirmedExportExpiry, 0, len(c.exportExpiries))
	for _, expiry := range c.exportExpiries {
		outstanding = append(outstanding, expiry)
	}
	return outstanding
}

func (c *commandStore) clearExportExpiry(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.exportExpiries[id]
	delete(c.exportExpiries, id)
	return ok
}

// releaseDelete frees only the active delete that belongs to id.
// The caller holds c.mu.
func (c *commandStore) releaseDelete(id string, info commandInfo) {
	if info.kind != cmdDeleteSandbox {
		return
	}
	key := deleteCommandKey{generation: info.generation, sandboxID: info.sandboxID}
	if c.deletes[key] == id {
		delete(c.deletes, key)
	}
}

// takeOutcome is the result of commandStore.take.
type takeOutcome int

const (
	// takeUnknown means the command has no live record: it never existed,
	// was already consumed, or its grace period has passed.
	takeUnknown takeOutcome = iota
	// takeFound means the record belongs to the reporting device; take
	// consumed it.
	takeFound
	// takeWrongDevice means a live record exists for another device; take
	// left it in place.
	takeWrongDevice
)

// take consumes the record of a command for the device that reports its
// result. A record whose grace period has passed counts as absent, also
// before the sweep removed it, and is removed. A live record of another
// device stays in the store, so a result from the wrong device cannot
// discard the command that its expected device still has to complete.
func (c *commandStore) take(id, deviceID string, now time.Time, grace time.Duration) (commandInfo, takeOutcome) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.m[id]
	if !ok {
		return commandInfo{}, takeUnknown
	}
	if p.expired(now, grace) {
		delete(c.m, id)
		return commandInfo{}, takeUnknown
	}
	if p.info.deviceID != deviceID {
		return commandInfo{}, takeWrongDevice
	}
	c.releaseDelete(id, p.info)
	delete(c.m, id)
	return p.info, takeFound
}

// markClosed starts the expiry of the commands that were sent on the
// channel of the device with the generation, and returns their number. The
// channel must already be closed. Records of other channels of the device
// stay untouched.
func (c *commandStore) markClosed(deviceID string, generation uint64, now time.Time) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for id, p := range c.m {
		if p.info.deviceID == deviceID && p.info.generation == generation && p.closedAt.IsZero() {
			c.releaseDelete(id, p.info)
			p.closedAt = now
			c.m[id] = p
			n++
		}
	}
	return n
}

// expire removes the records whose grace period has passed and returns their
// number.
func (c *commandStore) expire(now time.Time, grace time.Duration) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for id, p := range c.m {
		if p.expired(now, grace) {
			delete(c.m, id)
			n++
		}
	}
	return n
}

// len returns the number of retained records.
func (c *commandStore) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.m)
}

func (p pendingCommand) expired(now time.Time, grace time.Duration) bool {
	return !p.closedAt.IsZero() && now.Sub(p.closedAt) >= grace
}
