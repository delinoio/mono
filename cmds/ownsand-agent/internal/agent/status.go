// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"context"
	"sync"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/version"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Status is the status file of the running agent, which
// `ownsand-agent status` prints.
type Status struct {
	DeviceID      string    `json:"device_id"`
	APIURL        string    `json:"api_url"`
	AgentVersion  string    `json:"agent_version"`
	Runtime       string    `json:"runtime"`
	Connected     bool      `json:"connected"`
	LastConnected time.Time `json:"last_connected,omitzero"`
	UpdateState   string    `json:"update_state"`
	UpdateTarget  string    `json:"update_target,omitempty"`
	Sandboxes     int       `json:"sandboxes"`
	UpdatedAt     time.Time `json:"updated_at"`
	// GuestOSes, BaseImages and Checks are the capabilities of the last
	// capability report of this agent process and CapabilitiesAt is its
	// time; all are empty until the agent built its first report.
	GuestOSes      []string      `json:"guest_oses,omitempty"`
	BaseImages     []string      `json:"base_images,omitempty"`
	Checks         []StatusCheck `json:"checks,omitempty"`
	CapabilitiesAt time.Time     `json:"capabilities_at,omitzero"`
}

// StatusCheck is one hypervisor check of a capability report.
type StatusCheck struct {
	ID     string `json:"id"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail,omitempty"`
}

// setCapabilities records the capabilities of a capability report in the
// status and writes the status file, so that `ownsand-agent status` shows
// the checks that decide which sandboxes the device can run.
func (a *Agent) setCapabilities(ctx context.Context, channel *conn, c *ownsandv1.DeviceCapabilities) {
	var guests, images []string
	for _, g := range c.GetGuestOses() {
		guests = append(guests, g.String())
	}
	for _, b := range c.GetBuiltBaseImages() {
		images = append(images, b.String())
	}
	checks := make([]StatusCheck, 0, len(c.GetHypervisorChecks()))
	for _, ch := range c.GetHypervisorChecks() {
		checks = append(checks, StatusCheck{ID: ch.GetCheckId(), Passed: ch.GetPassed(), Detail: ch.GetDetail()})
	}
	a.mu.Lock()
	if a.conn != channel {
		a.mu.Unlock()
		return
	}
	a.status.GuestOSes, a.status.BaseImages, a.status.Checks = guests, images, checks
	a.status.CapabilitiesAt = time.Now()
	a.mu.Unlock()
	a.writeStatus(ctx)
}

func (a *Agent) setConnected(ctx context.Context, connected bool) {
	a.mu.Lock()
	a.status.Connected = connected
	if connected {
		a.status.LastConnected = time.Now()
	}
	a.mu.Unlock()
	a.writeStatus(ctx)
}

// writeStatus writes the status file. It holds statusMu for the whole
// gather-and-save step, so stopStatusWriter waits for a write that is in
// flight, and it does nothing once the writer is stopped.
func (a *Agent) writeStatus(ctx context.Context) {
	a.statusMu.Lock()
	defer a.statusMu.Unlock()
	if a.statusStopped {
		return
	}
	if a.statusWriteHook != nil {
		a.statusWriteHook()
	}
	state, target := a.updater.State()
	a.mu.Lock()
	s := a.status
	a.mu.Unlock()
	s.DeviceID = a.DeviceID()
	s.APIURL = a.cp.APIURL
	s.AgentVersion = version.Version
	s.Runtime = a.rt.Kind().String()
	s.UpdateState = state.String()
	s.UpdateTarget = target
	s.Sandboxes = len(a.Sandboxes.Entries())
	s.UpdatedAt = time.Now()
	if err := a.st.SaveStatusContext(ctx, s); err != nil {
		a.logger.Warn("write status file failed", "error", err)
	}
}

// stopStatusWriter fences the status file: it waits for a write that is in
// flight, and every later writeStatus (from statusLoop or setConnected)
// does nothing. The device removal calls it before it wipes local data and
// before the final deletion, because statusLoop keeps running during the
// removal and would otherwise write status.json while it is deleted.
func (a *Agent) stopStatusWriter() {
	if a.statusDrainHook != nil {
		a.statusDrainHook()
	}
	a.fenceStatusWriter()
}

// fenceStatusWriter sets the fence without the test hook of stopStatusWriter.
func (a *Agent) fenceStatusWriter() {
	a.statusMu.Lock()
	a.statusStopped = true
	a.statusMu.Unlock()
}

// resumeStatusWriter lifts the fence after a removal attempt that failed
// and left the agent enrolled, so that the status file renews again while
// the removal retries.
func (a *Agent) resumeStatusWriter() {
	a.statusMu.Lock()
	a.statusStopped = false
	a.statusMu.Unlock()
}

// statusRenewInterval is the period of the status file renewal.
const statusRenewInterval = 15 * time.Second

func (a *Agent) statusRenewEvery() time.Duration {
	if a.statusInterval > 0 {
		return a.statusInterval
	}
	return statusRenewInterval
}

// statusRenewal renews the status file during a device removal whose
// confirmation retries.
type statusRenewal struct {
	a    *Agent
	quit chan struct{}
	done chan struct{}
	once sync.Once
}

// startStatusRenewal lifts the status fence that removeDevice set before the
// local wipe, writes the status file at once and renews it until stop. The
// removal needs its own renewal because an interrupted removal that a
// restarted agent continues runs before Run starts statusLoop. While statusLoop
// also runs, both writers are serialized by statusMu and write the same data.
func (a *Agent) startStatusRenewal(ctx context.Context) *statusRenewal {
	a.resumeStatusWriter()
	a.writeStatus(ctx)
	r := &statusRenewal{a: a, quit: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(r.done)
		t := time.NewTicker(a.statusRenewEvery())
		defer t.Stop()
		for {
			select {
			case <-r.quit:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				a.writeStatus(ctx)
			}
		}
	}()
	return r
}

// stop ends the renewal, sets the status fence again and waits for a write
// that is in flight. It does nothing for a nil renewal and when called again.
func (r *statusRenewal) stop() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		close(r.quit)
		<-r.done
		r.a.fenceStatusWriter()
	})
}

func (a *Agent) statusLoop(ctx context.Context) {
	t := time.NewTicker(a.statusRenewEvery())
	defer t.Stop()
	a.writeStatus(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.writeStatus(ctx)
		}
	}
}
